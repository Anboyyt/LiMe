package store

import (
	"context"
	"testing"
	"time"
)

// 移除库路径后，扫描不会再走那个目录；这里验证按路径边界清理时
// 只删越界条目，多版本、嵌套和别的库都不受影响。
func TestPruneItemsOutsidePaths(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "测试库", []string{"/strm/A", "/strm/B"}, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateLibrary(context.Background(), "别的库", []string{"/strm/C"}, "movies")
	if err != nil {
		t.Fatal(err)
	}

	items := []*Item{
		{ID: "mA", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "A 片"},
		{ID: "mB", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "B 片"},
		{ID: "mMix", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "多版本"},
		{ID: "sX", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeSeries, Name: "剧"},
		{ID: "seX", LibraryID: lib.ID, ParentID: "sX", Type: TypeSeason, Name: "第 1 季", SeriesID: "sX"},
		{ID: "eX", LibraryID: lib.ID, ParentID: "seX", Type: TypeEpisode, Name: "第 1 集", SeriesID: "sX", SeasonID: "seX"},
		{ID: "mC", LibraryID: other.ID, ParentID: other.ID, Type: TypeMovie, Name: "C 片"},
	}
	for _, it := range items {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}
	sources := []*MediaSource{
		{ID: "srcA", ItemID: "mA", StrmPath: "/strm/A/a.strm", URL: "http://x/a"},
		{ID: "srcB", ItemID: "mB", StrmPath: "/strm/B/b.strm", URL: "http://x/b"},
		{ID: "srcMixA", ItemID: "mMix", StrmPath: "/strm/A/mix.strm", URL: "http://x/mix-a"},
		{ID: "srcMixB", ItemID: "mMix", StrmPath: "/strm/B/mix.strm", URL: "http://x/mix-b"},
		{ID: "srcE", ItemID: "eX", StrmPath: "/strm/A/e.strm", URL: "http://x/e"},
		{ID: "srcC", ItemID: "mC", StrmPath: "/strm/C/c.strm", URL: "http://x/c"},
	}
	for _, src := range sources {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatalf("upsert source %s: %v", src.ID, err)
		}
	}

	if _, err := db.Exec(`INSERT INTO users (id, name, password_hash, created_at) VALUES ('u1','admin','x',?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), "u1", "mA", 1234, false); err != nil {
		t.Fatal(err)
	}

	res, err := db.PruneItemsOutsidePaths(context.Background(), lib.ID, []string{"/strm/B"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sources != 3 || res.Items != 4 {
		t.Fatalf("pruned = %+v, want sources=3 items=4", res)
	}

	exists := func(id string) bool {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	for _, id := range []string{"mA", "sX", "seX", "eX"} {
		if exists(id) {
			t.Fatalf("%s should be pruned", id)
		}
	}
	for _, id := range []string{"mB", "mMix", "mC"} {
		if !exists(id) {
			t.Fatalf("%s should be kept", id)
		}
	}

	var mixSources int
	if err := db.QueryRow(`SELECT COUNT(*) FROM media_sources WHERE item_id = 'mMix'`).Scan(&mixSources); err != nil {
		t.Fatal(err)
	}
	if mixSources != 1 {
		t.Fatalf("mixed sources = %d, want 1", mixSources)
	}
	var mixPath string
	if err := db.QueryRow(`SELECT strm_path FROM media_sources WHERE item_id = 'mMix'`).Scan(&mixPath); err != nil {
		t.Fatal(err)
	}
	if mixPath != "/strm/B/mix.strm" {
		t.Fatalf("mixed path = %s", mixPath)
	}

	var playstates int
	if err := db.QueryRow(`SELECT COUNT(*) FROM playstates WHERE item_id = 'mA'`).Scan(&playstates); err != nil {
		t.Fatal(err)
	}
	if playstates != 0 {
		t.Fatalf("playstate for pruned item = %d, want 0", playstates)
	}
}

// 库根收窄时（/strm/P -> /strm/P/sub），外层条目清掉，子目录条目保留。
func TestPruneItemsOutsidePathsNestedKeep(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "嵌套", []string{"/strm/P"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"outer": "外层", "inner": "内层"} {
		if err := db.UpsertItem(context.Background(), &Item{ID: id, LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	for _, src := range []*MediaSource{
		{ID: "srcOuter", ItemID: "outer", StrmPath: "/strm/P/o.strm", URL: "http://x/o"},
		{ID: "srcInner", ItemID: "inner", StrmPath: "/strm/P/sub/i.strm", URL: "http://x/i"},
	} {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}

	res, err := db.PruneItemsOutsidePaths(context.Background(), lib.ID, []string{"/strm/P/sub"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Items != 1 {
		t.Fatalf("items pruned = %d, want 1", res.Items)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = 'outer'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("outer item should be pruned")
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = 'inner'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("inner item should be kept")
	}
}

// 归并键改成番号后，旧条目会变成没有片源的空壳；播放记录必须迁到
// 同番号的新条目上，否则续播进度会丢。
func TestReassignOrphanPlaystates(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	for _, it := range []*Item{
		{ID: "old1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "SONE-266 测试", SortName: "sone-266 测试"},
		{ID: "new1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "SONE-266 测试", SortName: "sone-266 测试"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "src-new", ItemID: "new1", URL: "http://example/x", StrmPath: "/strm/new1.strm",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), "u1", "old1", 12345, false); err != nil {
		t.Fatal(err)
	}

	n, err := db.ReassignOrphanPlaystates(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("moved = %d, %v; want 1", n, err)
	}

	states, err := db.Playstates(context.Background(), "u1", []string{"old1", "new1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := states["old1"]; ok {
		t.Fatal("old playstate should be removed")
	}
	if states["new1"].PositionTicks != 12345 {
		t.Fatalf("new1 position = %d, want 12345", states["new1"].PositionTicks)
	}
}

func TestDeleteEntryMovie(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "测试", []string{"/strm"}, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "电影"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s1", "s2"} {
		if err := db.UpsertMediaSource(context.Background(), &MediaSource{ID: id, ItemID: "m1", StrmPath: "/strm/" + id + ".strm", URL: "http://x/" + id}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := db.DeleteEntry(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("deleted nothing")
	}
	var items, sources int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = 'm1'`).Scan(&items); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM media_sources WHERE item_id = 'm1'`).Scan(&sources); err != nil {
		t.Fatal(err)
	}
	if items != 0 || sources != 0 {
		t.Fatalf("items=%d sources=%d, want 0/0", items, sources)
	}
}

func TestDeleteEntryEpisodePrunesEmptyParents(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "测试", []string{"/strm"}, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*Item{
		{ID: "s", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeSeries, Name: "剧"},
		{ID: "se", LibraryID: lib.ID, ParentID: "s", Type: TypeSeason, Name: "第 1 季", SeriesID: "s"},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se", Type: TypeEpisode, Name: "第 1 集", SeriesID: "s", SeasonID: "se"},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se", Type: TypeEpisode, Name: "第 2 集", SeriesID: "s", SeasonID: "se"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.DeleteEntry(context.Background(), "e1"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"e1": false, "se": true, "s": true, "e2": true} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if (n > 0) != want {
			t.Fatalf("%s exists=%v, want %v", id, n > 0, want)
		}
	}
	if _, err := db.DeleteEntry(context.Background(), "e2"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"e2", "se", "s"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s should be gone", id)
		}
	}
}

func TestDeleteEntrySeasonAndSeries(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "测试", []string{"/strm"}, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*Item{
		{ID: "s", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeSeries, Name: "剧"},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s", Type: TypeSeason, Name: "第 1 季", SeriesID: "s"},
		{ID: "se2", LibraryID: lib.ID, ParentID: "s", Type: TypeSeason, Name: "第 2 季", SeriesID: "s"},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: TypeEpisode, Name: "第 1 集", SeriesID: "s", SeasonID: "se1"},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: TypeEpisode, Name: "第 2 集", SeriesID: "s", SeasonID: "se1"},
		{ID: "e3", LibraryID: lib.ID, ParentID: "se2", Type: TypeEpisode, Name: "第 1 集", SeriesID: "s", SeasonID: "se2"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.DeleteEntry(context.Background(), "se1"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"se1": false, "e1": false, "e2": false, "se2": true, "e3": true, "s": true} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if (n > 0) != want {
			t.Fatalf("%s exists=%v, want %v", id, n > 0, want)
		}
	}
	if _, err := db.DeleteEntry(context.Background(), "s"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s", "se2", "e3"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s should be gone", id)
		}
	}
}
