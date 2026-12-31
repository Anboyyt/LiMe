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

func TestRemoveMissingCleansItems(t *testing.T) {
	root := t.TempDir()
	movieDir := filepath.Join(root, "电影", "测试片 Test (2026) {tmdb-1}")
	movie := filepath.Join(movieDir, "测试片.2026.1080p.strm")
	seriesDir := filepath.Join(root, "剧集", "测试剧 (2026) {tmdb-2}")
	episode := filepath.Join(seriesDir, "Season 1", "测试剧.2026.S01E01.strm")

	writeStrm(t, movie, "http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")
	writeStrm(t, episode, "http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=2&size=1000&file_name=b.mp4")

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
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	count := func() int {
		_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
		if err != nil {
			t.Fatal(err)
		}
		return total
	}
	if got := count(); got != 4 { // 电影 + 剧 + 季 + 集
		items, _, _ := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
		for _, it := range items {
			t.Logf("item type=%s name=%s parent=%s", it.Type, it.Name, it.ParentID)
		}
		t.Fatalf("items after scan = %d, want 4", got)
	}

	// 文件还在时不应该误删。
	if n, err := sc.RemoveMissing(context.Background(), []string{movie}); err != nil || n != 0 {
		t.Fatalf("RemoveMissing existing = %d, %v", n, err)
	}

	if err := os.Remove(movie); err != nil {
		t.Fatal(err)
	}
	if n, err := sc.RemoveMissing(context.Background(), []string{movie}); err != nil || n != 1 {
		t.Fatalf("RemoveMissing movie = %d, %v", n, err)
	}
	if got := count(); got != 3 {
		t.Fatalf("items after movie removal = %d, want 3", got)
	}

	// 整个剧集目录被删：应该连季和剧一起清掉。
	if err := os.RemoveAll(seriesDir); err != nil {
		t.Fatal(err)
	}
	if n, err := sc.RemoveMissing(context.Background(), []string{seriesDir}); err != nil || n != 1 {
		t.Fatalf("RemoveMissing series dir = %d, %v", n, err)
	}
	if got := count(); got != 0 {
		t.Fatalf("items after series removal = %d, want 0", got)
	}
}

// 容器停机期间删掉的文件不会产生 fsnotify 事件；每日增量扫描要兜底清理。
func TestFastScanRemovesFileDeletedWhileStopped(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "电影", "保留 (2020) {tmdb-1}", "keep.strm")
	gone := filepath.Join(root, "电影", "删除 (2021) {tmdb-2}", "gone.strm")
	writeStrm(t, keep, "http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")
	writeStrm(t, gone, "http://host/strm/123/drive?drive_id=6&file_id=2&size=1000&file_name=b.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}

	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		for _, it := range items {
			t.Logf("item %s %s", it.Type, it.Name)
		}
		t.Fatalf("items = %d, want 1", total)
	}
	if items[0].Name != "保留" {
		t.Fatalf("kept item = %q, want 保留", items[0].Name)
	}
}

// 全量扫描时文件临时读不到（这里用空文件模拟解析失败），
// 条目不能被当成已删除清掉，播放进度也要保住。
func TestFullScanKeepsItemWhenParseFails(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "电影", "临时故障 (2020) {tmdb-1}", "movie.strm")
	writeStrm(t, path, "http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	items, _, _ := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	itemID := items[0].ID

	// 空文件 -> ParseFile 返回 ErrEmpty，条目不会被 upsert。
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	if _, err := db.GetItem(context.Background(), itemID); err != nil {
		t.Fatalf("item should be kept, got: %v", err)
	}
	srcs, _ := db.MediaSourcesByItem(context.Background(), itemID)
	if len(srcs) != 1 {
		t.Fatalf("sources = %d, want 1", len(srcs))
	}
}

func countLibraryItems(t *testing.T, db *store.DB, libID string) int {
	t.Helper()
	_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// 本地元数据目录里只剩 NFO/海报、最后一个 STRM 被删掉时，
// 快速扫描和全量扫描都要把条目清掉。
func TestScanRemovesLastStrmWithLocalMeta(t *testing.T) {
	for _, fast := range []bool{true, false} {
		t.Run(map[bool]string{true: "fast", false: "full"}[fast], func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "电影", "本地片 (2020)")
			strm := filepath.Join(dir, "本地片.strm")
			writeStrm(t, strm, "http://host/strm/123/drive?drive_id=6&file_id=1&size=1000&file_name=a.mp4")
			if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("jpg"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "本地片.nfo"),
				[]byte(`<?xml version="1.0"?><movie><title>本地片</title></movie>`), 0o644); err != nil {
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
			lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
			if err != nil {
				t.Fatal(err)
			}
			sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
			if _, err := sc.ScanAll(); err != nil {
				t.Fatal(err)
			}
			if got := countLibraryItems(t, db, lib.ID); got != 1 {
				t.Fatalf("initial items = %d, want 1", got)
			}

			if err := os.Remove(strm); err != nil {
				t.Fatal(err)
			}
			if fast {
				if _, err := sc.ScanAllFast(); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := sc.ScanAll(); err != nil {
					t.Fatal(err)
				}
			}
			if got := countLibraryItems(t, db, lib.ID); got != 0 {
				t.Fatalf("%s scan items = %d, want 0", map[bool]string{true: "fast", false: "full"}[fast], got)
			}
		})
	}
}

