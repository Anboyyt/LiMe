package library

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"lime/internal/store"
)

// Watcher 模拟 Emby 的实时媒体库监控：目录里出现新的 .strm 就增量解析，
// 不依赖 PanSave 的入库通知，也不需要遍历整个库。
type Watcher struct {
	db       *store.DB
	scanner  *Scanner
	log      *slog.Logger
	debounce time.Duration
	onIngest func([]string)

	// roots 是当前库路径快照，用来判断事件是否落在库内：
	// 库路径的父目录也会被 watch，那里的其它目录不能整棵加进来。
	rootsMu sync.Mutex
	roots   []string

	// applyMu 让定时刷新和启动对账串行，避免同时写片源表。
	applyMu sync.Mutex

	warnedLimit bool
	usageWarn   bool
	dirs        atomic.Int64

	// watched 记录已成功注册的目录，用于根路径变更时准确回收。
	watchedMu sync.Mutex
	watched   map[string]struct{}
	// missed 是 fsw.Add 失败的目录（通常是 inotify 上限）。每分钟重试，
	// 成功一个就补回一个，不再像以前那样失败一次就永久丢失。
	missedMu sync.Mutex
	missed   map[string]struct{}

	overflowCount atomic.Int64
	lastOverflow  atomic.Int64
	lastRecover   atomic.Int64
	recovering    atomic.Bool
	watchLimit    atomic.Int64

	// onInitialDone 在首次 watch 注册完成或 watcher 提前退出后调用。
	onInitialDone func()
}

// WatchStatus 是实时监控的状态快照，/health/deep 用它暴露降级信息。
type WatchStatus struct {
	Dirs           int   `json:"dirs"`
	Missed         int   `json:"missed"`
	Limit          int64 `json:"limit"`
	OverflowCount  int64 `json:"overflow_count"`
	LastOverflowAt int64 `json:"last_overflow_at"`
}

// WatchDirs 返回当前成功注册 watch 的目录数。
func (w *Watcher) WatchDirs() int { return int(w.dirs.Load()) }

func (w *Watcher) WatchStatus() WatchStatus {
	w.missedMu.Lock()
	missed := len(w.missed)
	w.missedMu.Unlock()
	return WatchStatus{
		Dirs:           w.WatchDirs(),
		Missed:         missed,
		Limit:          w.watchLimit.Load(),
		OverflowCount:  w.overflowCount.Load(),
		LastOverflowAt: w.lastOverflow.Load(),
	}
}

func (w *Watcher) markMissed(path string) {
	w.missedMu.Lock()
	if w.missed == nil {
		w.missed = make(map[string]struct{})
	}
	w.missed[path] = struct{}{}
	w.missedMu.Unlock()
}

func (w *Watcher) clearMissed(path string) {
	w.missedMu.Lock()
	delete(w.missed, path)
	w.missedMu.Unlock()
}

// retryMissed 重试最多 max 个失败目录，返回补回的数量。
func (w *Watcher) retryMissed(fsw *fsnotify.Watcher, max int) int {
	w.missedMu.Lock()
	paths := make([]string, 0, max)
	for p := range w.missed {
		paths = append(paths, p)
		if len(paths) >= max {
			break
		}
	}
	w.missedMu.Unlock()
	if len(paths) == 0 {
		return 0
	}
	ok := 0
	for _, p := range paths {
		// 目录可能已经被删除；先确认还在。
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			w.clearMissed(p)
			continue
		}
		if err := fsw.Add(p); err != nil {
			continue
		}
		w.clearMissed(p)
		w.watchedMu.Lock()
		if _, exists := w.watched[p]; !exists {
			w.watched[p] = struct{}{}
			w.dirs.Add(1)
		}
		w.watchedMu.Unlock()
		ok++
	}
	return ok
}

// NewWatcher 创建实时监控。debounce <= 0 时默认 2 秒；
// onIngest 在增量解析成功后回调，参数是受影响的条目 ID（用于精准刮削）。
func NewWatcher(db *store.DB, scanner *Scanner, log *slog.Logger, debounce time.Duration, onIngest func([]string)) *Watcher {
	if debounce <= 0 {
		debounce = 2 * time.Second
	}
	return &Watcher{
		db:       db,
		scanner:  scanner,
		log:      log.With("component", "watch"),
		debounce: debounce,
		onIngest: onIngest,
		watched:  make(map[string]struct{}),
		missed:   make(map[string]struct{}),
	}
}

