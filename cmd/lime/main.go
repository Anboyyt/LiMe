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

	logbuf.SetBaseLevel(logbuf.ParseLevel(cfg.LogLevel))
	var logFile *logbuf.RotatingWriter
	sinks := []io.Writer{os.Stdout}
	if cfg.LogFileMB > 0 {
		f, err := logbuf.NewRotatingWriter(cfg.LogDir, int64(cfg.LogFileMB)<<20, cfg.LogKeep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open log file: %v\n", err)
		} else {
			logFile = f
			defer func() { _ = logFile.Close() }()
			sinks = append(sinks, f)
		}
	}
	textLog := slog.NewTextHandler(io.MultiWriter(sinks...), &slog.HandlerOptions{Level: logbuf.LevelVar()})
	logger := slog.New(logbuf.NewHandler(textLog, logbuf.Default()))
	slog.SetDefault(logger)
	baseLogger := logger
	logger = logger.With("component", "startup")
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

	db, err := store.Open(dbPath, store.OpenOptions{
		CacheMB: cfg.SQLiteCacheMB,
		MmapMB:  cfg.SQLiteMmapMB,
	})
	if err != nil {
		logger.Error("open database", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	logger.Info("database migrating", "event", "db.migrate.start")
	migrateStart := time.Now()
	if err := db.Migrate(); err != nil {
		logger.Error("migrate", "event", "db.migrate.error", "err", err)
		os.Exit(1)
	}
	logger.Info("database ready", "event", "db.migrate.done",
		"dur", time.Since(migrateStart).Round(time.Millisecond).String())
	// 老版本只在 Stopped 时判定已播，补齐进度已到 90% 但仍是未播的记录。
	if n, err := db.BackfillPlayedFromProgress(store.PlayedPercent); err != nil {
		logger.Warn("backfill played states", "err", err)
	} else if n > 0 {
		logger.Info("played states backfilled", "count", n)
	}
	// 先把删除条目的播放记录/本地元数据迁到已重新入库的条目，
	// 再清理历史上留下的「没有片源但条目还在」的空壳。
	if n, err := db.ResolveTombstones(); err != nil {
		logger.Warn("resolve source tombstones", "err", err)
	} else if n > 0 {
		logger.Info("source tombstones resolved", "count", n)
	}
	if n, err := db.PruneTombstones(time.Now().AddDate(-1, 0, 0).Unix()); err != nil {
		logger.Warn("prune source tombstones", "err", err)
	} else if n > 0 {
		logger.Info("source tombstones pruned", "count", n)
	}
	if n, err := db.PurgeOrphanItems(); err != nil {
		logger.Warn("purge orphan items", "err", err)
	} else if n > 0 {
		logger.Info("orphan items removed", "count", n)
	}
	if n, err := db.PurgeOrphanScrapeFailures(); err != nil {
		logger.Warn("purge orphan scrape failures", "err", err)
	} else if n > 0 {
		logger.Info("orphan scrape failures removed", "count", n)
	}

	// 清理不发 Stopped 的客户端留下的僵尸会话，以及 90 天前的卡顿记录。
	purgeOld := func() {
		_, _ = db.PurgeStalePlaybackSessions(time.Now().Add(-store.PlaybackSessionRetention))
		_, _ = db.PurgePlaybackStalls(time.Now().Add(-90 * 24 * time.Hour).Unix())
	}
	purgeOld()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			purgeOld()
		}
	}()
	if rebuilt, err := db.EnsureSearchIndex(); err != nil {
		logger.Warn("search index unavailable, fallback to LIKE", "err", err)
	} else if rebuilt {
		logger.Info("search index built")
	}
	if err := db.EnsureItemPersonsIndex(); err != nil {
		logger.Warn("item persons index unavailable", "err", err)
	}
	if err := db.EnsureItemGenresIndex(); err != nil {
		logger.Warn("item genres index unavailable", "err", err)
	}
	// 老库升级后的补数据任务放后台：100 万条目时拼音/评分/persons 可能要几分钟，
	// 不能卡住 HTTP 启动。它们和启动扫描都是批量写，必须等扫描结束再跑，
	// 否则两边抢 SQLite 唯一写锁，扫描批次会因 busy_timeout 静默失败。
	scanDone := make(chan struct{})
	go func() {
		<-scanDone
		if err := db.BackfillRatingScores(); err != nil {
			logger.Warn("backfill rating scores", "err", err)
		}
		if n, err := db.BackfillPinyin(); err != nil {
			logger.Warn("backfill pinyin", "err", err)
		} else if n > 0 {
			logger.Info("pinyin sort keys built", "items", n)
		}
		start := time.Now()
		n, err := db.BackfillPersonsFromItems()
		if err != nil {
			logger.Warn("backfill persons", "err", err)
		} else if n > 0 {
			logger.Info("persons index built", "persons", n, "dur", time.Since(start).String())
		}
		if n, err := db.BackfillItemPersons(); err != nil {
			logger.Warn("backfill item persons", "err", err)
		} else if n > 0 {
			logger.Info("item persons index built", "rows", n, "dur", time.Since(start).String())
		}
		if n, err := db.BackfillItemPersonActors(); err != nil {
			logger.Warn("backfill item person actors", "err", err)
		} else if n > 0 {
			logger.Info("item person actor flags built", "rows", n, "dur", time.Since(start).String())
		}
		if n, err := db.NormalizeItemGenres(); err != nil {
			logger.Warn("normalize item genres", "err", err)
		} else if n > 0 {
			logger.Info("item genres normalized", "items", n)
		}
		if n, err := db.BackfillItemGenres(); err != nil {
			logger.Warn("backfill item genres", "err", err)
		} else if n > 0 {
			logger.Info("item genres index built", "rows", n, "dur", time.Since(start).String())
		}
		_ = db.Optimize()
	}()

	if err := db.EnsureAdmin(cfg.AdminUser, cfg.AdminPass); err != nil {
		logger.Error("ensure admin", "err", err)
		os.Exit(1)
	}

	// 每日数据库备份，避免误删/迁移出错时无法回滚。
	if cfg.BackupDailyAt != "" {
		go runBackupScheduler(cfg, db, baseLogger)
	}

	// 只在数据库还没有库时用环境变量初始化；之后以面板管理为准，
	// 这样面板里改名/删除的库不会在重启后被 LIME_LIBRARIES 覆盖回来。
	existing, err := db.ListLibraries()
	if err != nil {
		logger.Error("list libraries", "err", err)
		os.Exit(1)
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
				lib, err = db.UpsertLibrary(spec.Name, paths[0], spec.Kind)
			} else {
				lib, err = db.CreateLibrary(spec.Name, paths, spec.Kind)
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
	libs, err := db.ListLibraries()
	if err != nil {
		logger.Error("list libraries", "err", err)
		os.Exit(1)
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

	scanner := library.New(db, baseLogger)
	// 面板里保存的运行时配置优先于环境变量。
	if v, err := db.GetSetting("tmdb_api_keys"); err == nil && v != "" {
		keys := make([]string, 0, 4)
		for _, k := range strings.Split(v, "\n") {
			if k = strings.TrimSpace(k); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			cfg.TMDBAPIKeys = keys
		}
	} else if v, err := db.GetSetting("tmdb_api_key"); err == nil && v != "" {
		// 兼容早期只存了一个 key 的版本
		cfg.TMDBAPIKeys = []string{v}
		cfg.TMDBAPIKey = v
	}
	if v, err := db.GetSetting("tmdb_proxy"); err == nil {
		cfg.TMDBProxy = v
	}

	scraper := scrape.New(cfg, db, baseLogger)
	// 扫描结束后核对数据库里的 images/ 图片引用是否还在；
	// 文件被删掉的引用会清空，随后「缺图回填」/每日刮削可以重新补齐。
	scanner.SetOnScanDone(func() {
		if _, err := scraper.ReconcileImageRefs(); err != nil {
			logger.Warn("reconcile image refs failed", "err", err)
		}
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// handler 在 monitor 之后创建，用指针让 onIngest 回调能拿到 prober。
	var apiHandler *api.Handler
	monitor := library.NewMonitor(db, scanner, baseLogger, cfg.RealtimeMonitor, func(ids []string) {
		if scraper.Enabled() {
			go func() {
				if _, err := scraper.ScrapeItems(ids); err != nil {
					logger.Debug("realtime scrape skipped", "err", err)
				}
			}()
		}
		// 新入库/变更的条目立即探测，片头片尾在同一次 ffprobe 里顺带提取；
		// 否则只能等夜间预热窗口或开始播放后 10 分钟才触发。
		if apiHandler != nil {
			go apiHandler.QueueIngestProbe(ids)
		}
	})

	handler, apiHandler, err := api.New(cfg, db, baseLogger, scanner, scraper, monitor)
	if err != nil {
		logger.Error("init api", "err", err)
		os.Exit(1)
	}

	// 实时监控先启动：它只负责加 inotify watch 和收集事件，启动对账会
	// 自己等扫描结束（reconcile 里有 scanner.Status().Running 判断），
	// 因此扫描期间的新增/删除不会丢，也不会和扫描抢写锁。
	if len(libs) > 0 {
		go monitor.Run(ctx)
	}

	// 启动后异步扫描，不阻塞 HTTP 服务。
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
			for range ticker.C {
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

	// 每日定时增量扫描：适合 PanSave 每天入库新片的场景。
	// 时间可在面板里修改，调度器每分钟重新读取。
	if len(libs) > 0 {
		go runDailyScan(cfg, db, scanner, scraper, baseLogger)
		go runDailyScrape(cfg, db, scraper, baseLogger)
		go runDailyCovers(db, api.NewCoverGenerator(cfg, db, baseLogger), baseLogger)
		// 升级到新封面版本后，先等启动稳定再后台补生成，避免首次打开首页时逐个等待。
		go func() {
			time.Sleep(15 * time.Second)
			apiHandler.PreGenerateCovers()
		}()
	}

	// 实时监控媒体库（Emby 的实时监控行为）：PanSave 写入新 .strm 后
	// 不用等定时扫描，立刻增量解析；解析完顺手补刮削。
	// 开关在面板「系统 → 实时监控」，运行中也能即时启停。
	// 启动时机在上面和首扫绑在一起，这里不再重复启动。

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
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
}

// runDailyScan 每天在 HH:MM（容器本地时区）做一次增量扫描，
// 扫完按配置决定是否继续刮削。
func runDailyScan(cfg config.Config, db *store.DB, scanner *library.Scanner, scraper *scrape.Scraper, logger *slog.Logger) {
	logger = logger.With("component", "scan")
	lastRun := ""
	for {
		// 面板里可以随时改时间，每分钟重新读一次。
		at := normalizeDaily(cfg.ScanDailyAt)
		if v, err := db.GetSetting("scan_daily_at"); err == nil && v != "" {
			at = normalizeDaily(v)
		}
		now := time.Now()
		if at != "" && now.Format("15:04") == at {
			key := now.Format("2006-01-02") + " " + at
			if lastRun != key {
				lastRun = key
				if err := runDailyScanOnce(cfg, db, scanner, scraper, logger); err != nil &&
					strings.Contains(err.Error(), "scan already running") {
					// 撞上启动扫描/手动扫描：10 分钟后补跑，最多 3 次，
					// 不能因为一次时间点冲突就整天不扫。
					go retryDailyScan(cfg, db, scanner, scraper, logger, 3)
				}
			}
		}
		time.Sleep(time.Minute)
	}
}

func runDailyScanOnce(cfg config.Config, db *store.DB, scanner *library.Scanner, scraper *scrape.Scraper, logger *slog.Logger) error {
	nightly.Mu.Lock()
	defer nightly.Mu.Unlock()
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

// retryDailyScan 在每日扫描撞上其他扫描时补跑。每次间隔 10 分钟。
func retryDailyScan(cfg config.Config, db *store.DB, scanner *library.Scanner, scraper *scrape.Scraper, logger *slog.Logger, attempts int) {
	for i := 0; i < attempts; i++ {
		time.Sleep(10 * time.Minute)
		if err := runDailyScanOnce(cfg, db, scanner, scraper, logger); err == nil {
			return
		} else if !strings.Contains(err.Error(), "scan already running") {
			return
		}
	}
	logger.Warn("daily scan retry exhausted; will run at next scheduled time")
}

// runDailyScrape 独立的每日刮削任务，和扫描互不联动。
func runDailyScrape(cfg config.Config, db *store.DB, scraper *scrape.Scraper, logger *slog.Logger) {
	logger = logger.With("component", "scrape")
	lastRun := ""
	for {
		raw, _ := db.GetSetting("scrape_daily_at")
		if strings.TrimSpace(raw) == "" {
			raw = cfg.ScrapeDailyAt
		}
		at := normalizeDaily(raw)
		now := time.Now()
		if at != "" && now.Format("15:04") == at {
			key := now.Format("2006-01-02") + " " + at
			if lastRun != key {
				lastRun = key
				if !scraper.Enabled() {
					logger.Warn("daily scrape skipped: TMDB key not configured")
				} else {
					nightly.Mu.Lock()
					_, err := scraper.Run()
					nightly.Mu.Unlock()
					if err != nil {
						logger.Warn("daily scrape failed", "err", err)
					} else if scraper.StartArtworkBackfill() {
						// 刮削结束后顺手补齐缺海报/背景图的条目，避免它们
						// 因为 scraped_at>0 永远被每日刮削跳过。
						logger.Info("daily artwork backfill started")
					}
				}
			}
		}
		time.Sleep(time.Minute)
	}
}

// runDailyCovers 每天夜间给所有库预生成封面，避免客户端首次打开时等待。
// 默认 02:30，可用 settings.cover_daily_at 覆盖。
func runDailyCovers(db *store.DB, handler *api.Handler, logger *slog.Logger) {
	logger = logger.With("component", "cover")
	lastRun := ""
	for {
		at := "02:30"
		if v, err := db.GetSetting("cover_daily_at"); err == nil && v != "" {
			at = normalizeDaily(v)
		}
		now := time.Now()
		if at != "" && now.Format("15:04") == at {
			key := now.Format("2006-01-02") + " " + at
			if lastRun != key {
				lastRun = key
				start := time.Now()
				nightly.Mu.Lock()
				handler.PreGenerateCovers()
				nightly.Mu.Unlock()
				logger.Info("daily cover generation done", "dur", time.Since(start).String())
			}
		}
		time.Sleep(time.Minute)
	}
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

func durationUntilDaily(at string) (time.Duration, error) {
	parts := strings.SplitN(strings.TrimSpace(at), ":", 2)
	if len(parts) != 2 {
		return 0, fmt.Errorf("want HH:MM")
	}
	h, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return 0, err
	}
	m, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, err
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("time out of range")
	}
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	return time.Until(next), nil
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

// parseClock 把 "04:30" 解析成当天的分钟数。
func parseClock(v string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// runBackupScheduler 每天在固定时间做一次 SQLite 快照，只保留最近 keep 份。
// 时间可以随时在面板修改（每分钟重新读一次设置）。
func runBackupScheduler(cfg config.Config, db *store.DB, log *slog.Logger) {
	log = log.With("component", "backup")
	lastRun := ""
	for {
		at := normalizeDaily(cfg.BackupDailyAt)
		if v, err := db.GetSetting("backup_daily_at"); err == nil && v != "" {
			if strings.EqualFold(v, "off") {
				at = ""
			} else {
				at = normalizeDaily(v)
			}
		}
		keep := cfg.BackupKeep
		if v, err := db.GetSetting("backup_keep"); err == nil && v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				keep = n
			}
		}
		// 备份目录：面板设置 > LIME_BACKUP_DIR > 数据目录
		dir := cfg.BackupDir
		if v, err := db.GetSetting("backup_dir"); err == nil && strings.TrimSpace(v) != "" {
			dir = strings.TrimSpace(v)
		}
		if dir == "" {
			dir = cfg.DataDir
		}

		now := time.Now()
		if at != "" && now.Format("15:04") == at {
			key := now.Format("2006-01-02") + " " + at
			if lastRun != key {
				lastRun = key
				runBackupOnce(dir, db, keep, log)
			}
		}
		time.Sleep(time.Minute)
	}
}

func runBackupOnce(dir string, db *store.DB, keep int, log *slog.Logger) {
	nightly.Mu.Lock()
	defer nightly.Mu.Unlock()
	start := time.Now()
	name := "lime.db.bak-" + time.Now().Format("20060102-150405")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		_ = db.RecordTaskRun("backup", start.Unix(), time.Now().Unix(), "error", "备份目录不可用："+err.Error())
		log.Error("database backup failed", "event", "backup.error", "dir", dir, "err", err)
		return
	}
	dest := filepath.Join(dir, name)
	if err := db.BackupTo(dest); err != nil {
		_ = db.RecordTaskRun("backup", start.Unix(), time.Now().Unix(), "error", "备份失败："+err.Error())
		log.Error("database backup failed", "event", "backup.error", "dir", dir, "err", err)
		return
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
	_ = db.RecordTaskRun("backup", start.Unix(), time.Now().Unix(), "ok",
		fmt.Sprintf("自动备份 %s（%d MB）", name, size>>20))
}