// 根目录真的空了（像媒体盘没挂上）时仍要保守，不能清理。
func TestScanKeepsSourcesWhenRootEmpty(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "片 (2020)")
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
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	if got := countLibraryItems(t, db, lib.ID); got != 1 {
		t.Fatalf("empty root cleaned items = %d, want 1 (mount safety)", got)
	}
}

// 删除后同云盘文件在另一个目录重新入库：旧条目消失，播放进度/收藏/本地海报迁到新条目。
func TestDeletedItemTombstoneMigratesToReplacement(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "电影", "旧片 (2020)")
	oldStrm := filepath.Join(oldDir, "old.strm")
	url := "http://host/strm/123/drive?drive_id=6&file_id=42&size=1000&file_name=a.mp4"
	writeStrm(t, oldStrm, url)
	if err := os.WriteFile(filepath.Join(oldDir, "poster.jpg"), []byte("jpg"), 0o644); err != nil {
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
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	var oldID string
	if err := db.QueryRow(`SELECT id FROM items WHERE type = 'Movie' LIMIT 1`).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	hash, _ := store.HashPassword("pw")
	user, err := db.CreateUser(context.Background(), "u1", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), user.ID, oldID, 6000, false); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFavorite(context.Background(), user.ID, oldID, true); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(oldStrm); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.TombstoneCount(context.Background()); n != 1 {
		t.Fatalf("tombstones = %d, want 1", n)
	}

	newDir := filepath.Join(root, "电影", "新片名 (2021)")
	writeStrm(t, filepath.Join(newDir, "new.strm"), url)
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.TombstoneCount(context.Background()); n != 0 {
		t.Fatalf("tombstones after re-add = %d, want 0", n)
	}
	if got := countLibraryItems(t, db, lib.ID); got != 1 {
		t.Fatalf("items after re-add = %d, want 1", got)
	}
	var newID, imagePath string
	if err := db.QueryRow(`SELECT id, image_path FROM items WHERE type = 'Movie' LIMIT 1`).Scan(&newID, &imagePath); err != nil {
		t.Fatal(err)
	}
	if newID == oldID {
		t.Fatal("new item should have a different id")
	}
	if !strings.Contains(imagePath, "poster.jpg") {
		t.Fatalf("image_path = %q, want migrated local poster", imagePath)
	}
	states, err := db.Playstates(context.Background(), user.ID, []string{newID})
	if err != nil {
		t.Fatal(err)
	}
	st, ok := states[newID]
	if !ok || st.PositionTicks != 6000 || !st.IsFavorite {
		t.Fatalf("migrated playstate = %+v", states)
	}
}

// 重新入库的条目 ID 与原条目相同时，也要把播放记录迁回来。
func TestDeletedItemTombstoneSameID(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "同片 (2020)")
	strm := filepath.Join(dir, "a.strm")
	url := "http://host/strm/123/drive?drive_id=6&file_id=7&size=1000&file_name=a.mp4"
	writeStrm(t, strm, url)

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	var oldID string
	if err := db.QueryRow(`SELECT id FROM items WHERE type = 'Movie' LIMIT 1`).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	hash, _ := store.HashPassword("pw")
	user, err := db.CreateUser(context.Background(), "u1", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), user.ID, oldID, 5000, false); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(strm); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	writeStrm(t, strm, url)
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.TombstoneCount(context.Background()); n != 0 {
		t.Fatalf("tombstones = %d, want 0", n)
	}
	if got := countLibraryItems(t, db, lib.ID); got != 1 {
		t.Fatalf("items = %d, want 1", got)
	}
	states, err := db.Playstates(context.Background(), user.ID, []string{oldID})
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := states[oldID]; !ok || st.PositionTicks != 5000 {
		t.Fatalf("same-id playstate = %+v", states)
	}
}

// 手动删除只删库；文件还在，下一次扫描会重新入库。这是有意行为。
func TestManualDeleteReaddsOnNextScan(t *testing.T) {
	root := t.TempDir()
	movie := filepath.Join(root, "电影", "重新入库 (2026) {tmdb-9}", "a.strm")
	writeStrm(t, movie, "http://host/strm/123/drive?drive_id=6&file_id=9&size=1000&file_name=a.mp4")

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
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true, Types: []string{store.TypeMovie}})
	if err != nil || total != 1 {
		t.Fatalf("movies = %d, err=%v", total, err)
	}
	if _, err := db.DeleteEntry(context.Background(), items[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true}); err != nil || total != 0 {
		t.Fatalf("after delete total = %d, err=%v", total, err)
	}

	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true, Types: []string{store.TypeMovie}}); err != nil || total != 1 {
		t.Fatalf("after rescan movies = %d, err=%v", total, err)
	}
}
