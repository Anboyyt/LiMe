package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"lime/internal/api"
	"lime/internal/config"
	"lime/internal/library"
	"lime/internal/logbuf"
	"lime/internal/nightly"
	"lime/internal/scrape"
	"lime/internal/store"
	"lime/internal/version"
)

// autoDetectLibraries 在没配 LIME_LIBRARIES 时按目录结构自动建库：
// 根目录下的一级子目录视为分类，目录名用于推断类型。若识别出的分类名
// 不到一半（含一个都认不出的情况），说明这一层是标题目录而不是分类，
// 把根目录本身注册成一个混合库，避免每部片建一个库。
func autoDetectLibraries(roots []string) []config.LibrarySpec {
	if len(roots) == 0 {
		for _, d := range []string{"/strm", "/media", "./strm"} {
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				roots = append(roots, d)
			}
		}
	}

	out := make([]config.LibrarySpec, 0, 8)
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() && !strings.HasPrefix(name, ".") && name != "__MACOSX" {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			out = addLibrarySpec(out, config.LibrarySpec{Name: mediaLibraryName(root), Path: root, Paths: []string{root}, Kind: "mixed"})
			continue
		}

		specs := make([]config.LibrarySpec, 0, len(names))
		recognized := 0
		for _, name := range names {
			kind := inferLibraryKind(name)
			if kind != "mixed" {
				recognized++
			}
			path := filepath.Join(root, name)
			specs = append(specs, config.LibrarySpec{
				Name:  name,
				Path:  path,
				Paths: []string{path},
				Kind:  kind,
			})
		}
		// 分类名识别不过半，说明根目录本身就是单个媒体库；
		// 否则只有个别标题碰巧带「电影/剧/动漫」就会把每个标题建成一个库。
		if recognized*2 < len(names) {
			out = addLibrarySpec(out, config.LibrarySpec{Name: mediaLibraryName(root), Path: root, Paths: []string{root}, Kind: "mixed"})
			continue
		}
		for _, spec := range specs {
			out = addLibrarySpec(out, spec)
		}
	}
	return out
}

// addLibrarySpec 按「同名 + 同类型」合并自动探测出的库，把一个库的多个
// 路径合到一起。典型场景是 /strm 和 /media 各挂一块盘：两个根目录都会被
// 识别成「媒体库」，合并后只出现一个入口；分类目录（电影/剧集）同理。
func addLibrarySpec(out []config.LibrarySpec, spec config.LibrarySpec) []config.LibrarySpec {
	for i := range out {
		if out[i].Name == spec.Name && out[i].Kind == spec.Kind {
			out[i].Paths = append(out[i].Paths, spec.Paths...)
			if out[i].Path == "" {
				out[i].Path = spec.Path
			}
			return out
		}
	}
	return append(out, spec)
}

// mediaLibraryName 给「根目录本身就是库」的情况取可读名字：
// 容器内挂载点固定叫 /strm、/media，直接用会显示成 strm / media。
func mediaLibraryName(root string) string {
	base := filepath.Base(filepath.Clean(root))
	switch base {
	case "strm", "media":
		return "媒体库"
	}
	return base
}

// inferLibraryKind 按目录名猜库类型；猜不出来的留给用户配置
// LIME_LIBRARIES 或在面板里改。
func inferLibraryKind(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "演唱"), strings.Contains(n, "电影"),
		strings.Contains(n, "movie"), strings.Contains(n, "film"):
		return "movies"
	case strings.Contains(n, "剧"), strings.Contains(n, "动漫"), strings.Contains(n, "动画"),
		strings.Contains(n, "综艺"), strings.Contains(n, "纪录"), strings.Contains(n, "儿童"),
		strings.Contains(n, "tv"), strings.Contains(n, "show"), strings.Contains(n, "series"),
		strings.Contains(n, "anime"):
		return "tvshows"
	default:
		return "mixed"
	}
}

