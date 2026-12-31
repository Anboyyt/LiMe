package store

import (
	"context"
	"testing"
)

func TestSortByLatestEpisode(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // 已有 s1 + e1/e2

	// s1 的最新一集是 2025-02-01
	if _, err := db.Exec(`UPDATE items SET premiere_date = '2025-01-01' WHERE id = 'e1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET premiere_date = '2025-02-01' WHERE id = 'e2'`); err != nil {
		t.Fatal(err)
	}

	// 新剧 s2 的最新一集是 2026-01-01，应该排在前面
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s2", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "新剧", SortName: "新剧",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e21", LibraryID: "lib", ParentID: "s2", Type: TypeEpisode, Name: "第 1 集",
		SeriesID: "s2", SeasonID: "s2se1", IndexNumber: 1, ParentIndexNumber: 1,
		PremiereDate: "2026-01-01",
	}); err != nil {
		t.Fatal(err)
	}

	items, total, err := db.QueryItems(context.Background(), ItemQuery{
		Types:  []string{TypeSeries},
		SortBy: []string{"LatestEpisode"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(items) != 2 {
		t.Fatalf("total=%d items=%d, want 2", total, len(items))
	}
	if items[0].ID != "s2" || items[1].ID != "s1" {
		t.Fatalf("order = %s, %s; want s2, s1", items[0].ID, items[1].ID)
	}
}

// 客户端的 DateLastContentAdded 要按「最新一集的入库时间」排，
// 而不是剧集自身 created_at（整库扫描后两者可能全部相同）。
func TestSortByDateLastContentAdded(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	// 两部剧自身 created_at 相同（模拟整库扫描），靠单集时间区分
	if _, err := db.Exec(`UPDATE items SET created_at = 1000 WHERE type = 'Series'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 900 WHERE id IN ('e1','e2')`); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s2", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "新剧", SortName: "新剧",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e21", LibraryID: "lib", ParentID: "s2", Type: TypeEpisode, Name: "第 1 集",
		SeriesID: "s2", SeasonID: "s2se1", IndexNumber: 1, ParentIndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 1000 WHERE id = 's2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 2000 WHERE id = 'e21'`); err != nil {
		t.Fatal(err)
	}

	for _, sortBy := range []string{"DateLastContentAdded", "DateLastMediaAdded"} {
		items, _, err := db.QueryItems(context.Background(), ItemQuery{
			Types:      []string{TypeSeries},
			SortBy:     []string{sortBy},
			Descending: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 || items[0].ID != "s2" || items[1].ID != "s1" {
			t.Fatalf("%s order = %v, want s2, s1", sortBy, itemIDs(items))
		}
	}
}

// 分页 + Limit 会走「先按排序表达式取 id，再回表取条目」路径，顺序不能乱。
func TestSortByDateLastContentAddedPaged(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if _, err := db.Exec(`UPDATE items SET created_at = 1000 WHERE type = 'Series'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 900 WHERE id IN ('e1','e2')`); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s2", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "新剧", SortName: "新剧",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e21", LibraryID: "lib", ParentID: "s2", Type: TypeEpisode, Name: "第 1 集",
		SeriesID: "s2", SeasonID: "s2se1", IndexNumber: 1, ParentIndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 2000 WHERE id = 'e21'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 500 WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}

	for i, want := range []string{"s2", "s1"} {
		items, total, err := db.QueryItems(context.Background(), ItemQuery{
			ParentID:   "lib",
			Recursive:  true,
			Types:      []string{TypeSeries, TypeMovie, "Video", "MusicVideo", "MusicAlbum"},
			SortBy:     []string{"DateLastContentAdded", "DateCreated", "SortName"},
			Descending: true,
			Limit:      1,
			StartIndex: i,
		})
		if err != nil {
			t.Fatal(err)
		}
		if total != 3 || len(items) != 1 || items[0].ID != want {
			t.Fatalf("page %d: total=%d order=%v, want %s", i, total, itemIDs(items), want)
		}
	}
}

// 播放日期按当前用户的 playstates.updated_at 排；没有播放记录的条目
// 在降序时排最后。
func TestSortByDatePlayed(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // lib + u1 + m1

	for _, id := range []string{"m2", "m3"} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: id, SortName: id,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertPlaystate(context.Background(), "u1", "m1", 100, false); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), "u1", "m2", 100, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE playstates SET updated_at = 1000 WHERE item_id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE playstates SET updated_at = 2000 WHERE item_id = 'm2'`); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.QueryItems(context.Background(), ItemQuery{
		UserID:     "u1",
		Types:      []string{TypeMovie},
		SortBy:     []string{"DatePlayed"},
		Descending: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].ID != "m2" || items[1].ID != "m1" || items[2].ID != "m3" {
		t.Fatalf("order = %v, want m2, m1, m3", itemIDs(items))
	}
}

// SenPlayer 的「最后一集发行日期」发 SortBy=LastContentPremiereDate。
func TestSortByLastContentPremiereDate(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if _, err := db.Exec(`UPDATE items SET premiere_date = '2025-01-01' WHERE id = 'e1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET premiere_date = '2025-02-01' WHERE id = 'e2'`); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s2", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "新剧", SortName: "新剧",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e21", LibraryID: "lib", ParentID: "s2", Type: TypeEpisode, Name: "第 1 集",
		SeriesID: "s2", SeasonID: "s2se1", IndexNumber: 1, ParentIndexNumber: 1,
		PremiereDate: "2026-01-01",
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		desc bool
		want []string
	}{
		{true, []string{"s2", "s1"}},
		{false, []string{"s1", "s2"}},
	} {
		items, _, err := db.QueryItems(context.Background(), ItemQuery{
			Types:      []string{TypeSeries},
			SortBy:     []string{"LastContentPremiereDate"},
			Descending: tc.desc,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 || items[0].ID != tc.want[0] || items[1].ID != tc.want[1] {
			t.Fatalf("desc=%v order = %v, want %v", tc.desc, itemIDs(items), tc.want)
		}
	}
}

// TMDB 会排未来播出日期，剧其实早就入库了。这种情况要回退到入库时间，
// 不能把还没播的剧顶到最前面。
func TestSortByLatestEpisodeFallsBackOnFutureDate(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	// s1 的最后一集播出日期是未来，入库时间很早
	if _, err := db.Exec(`UPDATE items SET premiere_date = '2999-01-01' WHERE id = 'e2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 1000 WHERE id IN ('e1','e2')`); err != nil {
		t.Fatal(err)
	}
	// s2 的最后一集是正常日期
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s2", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "新剧", SortName: "新剧",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e21", LibraryID: "lib", ParentID: "s2", Type: TypeEpisode, Name: "第 1 集",
		SeriesID: "s2", SeasonID: "s2se1", IndexNumber: 1, ParentIndexNumber: 1,
		PremiereDate: "2026-01-01",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET created_at = 2000 WHERE id = 'e21'`); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.QueryItems(context.Background(), ItemQuery{
		Types:      []string{TypeSeries},
		SortBy:     []string{"LatestEpisode"},
		Descending: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "s2" || items[1].ID != "s1" {
		t.Fatalf("order = %v, want s2, s1", itemIDs(items))
	}
}

func itemIDs(items []*Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

func TestSortByProductionYear(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m2", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "老电影", SortName: "老电影", ProductionYear: 1999,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET production_year = 2020 WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.QueryItems(context.Background(), ItemQuery{
		Types:      []string{TypeMovie},
		SortBy:     []string{"ProductionYear"},
		Descending: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "m1" || items[1].ID != "m2" {
		t.Fatalf("order = %v, want m1 (2020), m2 (1999)", itemIDs(items))
	}
}

// 同一年内必须严格按开播/上映日期排，不能退化成索引扫描顺序。
func TestSortByProductionYearWithinYearByPremiereDate(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	for _, m := range []struct {
		id   string
		name string
		date string
	}{
		{"m1", "一月", "2024-01-05"},
		{"m2", "腊月", "2024-12-20"},
		{"m3", "六月", "2024-06-15"},
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: m.id, LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: m.name, SortName: m.name, ProductionYear: 2024, PremiereDate: m.date,
		}); err != nil {
			t.Fatal(err)
		}
	}

	items, _, err := db.QueryItems(context.Background(), ItemQuery{
		Types:      []string{TypeMovie},
		SortBy:     []string{"ProductionYear"},
		Descending: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemIDs(items); len(got) != 3 || got[0] != "m2" || got[1] != "m3" || got[2] != "m1" {
		t.Fatalf("order = %v, want m2 (12-20), m3 (06-15), m1 (01-05)", got)
	}
}

// 客户端直接发 SortBy=PremiereDate 时不能退化成按名称排。
func TestSortByPremiereDate(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	for _, m := range []struct {
		id   string
		name string
		date string
	}{
		{"m1", "老片", "1999-01-01"},
		{"m2", "新片", "2025-08-01"},
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: m.id, LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: m.name, SortName: m.name, PremiereDate: m.date,
		}); err != nil {
			t.Fatal(err)
		}
	}

	items, _, err := db.QueryItems(context.Background(), ItemQuery{
		Types:      []string{TypeMovie},
		SortBy:     []string{"PremiereDate"},
		Descending: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemIDs(items); len(got) != 2 || got[0] != "m2" || got[1] != "m1" {
		t.Fatalf("order = %v, want m2 (2025), m1 (1999)", got)
	}
}
