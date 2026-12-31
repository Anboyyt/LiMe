package store

import (
	"context"
	"testing"
	"time"
)

func TestItemGenresIndexAndFilter(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.EnsureItemGenresIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m1", SortName: "m1", Genres: `["动作","动画"]`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.QueryItems(context.Background(), ItemQuery{Genres: []string{"动作"}}); err != nil || total != 1 {
		t.Fatalf("genre filter total=%d err=%v", total, err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m1", SortName: "m1", Genres: `["喜剧"]`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := db.QueryItems(context.Background(), ItemQuery{Genres: []string{"动作"}}); total != 0 {
		t.Fatalf("old genre still matches: %d", total)
	}
	if _, total, _ := db.QueryItems(context.Background(), ItemQuery{Genres: []string{"喜剧"}}); total != 1 {
		t.Fatalf("new genre not indexed: %d", total)
	}
}

func TestItemGenresIndexDedupes(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.EnsureItemGenresIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, genres := range []string{
		`["动作","动作"]`,
		`["动作","动画"]`,
		`["动作","动作"]`,
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: "m1", SortName: "m1", Genres: genres, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}
	var got int
	if err := db.QueryRow(`SELECT COUNT(*) FROM item_genres WHERE item_id='m1'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("item_genres rows = %d, want 1", got)
	}
}

func TestBackfillItemGenres(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m1", SortName: "m1", Genres: `["动作"]`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM item_genres`); err != nil {
		t.Fatal(err)
	}
	n, err := db.BackfillItemGenres(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("backfilled = %d, want 1", n)
	}
}
