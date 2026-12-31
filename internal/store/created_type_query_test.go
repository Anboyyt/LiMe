package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 多类型按入库时间倒序：走 idx_items_created_type 后结果和分页不变，
// 且计划里不再出现临时 B-Tree 排序。
func TestQueryItemsMultiTypeDateCreatedUsesIndex(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)

	base := time.Unix(1700000000, 0)
	rows := []struct {
		id, typ string
		at      int64
	}{
		{"m1", TypeMovie, 100},
		{"e1", TypeEpisode, 500},
		{"s1", TypeSeries, 400},
		{"m2", TypeMovie, 300},
		{"s2", TypeSeries, 200},
	}
	for _, r := range rows {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: r.id, LibraryID: "lib", ParentID: "lib", Type: r.typ,
			Name: r.id, SortName: r.id, CreatedAt: base.Add(time.Duration(r.at) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}

	planRows, err := db.Query(`EXPLAIN QUERY PLAN
SELECT id FROM items INDEXED BY idx_items_created_type
WHERE type IN (?, ?) ORDER BY created_at DESC LIMIT 2`, TypeMovie, TypeSeries)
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
	if !strings.Contains(plan.String(), "idx_items_created_type") {
		t.Fatalf("plan did not use idx_items_created_type:\n%s", plan.String())
	}
	if strings.Contains(plan.String(), "TEMP B-TREE") {
		t.Fatalf("plan still sorts with temp b-tree:\n%s", plan.String())
	}

	ids := func(q ItemQuery) []string {
		items, total, err := db.QueryItems(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		if total != 4 {
			t.Fatalf("total = %d, want 4", total)
		}
		out := make([]string, 0, len(items))
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	q := ItemQuery{
		Types:      []string{TypeMovie, TypeSeries},
		SortBy:     []string{"DateCreated"},
		Descending: true,
		Limit:      2,
	}
	if got := ids(q); len(got) != 2 || got[0] != "s1" || got[1] != "m2" {
		t.Fatalf("page 1 = %v, want [s1 m2]", got)
	}
	q.StartIndex = 2
	if got := ids(q); len(got) != 2 || got[0] != "s2" || got[1] != "m1" {
		t.Fatalf("page 2 = %v, want [s2 m1]", got)
	}
	q.StartIndex = 0
	q.Descending = false
	if got := ids(q); len(got) != 2 || got[0] != "m1" || got[1] != "s2" {
		t.Fatalf("ascending = %v, want [m1 s2]", got)
	}
}

// 有额外筛选时不强走 created_at 索引，避免稀疏条件扫太久。
func TestUseCreatedTypeIndexOnlyForPlainMultiTypeQuery(t *testing.T) {
	plain := ItemQuery{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"DateCreated"}, Descending: true}
	if !useCreatedTypeIndex(plain, nil) {
		t.Fatal("plain multi-type DateCreated should use index")
	}
	cases := []ItemQuery{
		{Types: []string{TypeMovie}, SortBy: []string{"DateCreated"}, Descending: true},
		{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"SortName"}, Descending: true},
		{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"DateCreated"}, Descending: true, FavoriteOnly: true},
		{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"DateCreated"}, Descending: true, LibraryID: "lib"},
		{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"DateCreated"}, Descending: true, MaxRating: 3},
		{Types: []string{TypeMovie, TypeSeries}, SortBy: []string{"DateCreated"}, Descending: true, SearchTerm: "x"},
	}
	for i, q := range cases {
		if useCreatedTypeIndex(q, nil) {
			t.Fatalf("case %d should not force index: %+v", i, q)
		}
	}
}

func TestLatestSeriesOrderAndLimit(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	base := time.Unix(1700000000, 0)
	add := func(id, typ, series string, at int64) {
		t.Helper()
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: typ, Name: id, SortName: id,
			SeriesID: series, CreatedAt: base.Add(time.Duration(at) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 同一部剧的多集只出现一次，位置按该剧最新一集的入库时间。
	add("s1", TypeSeries, "", 1)
	add("s2", TypeSeries, "", 1)
	add("s3", TypeSeries, "", 1)
	add("e1a", TypeEpisode, "s1", 10)
	add("e1b", TypeEpisode, "s1", 50)
	add("e2a", TypeEpisode, "s2", 30)
	add("e3a", TypeEpisode, "s3", 20)

	got, err := db.LatestSeries(context.Background(), "lib", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "s1" || got[1].ID != "s2" {
		t.Fatalf("LatestSeries = %v, want [s1 s2]", testItemIDs(got))
	}
	got, err = db.LatestSeries(context.Background(), "lib", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "s1" || got[1].ID != "s2" || got[2].ID != "s3" {
		t.Fatalf("LatestSeries all = %v, want [s1 s2 s3]", testItemIDs(got))
	}
}

func TestHeroCandidatesFiltersBackdropAndRotates(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec(`INSERT INTO libraries (id, name, path, kind, created_at) VALUES
		('a','A','/a','movies',1),('b','B','/b','movies',1)`); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1700000000, 0)
	add := func(id, lib, typ, backdrop string, at int64) {
		t.Helper()
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: lib, ParentID: lib, Type: typ, Name: id, SortName: id,
			BackdropPath: backdrop, CreatedAt: base.Add(time.Duration(at) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("a1", "a", TypeMovie, "images/a1.jpg", 10)
	add("a2", "a", TypeMovie, "images/a2.jpg", 30)
	add("b1", "b", TypeSeries, "images/b1.jpg", 20)
	add("no-bg", "a", TypeMovie, "", 40)
	add("ep", "a", TypeEpisode, "images/ep.jpg", 50)

	got, err := db.HeroCandidates(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a2" || got[1].ID != "b1" {
		t.Fatalf("HeroCandidates = %v, want [a2 b1]", testItemIDs(got))
	}
}

func testItemIDs(items []*Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}
