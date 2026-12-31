package scrape

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/store"
)

func newArtworkTestDB(t *testing.T) *store.DB {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib','测试','/strm','mixed',?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	return db
}

func newArtworkTestScraper(t *testing.T, db *store.DB, srv *httptest.Server) *Scraper {
	t.Helper()
	s := New(config.Config{
		DataDir:       t.TempDir(),
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   srv.URL,
		TMDBImageBase: srv.URL,
	}, db, slog.Default())
	s.paceInterval = 0
	return s
}

// 锁定自定义封面后重刮：海报/背景图都不被 TMDB 覆盖，其它元数据照常更新。
func TestScrapeMovieKeepsLockedArtwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/123":
			_, _ = w.Write([]byte(`{"id":123,"title":"锁定片","overview":"简介","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`))
		case r.URL.Path == "/movie/124":
			_, _ = w.Write([]byte(`{"id":124,"title":"普通片","overview":"简介","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`))
		case strings.HasSuffix(r.URL.Path, ".jpg"):
			_, _ = w.Write([]byte("IMG"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db := newArtworkTestDB(t)
	s := newArtworkTestScraper(t, db, srv)
	for _, it := range []*store.Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "锁定片", TmdbID: "123"},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "普通片", TmdbID: "124"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	const customPoster = "images/m1-primary-1.png"
	const customBackdrop = "images/m1-backdrop-1.png"
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", customPoster, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "backdrop", customBackdrop, true); err != nil {
		t.Fatal(err)
	}

	it1, _ := db.GetItem(context.Background(), "m1")
	if err := s.scrapeMovie(context.Background(), it1); err != nil {
		t.Fatal(err)
	}
	got1, _ := db.GetItem(context.Background(), "m1")
	if got1.ImagePath != customPoster || got1.BackdropPath != customBackdrop {
		t.Fatalf("locked artwork overwritten: poster=%q backdrop=%q", got1.ImagePath, got1.BackdropPath)
	}
	if !got1.PosterLocked || !got1.BackdropLocked {
		t.Fatalf("locks cleared by scrape: %+v", got1)
	}
	if got1.Overview != "简介" || got1.ScrapedAt == 0 {
		t.Fatalf("metadata not updated: overview=%q scraped_at=%d", got1.Overview, got1.ScrapedAt)
	}

	it2, _ := db.GetItem(context.Background(), "m2")
	if err := s.scrapeMovie(context.Background(), it2); err != nil {
		t.Fatal(err)
	}
	got2, _ := db.GetItem(context.Background(), "m2")
	if got2.ImagePath == "" || got2.BackdropPath == "" {
		t.Fatalf("unlocked movie artwork not filled: %+v", got2)
	}
}

func TestRestoreArtwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/123":
			_, _ = w.Write([]byte(`{"id":123,"title":"片","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`))
		case r.URL.Path == "/movie/999":
			_, _ = w.Write([]byte(`{"id":999,"title":"无图","poster_path":"","backdrop_path":""}`))
		case r.URL.Path == "/tv/456":
			_, _ = w.Write([]byte(`{"id":456,"name":"剧","poster_path":"/tp.jpg","backdrop_path":"/tb.jpg"}`))
		case strings.HasSuffix(r.URL.Path, ".jpg"):
			_, _ = w.Write([]byte("IMG"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db := newArtworkTestDB(t)
	s := newArtworkTestScraper(t, db, srv)
	for _, it := range []*store.Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "片", TmdbID: "123"},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "无图", TmdbID: "999"},
		{ID: "s1", LibraryID: "lib", ParentID: "lib", Type: store.TypeSeries, Name: "剧", TmdbID: "456"},
		{ID: "se1", LibraryID: "lib", ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", TmdbID: "456"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	const oldPoster, oldBackdrop = "images/m1-primary-1.png", "images/m1-backdrop-1.png"
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "primary", oldPoster, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceArtwork(context.Background(), "m1", "backdrop", oldBackdrop, true); err != nil {
		t.Fatal(err)
	}
	const customSeries = "images/s1-primary-1.png"
	if _, err := db.ReplaceArtwork(context.Background(), "s1", "primary", customSeries, true); err != nil {
		t.Fatal(err)
	}
	// 模拟季继承剧集自定义封面。
	if err := db.SetItemImage(context.Background(), "se1", "primary", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET image_path = ? WHERE id = 'se1'`, customSeries); err != nil {
		t.Fatal(err)
	}

	rel, err := s.RestoreArtwork(context.Background(), "m1", "poster")
	if err != nil {
		t.Fatal(err)
	}
	if rel == "" || rel == oldPoster || !strings.HasPrefix(rel, "images/") {
		t.Fatalf("restored poster rel = %q", rel)
	}
	got, _ := db.GetItem(context.Background(), "m1")
	if got.ImagePath != rel || got.PosterLocked {
		t.Fatalf("m1 after restore = poster %q locked %v", got.ImagePath, got.PosterLocked)
	}
	if got.BackdropPath != oldBackdrop || !got.BackdropLocked {
		t.Fatalf("backdrop should be untouched: %q locked=%v", got.BackdropPath, got.BackdropLocked)
	}

	rel, err = s.RestoreArtwork(context.Background(), "m1", "backdrop")
	if err != nil {
		t.Fatal(err)
	}
	if rel == "" || rel == oldBackdrop {
		t.Fatalf("restored backdrop rel = %q", rel)
	}
	got, _ = db.GetItem(context.Background(), "m1")
	if got.BackdropPath != rel || got.BackdropLocked {
		t.Fatalf("m1 after backdrop restore = %q locked=%v", got.BackdropPath, got.BackdropLocked)
	}

	// 剧集恢复默认：级联到仍在继承旧自定义封面的季。
	rel, err = s.RestoreArtwork(context.Background(), "s1", "primary")
	if err != nil {
		t.Fatal(err)
	}
	if rel == "" || rel == customSeries {
		t.Fatalf("series restored poster rel = %q", rel)
	}
	gotSeries, _ := db.GetItem(context.Background(), "s1")
	gotSeason, _ := db.GetItem(context.Background(), "se1")
	if gotSeries.ImagePath != rel || gotSeries.PosterLocked {
		t.Fatalf("series after restore = %q locked=%v", gotSeries.ImagePath, gotSeries.PosterLocked)
	}
	if gotSeason.ImagePath != rel {
		t.Fatalf("season inherited image = %q, want %q", gotSeason.ImagePath, rel)
	}

	// TMDB 没有图：清空并解锁。
	if _, err := db.ReplaceArtwork(context.Background(), "m2", "primary", "images/m2-primary-1.png", true); err != nil {
		t.Fatal(err)
	}
	rel, err = s.RestoreArtwork(context.Background(), "m2", "primary")
	if err != nil {
		t.Fatal(err)
	}
	if rel != "" {
		t.Fatalf("no-source restore rel = %q", rel)
	}
	got2, _ := db.GetItem(context.Background(), "m2")
	if got2.ImagePath != "" || got2.PosterLocked {
		t.Fatalf("m2 after no-source restore = %q locked=%v", got2.ImagePath, got2.PosterLocked)
	}

	if _, err := s.RestoreArtwork(context.Background(), "se1", "primary"); !errors.Is(err, ErrArtworkNotSupported) {
		t.Fatalf("season restore err = %v, want ErrArtworkNotSupported", err)
	}
	if _, err := s.RestoreArtwork(context.Background(), "m1", "logo"); err == nil {
		t.Fatal("logo restore should fail")
	}
}
