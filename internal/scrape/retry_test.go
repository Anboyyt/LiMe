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

func newRetryTestScraper(t *testing.T, handler http.Handler) (*Scraper, *store.DB) {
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
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib','测试','/strm','movies',?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib",
		Type: store.TypeMovie, Name: "电影", TmdbID: "123",
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s := New(config.Config{
		DataDir:       dir,
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   srv.URL,
		TMDBImageBase: srv.URL,
	}, db, slog.Default())
	s.paceInterval = 0
	return s, db
}

func waitRetry(t *testing.T, s *Scraper) RetryStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := s.RetryFailedStatus()
		if !st.Running {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("retry did not finish")
	return RetryStatus{}
}

func TestFailedRetryClearsFailureOnSuccess(t *testing.T) {
	s, db := newRetryTestScraper(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/movie/123" {
			_, _ = w.Write([]byte(`{"id":123,"title":"电影","overview":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	if err := db.RecordScrapeFailure(context.Background(), "m1", store.FailureNotFound, "old"); err != nil {
		t.Fatal(err)
	}
	if !s.StartFailedRetry() {
		t.Fatal("retry did not start")
	}
	st := waitRetry(t, s)
	if st.Succeeded != 1 || st.Failed != 0 {
		t.Fatalf("status = %+v", st)
	}
	fails, err := db.ScrapeFailures(context.Background(), 10)
	if err != nil || len(fails) != 0 {
		t.Fatalf("failures = %+v, %v", fails, err)
	}
}

func TestFailedRetryKeepsAndExplainsNotFound(t *testing.T) {
	s, db := newRetryTestScraper(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	if err := db.RecordScrapeFailure(context.Background(), "m1", store.FailureNotFound, "old"); err != nil {
		t.Fatal(err)
	}
	if !s.StartFailedRetry() {
		t.Fatal("retry did not start")
	}
	st := waitRetry(t, s)
	if st.Succeeded != 0 || st.Failed != 1 {
		t.Fatalf("status = %+v", st)
	}
	fails, err := db.ScrapeFailures(context.Background(), 10)
	if err != nil || len(fails) != 1 {
		t.Fatalf("failures = %+v, %v", fails, err)
	}
	if !strings.Contains(fails[0].Detail, "123") || !strings.Contains(fails[0].Detail, "手动识别") {
		t.Fatalf("detail = %q", fails[0].Detail)
	}
}