func main() {
	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create data dir: %v\n", err)
		os.Exit(1)
	}

	// 进程级 ctx：SIGINT/SIGTERM 时取消。HTTP 优雅退出、扫描/探测/刮削、
	// 定时任务以及所有 store 查询都派生自它，退出时不再有查询悬在写锁上。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	baseLogger, logFile := setupLogging(cfg)
	if logFile != nil {
		defer func() { _ = logFile.Close() }()
	}
	logger := baseLogger.With("component", "startup")
	if logFile != nil {
		logger.Info("file log enabled", "event", "log.file", "dir", cfg.LogDir,
			"max_mb", cfg.LogFileMB, "keep", cfg.LogKeep)
	}

	dbPath := cfg.DBPath
	if dbPath == "" {
		dbPath = filepath.Join(cfg.DataDir, "lime.db")
	}
	logger.Info("LiMe starting", "event", "startup.begin",
		"version", version.Version, "protocol", cfg.Version, "http", cfg.HTTPAddr, "data", cfg.DataDir, "db", dbPath,
		"log_level", logbuf.LevelName(logbuf.LevelVar().Level()), "log_dir", cfg.LogDir,
		"libraries_env", len(cfg.Libraries), "scan_on_start", cfg.ScanOnStart,
		"realtime", cfg.RealtimeMonitor, "probe", cfg.ProbeEnabled,
		"scrape", len(cfg.TMDBAPIKeys) > 0, "backup_at", cfg.BackupDailyAt)

	db, err := openDatabase(ctx, dbPath, cfg, logger)
	if err != nil {
		logger.Error("init database", "err", err)
		os.Exit(1) //nolint:gocritic // 启动期失败直接退出；defer 的资源关闭由 OS 回收
	}
	defer func() { _ = db.Close() }()
	// 历史数据修复/清理（已播回填、tombstone、孤儿条目）放到后台独占任务执行，
	// 不阻塞 HTTP 启动；具体见 runStartupMaintenance。

	startPeriodicPurge(ctx, db)
	startSearchIndexRebuild(ctx, db, logger)

	libs, err := seedLibraries(ctx, cfg, db, logger)
	if err != nil {
		logger.Error("init libraries", "err", err)
		os.Exit(1)
	}
	applyPanelConfig(ctx, &cfg, db)

	scanner := library.New(db, baseLogger)
	// 扫描结束后核对数据库里的 images/ 图片引用是否还在；
	// 文件被删掉的引用会清空，随后「缺图回填」/每日刮削可以重新补齐。
	scraper := scrape.New(cfg, db, baseLogger)
	scraper.SetContext(ctx)
	scanner.SetOnScanDone(func() {
		if _, err := scraper.ReconcileImageRefs(); err != nil {
			logger.Warn("reconcile image refs failed", "err", err)
		}
	})

	// handler 在 monitor 之后创建，用指针让 onIngest 回调能拿到 prober。
	var apiHandler *api.Handler
	monitor := library.NewMonitor(db, scanner, baseLogger, cfg.RealtimeMonitor, func(ids []string) {
		// 入库条目统一走合并队列：精准刮削和即时探测各自去重、顺序消费；
		// 新入库/变更的条目立即探测，片头片尾在同一次 ffprobe 里顺带提取。
		if apiHandler != nil {
			apiHandler.EnqueueIngestedItems(ids)
		}
	})
	// 启动期重 IO 任务错峰：首扫（增量）和实时监控首次加 watch 先走，
	// 维护/补数据等两者都结束再开始。慢盘上几件事同时走盘会把 /health/deep
	// 拖到几十秒、容器被判 unhealthy；实时监控本身不延后，避免停机期间的
	// 变更落在「扫描已走过、watch 还没加上」的空档里。监控关闭时
	// WaitInitialWatch 立即返回，没有媒体库时不等待。
	scanDone := make(chan struct{})
	waitStartupIO := func() {
		<-scanDone
		if len(libs) > 0 {
			monitor.WaitInitialWatch(ctx)
		}
	}
	// 维护和补数据共用同一把全局门，合并成一个 goroutine 顺序执行，
	// 避免两者同时等锁、先后顺序不确定。
	go func() {
		waitStartupIO()
		runStartupMaintenance(ctx, db, baseLogger)
		runStartupBackfills(ctx, db, baseLogger)
	}()

	handler, apiHandler, err := api.New(cfg, db, baseLogger, scanner, scraper, monitor)
	if err != nil {
		logger.Error("init api", "err", err)
		os.Exit(1)
	}
	apiHandler.SetContext(ctx)

	// 实时监控先启动：它负责加 inotify watch 和收集事件，启动对账会
	// 自己等扫描结束（reconcile 里有 scanner.Status().Running 判断），
	// 因此扫描期间的新增/删除不会丢，也不会和扫描抢写锁。
	// 维护/补数据任务会等首扫和首次 watch 注册都完成（见 waitStartupIO）。
	if len(libs) > 0 {
		go monitor.Run(ctx)
	}

	startScans(ctx, cfg, libs, scanner, logger, scanDone)

	// 升级到新封面版本后，先等启动稳定再后台补生成，避免首次打开首页时逐个等待。
	if len(libs) > 0 {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
			}
			apiHandler.PreGenerateCovers()
		}()
	}
	// 调度器无条件启动：没有媒体库时备份任务仍然要按计划执行。
	coverGen := api.NewCoverGenerator(cfg, db, baseLogger.With("component", "cover"))
	go runDailyScheduler(ctx, cfg, db, scanner, scraper, coverGen, baseLogger)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// 空闲的 keep-alive 连接默认永不回收（IdleTimeout=0 时退化为 ReadTimeout，
		// 而这里没设 ReadTimeout），客户端异常断开或切网络后 fd/goroutine 只增不减。
		// 不设 WriteTimeout：大列表/图片响应遇到慢客户端会被整条掐断。
		IdleTimeout: 90 * time.Second,
	}

	go func() {
		logger.Info("LiMe listening", "event", "startup.ready", "addr", cfg.HTTPAddr, "data", cfg.DataDir, "db", dbPath)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()

	logger.Info("shutting down", "event", "shutdown")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	// 先停探测 worker/后台调度并等在跑任务退出，再让 defer db.Close() 关库，
	// 否则探测会继续查库刷出 database is closed 告警。
	if err := apiHandler.Shutdown(shutdownCtx); err != nil {
		logger.Warn("probe shutdown timed out", "err", err)
	}
}

