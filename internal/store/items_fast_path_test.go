package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func queryPlanText(t *testing.T, db *DB, sqlText string, args ...any) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+sqlText, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		b.WriteString(detail + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func fastPathItemIDs(items []*Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func fastPathSameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// 库级 DatePlayed 倒序：有播放记录的按时间倒序，未播放的按默认名称顺序补在后面。
func TestQueryItemsDatePlayedDescMatchesOrderAndPagination(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if _, err := db.Exec(`INSERT INTO users (id, name, password_hash, created_at) VALUES ('u1','u1','x',?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1700000000, 0)
	for i, id := range []string{"e1", "e2", "e3", "e4", "e5", "e6"} {
		sk := string(rune('a' + i))
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: TypeEpisode,
			Name: "name-" + id, SortName: sk, SortKey: sk,
			SeriesID: "s1", SeasonID: "se1", ParentIndexNumber: 1, IndexNumber: i + 1,
			CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// e3(300) > e1(100) > e5(500)? 实际：e5=500, e3=300, e1=100。
	for id, ts := range map[string]int64{"e1": 100, "e3": 300, "e5": 500} {
		if _, err := db.Exec(`INSERT INTO playstates
(user_id, item_id, position_ticks, played, is_favorite, hide_from_resume, updated_at)
VALUES ('u1', ?, 0, 1, 0, 0, ?)`, id, ts); err != nil {
			t.Fatal(err)
		}
	}
	page := func(user string, start, limit int) []string {
		t.Helper()
		items, total, err := db.QueryItems(context.Background(), ItemQuery{
			UserID: user, ParentID: "lib", Recursive: true, Types: []string{TypeEpisode},
			SortBy: []string{"DatePlayed"}, Descending: true,
			StartIndex: start, Limit: limit,
		})
		if err != nil {
			t.Fatal(err)
		}
		if total != 6 {
			t.Fatalf("total = %d, want 6", total)
		}
		return fastPathItemIDs(items)
	}
	if got := page("u1", 0, 4); !fastPathSameStrings(got, []string{"e5", "e3", "e1", "e2"}) {
		t.Fatalf("page1 = %v, want [e5 e3 e1 e2]", got)
	}
	if got := page("u1", 4, 4); !fastPathSameStrings(got, []string{"e4", "e6"}) {
		t.Fatalf("page2 = %v, want [e4 e6]", got)
	}
	if got := page("u1", 2, 2); !fastPathSameStrings(got, []string{"e1", "e2"}) {
		t.Fatalf("page cross boundary = %v, want [e1 e2]", got)
	}
	if got := page("u1", 0, 10); !fastPathSameStrings(got, []string{"e5", "e3", "e1", "e2", "e4", "e6"}) {
		t.Fatalf("full page = %v", got)
	}
	// 没有任何播放记录的用户：全部按未播放名称顺序。
	if got := page("u2", 0, 10); !fastPathSameStrings(got, []string{"e1", "e2", "e3", "e4", "e5", "e6"}) {
		t.Fatalf("no-play order = %v", got)
	}
}

func TestQueryItemsDatePlayedUsesPlaystatesIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	from := `items JOIN (SELECT p.item_id AS item_id, p.updated_at AS last_at
FROM playstates p INDEXED BY idx_playstates_user_updated WHERE p.user_id = ?) pd ON pd.item_id = items.id`
	plan := queryPlanText(t, db, `SELECT items.id FROM `+from+`
WHERE library_id = ? AND type = ?
ORDER BY pd.last_at DESC, items.id ASC LIMIT 4 OFFSET 0`, "u1", "lib", TypeEpisode)
	if !strings.Contains(plan, "idx_playstates_user_updated") {
		t.Fatalf("unexpected date played plan:\n%s", plan)
	}
	if strings.Contains(plan, "CORRELATED SCALAR SUBQUERY") {
		t.Fatalf("date played still uses correlated subquery:\n%s", plan)
	}
}

// 全库 Movie/Series 名称排序走小覆盖索引取一页 id，避免整行临时排序。
func TestQueryItemsMovieSeriesSortUsesCoverIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	base := time.Unix(1700000000, 0)
	for _, row := range []struct {
		id, typ, sortKey string
	}{
		{"m1", TypeMovie, "b"},
		{"m2", TypeMovie, "d"},
		{"s1", TypeSeries, "a"},
		{"s2", TypeSeries, "c"},
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: row.id, LibraryID: "lib", ParentID: "lib", Type: row.typ,
			Name: row.id, SortName: row.sortKey, SortKey: row.sortKey,
			CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatal(err)
		}
	}
	plan := queryPlanText(t, db,
		`SELECT id FROM items INDEXED BY idx_items_movie_series_sort
WHERE type IN ('Movie', 'Series') AND type = 'Series'
ORDER BY COALESCE(NULLIF(sort_key, ''), sort_name) ASC LIMIT 50 OFFSET 0`)
	if !strings.Contains(plan, "idx_items_movie_series_sort") {
		t.Fatalf("sort plan did not use covering index:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("single-type sort plan still uses temp b-tree:\n%s", plan)
	}

	items, total, err := db.QueryItems(context.Background(), ItemQuery{Types: []string{TypeSeries}, SortBy: []string{"SortName"}, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || !fastPathSameStrings(fastPathItemIDs(items), []string{"s1"}) {
		t.Fatalf("series page = %v total=%d, want [s1] total=2", fastPathItemIDs(items), total)
	}
	items, total, err = db.QueryItems(context.Background(), ItemQuery{Types: []string{TypeSeries}, SortBy: []string{"SortName"}, Descending: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || !fastPathSameStrings(fastPathItemIDs(items), []string{"s2", "s1"}) {
		t.Fatalf("series desc page = %v total=%d, want [s2 s1] total=2", fastPathItemIDs(items), total)
	}
	items, total, err = db.QueryItems(context.Background(), ItemQuery{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"SortName"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || !fastPathSameStrings(fastPathItemIDs(items), []string{"s1", "m1", "s2", "m2"}) {
		t.Fatalf("mixed page = %v total=%d", fastPathItemIDs(items), total)
	}
}

// 库级随机排序只从覆盖索引取随机窗口 id，再按 limit 回表。
func TestQueryItemsRandomUsesCoverIndexSample(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if _, err := db.Exec(`INSERT INTO libraries (id, name, path, kind, created_at) VALUES ('lib2','测试2','/strm2','tvshows',?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1700000000, 0)
	for i := 0; i < 30; i++ {
		id := "s" + string(rune('a'+i))
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: TypeSeries,
			Name: id, SortName: id, SortKey: id, CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		id := "o" + string(rune('a'+i))
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib2", ParentID: "lib2", Type: TypeSeries,
			Name: id, SortName: id, SortKey: id, CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatal(err)
		}
	}
	plan := queryPlanText(t, db,
		`SELECT id FROM items INDEXED BY idx_items_lib_type_sort_cover
WHERE library_id = ? AND type = ? LIMIT ? OFFSET ?`, "lib", TypeSeries, 1000, 0)
	if !strings.Contains(plan, "COVERING INDEX idx_items_lib_type_sort_cover") {
		t.Fatalf("random sample plan not covering:\n%s", plan)
	}

	for round := 0; round < 5; round++ {
		seen := map[string]bool{}
		items, total, err := db.QueryItems(context.Background(), ItemQuery{
			ParentID: "lib", Recursive: true, Types: []string{TypeSeries},
			SortBy: []string{"Random"}, Limit: 5,
		})
		if err != nil {
			t.Fatal(err)
		}
		if total != 30 || len(items) != 5 {
			t.Fatalf("round %d: got %d items total=%d, want 5/30", round, len(items), total)
		}
		for _, it := range items {
			if it.LibraryID != "lib" {
				t.Fatalf("round %d: got item from library %s", round, it.LibraryID)
			}
			if seen[it.ID] {
				t.Fatalf("round %d: duplicate item %s", round, it.ID)
			}
			seen[it.ID] = true
		}
	}
}

// NextUp 的 watched 直接从用户自己的 playstates 读取冗余元数据，不再回表 items。
func TestNextUpWatchedUsesPlaystateIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	plan := queryPlanText(t, db, `SELECT p.series_id AS sid, MAX(p.updated_at) AS last_at
FROM playstates p INDEXED BY idx_playstates_user_updated
WHERE p.user_id = ? AND p.item_type = 'Episode' AND p.series_id <> ''
  AND (p.played = 1 OR p.position_ticks > 0)
GROUP BY p.series_id`, "u1")
	if !strings.Contains(plan, "idx_playstates_user_updated") {
		t.Fatalf("watched plan did not use playstate index:\n%s", plan)
	}
	if strings.Contains(plan, "idx_items_missing_art") || strings.Contains(plan, "items_1") {
		t.Fatalf("watched plan still touches items:\n%s", plan)
	}
}

func TestPlaystatesSyncItemMetaTriggers(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if _, err := db.Exec(`INSERT INTO users (id, name, password_hash, created_at) VALUES ('u1','u1','x',?)`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "s1", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "s1", SortName: "s1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e1", LibraryID: "lib", ParentID: "s1", Type: TypeEpisode, Name: "e1", SortName: "e1",
		SeriesID: "s1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPlayed(context.Background(), "u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	var sid, lib, typ string
	if err := db.QueryRow(`SELECT series_id, library_id, item_type FROM playstates WHERE user_id='u1' AND item_id='e1'`).
		Scan(&sid, &lib, &typ); err != nil {
		t.Fatal(err)
	}
	if sid != "s1" || lib != "lib" || typ != TypeEpisode {
		t.Fatalf("playstate meta = (%q,%q,%q), want (s1,lib,Episode)", sid, lib, typ)
	}
	// 条目元数据变化也要同步到已有记录。
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "e1", LibraryID: "lib", ParentID: "s2", Type: TypeEpisode, Name: "e1", SortName: "e1",
		SeriesID: "s2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT series_id, library_id, item_type FROM playstates WHERE user_id='u1' AND item_id='e1'`).
		Scan(&sid, &lib, &typ); err != nil {
		t.Fatal(err)
	}
	if sid != "s2" || lib != "lib" || typ != TypeEpisode {
		t.Fatalf("after item update meta = (%q,%q,%q), want (s2,lib,Episode)", sid, lib, typ)
	}
}

// 剧集列表的集数/季数与观看进度改用覆盖索引，不再逐集回表。
func TestSeriesEnrichmentQueriesUseCoverIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	plan := queryPlanText(t, db,
		`SELECT series_id, COUNT(*) FROM items INDEXED BY idx_items_series_type
WHERE series_id <> '' AND type = 'Episode' AND series_id IN (?)
GROUP BY series_id, type`, "s1")
	if !strings.Contains(plan, "idx_items_series_type") {
		t.Fatalf("episode count plan did not use idx_items_series_type:\n%s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("episode count plan still uses temp b-tree:\n%s", plan)
	}
	plan = queryPlanText(t, db,
		`SELECT series_id, type, COUNT(*) FROM items INDEXED BY idx_items_series_type
WHERE series_id <> '' AND series_id IN (?) AND type IN ('Episode', 'Season')
GROUP BY series_id, type`, "s1")
	if !strings.Contains(plan, "idx_items_series_type") {
		t.Fatalf("children count plan did not use idx_items_series_type:\n%s", plan)
	}
	plan = queryPlanText(t, db,
		`SELECT series_id, COUNT(*) FROM playstates INDEXED BY idx_playstates_user_played
WHERE user_id = ? AND played = 1 AND item_type = 'Episode' AND series_id IN (?)
GROUP BY series_id`, "u1", "s1")
	if !strings.Contains(plan, "idx_playstates_user_played") {
		t.Fatalf("played count plan did not use idx_playstates_user_played:\n%s", plan)
	}
}

// 单库单类型 DatePlayed 倒序直接按 playstates 冗余列取播放记录，不 join items。
func TestDatePlayedSimpleUsesPlaystateColumns(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	plan := queryPlanText(t, db,
		`SELECT p.item_id FROM playstates p INDEXED BY idx_playstates_user_updated
WHERE p.user_id = ? AND p.library_id = ? AND p.item_type = ?
ORDER BY p.updated_at DESC, p.item_id ASC LIMIT ? OFFSET ?`, "u1", "lib", TypeEpisode, 8, 0)
	if !strings.Contains(plan, "idx_playstates_user_updated") {
		t.Fatalf("date played simple plan did not use playstate index:\n%s", plan)
	}
	if strings.Contains(plan, "items") {
		t.Fatalf("date played simple plan still joins items:\n%s", plan)
	}
}
