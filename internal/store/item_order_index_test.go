package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 无 SortBy 的库级 Movie+Episode 列表走覆盖索引取一页 id，排序结果不变。
func TestQueryItemsDefaultEpisodeOrderUsesCoverIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)

	base := time.Unix(1700000000, 0)
	rows := []*Item{
		{ID: "m1", Type: TypeMovie, Name: "m1", SortName: "B", ParentIndexNumber: 0, IndexNumber: 0},
		{ID: "e2", Type: TypeEpisode, Name: "e2", SortName: "a", ParentIndexNumber: 1, IndexNumber: 1},
		{ID: "e1", Type: TypeEpisode, Name: "e1", SortName: "z", ParentIndexNumber: 1, IndexNumber: 2},
		{ID: "e3", Type: TypeEpisode, Name: "e3", SortName: "c", ParentIndexNumber: 2, IndexNumber: 1},
	}
	for _, it := range rows {
		it.LibraryID = "lib"
		it.ParentID = "lib"
		it.CreatedAt = base
		it.UpdatedAt = base
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}

	planRows, err := db.Query(`EXPLAIN QUERY PLAN
SELECT id FROM items INDEXED BY idx_items_lib_type_ep_order
WHERE library_id = ? AND type IN ('Movie','Episode')
ORDER BY parent_index_number ASC, index_number ASC, COALESCE(NULLIF(sort_key, ''), sort_name) ASC
LIMIT 2`, "lib")
	if err != nil {
		t.Fatal(err)
	}
	defer planRows.Close()
	var plan strings.Builder
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail + "\n")
	}
	if err := planRows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "idx_items_lib_type_ep_order") {
		t.Fatalf("plan did not use idx_items_lib_type_ep_order:\n%s", plan.String())
	}

	items, total, err := db.QueryItems(context.Background(), ItemQuery{
		ParentID: "lib", Recursive: true, Types: []string{TypeMovie, TypeEpisode}, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("total = %d, want 4", total)
	}
	got := make([]string, 0, len(items))
	for _, it := range items {
		got = append(got, it.ID)
	}
	want := []string{"m1", "e2", "e1", "e3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}

	page2, _, err := db.QueryItems(context.Background(), ItemQuery{
		ParentID: "lib", Recursive: true, Types: []string{TypeMovie, TypeEpisode}, Limit: 2, StartIndex: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 2 || page2[0].ID != "e1" || page2[1].ID != "e3" {
		t.Fatalf("page 2 = %+v", page2)
	}

	// 部分索引不包含 Series：剧集列表不能被它带偏做临时排序。
	seriesPlan, err := db.Query(`EXPLAIN QUERY PLAN
SELECT id FROM items WHERE library_id = ? AND type = 'Series' ORDER BY created_at DESC LIMIT 10`, "lib")
	if err != nil {
		t.Fatal(err)
	}
	defer seriesPlan.Close()
	var seriesPlanText strings.Builder
	for seriesPlan.Next() {
		var id, parent, notused int
		var detail string
		if err := seriesPlan.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		seriesPlanText.WriteString(detail + "\n")
	}
	if err := seriesPlan.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seriesPlanText.String(), "idx_items_lib_type_ep_order") {
		t.Fatalf("Series list should not use episode order index:\n%s", seriesPlanText.String())
	}

	// Types 里有 Series 等其他类型时退回普通查询路径，不能强引用部分索引。
	if _, _, err := db.QueryItems(context.Background(), ItemQuery{
		ParentID: "lib", Recursive: true, Types: []string{TypeEpisode, TypeSeries}, Limit: 10,
	}); err != nil {
		t.Fatalf("mixed episode+series query failed: %v", err)
	}
	// 只有 Episode 时也要能命中部分索引（type='Episode' AND type IN (...))。
	if _, total, err := db.QueryItems(context.Background(), ItemQuery{
		ParentID: "lib", Recursive: true, Types: []string{TypeEpisode}, Limit: 10,
	}); err != nil || total != 3 {
		t.Fatalf("episode-only query = %v, %d", err, total)
	}
}

// 库列表按 DateLastContentAdded 排序改走聚合 JOIN 后顺序与剧集最新单集一致。
func TestQueryItemsDateLastContentAddedAggregateOrder(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)

	base := time.Unix(1700000000, 0)
	items := []*Item{
		{ID: "s1", Type: TypeSeries, Name: "s1", CreatedAt: base.Add(100 * time.Second)},
		{ID: "s2", Type: TypeSeries, Name: "s2", CreatedAt: base.Add(150 * time.Second)},
		{ID: "m1", Type: TypeMovie, Name: "m1", CreatedAt: base.Add(180 * time.Second)},
		{ID: "e1", Type: TypeEpisode, Name: "e1", SeriesID: "s1", ParentIndexNumber: 1, IndexNumber: 1, CreatedAt: base.Add(300 * time.Second)},
		{ID: "e2", Type: TypeEpisode, Name: "e2", SeriesID: "s2", ParentIndexNumber: 1, IndexNumber: 1, CreatedAt: base.Add(120 * time.Second)},
	}
	for _, it := range items {
		it.LibraryID = "lib"
		it.ParentID = "lib"
		it.UpdatedAt = it.CreatedAt
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}

	got, total, err := db.QueryItems(context.Background(), ItemQuery{
		ParentID:   "lib",
		Recursive:  true,
		Types:      []string{TypeSeries, TypeMovie},
		SortBy:     []string{"DateLastContentAdded", "DateCreated", "SortName"},
		Descending: true,
		Limit:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("total = %d, want 3", total)
	}
	ids := make([]string, 0, len(got))
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	// s1 最新单集 300，m1 自身 180，s2 最新单集 120 早于自身 150，回退 150。
	want := []string{"s1", "m1", "s2"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", ids, want)
	}
}
