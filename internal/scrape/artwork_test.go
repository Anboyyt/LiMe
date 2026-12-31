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
	"lime/internal/nightly"
	"lime/internal/store"
)

func TestRefreshMissingArtworkFillsAndMarksNoSource(t *testing.T) {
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
	for _, id := range []string{"m1", "m2"} {
		if err := db.UpsertItem(context.Background(), &store.Item{
			ID: id, LibraryID: "lib", ParentID: "lib",
			Type: store.TypeMovie, Name: id, TmdbID: map[string]string{"m1": "123", "m2": "124"}[id],
		}); err != nil {
			t.Fatal(err)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/123/images":
			_, _ = w.Write([]byte(`{"backdrops":[{"file_path":"/b.jpg","width":3840,"height":2160}]}`))
		case r.URL.Path == "/movie/123":
			_, _ = w.Write([]byte(`{"poster_path":"/p.jpg"}`))
		case r.URL.Path == "/movie/124/images":
			_, _ = w.Write([]byte(`{"backdrops":[]}`))
		case r.URL.Path == "/movie/124":
			_, _ = w.Write([]byte(`{"poster_path":""}`))
		case strings.HasSuffix(r.URL.Path, ".jpg"):
			_, _ = w.Write([]byte("IMG"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := New(config.Config{
		DataDir:       dir,
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   srv.URL,
		TMDBImageBase: srv.URL,
	}, db, slog.Default())
	s.paceInterval = 0

	noSource, err := s.refreshMissingArtwork(context.Background(), store.MissingArtworkItem{
		ID: "m1", Type: store.TypeMovie, TmdbID: "123",
	})
	if err != nil || noSource {
		t.Fatalf("m1: noSource=%v err=%v", noSource, err)
	}
	it, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if it.ImagePath == "" || it.BackdropPath == "" {
		t.Fatalf("m1 art not filled: %+v", it)
	}

	noSource, err = s.refreshMissingArtwork(context.Background(), store.MissingArtworkItem{
		ID: "m2", Type: store.TypeMovie, TmdbID: "124",
	})
	if err != nil || !noSource {
		t.Fatalf("m2 should be no-source: noSource=%v err=%v", noSource, err)
	}
}

// 每日刮削结束时封面任务可能已经排队等锁：排队启动的缺图回填必须等锁释放后
// 真正执行，不能被 TryLock 静默跳过；立即启动仍保持原来的非阻塞语义。
func TestStartArtworkBackfillQueuedWaitsForGate(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := New(config.Config{
		DataDir:       dir,
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   "http://127.0.0.1:1",
		TMDBImageBase: "http://127.0.0.1:1",
	}, db, slog.Default())
	s.paceInterval = 0

	if !nightly.TryLock("covers") {
		t.Fatal("hold gate failed")
	}
	if s.StartArtworkBackfill() {
		t.Fatal("immediate start should fail while gate is held")
	}
	if !s.StartArtworkBackfillQueued() {
		t.Fatal("queued start should be accepted while gate is held")
	}
	if !s.ArtworkStatus().Running {
		t.Fatal("queued backfill should show running while waiting")
	}
	time.Sleep(30 * time.Millisecond)
	if !s.ArtworkStatus().Running {
		t.Fatal("queued backfill finished before gate was released")
	}
	nightly.Unlock("covers")

	deadline := time.Now().Add(3 * time.Second)
	for s.ArtworkStatus().Running {
		if time.Now().After(deadline) {
			t.Fatal("queued backfill did not finish after gate released")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := s.ArtworkStatus(); st.LastFinished == 0 || st.LastError != "" {
		t.Fatalf("queued backfill result: %+v", st)
	}
}
