package scrape

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/store"
	"lime/internal/tmdb"
)

func TestCollectionBackfillLinksAndFetchesDetails(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib','测试','/strm','movies',?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	movies := []*store.Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "第一部", TmdbID: "55"},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "独立电影", TmdbID: "56"},
		{ID: "m3", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "另一部", TmdbID: "57"},
	}
	for _, m := range movies {
		if err := db.UpsertItem(m); err != nil {
			t.Fatal(err)
		}
	}
	// 剧集不参与合集回填。
	if err := db.UpsertItem(&store.Item{
		ID: "s1", LibraryID: "lib", ParentID: "lib", Type: store.TypeSeries, Name: "剧集", TmdbID: "99",
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/movie/55":
			_, _ = w.Write([]byte(`{"id":55,"belongs_to_collection":{"id":10,"name":"系列一","poster_path":"/p10.jpg","backdrop_path":"/b10.jpg"}}`))
		case "/movie/56":
			_, _ = w.Write([]byte(`{"id":56,"belongs_to_collection":null}`))
		case "/movie/57":
			_, _ = w.Write([]byte(`{"id":57,"belongs_to_collection":{"id":20,"name":"系列二","poster_path":"/p20.jpg","backdrop_path":null}}`))
		case "/collection/10":
			_, _ = w.Write([]byte(`{"id":10,"name":"系列一","overview":"系列一简介","poster_path":"/cp10.jpg","backdrop_path":"/cb10.jpg","parts":[]}`))
		case "/collection/20":
			_, _ = w.Write([]byte(`{"id":20,"name":"系列二","overview":"","poster_path":"/cp20.jpg","backdrop_path":"","parts":[]}`))
		case "/w780/cp10.jpg", "/w780/cp20.jpg":
			_, _ = w.Write([]byte("POSTER"))
		case "/original/cb10.jpg":
			_, _ = w.Write([]byte("BACKDROP"))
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
	s.workers = 2

	waitDone := func() BackfillStatus {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			st := s.CollectionStatus()
			if !st.Running {
				return st
			}
			if time.Now().After(deadline) {
				t.Fatal("collection backfill timeout")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	if !s.StartCollectionBackfill() {
		t.Fatal("StartCollectionBackfill returned false")
	}
	st := waitDone()
	if st.LastError != "" {
		t.Fatalf("backfill error: %s", st.LastError)
	}
	if st.Processed != 5 || st.Total != 5 {
		t.Fatalf("progress = %d/%d, want 5/5 (3 movies + 2 collections)", st.Processed, st.Total)
	}

	// m1 → 系列一，m2 独立影片无映射，m3 → 系列二；都标记为已检查。
	byItem, err := db.CollectionsForItems([]string{"m1", "m2", "m3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byItem["m1"]) != 1 || byItem["m1"][0].TmdbID != "10" {
		t.Fatalf("m1 collections = %+v", byItem["m1"])
	}
	if len(byItem["m2"]) != 0 {
		t.Fatalf("m2 should have no collection, got %+v", byItem["m2"])
	}
	if len(byItem["m3"]) != 1 || byItem["m3"][0].TmdbID != "20" {
		t.Fatalf("m3 collections = %+v", byItem["m3"])
	}
	if n, err := db.CountMoviesMissingCollectionCheck(); err != nil || n != 0 {
		t.Fatalf("missing checks = %d, err = %v", n, err)
	}

	// 合集详情：系列一有简介、海报、背景图；系列二没有简介/背景图也标记为已同步。
	c10 := byItem["m1"][0]
	if c10.Name != "系列一" || c10.Overview != "系列一简介" || !c10.MetadataChecked {
		t.Fatalf("collection 10 = %+v", c10)
	}
	if c10.PosterPath == "" || c10.BackdropPath == "" {
		t.Fatalf("collection 10 images missing: %+v", c10)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(c10.PosterPath))); err != nil {
		t.Fatalf("poster file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(c10.BackdropPath))); err != nil {
		t.Fatalf("backdrop file missing: %v", err)
	}
	c20 := byItem["m3"][0]
	if !c20.MetadataChecked || c20.PosterPath == "" || c20.BackdropPath != "" {
		t.Fatalf("collection 20 = %+v", c20)
	}

	// 再跑一次：没有待处理的电影和合集，进度归零且不报错。
	if !s.StartCollectionBackfill() {
		t.Fatal("second StartCollectionBackfill returned false")
	}
	st = waitDone()
	if st.LastError != "" || st.Processed != 0 || st.Total != 0 {
		t.Fatalf("second run status = %+v", st)
	}

	// 电影改了合集归属：重新检查时旧映射被替换，不会同时挂在两个合集下。
	if err := db.ClearItemCollectionCheck("m1"); err != nil {
		t.Fatal(err)
	}
	if err := s.applyMovieCollection("m1", &tmdb.CollectionRef{ID: 20, Name: "系列二"}); err != nil {
		t.Fatal(err)
	}
	byItem, err = db.CollectionsForItems([]string{"m1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byItem["m1"]) != 1 || byItem["m1"][0].TmdbID != "20" {
		t.Fatalf("m1 after relink = %+v", byItem["m1"])
	}
	// 独立影片：清掉旧映射。
	if err := s.applyMovieCollection("m1", nil); err != nil {
		t.Fatal(err)
	}
	if byItem, _ := db.CollectionsForItems([]string{"m1"}); len(byItem["m1"]) != 0 {
		t.Fatalf("m1 after unlink = %+v", byItem["m1"])
	}
}
