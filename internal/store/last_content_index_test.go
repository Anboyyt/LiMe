package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// SenPlayer 首页按 DateLastContentAdded,DateCreated,SortName 列库内容：
// 走部分表达式索引后不再整库回表 + 临时排序，结果顺序也不变。
func TestLastContentAddedUsesCoverIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	ctx := context.Background()

	base := time.Unix(1700000000, 0)
	add := func(id, typ string, at int64) {
		t.Helper()
		if err := db.UpsertItem(ctx, &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: typ,
			Name: id, SortName: id,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE items SET created_at = ? WHERE id = ?`, base.Unix()+at, id); err != nil {
			t.Fatal(err)
		}
	}
	add("s1", TypeSeries, 100)
	add("s2", TypeSeries, 200)
	add("m1", TypeMovie, 300)
	add("m2", TypeMovie, 150)
	add("e1", TypeEpisode, 500)
	// 剧集行按最新单集入库时间排序（真实库由触发器维护，这里直接写）。
	if _, err := db.Exec(`UPDATE items SET last_episode_at = ? WHERE id = 's1'`, base.Unix()+500); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET last_episode_at = ? WHERE id = 's2'`, base.Unix()+250); err != nil {
		t.Fatal(err)
	}

	q := ItemQuery{
		ParentID:   "lib",
		Recursive:  true,
		Types:      []string{TypeSeries, TypeMovie},
		SortBy:     []string{"DateLastContentAdded", "DateCreated", "SortName"},
		Descending: true,
		Limit:      10,
	}
	if !useLastContentCover(q, nil) {
		t.Fatal("expected DateLastContentAdded shape to use last content cover index")
	}
	items, total, err := db.QueryItems(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("total = %d, want 4", total)
	}
	got := testItemIDs(items)
	want := []string{"s1", "m1", "s2", "m2"}
	if len(got) != len(want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("items = %v, want %v", got, want)
		}
	}

	// 同口径的执行计划：命中表达式索引且没有临时排序。
	planRows, err := db.Query(`EXPLAIN QUERY PLAN
SELECT id FROM items INDEXED BY idx_items_lib_last_content_sort
WHERE library_id = 'lib' AND type IN ('Series','Movie') AND type <> 'Episode'
ORDER BY CASE WHEN items.type = 'Series' THEN COALESCE(NULLIF(items.last_episode_at, 0), items.created_at) ELSE items.created_at END DESC,
         created_at DESC, sort_name DESC
LIMIT 10`)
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
	if !strings.Contains(plan.String(), "idx_items_lib_last_content_sort") {
		t.Fatalf("plan did not use idx_items_lib_last_content_sort:\n%s", plan.String())
	}
	if strings.Contains(plan.String(), "TEMP B-TREE") {
		t.Fatalf("plan still sorts with temp b-tree:\n%s", plan.String())
	}

	// 含单集或不匹配的排序键不走这条索引。
	withEpisodes := q
	withEpisodes.Types = []string{TypeSeries, TypeEpisode}
	if useLastContentCover(withEpisodes, nil) {
		t.Fatal("episode-inclusive query must not use non-episode partial index")
	}
	otherOrder := q
	otherOrder.SortBy = []string{"DateLastContentAdded", "SortName"}
	if useLastContentCover(otherOrder, nil) {
		t.Fatal("mismatched sort keys must not force the index")
	}
}