// setupLogging 初始化日志输出：stdout + 可选滚动文件（LIME_LOG_FILE_MB > 0）。
func setupLogging(cfg config.Config) (*slog.Logger, *logbuf.RotatingWriter) {
	logbuf.SetBaseLevel(logbuf.ParseLevel(cfg.LogLevel))
	var logFile *logbuf.RotatingWriter
	sinks := []io.Writer{os.Stdout}
	if cfg.LogFileMB > 0 {
		f, err := logbuf.NewRotatingWriter(cfg.LogDir, int64(cfg.LogFileMB)<<20, cfg.LogKeep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open log file: %v\n", err)
		} else {
			logFile = f
			sinks = append(sinks, f)
		}
	}
	textLog := slog.NewTextHandler(io.MultiWriter(sinks...), &slog.HandlerOptions{Level: logbuf.LevelVar()})
	logger := slog.New(logbuf.NewHandler(textLog, logbuf.Default()))
	slog.SetDefault(logger)
	return logger, logFile
}

// openDatabase 打开数据库、执行迁移、补齐索引并确保管理员存在。
func openDatabase(ctx context.Context, dbPath string, cfg config.Config, logger *slog.Logger) (*store.DB, error) {
	db, err := store.Open(dbPath, store.OpenOptions{
		CacheMB: cfg.SQLiteCacheMB,
		MmapMB:  cfg.SQLiteMmapMB,
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	logger.Info("database migrating", "event", "db.migrate.start")
	migrateStart := time.Now()
	if err := db.Migrate(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	logger.Info("database ready", "event", "db.migrate.done",
		"dur", time.Since(migrateStart).Round(time.Millisecond).String())
	if err := db.EnsureItemPersonsIndex(ctx); err != nil {
		logger.Warn("item persons index unavailable", "err", err)
	}
	if err := db.EnsureItemGenresIndex(ctx); err != nil {
		logger.Warn("item genres index unavailable", "err", err)
	}
	if err := db.EnsureAdmin(ctx, cfg.AdminUser, cfg.AdminPass); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure admin: %w", err)
	}
	return db, nil
}

// startPeriodicPurge 清理不发 Stopped 的客户端留下的僵尸会话与 90 天前的卡顿记录：
// 启动时执行一次，之后每小时一次，ctx 取消后循环退出。
func startPeriodicPurge(ctx context.Context, db *store.DB) {
	purge := func() {
		_, _ = db.PurgeStalePlaybackSessions(ctx, time.Now().Add(-store.PlaybackSessionRetention))
		_, _ = db.PurgePlaybackStalls(ctx, time.Now().Add(-90*24*time.Hour).Unix())
	}
	purge()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				purge()
			}
		}
	}()
}

// startSearchIndexRebuild 搜索索引首次/版本变化重建要扫全库，放后台执行；
// 重建完成前搜索自动退回 LIKE，不再挡住 HTTP 启动。
func startSearchIndexRebuild(ctx context.Context, db *store.DB, logger *slog.Logger) {
	go func() {
		if rebuilt, err := db.EnsureSearchIndex(ctx); err != nil {
			logger.Warn("search index unavailable, fallback to LIKE", "err", err)
		} else if rebuilt {
			logger.Info("search index built")
		}
	}()
}

// seedLibraries 只在数据库还没有库时用环境变量/自动探测初始化；之后以面板管理为准，
// 这样面板里改名/删除的库不会在重启后被 LIME_LIBRARIES 覆盖回来。返回当前库列表。
func seedLibraries(ctx context.Context, cfg config.Config, db *store.DB, logger *slog.Logger) ([]*store.Library, error) {
	existing, err := db.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	if len(existing) == 0 {
		specs := cfg.Libraries
		if len(specs) == 0 {
			// 没配 LIME_LIBRARIES 时按挂载目录自动建库：一级子目录
			// 当作分类（电影/剧集/动漫…），目录名用于推断类型。
			specs = autoDetectLibraries(cfg.LibraryRoots)
			for _, spec := range specs {
				logger.Info("library auto-detected", "name", spec.Name, "paths", strings.Join(spec.Paths, ","), "kind", spec.Kind)
			}
		}
		for _, spec := range specs {
			paths := spec.Paths
			if len(paths) == 0 && spec.Path != "" {
				paths = []string{spec.Path}
			}
			if len(paths) == 0 {
				continue
			}
			var lib *store.Library
			if len(paths) == 1 {
				lib, err = db.UpsertLibrary(ctx, spec.Name, paths[0], spec.Kind)
			} else {
				lib, err = db.CreateLibrary(ctx, spec.Name, paths, spec.Kind)
			}
			if err != nil {
				logger.Error("register library", "name", spec.Name, "paths", strings.Join(paths, ","), "err", err)
				continue
			}
			logger.Info("library registered", "name", lib.Name, "paths", strings.Join(lib.Paths, ","), "kind", lib.Kind)
		}
	} else if len(cfg.Libraries) > 0 {
		logger.Info("libraries managed in database; LIME_LIBRARIES seeding skipped", "count", len(existing))
	}
	libs, err := db.ListLibraries(ctx)
	if err != nil {
		return nil, err
	}
	// 库路径实际不存在时（常见于 compose 里路径拼错或没挂上）提前告警，
	// 避免扫描完 0 条才发现。嵌套在只读挂载下的情况容器根本起不来，
	// 这里管不到。
	for _, lib := range libs {
		paths := lib.Paths
		if len(paths) == 0 && lib.Path != "" {
			paths = []string{lib.Path}
		}
		for _, p := range paths {
			if st, statErr := os.Stat(p); statErr != nil || !st.IsDir() {
				logger.Warn("library path not found; check volume mount", "library", lib.Name, "path", p)
			}
		}
	}
	if len(libs) == 0 {
		logger.Warn("no libraries configured; add one in /web/ or set LIME_LIBRARIES=\"名称|路径|类型\"")
	}
	return libs, nil
}