// markInitialDone 通知等待首次 watch 注册的启动任务。
func (w *Watcher) markInitialDone() {
	if w.onInitialDone != nil {
		w.onInitialDone()
	}
}

// Run 阻塞运行，直到 ctx 取消。启动时递归给所有库目录加 watch，
// 之后按 debounce 窗口批量解析变化的 .strm。
func (w *Watcher) Run(ctx context.Context) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		w.log.Error("realtime monitor init failed", "err", err)
		w.markInitialDone()
		return
	}
	defer func() { _ = fsw.Close() }()

	roots := w.libraryRoots()
	w.setRoots(roots)
	for _, root := range roots {
		w.addTree(fsw, root)
	}
	// 库路径的父目录也要 watch：库整体被删除/改名时，只有父目录能收到事件。
	w.addParentWatches(fsw, roots)
	w.warnWatchUsage()
	w.markInitialDone()
	w.log.Info("realtime monitor watching", "event", "watch.start", "roots", len(roots), "dirs", w.WatchDirs())

	// 启动后补一次对账，把停机期间漏掉的增删补上。
	go w.reconcile(ctx)

	// 新库可能是运行中从面板加的，定期补 watch。
	reload := time.NewTicker(time.Minute)
	defer reload.Stop()

	ticker := time.NewTicker(w.debounce)
	defer ticker.Stop()

	pending := make(map[string]struct{})
	// 目录 -> 是否需要递归：NFO/海报后到时，要把同目录的 .strm 重新解析。
	metaDirs := make(map[string]bool)
	removed := make(map[string]struct{})
	// 扫描进行中时的事件不丢，攒到扫描结束后再处理。
	deferred := make(map[string]struct{})
	deferredRemoved := make(map[string]struct{})
	watchedRoots := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		watchedRoots[root] = struct{}{}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-fsw.Events:
			if !ok {
				return
			}
			w.handleEvent(fsw, ev, pending, metaDirs, removed)
		case err, ok := <-fsw.Errors:
			if !ok {
				continue
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				w.overflowCount.Add(1)
				w.lastOverflow.Store(time.Now().Unix())
				w.log.Warn("realtime monitor queue overflow; events may be lost",
					"event", "watch.overflow", "count", w.overflowCount.Load())
				go w.recoverAfterOverflow(ctx, fsw)
				continue
			}
			w.log.Warn("realtime monitor error", "err", err)
		case <-reload.C:
			w.warnWatchUsage()
			// 失败的目录（通常是 inotify 上限）逐分钟补回。
			if n := w.retryMissed(fsw, 2000); n > 0 {
				w.log.Info("realtime monitor recovered missed watches", "count", n, "dirs", w.WatchDirs())
			}
			current := w.libraryRoots()
			if !sameRoots(current, watchedRoots) {
				// 根路径增删：整体重建，避免旧根的 watch 一直占着句柄。
				w.rearm(fsw, current)
				watchedRoots = make(map[string]struct{}, len(current))
				for _, root := range current {
					watchedRoots[root] = struct{}{}
				}
				continue
			}
			for _, root := range current {
				if _, seen := watchedRoots[root]; seen {
					continue
				}
				watchedRoots[root] = struct{}{}
				w.addTree(fsw, root)
			}
			w.addParentWatches(fsw, current)
		case <-ticker.C:
			// 元数据/图片事件先转成目录里的 .strm，再和普通事件一起走 debounce。
			// 扫描进行中就先攒着，避免和全量扫描抢磁盘。
			if !w.scanner.Status().Running && len(metaDirs) > 0 {
				for dir, recursive := range metaDirs {
					if st, err := os.Stat(dir); err == nil && st.IsDir() {
						w.queueDir(dir, recursive, pending)
					}
				}
				clear(metaDirs)
			}
			for p := range pending {
				deferred[p] = struct{}{}
			}
			clear(pending)
			for p := range removed {
				deferredRemoved[p] = struct{}{}
			}
			clear(removed)

			if w.scanner.Status().Running {
				if len(deferred)+len(deferredRemoved) > 0 {
					w.log.Debug("realtime events deferred: scan running",
						"ingest", len(deferred), "removed", len(deferredRemoved))
				}
				continue
			}
			w.applyMu.Lock()
			if len(deferred) > 0 {
				paths := mapKeys(deferred)
				if _, ok := w.refresh(paths); ok {
					clear(deferred)
				}
			}
			if len(deferredRemoved) > 0 {
				n, err := w.scanner.RemoveMissing(ctx, mapKeys(deferredRemoved))
				if err != nil {
					w.log.Warn("realtime remove failed", "err", err)
				} else if n > 0 {
					w.log.Info("realtime removed", "paths", len(deferredRemoved), "sources", n)
					// 如果替换条目已经入库，立刻把播放记录/收藏迁过去。
					if r, err := w.db.ResolveTombstones(ctx); err != nil {
						w.log.Warn("resolve source tombstones", "err", err)
					} else if r > 0 {
						w.log.Info("source tombstones resolved", "count", r)
					}
				}
				clear(deferredRemoved)
			}
			w.applyMu.Unlock()
		}
	}
}

func mapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func (w *Watcher) libraryRoots() []string {
	libs, err := w.db.ListLibraries(context.Background())
	if err != nil {
		w.log.Error("realtime monitor: list libraries", "err", err)
		return nil
	}
	seen := make(map[string]struct{}, len(libs))
	roots := make([]string, 0, len(libs))
	for _, lib := range libs {
		// 单库关闭实时监控时跳过它的全部目录；其它库照常监听。
		if strings.EqualFold(strings.TrimSpace(
			w.db.LibrarySetting(context.Background(), lib.ID, store.LibSettingRealtimeMonitor)), "off") {
			continue
		}
		paths := lib.Paths
		if len(paths) == 0 && lib.Path != "" {
			paths = []string{lib.Path}
		}
		for _, p := range paths {
			p = filepath.Clean(p)
			if p == "" || p == "." {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			roots = append(roots, p)
		}
	}
	return roots
}

func (w *Watcher) setRoots(roots []string) {
	cp := append([]string(nil), roots...)
	w.rootsMu.Lock()
	w.roots = cp
	w.rootsMu.Unlock()
}

// inLibrary 判断路径是否落在某个库路径内。父目录里与库无关的新目录
// 不能整棵加 watch，否则会白收一大堆事件、还会把库外文件扫一遍。
func (w *Watcher) inLibrary(path string) bool {
	p := filepath.ToSlash(filepath.Clean(path))
	w.rootsMu.Lock()
	roots := w.roots
	w.rootsMu.Unlock()
	for _, root := range roots {
		r := strings.TrimRight(filepath.ToSlash(filepath.Clean(root)), "/")
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

// addParentWatches 给每个库路径的父目录加 watch。库路径被整体删除或
// 改名时，只有父目录能收到事件；库内部的子目录本来就在递归 watch 里。
func (w *Watcher) addParentWatches(fsw *fsnotify.Watcher, roots []string) {
	seen := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		parent := filepath.Dir(filepath.Clean(root))
		if parent == root || parent == "." || parent == string(filepath.Separator) {
			continue
		}
		if _, ok := seen[parent]; ok {
			continue
		}
		seen[parent] = struct{}{}
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			continue
		}
		if err := fsw.Add(parent); err != nil {
			w.warnWatchLimit(err)
		}
	}
}

// reconcile 在启动后对账一次，补齐容器停机期间新增/删除的 STRM；
// 停机期间的 inotify 事件是收不到的，只能靠这次比对。
//
// 关键保护：库根目录不存在时直接跳过。媒体盘没挂上时不能把整库片源清空。
func (w *Watcher) reconcile(ctx context.Context) {
	if !reconcileEnabled() {
		w.log.Info("realtime reconcile disabled")
		return
	}
	// 启动扫描期间先等它结束，避免两边同时写片源表。
	for i := 0; w.scanner.Status().Running; i++ {
		if i >= 120 {
			w.log.Info("realtime reconcile skipped: initial scan still running")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
	// 启动扫描刚结束（或面板刚扫过）时，本轮扫描已经做过同样的对账和清理，
	// 再全量走一遍目录树只是重复消耗磁盘和内存。
	if st := w.scanner.Status(); st.LastFinished > 0 &&
		time.Since(time.Unix(st.LastFinished, 0)) < 15*time.Minute &&
		!st.Canceled && st.LastError == "" {
		w.log.Info("realtime reconcile skipped: recent scan already reconciled",
			"last_finished", st.LastFinished)
		return
	}

	start := time.Now()
	roots := w.libraryRoots()
	var files, removed, added int
	for _, root := range roots {
		if ctx.Err() != nil {
			return
		}
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			w.log.Warn("realtime reconcile: library root unavailable, skipped", "root", root)
			continue
		}

		// 用路径哈希集合代替整批字符串 map；遍历复用 scanner 的 walkLibraryTree，
		// 保持软链接目录、本地视频和跳过目录的规则一致。
		disk := make(map[uint64]string, 4096)
		walkIncomplete := false
		if err := walkLibraryTree(root, func(path string, isDir bool, _ fs.FileInfo) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if isDir {
				// trailers/extras/sample 是附加内容，扫描器本来就不入库。
				if path != root && (skipDirName(filepath.Base(path)) || extraDirNames[strings.ToLower(filepath.Base(path))]) {
					return fs.SkipDir
				}
				return nil
			}
			if isMediaFile(path) {
				disk[store.PathHash(path)] = path
			}
			return nil
		}, func(p string, walkErr error) {
			// 子目录读不到时不中断遍历，但这次对账的集合不完整，
			// 后面绝不能按「disk 里没有 = 已删除」来删片源。
			walkIncomplete = true
			w.log.Warn("realtime reconcile: unreadable dir", "root", root, "dir", p, "err", walkErr)
		}); err != nil {
			if ctx.Err() != nil {
				return
			}
			w.log.Warn("realtime reconcile: walk failed", "root", root, "err", err)
			continue
		}
		files += len(disk)

		// 目录读失败（网络盘/子挂载抖动）时 disk 集合不完整，跳过这个
		// root 的新增和删除，交给下一轮对账，避免误删整片条目。
		if walkIncomplete {
			w.log.Error("realtime reconcile: walk incomplete; skip removal, check mount",
				"event", "watch.reconcile_incomplete", "root", root, "files", len(disk))
			continue
		}

		dbPaths, err := w.db.SourcePathsUnder(ctx, root)
		if err != nil {
			w.log.Warn("realtime reconcile: query failed", "root", root, "err", err)
			continue
		}
		if len(dbPaths) == 0 {
			// 空库交给启动扫描，这里不重复入库。
			continue
		}

		known := make(map[uint64]struct{}, len(dbPaths))
		gone := make([]string, 0)
		for _, p := range dbPaths {
			h := store.PathHash(p)
			known[h] = struct{}{}
			if _, ok := disk[h]; !ok {
				gone = append(gone, p)
			}
		}
		fresh := make([]string, 0)
		for h, p := range disk {
			if _, ok := known[h]; !ok {
				fresh = append(fresh, p)
			}
		}

		// 根目录存在但一个文件都没扫到、库里却有片源：大概率是磁盘没挂上
		// （Docker 会静默建空目录）。这时不能把 gone 当成真删除。
		if len(disk) == 0 && len(dbPaths) > 0 {
			w.log.Error("realtime reconcile: root looks empty; skip removal, check volume mount",
				"event", "watch.reconcile_empty_root", "root", root, "db_sources", len(dbPaths))
			continue
		}

		// 先入库新路径、再删旧路径：目录改名时新路径的条目可能已经生成，
		// 先删会把共享的播放进度/收藏一起级联删掉。
		for i := 0; i < len(fresh); i += 500 {
			if ctx.Err() != nil {
				return
			}
			end := min(i+500, len(fresh))
			w.applyMu.Lock()
			n, ok := w.refresh(fresh[i:end])
			w.applyMu.Unlock()
			if !ok {
				w.log.Info("realtime reconcile paused: scan running")
				break
			}
			added += n
		}
		for i := 0; i < len(gone); i += 500 {
			if ctx.Err() != nil {
				return
			}
			end := min(i+500, len(gone))
			w.applyMu.Lock()
			n, err := w.scanner.RemoveMissing(ctx, gone[i:end])
			w.applyMu.Unlock()
			if err != nil {
				w.log.Warn("realtime reconcile: remove failed", "root", root, "err", err)
			}
			removed += n
		}
	}
	w.log.Info("realtime reconcile done", "event", "watch.reconcile_done", "roots", len(roots), "files", files,
		"removed", removed, "added", added, "dur", time.Since(start).String())
}

func reconcileEnabled() bool {
	v := strings.TrimSpace(os.Getenv("LIME_REALTIME_RECONCILE"))
	if v == "" {
		return true
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return true
	}
	return b
}

// addTree 递归给目录树加 watch，返回成功添加的目录数。
func (w *Watcher) addTree(fsw *fsnotify.Watcher, root string) int {
	dirs := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && (skipDirName(d.Name()) || extraDirNames[strings.ToLower(d.Name())]) {
			return filepath.SkipDir
		}
		if !w.addWatch(fsw, path) {
			return nil
		}
		dirs++
		if dirs%5000 == 0 {
			w.log.Info("realtime monitor progress", "root", root, "dirs", dirs)
		}
		return nil
	})
	return dirs
}

