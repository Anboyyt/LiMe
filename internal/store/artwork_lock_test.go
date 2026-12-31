package store

import (
	"context"
	"testing"
)

const (
	tmdbPosterA  = "images/0123456789abcdef01234567.jpg"
	tmdbPosterB  = "images/abcdef0123456789abcdef01.jpg"
	tmdbBackA    = "images/111111111111111111111111.jpg"
	tmdbBackB    = "images/222222222222222222222222.jpg"
	tmdbStillE2  = "images/333333333333333333333333.jpg"
	customS1Post = "images/s1-primary-1730000000000000000.jpg"
	customS1Back = "images/s1-backdrop-1730000000000000000.jpg"
)

func seedArtworkFixture(t *testing.T, db *DB) {
	t.Helper()
	seedPlaybackFixture(t, db)
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s1", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "剧", SortName: "剧",
		TmdbID: "100", ImagePath: tmdbPosterA, BackdropPath: tmdbBackA,
	}); err != nil {
		t.Fatal(err)
	}
	for _, it := range []*Item{
		{ID: "se1", LibraryID: "lib", ParentID: "s1", Type: TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1,
			TmdbID: "100", ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
		{ID: "e1", LibraryID: "lib", ParentID: "se1", Type: TypeEpisode, Name: "第 1 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 1, ParentIndexNumber: 1,
			TmdbID: "100", ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
		{ID: "e2", LibraryID: "lib", ParentID: "se1", Type: TypeEpisode, Name: "第 2 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 2, ParentIndexNumber: 1,
			TmdbID: "100", ImagePath: tmdbStillE2, BackdropPath: tmdbBackA},
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "电影", SortName: "电影", TmdbID: "200",
			ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}
}

func TestReplaceArtworkLocksAndCascades(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)

	old, err := db.ReplaceArtwork(context.Background(), "s1", "primary", customS1Post, true)
	if err != nil {
		t.Fatal(err)
	}
	if old != tmdbPosterA {
		t.Fatalf("old = %q, want %q", old, tmdbPosterA)
	}

	s1, err := db.GetItem(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if s1.ImagePath != customS1Post || !s1.PosterLocked || s1.BackdropLocked {
		t.Fatalf("s1 after upload = %+v", s1)
	}
	for _, id := range []string{"se1", "e1"} {
		it, err := db.GetItem(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if it.ImagePath != customS1Post {
			t.Fatalf("%s image_path = %q, want cascaded %q", id, it.ImagePath, customS1Post)
		}
	}
	e2, _ := db.GetItem(context.Background(), "e2")
	if e2.ImagePath != tmdbStillE2 {
		t.Fatalf("e2 own still changed: %q", e2.ImagePath)
	}

	// 重刮写回海报不能覆盖锁定的封面，未锁定的背景图照常更新。
	if err := db.UpdateItemMetadata(context.Background(), "s1", MetadataUpdate{
		ImagePath: tmdbPosterB, BackdropPath: tmdbBackB, MetadataChecked: true,
	}); err != nil {
		t.Fatal(err)
	}
	s1, _ = db.GetItem(context.Background(), "s1")
	if s1.ImagePath != customS1Post {
		t.Fatalf("scrape overwrote locked poster: %q", s1.ImagePath)
	}
	if s1.BackdropPath != tmdbBackB {
		t.Fatalf("unlocked backdrop not updated: %q", s1.BackdropPath)
	}

	// 重扫时目录里的本地 poster.jpg 也不能覆盖锁定封面，但背景图仍会被本地图接管。
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s1", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "剧", SortName: "剧",
		TmdbID: "100", ImagePath: "local:/strm/tv/poster.jpg", BackdropPath: "local:/strm/tv/fanart.jpg",
		ScanDir: "/strm/tv",
	}); err != nil {
		t.Fatal(err)
	}
	s1, _ = db.GetItem(context.Background(), "s1")
	if s1.ImagePath != customS1Post {
		t.Fatalf("local poster overwrote locked poster: %q", s1.ImagePath)
	}
	if s1.BackdropPath != "local:/strm/tv/fanart.jpg" {
		t.Fatalf("unlocked backdrop should follow local poster: %q", s1.BackdropPath)
	}

	// 背景图上传同样加锁并级联到季/单集。
	old, err = db.ReplaceArtwork(context.Background(), "s1", "backdrop", customS1Back, true)
	if err != nil {
		t.Fatal(err)
	}
	if old != "local:/strm/tv/fanart.jpg" {
		t.Fatalf("backdrop old = %q", old)
	}
	s1, _ = db.GetItem(context.Background(), "s1")
	if s1.BackdropPath != customS1Back || !s1.BackdropLocked {
		t.Fatalf("s1 backdrop after upload = %+v", s1)
	}
	for _, id := range []string{"se1", "e1", "e2"} {
		it, _ := db.GetItem(context.Background(), id)
		if it.BackdropPath != customS1Back {
			t.Fatalf("%s backdrop = %q, want %q", id, it.BackdropPath, customS1Back)
		}
	}

	// 删除/恢复默认：清锁并把继承旧封面的子项一起清空。
	old, err = db.ReplaceArtwork(context.Background(), "s1", "primary", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if old != customS1Post {
		t.Fatalf("clear old = %q", old)
	}
	s1, _ = db.GetItem(context.Background(), "s1")
	if s1.ImagePath != "" || s1.PosterLocked {
		t.Fatalf("s1 after clear = %+v", s1)
	}
	for _, id := range []string{"se1", "e1"} {
		it, _ := db.GetItem(context.Background(), id)
		if it.ImagePath != "" {
			t.Fatalf("%s image_path not cleared: %q", id, it.ImagePath)
		}
	}
	e2, _ = db.GetItem(context.Background(), "e2")
	if e2.ImagePath != tmdbStillE2 {
		t.Fatalf("e2 own still cleared: %q", e2.ImagePath)
	}

	if _, err := db.ReplaceArtwork(context.Background(), "m1", "logo", "images/x.jpg", true); err == nil {
		t.Fatal("logo should not be an artwork kind")
	}
	if _, err := db.ReplaceArtwork(context.Background(), "nope", "primary", "images/x.jpg", true); err == nil {
		t.Fatal("missing item should fail")
	}
}

func TestSetItemImageRespectsLock(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", "images/m1-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	if err := db.SetItemImage(context.Background(), "m1", "primary", tmdbPosterB); err != nil {
		t.Fatal(err)
	}
	m1, _ := db.GetItem(context.Background(), "m1")
	if m1.ImagePath != "images/m1-primary-1.png" {
		t.Fatalf("SetItemImage overwrote locked poster: %q", m1.ImagePath)
	}
	if err := db.SetItemImage(context.Background(), "m1", "backdrop", tmdbBackB); err != nil {
		t.Fatal(err)
	}
	m1, _ = db.GetItem(context.Background(), "m1")
	if m1.BackdropPath != tmdbBackB {
		t.Fatalf("unlocked backdrop not updated: %q", m1.BackdropPath)
	}
}

func TestArtworkBackfillSkipsLocked(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)

	// 未锁定时两部都在海报/背景图回填候选里。
	if items, err := db.PosterBackfillItems(context.Background()); err != nil || len(items) != 2 {
		t.Fatalf("poster candidates = %d, err = %v", len(items), err)
	}
	if n, err := db.CountPosterBackfillItems(context.Background()); err != nil || n != 2 {
		t.Fatalf("poster count = %d, err = %v", n, err)
	}

	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", "images/m1-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "backdrop", "images/m1-backdrop-1.png", true); err != nil {
		t.Fatal(err)
	}

	items, err := db.PosterBackfillItems(context.Background())
	if err != nil || len(items) != 1 || items[0].ID != "s1" {
		t.Fatalf("poster candidates after lock = %+v, err = %v", items, err)
	}
	if n, err := db.CountPosterBackfillItems(context.Background()); err != nil || n != 1 {
		t.Fatalf("poster count after lock = %d, err = %v", n, err)
	}
	if page, err := db.PosterBackfillItemsPage(context.Background(), "", 500); err != nil || len(page) != 1 || page[0].ID != "s1" {
		t.Fatalf("poster page after lock = %+v, err = %v", page, err)
	}

	backs, err := db.BackdropBackfillItems(context.Background())
	if err != nil || len(backs) != 1 || backs[0].ID != "s1" {
		t.Fatalf("backdrop candidates after lock = %+v, err = %v", backs, err)
	}
	if n, err := db.CountBackdropBackfillItems(context.Background()); err != nil || n != 1 {
		t.Fatalf("backdrop count after lock = %d, err = %v", n, err)
	}
	if page, err := db.BackdropBackfillItemsPage(context.Background(), "", 500); err != nil || len(page) != 1 || page[0].ID != "s1" {
		t.Fatalf("backdrop page after lock = %+v, err = %v", page, err)
	}

	// ReplacePoster / ReplaceBackdrop 也不能碰锁定条目。
	if err := db.ReplacePoster(context.Background(), tmdbPosterA, tmdbPosterB); err != nil {
		t.Fatal(err)
	}
	m1, _ := db.GetItem(context.Background(), "m1")
	if m1.ImagePath != "images/m1-primary-1.png" {
		t.Fatalf("ReplacePoster overwrote locked poster: %q", m1.ImagePath)
	}
}