// applyPanelConfig 读取面板里保存的运行时配置，覆盖环境变量默认值。
func applyPanelConfig(ctx context.Context, cfg *config.Config, db *store.DB) {
	if v, err := db.GetSetting(ctx, "tmdb_api_keys"); err == nil && v != "" {
		keys := make([]string, 0, 4)
		for _, k := range strings.Split(v, "\n") {
			if k = strings.TrimSpace(k); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			cfg.TMDBAPIKeys = keys
		}
	} else if v, err := db.GetSetting(ctx, "tmdb_api_key"); err == nil && v != "" {
		// 兼容早期只存了一个 key 的版本
		cfg.TMDBAPIKeys = []string{v}
		cfg.TMDBAPIKey = v
	}
	if v, err := db.GetSetting(ctx, "tmdb_proxy"); err == nil {
		cfg.TMDBProxy = v
	}
}

// startScans 启动后台扫描：启动后的首次增量扫描（可选）与周期性重扫。
// 两个扫描都走 Scanner 自己的取消机制，不阻塞 HTTP 启动。
func startScans(ctx context.Context, cfg config.Config, libs []*store.Library, scanner *library.Scanner, logger *slog.Logger, scanDone chan struct{}) {
	// 启动扫描用增量模式：29 万条全量重写每条 6-8 条 SQL，重启后要很久
	// 才能恢复实时入库；增量模式按 mtime/size 跳过未变化文件。
	// 需要彻底清理时在面板里手动执行全量扫描。
	if len(libs) > 0 && cfg.ScanOnStart {
		go func() {
			defer close(scanDone)
			start := time.Now()
			count, err := scanner.ScanAllFast()
			if err != nil {
				if errors.Is(err, context.Canceled) {
					logger.Info("initial scan stopped by user", "strm", count)
				} else {
					logger.Error("initial scan failed", "err", err)
				}
			} else {
				logger.Info("initial scan done", "event", "scan.initial_finish", "strm", count, "dur", time.Since(start).String())
			}
		}()
	} else {
		if len(libs) > 0 {
			logger.Info("startup scan disabled; POST /Library/Refresh to scan manually")
		}
		close(scanDone)
	}

	// 周期性重扫
	if len(libs) > 0 && cfg.ScanInterval > 0 {
		go func() {
			ticker := time.NewTicker(cfg.ScanInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				start := time.Now()
				count, err := scanner.ScanAllFast()
				if err != nil {
					if errors.Is(err, context.Canceled) {
						logger.Info("periodic scan stopped by user", "strm", count)
					} else {
						logger.Error("periodic scan failed", "err", err)
					}
					continue
				}
				logger.Info("periodic scan done", "event", "scan.periodic_finish", "strm", count, "dur", time.Since(start).String())
			}
		}()
	}
}

// dailyCatchUpWindow：进程在定时点之后启动时，只要还在这个窗口内就补跑一次；
// 超过窗口则等下一个周期，避免白天重启把凌晨任务突然跑起来。
const dailyCatchUpWindow = time.Hour

// orphanPurgeInterval 限制启动时的孤儿条目兜底清理频率。
// 正常删除由扫描/监控即时完成，这项只用于修复历史版本遗留的脏数据；
// 每次启动都全表扫描 30 万条会在冷盘上耗几十秒并干扰启动后的首页响应。
const orphanPurgeInterval = 24 * time.Hour

func shouldRunOrphanPurge(ctx context.Context, db *store.DB) bool {
	last, err := db.GetSetting(ctx, "orphan_purge_at")
	if err != nil || last == "" {
		return true
	}
	ts, err := strconv.ParseInt(last, 10, 64)
	if err != nil {
		return true
	}
	return time.Since(time.Unix(ts, 0)) >= orphanPurgeInterval
}