// addWatch 注册单个目录；已注册过的不重复计数，失败记入 missed 稍后重试。
func (w *Watcher) addWatch(fsw *fsnotify.Watcher, path string) bool {
	w.watchedMu.Lock()
	_, already := w.watched[path]
	w.watchedMu.Unlock()
	if already {
		w.clearMissed(path)
		return true
	}
	if err := fsw.Add(path); err != nil {
		w.markMissed(path)
		w.warnWatchLimit(err)
		return false
	}
	w.watchedMu.Lock()
	if _, exists := w.watched[path]; !exists {
		w.watched[path] = struct{}{}
		w.dirs.Add(1)
	}
	w.watchedMu.Unlock()
	w.clearMissed(path)
	return true
}

// rearm 在库根集合变化时整体重建 watch：移除旧目录、清空失败队列、
// 重新递归注册。67k 目录约 1 秒，根路径变更本身很少发生。
func (w *Watcher) rearm(fsw *fsnotify.Watcher, roots []string) {
	w.watchedMu.Lock()
	for p := range w.watched {
		_ = fsw.Remove(p)
	}
	w.watched = make(map[string]struct{})
	w.watchedMu.Unlock()
	w.dirs.Store(0)
	w.missedMu.Lock()
	w.missed = make(map[string]struct{})
	w.missedMu.Unlock()

	w.setRoots(roots)
	for _, root := range roots {
		w.addTree(fsw, root)
	}
	w.addParentWatches(fsw, roots)
	w.log.Info("realtime monitor rearmed", "roots", len(roots), "dirs", w.WatchDirs())
}

