package library

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/store"
)

func newScanTestDB(t *testing.T, root string) (*store.DB, *Scanner) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "movies"); err != nil {
		t.Fatal(err)
	}
	return db, New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
}

func sourceURL(t *testing.T, db *store.DB) string {
	t.Helper()
	var u string
	if err := db.QueryRow(`SELECT url FROM media_sources LIMIT 1`).Scan(&u); err != nil {
		t.Fatal(err)
	}
	return u
}

func waitItemImage(t *testing.T, db *store.DB, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var v string
		_ = db.QueryRow(`SELECT image_path FROM items WHERE type = 'Movie' LIMIT 1`).Scan(&v)
		if v == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("image_path = %q, want %q", v, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// 同路径替换后 mtime 和大小都没变，但 ctime 变了：增量扫描必须重新解析。
func TestFastScanDetectsReplacementByCTime(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "片名 (2020)")
	path := filepath.Join(dir, "a.strm")
	oldURL := "http://host/strm/123/drive?drive_id=6&file_id=111&size=1000&file_name=a.mp4"
	newURL := "http://host/strm/123/drive?drive_id=6&file_id=222&size=1000&file_name=a.mp4"
	writeStrm(t, path, oldURL)

	db, sc := newScanTestDB(t, root)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	writeStrm(t, path, newURL)
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	st2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Size() != st.Size() || !st2.ModTime().Equal(st.ModTime()) {
		t.Fatalf("setup: mtime/size changed, size=%d/%d mtime=%v/%v", st.Size(), st2.Size(), st.ModTime(), st2.ModTime())
	}

	// Windows 上 FileCTime 退回 mtime，这里直接改库里的 ctime 模拟 Linux 的 ctime 变化。
	if _, err := db.Exec(`UPDATE media_sources SET strm_ctime = strm_ctime + 1000000000`); err != nil {
		t.Fatal(err)
	}
	n, err := sc.ScanAllFast()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("fast scan changed = %d, want 1", n)
	}
	if got := sourceURL(t, db); got != newURL {
		t.Fatalf("url = %q, want %q", got, newURL)
	}
}

// 老库 strm_ctime = 0：未变化文件不重解析，但扫描结束要把 ctime 补上。
func TestFastScanBackfillsSourceCTime(t *testing.T) {
	root := t.TempDir()
	writeStrm(t, filepath.Join(root, "电影", "片名 (2020)", "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=111&size=1000&file_name=a.mp4")

	db, sc := newScanTestDB(t, root)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE media_sources SET strm_ctime = 0`); err != nil {
		t.Fatal(err)
	}
	n, err := sc.ScanAllFast()
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("fast scan changed = %d, want 0", n)
	}
	var ctime int64
	if err := db.QueryRow(`SELECT strm_ctime FROM media_sources LIMIT 1`).Scan(&ctime); err != nil {
		t.Fatal(err)
	}
	if ctime == 0 {
		t.Fatal("strm_ctime was not backfilled")
	}
}

// 只删本地海报、保留 STRM：重解析后必须清掉已经失效的 local: 路径。
func TestFastScanClearsDeletedLocalImages(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "片名 (2020)")
	writeStrm(t, filepath.Join(dir, "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=111&size=1000&file_name=a.mp4")
	poster := filepath.Join(dir, "poster.jpg")
	backdrop := filepath.Join(dir, "fanart.jpg")
	for _, p := range []string{poster, backdrop} {
		if err := os.WriteFile(p, []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	db, sc := newScanTestDB(t, root)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	var image, back string
	if err := db.QueryRow(`SELECT image_path, backdrop_path FROM items WHERE type = 'Movie' LIMIT 1`).Scan(&image, &back); err != nil {
		t.Fatal(err)
	}
	if image == "" || back == "" {
		t.Fatalf("initial image/backdrop = %q / %q", image, back)
	}

	if err := os.Remove(poster); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(backdrop); err != nil {
		t.Fatal(err)
	}
	n, err := sc.ScanAllFast()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("fast scan changed = %d, want 1", n)
	}
	if err := db.QueryRow(`SELECT image_path, backdrop_path FROM items WHERE type = 'Movie' LIMIT 1`).Scan(&image, &back); err != nil {
		t.Fatal(err)
	}
	if image != "" || back != "" {
		t.Fatalf("after delete image/backdrop = %q / %q, want empty", image, back)
	}
}

// 实时监控也要处理本地海报的删除事件，不能只处理新增/改写。
func TestRealtimeWatcherClearsDeletedLocalImage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "片名 (2020)")
	writeStrm(t, filepath.Join(dir, "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=111&size=1000&file_name=a.mp4")
	poster := filepath.Join(dir, "poster.jpg")
	if err := os.WriteFile(poster, []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, sc := newScanTestDB(t, root)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	w := NewWatcher(db, sc, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})), 100*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	time.Sleep(300 * time.Millisecond)

	if err := os.Remove(poster); err != nil {
		t.Fatal(err)
	}
	waitItemImage(t, db, "")
}