// runStartupMaintenance 把历史数据修复/清理从启动阻塞路径挪到后台独占任务，
// 和启动扫描/每日任务通过 nightly 门串行。
func runStartupMaintenance(ctx context.Context, db *store.DB, logger *slog.Logger) {
	logger = logger.With("component", "startup")
	if !nightly.Lock(ctx, "startup-maintenance") {
		return
	}
	defer nightly.Unlock("startup-maintenance")
	start := time.Now()
	logger.Info("startup maintenance begin", "event", "startup.maintenance_begin")

	if n, err := db.BackfillPlayedFromProgress(ctx, store.PlayedPercent); err != nil {
		logger.Warn("backfill played states", "err", err)
	} else if n > 0 {
		logger.Info("played states backfilled", "count", n)
	}
	if n, err := db.ResolveTombstones(ctx); err != nil {
		logger.Warn("resolve source tombstones", "err", err)
	} else if n > 0 {
		logger.Info("source tombstones resolved", "count", n)
	}
	if n, err := db.PruneTombstones(ctx, time.Now().AddDate(-1, 0, 0).Unix()); err != nil {
		logger.Warn("prune source tombstones", "err", err)
	} else if n > 0 {
		logger.Info("source tombstones pruned", "count", n)
	}
	if shouldRunOrphanPurge(ctx, db) {
		if n, err := db.PurgeOrphanItems(ctx); err != nil {
			logger.Warn("purge orphan items", "err", err)
		} else {
			if n > 0 {
				logger.Info("orphan items removed", "count", n)
			}
			_ = db.SetSetting(ctx, "orphan_purge_at", strconv.FormatInt(time.Now().Unix(), 10))
		}
	}
	if n, err := db.PurgeOrphanScrapeFailures(ctx); err != nil {
		logger.Warn("purge orphan scrape failures", "err", err)
	} else if n > 0 {
		logger.Info("orphan scrape failures removed", "count", n)
	}
	logger.Info("startup maintenance done", "event", "startup.maintenance_done",
		"dur", time.Since(start).Round(time.Millisecond).String())
}

// runStartupBackfills 是老库升级后的补数据任务（拼音/演员/类型索引），
// 和启动维护串行执行，共用全局独占门。
func runStartupBackfills(ctx context.Context, db *store.DB, logger *slog.Logger) {
	if !nightly.Lock(ctx, "startup-backfills") {
		return
	}
	defer nightly.Unlock("startup-backfills")
	start := time.Now()
	logger.Info("startup backfills begin", "event", "startup.backfill_begin")
	if err := db.BackfillRatingScores(ctx); err != nil {
		logger.Warn("backfill rating scores", "err", err)
	}
	if n, err := db.BackfillPinyin(ctx); err != nil {
		logger.Warn("backfill pinyin", "err", err)
	} else if n > 0 {
		logger.Info("pinyin sort keys built", "items", n)
	}
	personStart := time.Now()
	n, err := db.BackfillPersonsFromItems(ctx)
	if err != nil {
		logger.Warn("backfill persons", "err", err)
	} else if n > 0 {
		logger.Info("persons index built", "persons", n, "dur", time.Since(personStart).String())
	}
	if n, err := db.BackfillItemPersons(ctx); err != nil {
		logger.Warn("backfill item persons", "err", err)
	} else if n > 0 {
		logger.Info("item persons index built", "rows", n, "dur", time.Since(personStart).String())
	}
	if n, err := db.BackfillItemPersonActors(ctx); err != nil {
		logger.Warn("backfill item person actors", "err", err)
	} else if n > 0 {
		logger.Info("item person actor flags built", "rows", n, "dur", time.Since(personStart).String())
	}
	if n, err := db.NormalizeItemGenres(ctx); err != nil {
		logger.Warn("normalize item genres", "err", err)
	} else if n > 0 {
		logger.Info("item genres normalized", "items", n)
	}
	if n, err := db.BackfillItemGenres(ctx); err != nil {
		logger.Warn("backfill item genres", "err", err)
	} else if n > 0 {
		logger.Info("item genres index built", "rows", n, "dur", time.Since(personStart).String())
	}
	_ = db.Optimize()
	logger.Info("startup backfills done", "event", "startup.backfill_done",
		"dur", time.Since(start).Round(time.Millisecond).String())
}

type dailyTask struct {
	key        string
	defaultAt  string
	settingKey string
	offAllowed bool
	run        func() error
}

type dailyResult struct {
	taskKey     string
	scheduleKey string
	err         error
}

const (
	dailyRetryDelay = 10 * time.Minute
	dailyRetryMax   = 3
)

// dailySettingAt 返回任务当前生效的时间；off 或非法返回空串。
func dailySettingAt(ctx context.Context, db *store.DB, settingKey, def string, offAllowed bool) string {
	raw := def
	if v, err := db.GetSetting(ctx, settingKey); err == nil && strings.TrimSpace(v) != "" {
		raw = v
	}
	if offAllowed && strings.EqualFold(strings.TrimSpace(raw), "off") {
		return ""
	}
	return normalizeDaily(raw)
}

