package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestScrapeMetadataSurvivesRescan(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	movie, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	movie.TmdbID = "123"

	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{
		Overview:        "剧情简介",
		OriginalTitle:   "Original",
		PremiereDate:    "2020-01-02",
		CommunityRating: 8.5,
		RunTimeTicks:    120 * 60 * 10_000_000,
		ImagePath:       "images/poster.jpg",
		BackdropPath:    "images/backdrop.jpg",
	}); err != nil {
		t.Fatal(err)
	}

	// 模拟定时重扫：扫描器只认识路径信息，元数据字段都是空的。
	rescan := &Item{
		ID:             "m1",
		LibraryID:      "lib",
		ParentID:       "lib",
		Type:           TypeMovie,
		Name:           "电影",
		SortName:       "电影",
		TmdbID:         "123",
		ProductionYear: 2020,
	}
	if err := db.UpsertItem(context.Background(), rescan); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Overview != "剧情简介" || got.ImagePath != "images/poster.jpg" ||
		got.BackdropPath != "images/backdrop.jpg" || got.ScrapedAt == 0 {
		t.Fatalf("scrape metadata was wiped: %+v", got)
	}
	if got.CommunityRating != 8.5 || got.PremiereDate != "2020-01-02" || got.OriginalTitle != "Original" {
		t.Fatalf("scrape fields lost: %+v", got)
	}
	if got.RunTimeTicks != 120*60*10_000_000 {
		t.Fatalf("runtime lost: %d", got.RunTimeTicks)
	}
}

