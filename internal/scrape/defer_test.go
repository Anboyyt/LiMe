package scrape

import (
	"context"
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

// TMDB 新条目的详情可能暂时只有标题（简介和海报都为空）。首次刮削不能盖章
// scraped_at，否则每日刮削永远不会重试；资料补全后重刮正常盖章；超过宽限期
// 仍为空则按现状收下，避免无限期每天重试。
func TestScrapeDefersIncompleteTmdbEntry(t *testing.T) {
	filled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/101":
			if filled {
				_, _ = w.Write([]byte(`{"id":101,"title":"新片","overview":"补全后的简介","poster_path":"/p.jpg"}`))
			} else {
				_, _ = w.Write([]byte(`{"id":101,"title":"新片","overview":"","poster_path":""}`))
			}
		case r.URL.Path == "/tv/201":
			if filled {
				_, _ = w.Write([]byte(`{"id":201,"name":"新剧","overview":"补全后的简介","poster_path":"/p.jpg"}`))
			} else {
				_, _ = w.Write([]byte(`{"id":201,"name":"新剧","overview":"","poster_path":""}`))
			}
		case r.URL.Path == "/tv/201/season/1":
			if filled {
				_, _ = w.Write([]byte(`{"overview":"第一季","poster_path":"/sp.jpg","episodes":[]}`))
			} else {
				_, _ = w.Write([]byte(`{"overview":"","poster_path":"","episodes":[]}`))
			}
		case strings.HasSuffix(r.URL.Path, ".jpg"):
			_, _ = w.Write([]byte("IMG"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib','测试','/strm','movies',?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "新片", TmdbID: "101",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &store.Item{
		ID: "s1", LibraryID: "lib", ParentID: "lib", Type: store.TypeSeries, Name: "新剧", TmdbID: "201",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &store.Item{
		ID: "s1e1", LibraryID: "lib", ParentID: "s1", SeriesID: "s1",
		Type: store.TypeSeason, Name: "第 1 季", IndexNumber: 1, TmdbID: "201",
	}); err != nil {
		t.Fatal(err)
	}

	s := New(config.Config{
		DataDir:       dir,
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   srv.URL,
		TMDBImageBase: srv.URL,
	}, db, slog.Default())
	s.paceInterval = 0

	scrapeOne := func(id string) {
		t.Helper()
		it, err := db.GetItem(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		switch it.Type {
		case store.TypeMovie:
			err = s.scrapeMovie(context.Background(), it)
		case store.TypeSeries:
			err = s.scrapeSeries(context.Background(), it)
		default:
			err = s.scrapeSeason(context.Background(), it)
		}
		if err != nil {
			t.Fatalf("scrape %s: %v", id, err)
		}
	}
	pendingSince := func(id string) int64 {
		t.Helper()
		var v int64
		if err := db.QueryRow(`SELECT metadata_pending_since FROM items WHERE id = ?`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	// 首次刮削：资料为空 → 不推进 scraped_at，下一次每日刮削还会选中它们。
	for _, id := range []string{"m1", "s1", "s1e1"} {
		scrapeOne(id)
		got, err := db.GetItem(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.ScrapedAt != 0 {
			t.Fatalf("%s scraped_at = %d, want 0 (deferred)", id, got.ScrapedAt)
		}
		if pendingSince(id) == 0 {
			t.Fatalf("%s metadata_pending_since not recorded", id)
		}
	}
	for _, typ := range []string{store.TypeMovie, store.TypeSeries, store.TypeSeason} {
		items, err := db.ItemsForScrape(context.Background(), typ)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 1 {
			t.Fatalf("%s ItemsForScrape = %d, want 1", typ, len(items))
		}
	}

	// 资料补全后重刮：正常盖章，清掉待定状态和空简介。
	filled = true
	for _, id := range []string{"m1", "s1", "s1e1"} {
		scrapeOne(id)
		got, err := db.GetItem(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.ScrapedAt == 0 {
			t.Fatalf("%s scraped_at not set after metadata completed", id)
		}
		if got.Overview == "" || got.ImagePath == "" {
			t.Fatalf("%s metadata not filled: overview=%q image=%q", id, got.Overview, got.ImagePath)
		}
		if pendingSince(id) != 0 {
			t.Fatalf("%s metadata_pending_since = %d, want 0", id, pendingSince(id))
		}
	}

	// 宽限期过后 TMDB 仍为空：按现状收下，不再每天重试。
	filled = false
	old := time.Now().Add(-store.MetadataIncompleteWindow - time.Hour).Unix()
	if _, err := db.Exec(`UPDATE items SET scraped_at = 0, metadata_pending_since = ? WHERE id = 'm1'`, old); err != nil {
		t.Fatal(err)
	}
	scrapeOne("m1")
	got, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ScrapedAt == 0 {
		t.Fatal("expired pending window should accept current metadata and stamp scraped_at")
	}
}