func TestClearImageRefsClearsLock(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", "images/m1-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "backdrop", "images/m1-backdrop-1.png", true); err != nil {
		t.Fatal(err)
	}
	// 自定义图文件丢失（换机/清目录）：清引用时同步解锁，让缺图回填按 TMDB 补回。
	if _, err := db.ClearImageRefs(context.Background(), []string{"images/m1-primary-1.png"}); err != nil {
		t.Fatal(err)
	}
	m1, _ := db.GetItem(context.Background(), "m1")
	if m1.ImagePath != "" || m1.PosterLocked {
		t.Fatalf("poster after ClearImageRefs = %+v", m1)
	}
	if m1.BackdropPath != "images/m1-backdrop-1.png" || !m1.BackdropLocked {
		t.Fatalf("backdrop should stay locked: %+v", m1)
	}
	if _, err := db.ClearImageRefs(context.Background(), []string{"images/m1-backdrop-1.png"}); err != nil {
		t.Fatal(err)
	}
	m1, _ = db.GetItem(context.Background(), "m1")
	if m1.BackdropPath != "" || m1.BackdropLocked {
		t.Fatalf("backdrop after ClearImageRefs = %+v", m1)
	}
}

func TestUpdateEpisodeMetadataManyRespectsLock(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)
	if _, err := db.ReplaceArtwork(context.Background(), "e1", "primary", "images/e1-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateEpisodeMetadataMany(context.Background(), []EpisodeMetadataUpdate{
		{ID: "e1", Name: "第 1 集", ImagePath: tmdbPosterB, BackdropPath: tmdbBackB, OfficialRating: "PG"},
		{ID: "e2", Name: "第 2 集", ImagePath: tmdbPosterB, BackdropPath: tmdbBackB, OfficialRating: "PG"},
	}); err != nil {
		t.Fatal(err)
	}
	e1, _ := db.GetItem(context.Background(), "e1")
	if e1.ImagePath != "images/e1-primary-1.png" {
		t.Fatalf("locked episode poster overwritten: %q", e1.ImagePath)
	}
	if e1.BackdropPath != tmdbBackB {
		t.Fatalf("unlocked episode backdrop not updated: %q", e1.BackdropPath)
	}
	e2, _ := db.GetItem(context.Background(), "e2")
	if e2.ImagePath != tmdbPosterB {
		t.Fatalf("unlocked episode poster not updated: %q", e2.ImagePath)
	}
}

