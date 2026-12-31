package library

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"lime/internal/store"
)

func TestScanDoneHookFiresOncePerScan(t *testing.T) {
	root := t.TempDir()
	writeStrm(t, filepath.Join(root, "电影", "测试片 (2026) {tmdb-1}", "测试片.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")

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
	calls := 0
	sc.SetOnScanDone(func() { calls++ })

	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls after ScanAll = %d, want 1", calls)
	}
	if _, err := sc.ScanLibrary(lib.ID); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls after ScanLibrary = %d, want 2", calls)
	}
}