// nextDailyDue 计算下一次执行时间。lastKey 记录上次已执行的「日期 HH:MM」，
// 进程重启后也能判断今天是否已经跑过；错过时间点但仍在补跑窗口内时立即到期。
func nextDailyDue(now time.Time, at, lastKey string) (due bool, key string, next time.Time) {
	at = normalizeDaily(at)
	if at == "" {
		return false, "", time.Time{}
	}
	parts := strings.SplitN(at, ":", 2)
	hh, _ := strconv.Atoi(parts[0])
	mm, _ := strconv.Atoi(parts[1])
	scheduled := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	key = now.Format("2006-01-02") + " " + at
	if now.Before(scheduled) {
		return false, key, scheduled
	}
	if lastKey != key && now.Sub(scheduled) <= dailyCatchUpWindow {
		return true, key, now
	}
	return false, key, scheduled.Add(24 * time.Hour)
}

// dailyCollectionAllowed 判断每日合集回填是否该执行：合集总开关与自动合集开关
// 都开启才跑（与 API 层口径一致，未配置视为开启）。
func dailyCollectionAllowed(ctx context.Context, db *store.DB) bool {
	for _, key := range []string{"collections_enabled", "collections_auto_enabled"} {
		v, err := db.GetSetting(ctx, key)
		if err != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "false", "0", "off", "no":
			return false
		}
	}
	return true
}

