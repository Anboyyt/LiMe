package library

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lime/internal/store"
)

func TestRealtimeWatcherIngestsNewSTRM(t *testing.T) {
	root := t.TempDir()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "auto"); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	ingested := make(chan int, 1)

	w := NewWatcher(db, sc, logger, 100*time.Millisecond, func(ids []string) {
		select {
		case ingested <- len(ids):
		default:
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	// 等初始 watch 建立；测试里目录很小。
	time.Sleep(300 * time.Millisecond)

	path := filepath.Join(root, "电影", "测试片 Test (2026) {tmdb-1}", "测试片.2026.1080p.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=999&size=1000&file_name=a.mp4")

	select {
	case n := <-ingested:
		if n < 1 {
			t.Fatalf("ingested %d, want >= 1", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not ingest new strm")
	}

	libs, err := db.ListLibraries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Fatal("new strm was not written to db")
	}
}

func TestRealtimeWatcherDefersDuringScan(t *testing.T) {
	root := t.TempDir()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "auto")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)

	// 模拟扫描进行中：watcher 应该把事件攒起来而不是丢掉。
	sc.mu.Lock()
	sc.running = true
	sc.mu.Unlock()

	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	time.Sleep(300 * time.Millisecond)

	path := filepath.Join(root, "电影", "扫描中 Test (2026) {tmdb-3}", "扫描中.2026.1080p.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=777&size=1000&file_name=a.mp4")

	time.Sleep(time.Second)
	if n, _ := db.CountSources(context.Background(), lib.ID); n != 0 {
		t.Fatalf("ingested during scan: %d sources", n)
	}

	sc.mu.Lock()
	sc.running = false
	sc.mu.Unlock()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if n, _ := db.CountSources(context.Background(), lib.ID); n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("deferred event was not processed after scan")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRealtimeWatcherRemovesDeletedSTRM(t *testing.T) {
	root := t.TempDir()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "auto")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	time.Sleep(300 * time.Millisecond)

	path := filepath.Join(root, "电影", "测试片 Test (2026) {tmdb-1}", "测试片.2026.1080p.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=999&size=1000&file_name=a.mp4")

	deadline := time.Now().Add(5 * time.Second)
	for {
		if n, _ := db.CountSources(context.Background(), lib.ID); n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("new strm was not ingested")
		}
		time.Sleep(50 * time.Millisecond)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		n, _ := db.CountSources(context.Background(), lib.ID)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("deleted strm still has %d sources", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRealtimeReconcileAppliesOfflineChanges(t *testing.T) {
	root := t.TempDir()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "auto")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)

	gone := filepath.Join(root, "电影", "旧片 Old (2020) {tmdb-2}", "old.2020.1080p.strm")
	writeStrm(t, gone,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=101&size=1000&file_name=old.mp4")
	if _, _, err := sc.RefreshFilesWithIDs(context.Background(), []string{gone}); err != nil {
		t.Fatal(err)
	}

	// 模拟容器停机期间的变更：删一个、加一个；watcher 不在跑，收不到事件。
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(root, "电影", "新片 New (2026) {tmdb-3}", "new.2026.1080p.strm")
	writeStrm(t, fresh,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=202&size=1000&file_name=new.mp4")

	w.reconcile(context.Background())

	paths, err := db.SourcePathsUnder(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != fresh {
		t.Fatalf("sources after reconcile = %v, want only %s", paths, fresh)
	}
	if n, _ := db.CountSources(context.Background(), lib.ID); n != 1 {
		t.Fatalf("source count = %d, want 1", n)
	}
}

// trailers/extras 里的 .strm 扫描器本来就不入库；reconcile 不跳过的话，
// 每次启动都会当新文件重入库并触发入库通知，下一轮扫描再清掉。
func TestRealtimeReconcileSkipsExtraDirs(t *testing.T) {
	root := t.TempDir()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "auto"); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)

	normal := filepath.Join(root, "电影", "正片 Movie (2026) {tmdb-1}", "movie.2026.strm")
	writeStrm(t, normal,
		"http://host/strm/1?drive_id=6&file_id=1&size=100&file_name=movie.mp4")
	if _, _, err := sc.RefreshFilesWithIDs(context.Background(), []string{normal}); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(root, "电影", "正片 Movie (2026) {tmdb-1}", "extras", "trailer.strm")
	writeStrm(t, extra,
		"http://host/strm/1?drive_id=6&file_id=2&size=100&file_name=trailer.mp4")

	w.reconcile(context.Background())

	paths, err := db.SourcePathsUnder(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != normal {
		t.Fatalf("sources after reconcile = %v, want only %s", paths, normal)
	}
}

func TestRealtimeReconcileSkipsUnavailableRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lib")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "auto")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)

	path := filepath.Join(root, "电影", "测试片 Test (2026) {tmdb-1}", "测试片.2026.1080p.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=999&size=1000&file_name=a.mp4")
	if _, _, err := sc.RefreshFilesWithIDs(context.Background(), []string{path}); err != nil {
		t.Fatal(err)
	}

	// 媒体盘没挂上：库根整个不存在，对账必须跳过，不能把整库片源清空。
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	w.reconcile(context.Background())

	if n, _ := db.CountSources(context.Background(), lib.ID); n != 1 {
		t.Fatalf("unavailable root cleared sources: %d, want 1", n)
	}
}

func TestRealtimeWatcherPicksUpLibraryRootCreatedLater(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "lib")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "auto")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	time.Sleep(300 * time.Millisecond) // 建立库路径父目录的 watch

	path := filepath.Join(root, "电影", "后建片 Later (2026) {tmdb-4}", "later.2026.1080p.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=303&size=1000&file_name=later.mp4")

	deadline := time.Now().Add(5 * time.Second)
	for {
		if n, _ := db.CountSources(context.Background(), lib.ID); n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher did not pick up library root created after startup")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestWatchStatusTracksMissedDirs(t *testing.T) {
	w := NewWatcher(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second, nil)
	w.markMissed("/strm/missed-a")
	w.markMissed("/strm/missed-b")
	st := w.WatchStatus()
	if st.Missed != 2 {
		t.Fatalf("missed=%d, want 2", st.Missed)
	}
	w.clearMissed("/strm/missed-a")
	if st = w.WatchStatus(); st.Missed != 1 {
		t.Fatalf("missed after clear=%d, want 1", st.Missed)
	}
	if !sameRoots([]string{"/a", "/b"}, map[string]struct{}{"/a": {}, "/b": {}}) {
		t.Fatal("sameRoots should match equal sets")
	}
	if sameRoots([]string{"/a"}, map[string]struct{}{"/a": {}, "/b": {}}) {
		t.Fatal("sameRoots should detect removed root")
	}
}

// 实时监控：STRM 已入库、poster 后到时，也要重新解析并补上海报。
func TestRealtimeWatcherPicksUpLatePoster(t *testing.T) {
	root := t.TempDir()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "movies"); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	ingested := make(chan int, 2)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, func(ids []string) {
		select {
		case ingested <- len(ids):
		default:
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	time.Sleep(300 * time.Millisecond)

	dir := filepath.Join(root, "电影", "测试片 (2026) {tmdb-1}")
	strmPath := filepath.Join(dir, "测试片.2026.1080p.strm")
	writeStrm(t, strmPath,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=999&size=1000&file_name=a.mp4")
	select {
	case <-ingested:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not ingest new strm")
	}
	if got := itemColumn(t, db, "image_path", "Movie"); got != "" {
		t.Fatalf("initial image_path = %q, want empty", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := itemColumn(t, db, "image_path", "Movie"); strings.Contains(got, "poster.jpg") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("poster was not picked up, image_path = %q", itemColumn(t, db, "image_path", "Movie"))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// 对账时子目录读失败（网络盘/子挂载抖动）不能让 disk 集合当成完整，
// 否则该目录下的片源会被 RemoveMissing 误删。
func TestRealtimeReconcileSkipsIncompleteWalk(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 下 chmod 000 不影响读取")
	}
	if os.Geteuid() == 0 {
		t.Skip("root 会忽略目录权限")
	}

	root := t.TempDir()
	category := filepath.Join(root, "电影")
	path := filepath.Join(category, "测试片 Test (2026) {tmdb-1}", "a.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=999&size=1000&file_name=a.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "auto")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	w := NewWatcher(db, sc, logger, 100*time.Millisecond, nil)

	if _, _, err := sc.RefreshFilesWithIDs(context.Background(), []string{path}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(category, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(category, 0o755) })

	w.reconcile(context.Background())

	if n, err := db.CountSources(context.Background(), lib.ID); err != nil || n != 1 {
		t.Fatalf("sources after incomplete reconcile = %d, %v, want 1", n, err)
	}
}