func TestCustomArtworkItems(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", "images/m1-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	list, err := db.CustomArtworkItems(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "m1" || !list[0].PosterLocked || list[0].BackdropLocked {
		t.Fatalf("custom list = %+v", list)
	}
}

// 锁定后的海报/背景图：SetPoster、UpdateItemImage 与剧集级联都不能改写它。
func TestLockedArtworkGuardsAndCascadeSkip(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", "images/m1-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPoster(context.Background(), "m1", tmdbPosterB); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemImage(context.Background(), "m1", tmdbPosterB); err != nil {
		t.Fatal(err)
	}
	m1, _ := db.GetItem(context.Background(), "m1")
	if m1.ImagePath != "images/m1-primary-1.png" {
		t.Fatalf("SetPoster/UpdateItemImage overwrote locked poster: %q", m1.ImagePath)
	}

	// 子项自己锁定的图即使路径与剧集旧海报相同，也不能被剧集级联改写。
	if _, err := db.ReplaceArtwork(context.Background(), "e1", "primary", tmdbPosterA, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceArtwork(context.Background(), "s1", "primary", customS1Post, true); err != nil {
		t.Fatal(err)
	}
	e1, _ := db.GetItem(context.Background(), "e1")
	if e1.ImagePath != tmdbPosterA {
		t.Fatalf("locked child e1 cascaded to %q", e1.ImagePath)
	}
	se1, _ := db.GetItem(context.Background(), "se1")
	if se1.ImagePath != customS1Post {
		t.Fatalf("unlocked child se1 not cascaded: %q", se1.ImagePath)
	}

	// 单集自己的自定义背景图（未锁定）也不能被剧集背景图级联覆盖；
	// 仍指向 TMDB 图的季照常同步。
	if _, err := db.ReplaceArtwork(context.Background(), "e2", "backdrop", "images/e2-backdrop-1.png", false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceArtwork(context.Background(), "s1", "backdrop", customS1Back, true); err != nil {
		t.Fatal(err)
	}
	e2, _ := db.GetItem(context.Background(), "e2")
	if e2.BackdropPath != "images/e2-backdrop-1.png" {
		t.Fatalf("episode own backdrop overwritten by cascade: %q", e2.BackdropPath)
	}
	se1, _ = db.GetItem(context.Background(), "se1")
	if se1.BackdropPath != customS1Back {
		t.Fatalf("season TMDB backdrop not cascaded: %q", se1.BackdropPath)
	}
}

// CountArtworkRefs 同时统计条目与合集的引用，避免删除仍被合集使用的图。
func TestCountArtworkRefs(t *testing.T) {
	db := newTestDB(t)
	seedArtworkFixture(t, db)
	if n, err := db.CountArtworkRefs(context.Background(), "primary", tmdbPosterA); err != nil || n != 4 {
		t.Fatalf("item refs = %d, err = %v, want 4", n, err)
	}
	if _, err := db.UpsertTMDBCollection(context.Background(), "999", "合集", tmdbPosterB, tmdbBackB); err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountArtworkRefs(context.Background(), "primary", tmdbPosterB); err != nil || n != 1 {
		t.Fatalf("collection poster refs = %d, err = %v, want 1", n, err)
	}
	if n, err := db.CountArtworkRefs(context.Background(), "backdrop", tmdbBackB); err != nil || n != 1 {
		t.Fatalf("collection backdrop refs = %d, err = %v, want 1", n, err)
	}
	if n, err := db.CountArtworkRefs(context.Background(), "primary", ""); err != nil || n != 0 {
		t.Fatalf("empty refs = %d, err = %v", n, err)
	}
}