// recoverAfterOverflow 在事件队列溢出后补一次对账，把丢失的增删找回来。
// 5 分钟内只做一次，避免持续溢出时反复全库遍历。
func (w *Watcher) recoverAfterOverflow(ctx context.Context, fsw *fsnotify.Watcher) {
	if !w.recovering.CompareAndSwap(false, true) {
		return
	}
	defer w.recovering.Store(false)
	now := time.Now().Unix()
	if last := w.lastRecover.Load(); last > 0 && now-last < 300 {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
	}
	w.lastRecover.Store(now)
	w.retryMissed(fsw, 2000)
	w.log.Info("realtime monitor reconcile after overflow", "event", "watch.overflow_recover")
	w.reconcile(ctx)
}

func sameRoots(roots []string, set map[string]struct{}) bool {
	if len(roots) != len(set) {
		return false
	}
	for _, r := range roots {
		if _, ok := set[r]; !ok {
			return false
		}
	}
	return true
}

// warnWatchUsage 在接近 inotify 上限时提前告警；超限后 addTree 会失败并进入重试队列。
func (w *Watcher) warnWatchUsage() {
	raw, err := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
	if err != nil {
		return
	}
	limit, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || limit <= 0 {
		return
	}
	w.watchLimit.Store(int64(limit))
	if w.usageWarn {
		return
	}
	if w.WatchDirs()*100/limit >= 80 {
		w.usageWarn = true
		w.log.Warn("realtime monitor: inotify watch usage is high",
			"dirs", w.WatchDirs(), "limit", limit,
			"hint", "raise fs.inotify.max_user_watches before adding a larger library")
	}
}

func (w *Watcher) warnWatchLimit(err error) {
	if w.warnedLimit {
		return
	}
	w.warnedLimit = true
	w.log.Warn("realtime monitor: cannot watch directory; falling back to scheduled scans",
		"err", err, "hint", "raise fs.inotify.max_user_watches if this is ENOSPC")
}