// runDailyScheduler 统一调度每日扫描、刮削、封面、合集回填和备份。
// 用 timer 等到精确的下次时间，不靠每分钟字符串比较；任务在 goroutine 里执行，
// 不会阻塞调度循环；任务成功后才写入 daily_last_*，失败按间隔补跑，最多尝试
// dailyRetryMax 次；重启后仍可补跑/防重。
//
// 每日刮削结束后会在同一任务里按固定顺序串行执行夜间链：缺图回填 → 已到点的
// 封面预生成 → 已到点的合集回填，避免它们各自按固定时刻抢全局锁。
func runDailyScheduler(ctx context.Context, cfg config.Config, db *store.DB, scanner *library.Scanner, scraper *scrape.Scraper, coverGen *api.Handler, baseLogger *slog.Logger) {
	scanLog := baseLogger.With("component", "scan")
	scrapeLog := baseLogger.With("component", "scrape")
	backupLog := baseLogger.With("component", "backup")
	collectionLog := baseLogger.With("component", "collection")
	logger := baseLogger.With("component", "daily")

	collectionRun := func() error {
		if !scraper.Enabled() {
			collectionLog.Warn("daily collections skipped: TMDB key not configured")
			return nil
		}
		if !dailyCollectionAllowed(ctx, db) {
			collectionLog.Info("daily collections skipped: collections disabled")
			return nil
		}
		if err := scraper.RunCollectionBackfill(ctx); err != nil {
			return fmt.Errorf("daily collections failed: %w", err)
		}
		st := scraper.CollectionStatus()
		collectionLog.Info("daily collections done", "processed", st.Processed, "total", st.Total)
		return nil
	}

	tasks := []dailyTask{
		{
			key: "scan", defaultAt: cfg.ScanDailyAt, settingKey: "scan_daily_at",
			run: func() error {
				return runDailyScanOnce(cfg, db, scanner, scraper, scanLog)
			},
		},
		{
			key: "scrape", defaultAt: cfg.ScrapeDailyAt, settingKey: "scrape_daily_at",
			run: func() error {
				if !scraper.Enabled() {
					scrapeLog.Warn("daily scrape skipped: TMDB key not configured")
				} else {
					n, err := scraper.Run()
					if err != nil {
						return fmt.Errorf("daily scrape failed: %w", err)
					}
					scrapeLog.Info("daily scrape done", "items", n)
				}
				runNightlyChain(ctx, db, scraper, coverGen, logger, scrapeLog, collectionLog)
				return nil
			},
		},
		{
			key: "covers", defaultAt: api.DefaultCoverDailyAt, settingKey: "cover_daily_at", offAllowed: true,
			run: func() error { coverGen.RunPreGenerateCovers("每日"); return nil },
		},
		{
			// 合集每日增量回填：只处理还没查过合集归属的电影和待同步详情/旧版本
			// 合集，新刮削的电影已顺带写入映射，日常一般很快结束；新库首次会跑久一点。
			key: "collections", defaultAt: api.DefaultCollectionDailyAt, settingKey: "collection_daily_at", offAllowed: true,
			run: collectionRun,
		},
		{
			key: "backup", defaultAt: cfg.BackupDailyAt, settingKey: "backup_daily_at", offAllowed: true,
			run: func() error {
				dir, keep := backupTarget(ctx, cfg, db)
				return runBackupOnce(ctx, dir, db, keep, backupLog)
			},
		},
	}

	results := make(chan dailyResult, len(tasks))
	running := make(map[string]bool, len(tasks))
	attempts := make(map[string]int, len(tasks))
	retryAt := make(map[string]time.Time, len(tasks))

	for {
		// 先收取已经结束的任务结果。成功才写 daily_last_*；失败留空以便重试。
		for {
			drained := false
			select {
			case res := <-results:
				running[res.taskKey] = false
				if res.err != nil {
					attempts[res.taskKey]++
					logger.Warn("daily task failed", "task", res.taskKey,
						"attempt", attempts[res.taskKey], "err", res.err)
					if attempts[res.taskKey] < dailyRetryMax {
						retryAt[res.taskKey] = time.Now().Add(dailyRetryDelay)
					} else {
						// 今天不再重试，记成已处理，等下一个周期。
						_ = db.SetSetting(ctx, "daily_last_"+res.taskKey, res.scheduleKey)
						logger.Warn("daily task giving up for today", "task", res.taskKey,
							"attempts", attempts[res.taskKey])
						attempts[res.taskKey] = 0
						delete(retryAt, res.taskKey)
					}
				} else {
					if err := db.SetSetting(ctx, "daily_last_"+res.taskKey, res.scheduleKey); err != nil {
						logger.Warn("record daily last run failed", "task", res.taskKey, "err", err)
					}
					attempts[res.taskKey] = 0
					delete(retryAt, res.taskKey)
				}
			default:
				drained = true
			}
			if drained {
				break
			}
		}

		now := time.Now()
		wake := now.Add(30 * time.Second) // 面板改时间后最迟 30 秒生效
		for _, t := range tasks {
			at := dailySettingAt(ctx, db, t.settingKey, t.defaultAt, t.offAllowed)
			if at == "" {
				continue
			}
			lastKey, _ := db.GetSetting(ctx, "daily_last_"+t.key)
			due, key, next := nextDailyDue(now, at, lastKey)
			if due && !running[t.key] {
				// 每日刮削（含其后的夜间链）正在跑：不抢锁触发封面/合集，
				// 刮削结束后的夜间链会按顺序执行已到点的任务。
				if (t.key == "covers" || t.key == "collections") && running["scrape"] {
					continue
				}
				if rt := retryAt[t.key]; !rt.IsZero() && now.Before(rt) {
					if rt.Before(wake) {
						wake = rt
					}
					continue
				}
				running[t.key] = true
				logger.Info("daily task triggered", "task", t.key, "at", at,
					"attempt", attempts[t.key]+1)
				run := t.run
				tk, sk := t.key, key
				go func() {
					var err error
					func() {
						defer func() {
							if v := recover(); v != nil {
								err = fmt.Errorf("panic: %v", v)
							}
						}()
						err = run()
					}()
					results <- dailyResult{taskKey: tk, scheduleKey: sk, err: err}
				}()
				continue
			}
			if due {
				// 正在运行：结果写入缓冲通道，下一轮（≤30 秒）收取。
				continue
			}
			if !next.IsZero() && next.Before(wake) {
				wake = next
			}
		}
		if d := time.Until(wake); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// dailyKey 返回某个定时任务在 now 所在日期的「日期 HH:MM」键，与 nextDailyDue 口径一致。
func dailyKey(now time.Time, at string) string {
	return now.Format("2006-01-02") + " " + at
}

// dailyTimeReached 表示 now 是否已到当天 at（HH:MM）。用于夜间链判断下游任务
// 是否已到设定时间：时间只作为「不早于」，没到点的仍留给调度器到点触发。
func dailyTimeReached(now time.Time, at string) bool {
	at = normalizeDaily(at)
	if at == "" {
		return false
	}
	parts := strings.SplitN(at, ":", 2)
	hh, _ := strconv.Atoi(parts[0])
	mm, _ := strconv.Atoi(parts[1])
	scheduled := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	return !now.Before(scheduled)
}

// runNightlyChain 在每日刮削结束后按固定顺序串行执行「缺图回填 → 封面预生成 →
// 合集回填」。三者共用全局独占门，以前各自按固定时刻抢锁（封面排队白等、
// 缺图回填被挤掉、合集撞锁放弃）；这里依次执行已到设定时间的任务，
// 还没到点的留给调度器到点触发，用户改的时间仍是「不早于」。
func runNightlyChain(ctx context.Context, db *store.DB, scraper *scrape.Scraper, coverGen *api.Handler, logger, scrapeLog, collectionLog *slog.Logger) {
	if ctx.Err() != nil {
		return
	}
	if scraper.Enabled() {
		logger.Info("nightly chain: artwork backfill begin", "event", "chain.artwork_begin")
		if err := scraper.RunArtworkBackfillSync(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			scrapeLog.Warn("nightly chain: artwork backfill failed", "err", err)
		} else {
			logger.Info("nightly chain: artwork backfill done", "event", "chain.artwork_done")
		}
	}
	now := time.Now()
	if at := dailySettingAt(ctx, db, "cover_daily_at", api.DefaultCoverDailyAt, true); at != "" && dailyTimeReached(now, at) {
		key := dailyKey(now, at)
		if last, _ := db.GetSetting(ctx, "daily_last_covers"); last != key {
			logger.Info("nightly chain: covers begin", "event", "chain.covers_begin", "at", at)
			coverGen.RunPreGenerateCovers("每日（刮削后）")
			_ = db.SetSetting(ctx, "daily_last_covers", key)
			logger.Info("nightly chain: covers done", "event", "chain.covers_done")
		}
	}
	if !scraper.Enabled() || !dailyCollectionAllowed(ctx, db) || ctx.Err() != nil {
		return
	}
	now = time.Now()
	if at := dailySettingAt(ctx, db, "collection_daily_at", api.DefaultCollectionDailyAt, true); at != "" && dailyTimeReached(now, at) {
		key := dailyKey(now, at)
		if last, _ := db.GetSetting(ctx, "daily_last_collections"); last != key {
			logger.Info("nightly chain: collections begin", "event", "chain.collections_begin", "at", at)
			if err := scraper.RunCollectionBackfill(ctx); err != nil {
				collectionLog.Warn("nightly chain: collections failed", "err", err)
			} else {
				_ = db.SetSetting(ctx, "daily_last_collections", key)
				logger.Info("nightly chain: collections done", "event", "chain.collections_done")
			}
		}
	}
}

func backupTarget(ctx context.Context, cfg config.Config, db *store.DB) (dir string, keep int) {
	dir = cfg.BackupDir
	if v, err := db.GetSetting(ctx, "backup_dir"); err == nil && strings.TrimSpace(v) != "" {
		dir = strings.TrimSpace(v)
	}
	if dir == "" {
		dir = cfg.DataDir
	}
	keep = cfg.BackupKeep
	if v, err := db.GetSetting(ctx, "backup_keep"); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			keep = n
		}
	}
	return dir, keep
}

