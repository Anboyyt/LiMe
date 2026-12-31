package store

import (
	"context"
	"strings"
	"testing"
)

func TestRatingScore(t *testing.T) {
	cases := map[string]int{
		"":       0,
		"G":      1,
		"TV-Y":   1,
		"PG":     2,
		"TV-PG":  2,
		"PG-13":  3,
		"TV-14":  3,
		"12":     3,
		"R":      4,
		"FSK 16": 4,
		"NC-17":  5,
		"TV-MA":  5,
		"18+":    5,
		"R18":    5,
		"random": 0,
		"全年龄":    1,
	}
	for rating, want := range cases {
		if got := RatingScore(rating); got != want {
			t.Errorf("RatingScore(%q) = %d, want %d", rating, got, want)
		}
	}
}

// 家长控制查询：未分级放行，超限过滤。
func TestQueryItemsMaxRating(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "电影", []string{"/strm/movies"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*Item{
		{ID: "g", LibraryID: lib.ID, Type: TypeMovie, Name: "G", OfficialRating: "G"},
		{ID: "pg13", LibraryID: lib.ID, Type: TypeMovie, Name: "PG13", OfficialRating: "PG-13"},
		{ID: "r", LibraryID: lib.ID, Type: TypeMovie, Name: "R", OfficialRating: "R"},
		{ID: "none", LibraryID: lib.ID, Type: TypeMovie, Name: "None"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
		if err := db.UpdateItemRating(context.Background(), it.ID, it.OfficialRating); err != nil {
			t.Fatal(err)
		}
	}

	items, total, err := db.QueryItems(context.Background(), ItemQuery{Types: []string{TypeMovie}, MaxRating: 3})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("total = %d, want 3", total)
	}
	for _, it := range items {
		if it.ID == "r" {
			t.Fatal("R-rated item should be filtered")
		}
	}
}

// 启动回填只扫「未映射分级」的部分索引；ANALYZE 后优化器曾误选
// idx_items_rating_score 全扫 27 万条，这里锁死计划。
func TestBackfillRatingScoresUsesPartialIndex(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.CreateLibrary(context.Background(), "电影", []string{"/strm/movies"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "r1", LibraryID: lib.ID, Type: TypeMovie, Name: "PG13", OfficialRating: "PG-13",
	}); err != nil {
		t.Fatal(err)
	}
	var warm int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&warm); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("EXPLAIN QUERY PLAN SELECT DISTINCT official_rating FROM items INDEXED BY idx_items_rating_score_zero " +
		"WHERE official_rating <> '' AND rating_score = 0")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "idx_items_rating_score_zero") {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("BackfillRatingScores should use idx_items_rating_score_zero")
	}
	if err := db.BackfillRatingScores(context.Background()); err != nil {
		t.Fatalf("BackfillRatingScores: %v", err)
	}
	var score int
	if err := db.QueryRow(`SELECT rating_score FROM items WHERE id = 'r1'`).Scan(&score); err != nil {
		t.Fatal(err)
	}
	if score != 3 {
		t.Fatalf("rating_score = %d, want 3", score)
	}
}