func TestMissingRuntimeQueries(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	// 电影：刮过但没时长才返回
	movie, _ := db.GetItem(context.Background(), "m1")
	movie.TmdbID = "99"
	if err := db.UpsertItem(context.Background(), movie); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET run_time_ticks = 0 WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{Overview: "x"}); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Unix()
	if items, err := db.ItemsMissingRuntime(context.Background(), TypeMovie, before); err != nil || len(items) != 1 {
		t.Fatalf("missing runtime movies = %v %v", items, err)
	}
	if err := db.UpdateItemRuntime(context.Background(), "m1", 90*60*10_000_000); err != nil {
		t.Fatal(err)
	}
	if items, err := db.ItemsMissingRuntime(context.Background(), TypeMovie, before); err != nil || len(items) != 0 {
		t.Fatalf("movie still missing runtime: %v %v", items, err)
	}

	// 剧集：按季聚合，只返回有已刮削单集的那一季
	series, _ := db.GetItem(context.Background(), "s1")
	series.TmdbID = "123"
	if err := db.UpsertItem(context.Background(), series); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemMetadata(context.Background(), "s1", MetadataUpdate{Overview: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateEpisodeMetadata(context.Background(), "e1", "第一集", "", "", 0, "", "", ""); err != nil {
		t.Fatal(err)
	}
	seasons, err := db.SeriesSeasonsMissingEpisodeRuntime(context.Background(), before)
	if err != nil || len(seasons) != 1 || seasons[0].SeriesID != "s1" || seasons[0].Season != 1 {
		t.Fatalf("missing runtime seasons = %+v %v", seasons, err)
	}
	if err := db.UpdateItemRuntime(context.Background(), "e1", 45*60*10_000_000); err != nil {
		t.Fatal(err)
	}
	if seasons, err := db.SeriesSeasonsMissingEpisodeRuntime(context.Background(), before); err != nil || len(seasons) != 0 {
		t.Fatalf("season still missing runtime: %+v %v", seasons, err)
	}
}

func TestEpisodeNameSurvivesRescan(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.UpdateEpisodeMetadata(context.Background(), "e1", "真正的剧集标题", "简介", "2020-01-01", 24*60*10_000_000, "images/p.jpg", "images/b.jpg", ""); err != nil {
		t.Fatal(err)
	}

	// 重扫会重新写入「第 1 集」
	if err := db.UpsertItem(context.Background(), &Item{
		ID:                "e1",
		LibraryID:         "lib",
		ParentID:          "se1",
		Type:              TypeEpisode,
		Name:              "第 1 集",
		SortName:          "0001",
		SeriesID:          "s1",
		SeasonID:          "se1",
		IndexNumber:       1,
		ParentIndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetItem(context.Background(), "e1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "真正的剧集标题" {
		t.Fatalf("episode name = %q, want tmdb name", got.Name)
	}
}

func TestGenresAndPeopleSurviveRescan(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	movie, _ := db.GetItem(context.Background(), "m1")
	movie.TmdbID = "123"
	if err := db.UpsertItem(context.Background(), movie); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{
		Genres: `["动画","奇幻"]`,
		People: `[{"Name":"张三","Role":"主角","Type":"Actor"}]`,
	}); err != nil {
		t.Fatal(err)
	}

	// 重扫只带路径信息，不能把类型/演员冲掉
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "电影", SortName: "电影", TmdbID: "123",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Genres != `["动画","奇幻"]` || got.People == "" {
		t.Fatalf("metadata wiped: %+v", got)
	}

	names, err := db.GenreNames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "动画" || names[1] != "奇幻" {
		t.Fatalf("genre names = %v", names)
	}
}

// TMDB 本身没有评分/类型/时长的条目，尝试一次后应退出补齐队列，
// 不能每天重复请求。
func TestMissingMetadataConverges(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	movie, _ := db.GetItem(context.Background(), "m1")
	movie.TmdbID = "99"
	if err := db.UpsertItem(context.Background(), movie); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET run_time_ticks = 0, official_rating = '', genres = '' WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{Overview: "x"}); err != nil {
		t.Fatal(err)
	}

	before := time.Now().Unix()
	if items, err := db.ItemsMissingOfficialRating(context.Background(), TypeMovie, before); err != nil || len(items) != 1 {
		t.Fatalf("missing ratings = %v %v", items, err)
	}
	if items, err := db.ItemsMissingGenres(context.Background(), TypeMovie, before); err != nil || len(items) != 1 {
		t.Fatalf("missing genres = %v %v", items, err)
	}
	if items, err := db.ItemsMissingRuntime(context.Background(), TypeMovie, before); err != nil || len(items) != 1 {
		t.Fatalf("missing runtime = %v %v", items, err)
	}

	// TMDB 三个字段都返回空，仍要记一次尝试
	if err := db.UpdateItemRating(context.Background(), "m1", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemRuntime(context.Background(), "m1", 0); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{MetadataChecked: true}); err != nil {
		t.Fatal(err)
	}

	if items, err := db.ItemsMissingOfficialRating(context.Background(), TypeMovie, before); err != nil || len(items) != 0 {
		t.Fatalf("ratings not converged: %v %v", items, err)
	}
	if items, err := db.ItemsMissingGenres(context.Background(), TypeMovie, before); err != nil || len(items) != 0 {
		t.Fatalf("genres not converged: %v %v", items, err)
	}
	if items, err := db.ItemsMissingRuntime(context.Background(), TypeMovie, before); err != nil || len(items) != 0 {
		t.Fatalf("runtime not converged: %v %v", items, err)
	}

	// 过了重试间隔还会再试一次
	later := time.Now().Add(31 * 24 * time.Hour).Unix()
	if items, err := db.ItemsMissingGenres(context.Background(), TypeMovie, later); err != nil || len(items) != 1 {
		t.Fatalf("genres should retry after interval: %v %v", items, err)
	}
}

// 季级补缺（单集时长）同样要收敛，并带回季 ID 用于标记。
func TestMissingSeasonWorkConverges(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	series, _ := db.GetItem(context.Background(), "s1")
	series.TmdbID = "123"
	if err := db.UpsertItem(context.Background(), series); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemMetadata(context.Background(), "s1", MetadataUpdate{Overview: "x"}); err != nil {
		t.Fatal(err)
	}
	// e1 已刮削但无时长
	if err := db.UpdateEpisodeMetadata(context.Background(), "e1", "第一集", "", "", 0, "", "", ""); err != nil {
		t.Fatal(err)
	}

	before := time.Now().Unix()
	runtimeSeasons, err := db.SeriesSeasonsMissingEpisodeRuntime(context.Background(), before)
	if err != nil || len(runtimeSeasons) != 1 || runtimeSeasons[0].SeasonID != "se1" {
		t.Fatalf("missing runtime = %+v %v", runtimeSeasons, err)
	}

	if err := db.MarkSeasonRuntimeChecked(context.Background(), "se1"); err != nil {
		t.Fatal(err)
	}

	if seasons, err := db.SeriesSeasonsMissingEpisodeRuntime(context.Background(), before); err != nil || len(seasons) != 0 {
		t.Fatalf("runtime not converged: %+v %v", seasons, err)
	}
}

func TestItemsForScrape(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	// 没有 TMDB ID 的不参与刮削
	if items, err := db.ItemsForScrape(context.Background(), TypeMovie); err != nil || len(items) != 0 {
		t.Fatalf("unexpected items: %v %v", items, err)
	}

	movie, _ := db.GetItem(context.Background(), "m1")
	movie.TmdbID = "123"
	if err := db.UpsertItem(context.Background(), movie); err != nil {
		t.Fatal(err)
	}

	items, err := db.ItemsForScrape(context.Background(), TypeMovie)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "m1" {
		t.Fatalf("ItemsForScrape = %+v, want m1", items)
	}

	// 刮过的不再返回
	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{Overview: "x"}); err != nil {
		t.Fatal(err)
	}
	if items, err := db.ItemsForScrape(context.Background(), TypeMovie); err != nil || len(items) != 0 {
		t.Fatalf("already scraped item returned: %v %v", items, err)
	}
}

