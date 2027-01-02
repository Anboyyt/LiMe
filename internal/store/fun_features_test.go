package store

import (
	"context"
	"testing"
	"time"
)

func TestAddWatchTimeAggregates(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()

	day1 := time.Date(2026, 12, 30, 23, 10, 0, 0, time.Local)
	day2 := time.Date(2026, 12, 31, 1, 20, 0, 0, time.Local)
	incs := []WatchIncrement{
		{UserID: "u1", ItemID: "e1", Seconds: 600, At: day1},
		{UserID: "u1", ItemID: "e1", Seconds: 300, Played: true, At: day1.Add(5 * time.Minute)},
		{UserID: "u1", ItemID: "e2", Seconds: 900, At: day2},
		{UserID: "u1", ItemID: "m1", Seconds: 0, Played: true, At: day2},
		// 空用户 / 空条目 / 零增量都不应写入。
		{UserID: "", ItemID: "e1", Seconds: 100},
		{UserID: "u1", ItemID: "", Seconds: 100},
		{UserID: "u1", ItemID: "e1"},
		{UserID: "u2", ItemID: "m1", Seconds: 60, At: day2},
	}
	for _, inc := range incs {
		if err := db.AddWatchTime(ctx, inc); err != nil {
			t.Fatalf("add watch time: %v", err)
		}
	}

	days, err := db.WatchDays(ctx, "u1", "2026-12-30", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 {
		t.Fatalf("days = %+v, want 2 rows", days)
	}
	if days[0].Day != "2026-12-30" || days[0].Seconds != 900 || days[0].Plays != 1 {
		t.Fatalf("day1 = %+v", days[0])
	}
	if days[1].Day != "2026-12-31" || days[1].Seconds != 900 || days[1].Plays != 1 {
		t.Fatalf("day2 = %+v", days[1])
	}

	hours, err := db.WatchHours(ctx, "u1", 2026)
	if err != nil {
		t.Fatal(err)
	}
	if hours[23] != 900 || hours[1] != 900 {
		t.Fatalf("hours = %v, want 900 at 23 and 1", hours)
	}
	if total := sumHours(hours); total != 1800 {
		t.Fatalf("hour total = %d, want 1800", total)
	}

	stats, err := db.WatchItemStats(ctx, "u1", 0)
	if err != nil {
		t.Fatal(err)
	}
	// e1 + e2 应归并到剧集 s1；m1 单独一条。
	if len(stats) != 2 {
		t.Fatalf("stats = %d rows, want 2", len(stats))
	}
	var series, movie *WatchItemStat
	for _, s := range stats {
		switch s.ItemID {
		case "s1":
			series = s
		case "m1":
			movie = s
		}
	}
	if series == nil || movie == nil {
		t.Fatalf("stats missing entries: %+v", stats)
	}
	if series.Type != TypeSeries || series.Seconds != 1800 || series.Plays != 1 || series.Episodes != 2 {
		t.Fatalf("series stat = %+v", series)
	}
	if movie.Type != TypeMovie || movie.Plays != 1 || movie.Seconds != 0 {
		t.Fatalf("movie stat = %+v", movie)
	}
}

func TestWatchItemStatsYearScoped(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()

	// 同一部片跨年观看：各年报告只算当年的时长；剧集归并后要按合计时长重排。
	for _, inc := range []WatchIncrement{
		{UserID: "u1", ItemID: "m1", Seconds: 3600, Played: true, At: time.Date(2025, 12, 30, 20, 0, 0, 0, time.Local)},
		{UserID: "u1", ItemID: "m1", Seconds: 600, At: time.Date(2026, 1, 2, 20, 0, 0, 0, time.Local)},
		{UserID: "u1", ItemID: "e1", Seconds: 1200, At: time.Date(2025, 12, 30, 21, 0, 0, 0, time.Local)},
		{UserID: "u1", ItemID: "e1", Seconds: 400, At: time.Date(2026, 1, 3, 21, 0, 0, 0, time.Local)},
		{UserID: "u1", ItemID: "e2", Seconds: 400, At: time.Date(2026, 1, 3, 22, 0, 0, 0, time.Local)},
	} {
		if err := db.AddWatchTime(ctx, inc); err != nil {
			t.Fatal(err)
		}
	}

	stats, err := db.WatchItemStats(ctx, "u1", 2026)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 2 {
		t.Fatalf("2026 stats = %d rows, want 2", len(stats))
	}
	// 原始行口径 m1（600）大于单集 e1/e2（各 400），但剧集归并后 s1 合计 800，
	// 必须排在「看得最多」第一位。
	if stats[0].ItemID != "s1" || stats[0].Seconds != 800 || stats[0].Episodes != 2 {
		t.Fatalf("2026 first = %+v, want s1 800s / 2 episodes", stats[0])
	}
	if stats[1].ItemID != "m1" || stats[1].Seconds != 600 {
		t.Fatalf("2026 second = %+v, want m1 600s", stats[1])
	}

	stats2025, err := db.WatchItemStats(ctx, "u1", 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats2025) != 2 || stats2025[0].ItemID != "m1" || stats2025[0].Seconds != 3600 {
		t.Fatalf("2025 stats = %+v, want m1 3600s first", stats2025)
	}
	if stats2025[1].ItemID != "s1" || stats2025[1].Seconds != 1200 {
		t.Fatalf("2025 series = %+v, want s1 1200s", stats2025[1])
	}

	// year <= 0 汇总全部年份，单集按唯一 item 去重计数。
	all, err := db.WatchItemStats(ctx, "u1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ItemID != "m1" || all[0].Seconds != 4200 {
		t.Fatalf("all years = %+v, want m1 4200s first", all)
	}
	if all[1].ItemID != "s1" || all[1].Seconds != 2000 || all[1].Episodes != 2 {
		t.Fatalf("all years series = %+v, want s1 2000s / 2 episodes", all[1])
	}
}

func sumHours(h [24]int64) int64 {
	var total int64
	for _, v := range h {
		total += v
	}
	return total
}

func TestRandomItemsFilters(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()

	seed := []*Item{
		{ID: "r1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "高分动画", SortName: "a", Genres: `["动画","奇幻"]`, ProductionYear: 2015, CommunityRating: 8.6},
		{ID: "r2", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "高分动画2", SortName: "b", Genres: `["动画"]`, ProductionYear: 2020, CommunityRating: 8.1},
		{ID: "r3", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "老剧", SortName: "c", Genres: `["动画"]`, ProductionYear: 1998, CommunityRating: 9.0},
	}
	for _, it := range seed {
		if err := db.UpsertItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}

	all, err := db.RandomItems(ctx, RandomFilter{LibraryIDs: []string{"lib"}}, 5)
	if err != nil {
		t.Fatal(err)
	}
	// lib 里有 8 条（s1、e1、e2、m1 + r1..r3），抽 5 条不应重复。
	seen := map[string]bool{}
	for _, it := range all {
		if seen[it.ID] {
			t.Fatalf("duplicate pick %s", it.ID)
		}
		seen[it.ID] = true
	}
	if len(all) != 5 {
		t.Fatalf("picked %d items, want 5", len(all))
	}

	movies, err := db.RandomItems(ctx, RandomFilter{LibraryIDs: []string{"lib"}, Type: TypeMovie, Genre: "动画", MinRating: 8.0, ExcludeIDs: []string{"r1"}}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].ID != "r2" {
		t.Fatalf("filtered picks = %+v, want only r2", movies)
	}

	// 年份区间只命中老剧，且不存在的媒体库返回空。
	old, err := db.RandomItems(ctx, RandomFilter{LibraryIDs: []string{"lib"}, YearFrom: 1990, YearTo: 2000, Type: TypeSeries}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != 1 || old[0].ID != "r3" {
		t.Fatalf("year filter picks = %+v, want r3", old)
	}
	none, err := db.RandomItems(ctx, RandomFilter{LibraryIDs: []string{"nope"}}, 3)
	if err != nil || len(none) != 0 {
		t.Fatalf("empty library = %+v, err=%v", none, err)
	}

	// 家长分级下推到 SQL：r1=PG(2)、r2=R(4)、m1 未分级(0)。
	// 上限 2 只能抽到 r1 与 m1，r2 必须被 SQL 直接挡掉，不能靠抽完再过滤。
	if err := db.UpdateItemRating(ctx, "r1", "PG"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateItemRating(ctx, "r2", "R"); err != nil {
		t.Fatal(err)
	}
	safe, err := db.RandomItems(ctx, RandomFilter{LibraryIDs: []string{"lib"}, Type: TypeMovie, MaxRatingScore: 2}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(safe) != 2 {
		t.Fatalf("parental picks = %+v, want r1 + m1", safe)
	}
	for _, it := range safe {
		if it.ID == "r2" {
			t.Fatalf("rated item leaked: %+v", it)
		}
	}
	stricter, err := db.RandomItems(ctx, RandomFilter{LibraryIDs: []string{"lib"}, Type: TypeMovie, MaxRatingScore: 1}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(stricter) != 1 || stricter[0].ID != "m1" {
		t.Fatalf("unrated-only picks = %+v, want m1", stricter)
	}
}

func TestSeriesAirAndFollowed(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()

	now := time.Now().Unix()
	if err := db.UpsertSeriesAir(ctx, &SeriesAir{
		ItemID: "s1", Status: "Returning Series",
		NextAirDate: "2027-01-05", NextSeason: 1, NextEpisode: 3, NextName: "第三集",
		LastAirDate: "2026-12-29", LastSeason: 1, LastEpisode: 2, LastName: "第二集",
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// 再写一次覆盖，不应报唯一冲突。
	if err := db.UpsertSeriesAir(ctx, &SeriesAir{ItemID: "s1", Status: "Ended", UpdatedAt: now + 1}); err != nil {
		t.Fatal(err)
	}
	airs, err := db.SeriesAirForItems(ctx, []string{"s1", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if a := airs["s1"]; a == nil || a.Status != "Ended" || a.NextAirDate != "" {
		t.Fatalf("air = %+v", a)
	}

	// 收藏剧集或看过任一集都算「在追」。
	if err := db.SetFavorite(ctx, "u1", "s1", true); err != nil {
		t.Fatal(err)
	}
	followed, err := db.FollowedSeries(ctx, "u1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(followed) != 1 || followed[0].ID != "s1" {
		t.Fatalf("followed = %+v", followed)
	}
	// 另一个用户没有记录，不返回。
	if other, _ := db.FollowedSeries(ctx, "u2", 10); len(other) != 0 {
		t.Fatalf("u2 followed = %+v", other)
	}

	// 到货检测：e2 是第 1 季第 2 集，e3 不存在。
	if id, err := db.EpisodeExists(ctx, "s1", 1, 2); err != nil || id != "e2" {
		t.Fatalf("episode exists = %q, err=%v", id, err)
	}
	if id, err := db.EpisodeExists(ctx, "s1", 1, 3); err != nil || id != "" {
		t.Fatalf("episode missing = %q, err=%v", id, err)
	}
	// 批量判断：存在的命中、缺失的与不存在的剧集不命中。
	refs := []EpisodeRef{
		{SeriesID: "s1", Season: 1, Episode: 1},
		{SeriesID: "s1", Season: 1, Episode: 2},
		{SeriesID: "s1", Season: 1, Episode: 3},
		{SeriesID: "s1", Season: 2, Episode: 1},
		{SeriesID: "nope", Season: 1, Episode: 1},
		{SeriesID: "s1", Season: 1, Episode: 0},
	}
	got, err := db.EpisodeExistence(ctx, refs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[EpisodeRef{"s1", 1, 1}] || !got[EpisodeRef{"s1", 1, 2}] {
		t.Fatalf("episode existence = %v, want e1/e2 only", got)
	}
}