// runDailyScanOnce 做一次每日增量扫描；互斥由 Scanner 内部的 nightly 门保证。
func runDailyScanOnce(cfg config.Config, db *store.DB, scanner *library.Scanner, scraper *scrape.Scraper, logger *slog.Logger) error {
	start := time.Now()
	count, err := scanner.ScanAllFast()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			logger.Info("daily scan stopped by user", "strm", count)
			return nil
		}
		logger.Error("daily scan failed", "err", err)
		return err
	}
	logger.Info("daily scan done", "event", "scan.daily_finish", "strm", count, "dur", time.Since(start).String())
	cleanupImageCache(cfg.DataDir, logger)
	return nil
}

// cleanupImageCache 清理 90 天没有访问过的缩略图缓存。
func cleanupImageCache(dataDir string, logger *slog.Logger) {
	dir := filepath.Join(dataDir, "image-cache")
	cutoff := time.Now().AddDate(0, 0, -90)
	removed := 0
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.ModTime().Before(cutoff) && os.Remove(path) == nil {
			removed++
		}
		return nil
	})
	if removed > 0 {
		logger.Info("image cache cleaned", "removed", removed)
	}
}

// normalizeDaily 把 "3:00" / "03:00" 统一成 "03:00"，非法返回空。
func normalizeDaily(s string) string {
	parts := strings.SplitN(strings.TrimSpace(s), ":", 2)
	if len(parts) != 2 {
		return ""
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}

// runBackupOnce 做一次 SQLite 快照并清理旧备份；备份属于重 IO 独占任务。
func runBackupOnce(ctx context.Context, dir string, db *store.DB, keep int, log *slog.Logger) error {
	if !nightly.Lock(ctx, "backup") {
		return fmt.Errorf("backup canceled")
	}
	defer nightly.Unlock("backup")
	start := time.Now()
	name := "lime.db.bak-" + time.Now().Format("20060102-150405")
	compress := false
	if v, err := db.GetSetting(ctx, "backup_compress"); err == nil {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "on", "yes":
			compress = true
		}
	}
	if compress {
		name += ".gz"
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		_ = db.RecordTaskRun(ctx, "backup", start.Unix(), time.Now().Unix(), "error", "备份目录不可用："+err.Error())
		log.Error("database backup failed", "event", "backup.error", "dir", dir, "err", err)
		return fmt.Errorf("备份目录不可用：%w", err)
	}
	dest := filepath.Join(dir, name)
	var berr error
	if compress {
		berr = db.BackupToGzip(ctx, dest)
	} else {
		berr = db.BackupTo(ctx, dest)
	}
	if berr != nil {
		_ = db.RecordTaskRun(ctx, "backup", start.Unix(), time.Now().Unix(), "error", "备份失败："+berr.Error())
		log.Error("database backup failed", "event", "backup.error", "dir", dir, "err", berr)
		return fmt.Errorf("备份失败：%w", berr)
	}
	if removed, err := store.PruneBackups(dir, keep); err != nil {
		log.Warn("prune old backups failed", "dir", dir, "err", err)
	} else if removed > 0 {
		log.Info("old database backups pruned", "event", "backup.prune", "dir", dir, "removed", removed)
	}
	var size int64
	if st, err := os.Stat(dest); err == nil {
		size = st.Size()
	}
	log.Info("database backup created", "event", "backup.finish",
		"file", name, "dir", dir, "mb", size>>20, "dur", time.Since(start).Round(time.Second).String())
	_ = db.RecordTaskRun(ctx, "backup", start.Unix(), time.Now().Unix(), "ok",
		fmt.Sprintf("自动备份 %s（%d MB）", name, size>>20))
	return nil
}