func TestEpisodeByNumber(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	it, err := db.EpisodeByNumber(context.Background(), "s1", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID != "e2" {
		t.Fatalf("got %s, want e2", it.ID)
	}

	if _, err := db.EpisodeByNumber(context.Background(), "s1", 1, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// 刮削写回的年份以 TMDB 日期为准，且重扫时不能被目录名年份覆盖。
func TestScrapeProductionYearFromTMDB(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{
		PremiereDate:   "2020-12-11",
		ProductionYear: 2020,
	}); err != nil {
		t.Fatal(err)
	}
	it, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if it.ProductionYear != 2020 {
		t.Fatalf("year = %d, want 2020", it.ProductionYear)
	}

	// 模拟重扫：目录名年份是 2021，不能覆盖 TMDB 的 2020。
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "电影", ProductionYear: 2021,
	}); err != nil {
		t.Fatal(err)
	}
	it, err = db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if it.ProductionYear != 2020 {
		t.Fatalf("after rescan year = %d, want 2020", it.ProductionYear)
	}

	// 后续刮削没带年份时保持原值。
	if err := db.UpdateItemMetadata(context.Background(), "m1", MetadataUpdate{Overview: "x"}); err != nil {
		t.Fatal(err)
	}
	it, _ = db.GetItem(context.Background(), "m1")
	if it.ProductionYear != 2020 {
		t.Fatalf("after metadata update year = %d, want 2020", it.ProductionYear)
	}
}

// 单集封面继承剧集海报：旧的刮削剧照被批量改回剧集海报，
// 面板上传的封面和本地海报不动。
func TestRepointEpisodeImagesToSeriesPoster(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.SetItemImage(context.Background(), "s1", "primary", "images/series-poster.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemImage(context.Background(), "e1", "images/old-still.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemImage(context.Background(), "e2", "images/e2-primary-123.jpg"); err != nil {
		t.Fatal(err)
	}

	n, err := db.RepointEpisodeImagesToSeriesPoster(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("repointed = %d, %v; want 1", n, err)
	}

	e1, _ := db.GetItem(context.Background(), "e1")
	e2, _ := db.GetItem(context.Background(), "e2")
	if e1.ImagePath != "images/series-poster.jpg" {
		t.Fatalf("e1 image = %q, want series poster", e1.ImagePath)
	}
	if e2.ImagePath != "images/e2-primary-123.jpg" {
		t.Fatalf("uploaded cover overwritten: %q", e2.ImagePath)
	}
}

// 切回「单集封面=剧照」时，只挑还在共用剧集海报的单集去补，不碰自上传封面。
func TestMissingEpisodeStillUsesSeriesPoster(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	series, _ := db.GetItem(context.Background(), "s1")
	series.TmdbID = "123"
	if err := db.UpsertItem(context.Background(), series); err != nil {
		t.Fatal(err)
	}
	if err := db.SetItemImage(context.Background(), "s1", "primary", "images/series-poster.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateEpisodeMetadata(context.Background(), "e1", "第一集", "", "", 0, "images/series-poster.jpg", "", ""); err != nil {
		t.Fatal(err)
	}

	before := time.Now().Unix()
	seasons, err := db.SeriesSeasonsMissingEpisodeStill(context.Background(), before)
	if err != nil || len(seasons) != 1 || seasons[0].SeasonID != "se1" {
		t.Fatalf("missing stills = %+v %v", seasons, err)
	}

	if err := db.UpdateItemImage(context.Background(), "e1", "images/e1-primary-123.jpg"); err != nil {
		t.Fatal(err)
	}
	if seasons, err := db.SeriesSeasonsMissingEpisodeStill(context.Background(), before); err != nil || len(seasons) != 0 {
		t.Fatalf("uploaded cover should not be treated as missing still: %+v %v", seasons, err)
	}
}

func TestSeriesSeasonsForStills(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	series, _ := db.GetItem(context.Background(), "s1")
	series.TmdbID = "123"
	if err := db.UpsertItem(context.Background(), series); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateEpisodeMetadata(context.Background(), "e1", "第一集", "", "", 0, "", "", ""); err != nil {
		t.Fatal(err)
	}

	seasons, err := db.SeriesSeasonsForStills(context.Background())
	if err != nil || len(seasons) != 1 || seasons[0].SeasonID != "se1" || seasons[0].TmdbID != "123" {
		t.Fatalf("seasons = %+v %v", seasons, err)
	}
}

func TestEpisodeStillPaths(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.SetItemImage(context.Background(), "s1", "primary", "images/series-poster.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemImage(context.Background(), "e1", "images/still-old.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemImage(context.Background(), "e2", "images/e2-primary-123.jpg"); err != nil {
		t.Fatal(err)
	}

	paths, err := db.EpisodeStillPaths(context.Background())
	if err != nil || len(paths) != 1 || paths[0] != "images/still-old.jpg" {
		t.Fatalf("still paths = %v %v", paths, err)
	}
}

func TestResetSeriesScrape(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.SetItemTmdbID(context.Background(), "s1", "456"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET scraped_at = 1 WHERE id IN ('s1','se1','e1')`); err != nil {
		t.Fatal(err)
	}

	ids, err := db.SeasonIDsForSeries(context.Background(), "s1")
	if err != nil || len(ids) != 1 || ids[0] != "se1" {
		t.Fatalf("season ids = %v %v", ids, err)
	}
	if err := db.ResetSeriesScrape(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items WHERE id IN ('s1','se1','e1') AND scraped_at <> 0`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d items still marked scraped", n)
	}
	series, _ := db.GetItem(context.Background(), "s1")
	if series.TmdbID != "456" {
		t.Fatalf("tmdb id = %q, want 456", series.TmdbID)
	}
}
