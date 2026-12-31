package store

import (
	"context"
	"testing"
)

// ClearImageRefs 只清掉指定缺失引用对应的字段并重置检查状态，不改正常图片和 local: 路径。
func TestClearImageRefs(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	seed := func(id, image, backdrop, logo string) {
		t.Helper()
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: lib.ID, ParentID: lib.ID,
			Type: TypeMovie, Name: id, SortName: id, TmdbID: "1",
			ImagePath: image, BackdropPath: backdrop, LogoPath: logo,
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed("m1", "images/keep.jpg", "images/missing-b.jpg", "images/missing-l.png")
	seed("m2", "images/missing-p.jpg", "images/keep2.jpg", "")
	seed("m3", "local:/strm/x/poster.jpg", "", "")
	for _, id := range []string{"m1", "m2"} {
		if _, err := db.Exec(`UPDATE items SET art_checked_at = 1700000000, art_missing = 1, logo_checked = 1 WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}

	cleared, err := db.ClearImageRefs(context.Background(), []string{
		"images/missing-b.jpg", "images/missing-l.png", "images/missing-p.jpg", "images/nope.jpg",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 3 {
		t.Fatalf("cleared = %d, want 3", cleared)
	}

	m1, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if m1.ImagePath != "images/keep.jpg" || m1.BackdropPath != "" || m1.LogoPath != "" {
		t.Fatalf("m1 = image:%q backdrop:%q logo:%q", m1.ImagePath, m1.BackdropPath, m1.LogoPath)
	}
	m2, err := db.GetItem(context.Background(), "m2")
	if err != nil {
		t.Fatal(err)
	}
	if m2.ImagePath != "" || m2.BackdropPath != "images/keep2.jpg" {
		t.Fatalf("m2 = image:%q backdrop:%q", m2.ImagePath, m2.BackdropPath)
	}
	m3, err := db.GetItem(context.Background(), "m3")
	if err != nil {
		t.Fatal(err)
	}
	if m3.ImagePath != "local:/strm/x/poster.jpg" {
		t.Fatalf("local poster changed: %q", m3.ImagePath)
	}
	var checked, missing, logoChecked int
	if err := db.QueryRow(`SELECT art_checked_at, art_missing, logo_checked FROM items WHERE id = 'm1'`).
		Scan(&checked, &missing, &logoChecked); err != nil {
		t.Fatal(err)
	}
	if checked != 0 || missing != 0 || logoChecked != 0 {
		t.Fatalf("m1 flags = %d,%d,%d, want 0,0,0", checked, missing, logoChecked)
	}

	// 重复清同一批路径不应再影响任何行。
	cleared, err = db.ClearImageRefs(context.Background(), []string{"images/missing-b.jpg", "images/missing-l.png", "images/missing-p.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 0 {
		t.Fatalf("second cleared = %d, want 0", cleared)
	}
}
