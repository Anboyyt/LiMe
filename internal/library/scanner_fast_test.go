package library

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/store"
)

// 增量扫描必须跳过 mtime/size 都没变的文件，否则每天都会重解析整个库。
func TestFastScanSkipsUnchangedFiles(t *testing.T) {
	root := t.TempDir()
	writeStrm(t, filepath.Join(root, "电影", "片名 (2020) {tmdb-1}", "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")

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
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))

	if n, err := sc.ScanAll(); err != nil || n != 1 {
		t.Fatalf("full scan = %d, %v", n, err)
	}
	if n, err := sc.ScanAllFast(); err != nil || n != 0 {
		t.Fatalf("fast scan = %d, %v; want 0 changed", n, err)
	}
}

func itemColumn(t *testing.T, db *store.DB, field, itemType string) string {
	t.Helper()
	var v string
	if err := db.QueryRow(`SELECT `+field+` FROM items WHERE type = ? LIMIT 1`, itemType).Scan(&v); err != nil {
		t.Fatalf("query %s: %v", field, err)
	}
	return v
}

// STRM 先入库、poster 后到：快速扫描必须重新解析，把本地海报补上。
func TestFastScanPicksUpLatePoster(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "片名 (2020) {tmdb-1}")
	writeStrm(t, filepath.Join(dir, "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")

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
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))

	if n, err := sc.ScanAll(); err != nil || n != 1 {
		t.Fatalf("full scan = %d, %v", n, err)
	}
	if got := itemColumn(t, db, "image_path", "Movie"); got != "" {
		t.Fatalf("initial image_path = %q, want empty", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := sc.ScanAllFast(); err != nil || n != 1 {
		t.Fatalf("fast scan after poster = %d, %v; want 1", n, err)
	}
	if got := itemColumn(t, db, "image_path", "Movie"); !strings.Contains(got, "poster.jpg") {
		t.Fatalf("image_path = %q, want local poster", got)
	}

	// 签名已经写入，下一轮快速扫描应该继续跳过。
	if n, err := sc.ScanAllFast(); err != nil || n != 0 {
		t.Fatalf("second fast scan = %d, %v; want 0", n, err)
	}
}

// NFO 后到也要重新解析，不能只盯海报。
func TestFastScanPicksUpLateNFO(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "老标题 (2020)")
	writeStrm(t, filepath.Join(dir, "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")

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
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "a.nfo"),
		[]byte(`<?xml version="1.0"?><movie><title>NFO 新标题</title></movie>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := sc.ScanAllFast(); err != nil || n != 1 {
		t.Fatalf("fast scan after nfo = %d, %v; want 1", n, err)
	}
	if got := itemColumn(t, db, "name", "Movie"); got != "NFO 新标题" {
		t.Fatalf("name = %q, want NFO title", got)
	}
}

// 剧集根目录的 poster 后到，也要更新 Series 的本地海报。
func TestFastScanPicksUpSeriesPoster(t *testing.T) {
	root := t.TempDir()
	showDir := filepath.Join(root, "剧集", "测试剧 (2024)")
	writeStrm(t, filepath.Join(showDir, "Season 1", "测试剧.S01E01.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=e1.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "tvshows"); err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(showDir, "poster.jpg"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := sc.ScanAllFast(); err != nil || n != 1 {
		t.Fatalf("fast scan after series poster = %d, %v; want 1", n, err)
	}
	if got := itemColumn(t, db, "image_path", "Series"); !strings.Contains(got, "poster.jpg") {
		t.Fatalf("series image_path = %q, want local poster", got)
	}
}
