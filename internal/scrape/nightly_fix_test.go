package scrape

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/nightly"
	"lime/internal/store"
)

func newNightlyTestScraper(t *testing.T, h http.HandlerFunc) (*Scraper, *store.DB) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	s := New(config.Config{
		DataDir:       dir,
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   srv.URL,
		TMDBImageBase: srv.URL,
	}, db, log)
	s.paceInterval = 0
	return s, db
}

// TMDB 没有分级时也必须记一次检查时间，否则每晚都会重查同一批条目。
func TestBackfillRatingsStampsUnratedMovie(t *testing.T) {
	s, db := newNightlyTestScraper(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/movie/101" {
			_, _ = io.WriteString(w, `{"id":101,"title":"无分级电影"}`)
			return
		}
		http.NotFound(w, r)
	})
	lib, err := db.UpsertLibrary(context.Background(), "test", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "无分级电影", TmdbID: "101", ScrapedAt: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	before := now.Add(-recheckInterval).Unix()
	items, err := db.ItemsMissingOfficialRating(context.Background(), store.TypeMovie, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 unrated movie before backfill, got %d", len(items))
	}
	if n := s.backfillRatings(context.Background(), items, nil); n != 0 {
		t.Fatalf("backfillRatings count = %d, want 0", n)
	}
	var checked int64
	if err := db.QueryRow(`SELECT rating_checked_at FROM items WHERE id = 'm1'`).Scan(&checked); err != nil {
		t.Fatal(err)
	}
	if checked <= 0 || checked > now.Unix() {
		t.Fatalf("rating_checked_at = %d, want in (0, %d]", checked, now.Unix())
	}
	// 错峰时间戳落在 [now-30d, now) 内，刚检查完不应再次被选中。
	items, err = db.ItemsMissingOfficialRating(context.Background(), store.TypeMovie, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("expected no due movies right after stamp, got %d", len(items))
	}
}

// TMDB 季详情里没有的本地单集要记检查时间，冷却期内不再重复拉这一季。
func TestScrapeSeasonEpisodesMarksUnmatched(t *testing.T) {
	s, db := newNightlyTestScraper(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tv/123/season/1" {
			_, _ = io.WriteString(w, `{"season_number":1,"name":"第一季","episodes":[{"episode_number":1,"name":"第一集"}]}`)
			return
		}
		http.NotFound(w, r)
	})
	lib, err := db.UpsertLibrary(context.Background(), "test", "/strm", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "剧", SortName: "剧", TmdbID: "123"},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SortName: "Season 01", IndexNumber: 1, SeriesID: "s1", TmdbID: "123"},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 1 集", SortName: "0001", SeriesID: "s1", SeasonID: "se1", IndexNumber: 1, ParentIndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 2 集", SortName: "0002", SeriesID: "s1", SeasonID: "se1", IndexNumber: 2, ParentIndexNumber: 1},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	// 季本身已刮过，单集都还没刮。
	if _, err := db.Exec(`UPDATE items SET scraped_at = ? WHERE id = 'se1'`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	season, err := db.GetItem(context.Background(), "se1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.scrapeSeasonEpisodes(context.Background(), season, map[string]struct{}{"e1": {}, "e2": {}}); err != nil {
		t.Fatalf("scrapeSeasonEpisodes: %v", err)
	}
	e1, _ := db.GetItem(context.Background(), "e1")
	if e1.ScrapedAt == 0 {
		t.Fatalf("e1 should be scraped")
	}
	e2, _ := db.GetItem(context.Background(), "e2")
	if e2.ScrapedAt != 0 {
		t.Fatalf("e2 scraped_at = %d, want 0", e2.ScrapedAt)
	}
	var checkedAt int64
	if err := db.QueryRow(`SELECT episode_checked_at FROM items WHERE id = 'e2'`).Scan(&checkedAt); err != nil {
		t.Fatal(err)
	}
	if checkedAt <= 0 {
		t.Fatalf("e2 episode_checked_at = %d, want > 0", checkedAt)
	}
	// 冷却期内这一季不应再被选中。
	groups, err := db.SeasonsWithUnscrapedEpisodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 0 {
		t.Fatalf("expected season filtered by cooldown, got %d groups", len(groups))
	}
}

// 缺图回填在夜间链里同步运行：门被占时排队等待，锁释放后自动开始并结束。
func TestRunArtworkBackfillSyncQueuesBehindGate(t *testing.T) {
	s, _ := newNightlyTestScraper(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	ctx := context.Background()
	if !nightly.Lock(ctx, "scan") {
		t.Fatal("lock scan")
	}
	locked := true
	defer func() {
		if locked {
			nightly.Unlock("scan")
		}
	}()
	done := make(chan error, 1)
	go func() { done <- s.RunArtworkBackfillSync(ctx) }()
	waitQueueContains(t, "artwork")
	select {
	case err := <-done:
		t.Fatalf("RunArtworkBackfillSync returned before gate released: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	nightly.Unlock("scan")
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunArtworkBackfillSync: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunArtworkBackfillSync did not finish after gate released")
	}
}

// 合集回填排队启动：门被占时不放弃，锁释放后自动执行并写入 task_runs。
func TestStartCollectionBackfillQueuedWaitsForGate(t *testing.T) {
	s, db := newNightlyTestScraper(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	ctx := context.Background()
	if !nightly.Lock(ctx, "scan") {
		t.Fatal("lock scan")
	}
	locked := true
	defer func() {
		if locked {
			nightly.Unlock("scan")
		}
	}()
	if !s.StartCollectionBackfillQueued() {
		t.Fatal("StartCollectionBackfillQueued returned false")
	}
	waitQueueContains(t, "collection")
	if !s.CollectionStatus().Running {
		t.Fatal("collection should be waiting for gate")
	}
	nightly.Unlock("scan")
	locked = false
	deadline := time.Now().Add(5 * time.Second)
	for s.CollectionStatus().Running {
		if time.Now().After(deadline) {
			t.Fatal("collection backfill did not finish after gate released")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := s.CollectionStatus(); st.LastError != "" {
		t.Fatalf("collection backfill error: %s", st.LastError)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task_runs WHERE kind = 'collection'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("task_runs collection rows = %d, want 1", n)
	}
}

func waitQueueContains(t *testing.T, owner string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		for _, o := range nightly.Queue() {
			if o == owner {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue never contained %q: %v", owner, nightly.Queue())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