func (w *Watcher) handleEvent(fsw *fsnotify.Watcher, ev fsnotify.Event, pending map[string]struct{}, metaDirs map[string]bool, removed map[string]struct{}) {
	if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		// 文件或目录被删/改名：稍后确认路径真的不在了再清理。
		// Rename 同时可能对应新路径的 Create，新路径走下面的逻辑。
		removed[ev.Name] = struct{}{}
	}

	// 新建目录：补 watch，并把已经写进去的 .strm 抓出来。
	// 目录本身不参与解析。
	if ev.Op&(fsnotify.Create|fsnotify.Rename) != 0 {
		if info, err := os.Stat(ev.Name); err == nil && info.IsDir() && w.inLibrary(ev.Name) {
			w.addTree(fsw, ev.Name)
			w.queueTree(ev.Name, pending)
			return
		}
	}

	// NFO/海报/背景图后到时，扫描时已经读过一次 STRM，不会再看第二次。
	// 删除也要处理：重解析后拿不到本地图片，需要把条目上失效的 local: 路径清掉。
	// 这里把所在目录标脏，ticker 时把同目录（或剧集目录树）的 .strm 重新解析。
	if isLocalMetaFile(ev.Name) && ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Chmod|fsnotify.Rename|fsnotify.Remove) != 0 {
		if w.inLibrary(ev.Name) {
			dir := filepath.Dir(ev.Name)
			recursive := strings.EqualFold(filepath.Base(ev.Name), "tvshow.nfo") ||
				strings.EqualFold(filepath.Base(ev.Name), "season.nfo") ||
				hasSubdir(dir)
			if metaDirs[dir] {
				recursive = true
			}
			metaDirs[dir] = recursive
		}
		return
	}

	if !isMediaFile(ev.Name) {
		return
	}
	// Chmod 也收：部分同步工具只改 mtime（touch/utimensat），
	// 不处理的话实时监控会漏掉这类更新。
	if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Chmod) != 0 {
		pending[ev.Name] = struct{}{}
	}
}

// queueDir 把一个目录里的 .strm 加进待解析队列；recursive 时连子目录一起。
func (w *Watcher) queueDir(dir string, recursive bool, pending map[string]struct{}) {
	if recursive {
		w.queueTree(dir, pending)
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if isMediaFile(p) {
			pending[p] = struct{}{}
		}
	}
}

// hasSubdir 判断目录下是否还有子目录。
// 有子目录时（剧集根目录、多版本目录、分类目录）海报/NFO 变化要递归刷新。
func hasSubdir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			return true
		}
	}
	return false
}

func (w *Watcher) queueTree(root string, pending map[string]struct{}) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (skipDirName(d.Name()) || extraDirNames[strings.ToLower(d.Name())]) {
				return filepath.SkipDir
			}
			return nil
		}
		if isMediaFile(path) {
			pending[path] = struct{}{}
		}
		return nil
	})
}

// refresh 返回成功处理的条数和 ok。ok 为 false 表示扫描正在跑，
// 调用方应保留路径等下一轮；解析失败也返回 ok，避免坏文件无限重试。
func (w *Watcher) refresh(paths []string) (int, bool) {
	if w.scanner.Status().Running {
		return 0, false
	}
	n, ids, err := w.scanner.RefreshFilesWithIDs(context.Background(), paths)
	if err != nil {
		w.log.Error("realtime ingest failed", "paths", len(paths), "err", err)
		return 0, true
	}
	if n <= 0 {
		return 0, true
	}
	// 新片源入库后，尝试把之前删除条目的播放记录/收藏迁过来。
	if r, err := w.db.ResolveTombstones(context.Background()); err != nil {
		w.log.Warn("resolve source tombstones", "err", err)
	} else if r > 0 {
		w.log.Info("source tombstones resolved", "count", r)
	}
	w.log.Info("realtime ingest", "event", "watch.ingest", "paths", len(paths), "changed", n)
	if w.onIngest != nil && len(ids) > 0 {
		w.onIngest(ids)
	}
	return n, true
}

func isSTRM(path string) bool {
	// macOS 的 ._xxx.strm 是资源分叉，不是真正的 STRM。
	if strings.HasPrefix(filepath.Base(path), "._") {
		return false
	}
	return strings.EqualFold(filepath.Ext(path), ".strm")
}

// isMediaFile 是实时监控/对账需要处理的媒体文件：STRM 和本地视频。
// 和扫描器保持同一套规则。
func isMediaFile(path string) bool {
	if strings.HasPrefix(filepath.Base(path), "._") {
		return false
	}
	return isSTRM(path) || isLocalVideo(path)
}

func skipDirName(name string) bool {
	return strings.HasPrefix(name, ".") || name == "@eaDir" || name == "__MACOSX"
}
