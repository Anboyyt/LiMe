package store

import (
	"context"
	"testing"
	"time"
)

func TestPurgeOrphanItems(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	now := time.Now()
	items := []*Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "有片源", SortName: "a", CreatedAt: now},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "没片源", SortName: "b", CreatedAt: now},
	}
	for _, it := range items {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "s1", ItemID: "m1", StrmPath: "/strm/m1.strm", URL: "http://x/1",
	}); err != nil {
		t.Fatal(err)
	}

	n, err := db.PurgeOrphanItems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}
	if _, err := db.GetItem(context.Background(), "m1"); err != nil {
		t.Fatal("item with source should stay")
	}
	if _, err := db.GetItem(context.Background(), "m2"); err == nil {
		t.Fatal("orphan item should be removed")
	}
}

func TestPurgeOrphanItemsInLibraryOnlyTouchesThatLibrary(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if _, err := db.Exec(
		`INSERT INTO libraries (id, name, path, kind, created_at) VALUES ('lib2','另一个','/other','movies',?)`,
		time.Now().Unix(),
	); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, it := range []*Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "有片源", SortName: "a", CreatedAt: now},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "没片源", SortName: "b", CreatedAt: now},
		{ID: "m3", LibraryID: "lib2", ParentID: "lib2", Type: TypeMovie, Name: "别的库", SortName: "c", CreatedAt: now},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "s1", ItemID: "m1", StrmPath: "/strm/m1.strm", URL: "http://x/1",
	}); err != nil {
		t.Fatal(err)
	}

	n, err := db.PurgeOrphanItemsInLibrary(context.Background(), "lib")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}
	if _, err := db.GetItem(context.Background(), "m1"); err != nil {
		t.Fatal("item with source should stay")
	}
	if _, err := db.GetItem(context.Background(), "m2"); err == nil {
		t.Fatal("orphan item in target library should be removed")
	}
	if _, err := db.GetItem(context.Background(), "m3"); err != nil {
		t.Fatal("other library should be untouched")
	}
}

func TestItemIDByCloudFile(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	now := time.Now()
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "a", SortName: "a", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "s1", ItemID: "m1", StrmPath: "/strm/a.strm", URL: "http://x/a",
		DriveID: "5", CloudFileID: "100",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.ItemIDByCloudFile(context.Background(), "lib", "5", "100", TypeMovie)
	if err != nil {
		t.Fatal(err)
	}
	if got != "m1" {
		t.Fatalf("item = %q, want m1", got)
	}
	if got, _ := db.ItemIDByCloudFile(context.Background(), "lib", "5", "404", TypeMovie); got != "" {
		t.Fatalf("missing file should return empty, got %q", got)
	}
	if got, _ := db.ItemIDByCloudFile(context.Background(), "lib", "5", "", TypeMovie); got != "" {
		t.Fatalf("empty file id should return empty, got %q", got)
	}
	if got, _ := db.ItemIDByCloudFile(context.Background(), "lib", "5", "100", TypeEpisode); got != "" {
		t.Fatalf("type mismatch should return empty, got %q", got)
	}
}

func TestPurgeOrphanItemsSkipsEmptySourceTable(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "x", SortName: "x", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	n, err := db.PurgeOrphanItems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("purged = %d, want 0 when source table empty", n)
	}
	if _, err := db.GetItem(context.Background(), "m1"); err != nil {
		t.Fatal("item should be kept when source table is empty")
	}
}

func TestPurgeOrphanScrapeFailures(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "有效条目", SortName: "有效条目", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScrapeFailure(context.Background(), "m1", FailureNotFound, "404"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO scrape_failures (item_id, kind, detail, updated_at)
		VALUES ('gone', 'not_found', 'legacy', 0)`); err != nil {
		t.Fatal(err)
	}

	n, err := db.PurgeOrphanScrapeFailures(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}
	if ok, err := db.HasScrapeFailure(context.Background(), "m1"); err != nil || !ok {
		t.Fatalf("valid failure should stay: ok=%v err=%v", ok, err)
	}
	if ok, err := db.HasScrapeFailure(context.Background(), "gone"); err != nil || ok {
		t.Fatalf("orphan failure should be removed: ok=%v err=%v", ok, err)
	}
}
