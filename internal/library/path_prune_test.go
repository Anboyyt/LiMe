package library

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"lime/internal/store"
)

// 库移除一个路径后，全量扫描要清掉只属于该目录的条目；
// 同一个云盘文件在保留目录里也有一份时，条目和播放进度都要留下。
func TestScanPrunesRemovedLibraryPath(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "A")
	dirB := filepath.Join(root, "B")

	sharedURL := "http://host/strm/123/drive?drive_id=6&file_id=99&size=1000&file_name=shared.mp4"
	writeStrm(t, filepath.Join(dirA, "电影", "共享片 (2020) {tmdb-1}", "a.strm"), sharedURL)
	writeStrm(t, filepath.Join(dirB, "电影", "共享片 (2020) {tmdb-1}", "b.strm"), sharedURL)
	writeStrm(t, filepath.Join(dirA, "电影", "独有片 (2021) {tmdb-2}", "c.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=100&size=1000&file_name=only.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.CreateLibrary(context.Background(), "测试库", []string{dirA, dirB}, "movies")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	countItems := func() int {
		_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
		if err != nil {
			t.Fatal(err)
		}
		return total
	}
	if got := countItems(); got != 2 {
		t.Fatalf("items after first scan = %d, want 2", got)
	}

	var sharedID string
	if err := db.QueryRow(`SELECT id FROM items WHERE tmdb_id = '1'`).Scan(&sharedID); err != nil {
		t.Fatal(err)
	}
	hash, _ := store.HashPassword("pw")
	user, err := db.CreateUser(context.Background(), "u1", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), user.ID, sharedID, 4321, false); err != nil {
		t.Fatal(err)
	}

	// 从库里移除 A，只留 B。
	if err := db.UpdateLibrary(context.Background(), lib.ID, "测试库", []string{dirB}, "movies"); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanLibrary(lib.ID); err != nil {
		t.Fatal(err)
	}

	if got := countItems(); got != 1 {
		t.Fatalf("items after removing path A = %d, want 1", got)
	}
	paths, err := db.SourcePathsUnder(context.Background(), dirB)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || !filepath.IsAbs(paths[0]) {
		t.Fatalf("sources under B = %v", paths)
	}
	states, err := db.Playstates(context.Background(), user.ID, []string{sharedID})
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := states[sharedID]; !ok || st.PositionTicks != 4321 {
		t.Fatalf("shared item playstate lost: %+v", states)
	}
}

// 快速扫描不清条目：它跳过未变化文件，无法保证重复片源已指回保留目录。
func TestFastScanDoesNotPruneRemovedPath(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "A")
	dirB := filepath.Join(root, "B")
	writeStrm(t, filepath.Join(dirA, "片A (2020) {tmdb-1}", "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")
	writeStrm(t, filepath.Join(dirB, "片B (2021) {tmdb-2}", "b.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=2&size=1000&file_name=b.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.CreateLibrary(context.Background(), "测试库", []string{dirA, dirB}, "movies")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(db, logger)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateLibrary(context.Background(), lib.ID, "测试库", []string{dirB}, "movies"); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanLibraryFast(lib.ID); err != nil {
		t.Fatal(err)
	}

	_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("fast scan pruned items: got %d, want 2 (full scan does the cleanup)", total)
	}
}
