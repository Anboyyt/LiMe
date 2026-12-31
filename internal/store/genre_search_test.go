package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestSearchByGenreAndGenreFilters(t *testing.T) {
	db := newTestDB(t)
	seedSearchLibrary(t, db)
	now := time.Now()
	items := []*Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: "甲片", SortName: "甲片", Genres: `["战争","剧情"]`, CreatedAt: now},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: "乙片", SortName: "乙片", Genres: `["爱情"]`, CreatedAt: now},
		{ID: "m3", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: "战争与和平", SortName: "战争与和平", Genres: `["剧情"]`, CreatedAt: now},
		{ID: "m4", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: "纪录片甲", SortName: "纪录片甲", Genres: `["纪录片"]`, CreatedAt: now},
	}
	for _, it := range items {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}
	query := func(q ItemQuery) []string {
		t.Helper()
		got, _, err := db.QueryItems(context.Background(), q)
		if err != nil {
			t.Fatalf("query %+v: %v", q, err)
		}
		ids := make([]string, 0, len(got))
		for _, it := range got {
			ids = append(ids, it.ID)
		}
		return ids
	}

	// 搜索词是类型名：标题命中排前面，类型命中跟在后面。
	got := query(ItemQuery{SearchTerm: "战争"})
	if len(got) != 2 || got[0] != "m3" || got[1] != "m1" {
		t.Fatalf("genre search 战争 = %v, want [m3 m1]", got)
	}
	if got := query(ItemQuery{SearchTerm: "爱情"}); len(got) != 1 || got[0] != "m2" {
		t.Fatalf("genre search 爱情 = %v, want [m2]", got)
	}
	// 归一化别名也能搜：纪录 -> 纪录片。
	if got := query(ItemQuery{SearchTerm: "纪录"}); len(got) != 1 || got[0] != "m4" {
		t.Fatalf("alias genre search 纪录 = %v, want [m4]", got)
	}
	// 普通标题搜索不受影响。
	if got := query(ItemQuery{SearchTerm: "甲片"}); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("title search 甲片 = %v, want [m1]", got)
	}

	if got := query(ItemQuery{Genres: []string{"战争"}}); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("Genres filter = %v, want [m1]", got)
	}
	if got := query(ItemQuery{GenreIDs: []string{"战争"}}); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("GenreIDs filter = %v, want [m1]", got)
	}
	// 两个参数同时出现时取交集。
	if got := query(ItemQuery{Genres: []string{"战争"}, GenreIDs: []string{"爱情"}}); len(got) != 0 {
		t.Fatalf("Genres AND GenreIDs = %v, want empty", got)
	}
	if got := query(ItemQuery{Genres: []string{"战争"}, GenreIDs: []string{"剧情"}}); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("Genres AND GenreIDs = %v, want [m1]", got)
	}
	if got := query(ItemQuery{NoResults: true}); len(got) != 0 {
		t.Fatalf("NoResults = %v, want empty", got)
	}
}

func TestCanonicalGenres(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"Sci-Fi & Fantasy"}, []string{"科幻", "奇幻"}},
		{[]string{"War & Politics"}, []string{"战争"}},
		{[]string{"动作冒险"}, []string{"动作", "冒险"}},
		{[]string{"纪录"}, []string{"纪录片"}},
		{[]string{"战争", "War & Politics", "战争"}, []string{"战争"}},
		{[]string{"自定义标签"}, []string{"自定义标签"}},
	}
	for _, tc := range cases {
		got := CanonicalGenres(tc.in)
		if !sameStrings(got, tc.want) {
			t.Fatalf("CanonicalGenres(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeItemGenresSkipsLocalNFO(t *testing.T) {
	db := newTestDB(t)
	seedSearchLibrary(t, db)
	now := time.Now()
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "刮削片", SortName: "刮削片", TmdbID: "1",
		Genres: `["Sci-Fi & Fantasy","纪录","剧情"]`, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m2", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "本地片", SortName: "本地片",
		Genres: `["Sci-Fi & Fantasy"]`, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	n, err := db.NormalizeItemGenres(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("normalized = %d, want 1", n)
	}
	m1, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal([]byte(m1.Genres), &got); err != nil {
		t.Fatal(err)
	}
	if !sameStrings(got, []string{"科幻", "奇幻", "纪录片", "剧情"}) {
		t.Fatalf("m1 genres = %v", got)
	}
	m2, err := db.GetItem(context.Background(), "m2")
	if err != nil {
		t.Fatal(err)
	}
	if m2.Genres != `["Sci-Fi & Fantasy"]` {
		t.Fatalf("local NFO genres should stay unchanged, got %s", m2.Genres)
	}
	// 触发器要把旧类型行换掉。
	var oldRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM item_genres WHERE item_id='m1' AND genre IN ('Sci-Fi & Fantasy','纪录')`).Scan(&oldRows); err != nil {
		t.Fatal(err)
	}
	if oldRows != 0 {
		t.Fatalf("old genre rows = %d, want 0", oldRows)
	}
	// 第二次调用不应重复处理。
	if n, err := db.NormalizeItemGenres(context.Background()); err != nil || n != 0 {
		t.Fatalf("second normalize = %d, %v; want 0, nil", n, err)
	}
}
