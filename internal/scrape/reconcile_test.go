package scrape

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/store"
)

func TestReconcileImageRefsClearsMissingFiles(t *testing.T) {
	dir := t.TempDir()
	imgDir := filepath.Join(dir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"keep-p.jpg", "keep-b.jpg"} {
		if err := os.WriteFile(filepath.Join(imgDir, name), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib','测试','/strm','movies',?)`, now); err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "m1", SortName: "m1", TmdbID: "123",
			ImagePath: "images/missing-p.jpg", BackdropPath: "images/keep-b.jpg"},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "m2", SortName: "m2", TmdbID: "124",
			ImagePath: "images/keep-p.jpg", BackdropPath: "images/missing-b.jpg"},
		{ID: "m3", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "m3", SortName: "m3", TmdbID: "125",
			ImagePath: "images/keep-p.jpg", BackdropPath: "images/keep-b.jpg", LogoPath: "images/missing-l.png"},
		{ID: "m4", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "m4", SortName: "m4", TmdbID: "126",
			ImagePath: "local:/strm/x/poster.jpg", BackdropPath: "images/keep-b.jpg"},
	}
	for _, it := range items {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE items SET art_checked_at = 1700000000, art_missing = 0, logo_checked = 1, scraped_at = 1700000000 WHERE id IN ('m1','m2','m3')`); err != nil {
		t.Fatal(err)
	}

	s := New(config.Config{DataDir: dir, TMDBAPIKeys: []string{"k"}}, db, slog.Default())

	cleared, err := s.ReconcileImageRefs()
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 3 {
		t.Fatalf("cleared = %d, want 3", cleared)
	}
	check := func(id, image, backdrop, logo string) {
		t.Helper()
		it, err := db.GetItem(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if it.ImagePath != image || it.BackdropPath != backdrop || it.LogoPath != logo {
			t.Fatalf("%s = image:%q backdrop:%q logo:%q, want %q %q %q",
				id, it.ImagePath, it.BackdropPath, it.LogoPath, image, backdrop, logo)
		}
	}
	check("m1", "", "images/keep-b.jpg", "")
	check("m2", "images/keep-p.jpg", "", "")
	check("m3", "images/keep-p.jpg", "images/keep-b.jpg", "")
	check("m4", "local:/strm/x/poster.jpg", "images/keep-b.jpg", "")

	var checked, missing, logoChecked int
	if err := db.QueryRow(`SELECT art_checked_at, art_missing, logo_checked FROM items WHERE id = 'm2'`).
		Scan(&checked, &missing, &logoChecked); err != nil {
		t.Fatal(err)
	}
	if checked != 0 || missing != 0 {
		t.Fatalf("m2 art flags = %d,%d, want 0,0", checked, missing)
	}
	if err := db.QueryRow(`SELECT logo_checked FROM items WHERE id = 'm3'`).Scan(&logoChecked); err != nil {
		t.Fatal(err)
	}
	if logoChecked != 0 {
		t.Fatalf("m3 logo_checked = %d, want 0", logoChecked)
	}

	// 清理后缺图回填 / logo 补全立即能看到这些条目。
	cands, err := db.MissingArtworkCandidates(context.Background(), store.ArtworkCooldown{NoSourceBefore: 0, RetryBefore: 0})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range cands {
		seen[c.ID] = true
	}
	if !seen["m1"] || !seen["m2"] || len(cands) != 2 {
		t.Fatalf("artwork candidates = %v, want m1+m2", seen)
	}
	logos, err := db.ItemsMissingLogo(context.Background(), store.TypeMovie)
	if err != nil {
		t.Fatal(err)
	}
	if len(logos) != 1 || logos[0].ID != "m3" {
		t.Fatalf("missing logos = %v, want m3", logos)
	}

	// 幂等：没有新缺失时不再写库。
	if n, err := s.ReconcileImageRefs(); err != nil || n != 0 {
		t.Fatalf("second reconcile = %d, %v", n, err)
	}

	// 整个 images 目录被清空时视为所有 images/ 引用缺失（local: 不动）。
	if err := os.RemoveAll(imgDir); err != nil {
		t.Fatal(err)
	}
	cleared, err = s.ReconcileImageRefs()
	if err != nil {
		t.Fatal(err)
	}
	if cleared != 5 {
		t.Fatalf("missing dir cleared = %d, want 5 refs", cleared)
	}
	check("m1", "", "", "")
	check("m2", "", "", "")
	check("m3", "", "", "")
	check("m4", "local:/strm/x/poster.jpg", "", "")
}
