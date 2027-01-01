package scrape

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/store"
)

type recordedRequest struct {
	path  string
	query map[string]string
}

type scrapeStub struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
	images   []string
	handlers map[string]string
}

func newScrapeStub(t *testing.T, handlers map[string]string) *scrapeStub {
	t.Helper()
	st := &scrapeStub{handlers: handlers}
	st.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		flat := make(map[string]string, len(q))
		for k, vs := range q {
			if len(vs) > 0 {
				flat[k] = vs[0]
			}
		}
		st.mu.Lock()
		st.requests = append(st.requests, recordedRequest{path: r.URL.Path, query: flat})
		if strings.HasSuffix(r.URL.Path, ".jpg") {
			st.images = append(st.images, r.URL.Path)
		}
		st.mu.Unlock()

		if strings.HasSuffix(r.URL.Path, ".jpg") {
			_, _ = io.WriteString(w, "IMG")
			return
		}
		if body, ok := st.handlers[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(st.srv.Close)
	return st
}

func (st *scrapeStub) detailRequest(path string) (recordedRequest, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, req := range st.requests {
		if req.path == path {
			return req, true
		}
	}
	return recordedRequest{}, false
}

func (st *scrapeStub) imagePaths() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]string, len(st.images))
	copy(out, st.images)
	return out
}

func newLibraryScrapeEnv(t *testing.T, st *scrapeStub) (*Scraper, *store.DB, string) {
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
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib','动画','/strm','movies',?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	s := New(config.Config{
		DataDir:       dir,
		TMDBAPIKeys:   []string{"test-key"},
		TMDBLanguage:  "zh-CN",
		TMDBBaseURL:   st.srv.URL,
		TMDBImageBase: st.srv.URL,
	}, db, log)
	s.paceInterval = 0
	s.backdropSize = "w780"
	return s, db, dir
}

// 单库选了「原语言海报 + 日文元数据」：详情按日文请求且要拿全部语言的海报，
// 最终下载日本原版海报，而不是按元数据语言拿到的中文海报。
func TestScrapeMovieUsesLibraryMetadataLanguageAndOriginalPoster(t *testing.T) {
	st := newScrapeStub(t, map[string]string{
		"/movie/101": `{"id":101,"title":"日本語タイトル","overview":"日本語の概要","poster_path":"/fallback.jpg",
			"original_language":"ja","backdrop_path":"",
			"images":{"posters":[
				{"file_path":"/zh.jpg","iso_639_1":"zh","vote_average":9,"width":500},
				{"file_path":"/ja.jpg","iso_639_1":"ja","vote_average":5,"width":500}
			]}}`,
	})
	s, db, _ := newLibraryScrapeEnv(t, st)
	ctx := context.Background()
	if err := db.SetLibrarySettings(ctx, "lib", map[string]string{
		store.LibSettingMetadataLanguage: "ja-JP",
		store.LibSettingPosterLanguage:   "original",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(ctx, &store.Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "原名", TmdbID: "101",
	}); err != nil {
		t.Fatal(err)
	}
	it, err := db.GetItem(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.scrapeMovie(ctx, it); err != nil {
		t.Fatalf("scrapeMovie: %v", err)
	}

	req, ok := st.detailRequest("/movie/101")
	if !ok {
		t.Fatal("missing movie detail request")
	}
	if req.query["language"] != "ja-JP" {
		t.Fatalf("language = %q, want ja-JP", req.query["language"])
	}
	if _, has := req.query["include_image_language"]; has {
		t.Fatalf("original poster pref must request all images, got %v", req.query)
	}
	if got := st.imagePaths(); len(got) == 0 || !strings.HasSuffix(got[0], "/ja.jpg") {
		t.Fatalf("downloaded images = %v, want ja poster first", got)
	}
	got, err := db.GetItem(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Overview != "日本語の概要" {
		t.Fatalf("overview = %q", got.Overview)
	}
}

// 单库指定语言优先级 ja,zh：只请求这些语言 + 英文 + 无字，并按 ja 优先选图。
func TestScrapeMovieUsesLibraryPosterLanguageCodes(t *testing.T) {
	st := newScrapeStub(t, map[string]string{
		"/movie/102": `{"id":102,"title":"片子","overview":"简介","poster_path":"/fallback.jpg",
			"original_language":"fr","backdrop_path":"",
			"images":{"posters":[
				{"file_path":"/zh.jpg","iso_639_1":"zh","vote_average":9,"width":500},
				{"file_path":"/ja.jpg","iso_639_1":"ja","vote_average":5,"width":500}
			]}}`,
	})
	s, db, _ := newLibraryScrapeEnv(t, st)
	ctx := context.Background()
	if err := db.SetLibrarySettings(ctx, "lib", map[string]string{
		store.LibSettingPosterLanguage: "ja,zh",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(ctx, &store.Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "片子", TmdbID: "102",
	}); err != nil {
		t.Fatal(err)
	}
	it, _ := db.GetItem(ctx, "m1")
	if err := s.scrapeMovie(ctx, it); err != nil {
		t.Fatalf("scrapeMovie: %v", err)
	}
	req, ok := st.detailRequest("/movie/102")
	if !ok {
		t.Fatal("missing movie detail request")
	}
	if req.query["language"] != "zh-CN" {
		t.Fatalf("language = %q, want default zh-CN", req.query["language"])
	}
	if got := req.query["include_image_language"]; got != "ja,zh,en,null" {
		t.Fatalf("include_image_language = %q", got)
	}
	if got := st.imagePaths(); len(got) == 0 || !strings.HasSuffix(got[0], "/ja.jpg") {
		t.Fatalf("downloaded images = %v, want ja poster first", got)
	}
}

// 单库关闭自动刮削：新入库插队只刮其它库的条目。
func TestScrapeItemsAutoSkipsDisabledLibrary(t *testing.T) {
	st := newScrapeStub(t, map[string]string{
		"/movie/1": `{"id":1,"title":"自动刮","overview":"自动库简介","poster_path":"","backdrop_path":""}`,
		"/movie/2": `{"id":2,"title":"手动刮","overview":"手动库简介","poster_path":"","backdrop_path":""}`,
	})
	s, db, _ := newLibraryScrapeEnv(t, st)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO libraries (id,name,path,kind,created_at) VALUES ('lib2','手动','/strm2','movies',?)`,
		time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLibrarySettings(ctx, "lib2", map[string]string{store.LibSettingAutoScrape: "off"}); err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "自动库影片", TmdbID: "1"},
		{ID: "m2", LibraryID: "lib2", ParentID: "lib2", Type: store.TypeMovie, Name: "手动库影片", TmdbID: "2"},
	} {
		if err := db.UpsertItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.ScrapeItemsAuto([]string{"m1", "m2"})
	if err != nil {
		t.Fatalf("ScrapeItemsAuto: %v", err)
	}
	if n != 1 {
		t.Fatalf("scraped = %d, want 1", n)
	}
	if _, ok := st.detailRequest("/movie/2"); ok {
		t.Fatal("disabled library item should not be auto scraped")
	}
	on, _ := db.GetItem(ctx, "m1")
	off, _ := db.GetItem(ctx, "m2")
	if on.Overview != "自动库简介" {
		t.Fatalf("enabled item overview = %q", on.Overview)
	}
	if off.Overview != "" {
		t.Fatalf("disabled item overview = %q, want empty", off.Overview)
	}

	// 手动识别/失败重试走 ScrapeItems，不受单库开关限制。
	if _, err := s.ScrapeItems([]string{"m2"}); err != nil {
		t.Fatalf("ScrapeItems manual: %v", err)
	}
	off, _ = db.GetItem(ctx, "m2")
	if off.Overview != "手动库简介" {
		t.Fatalf("manual scrape overview = %q", off.Overview)
	}
}

// 「补全本库缺失信息」只处理缺字段/缺图的条目，完整条目不重新请求 TMDB。
func TestScrapeLibraryMissingOnlyTouchesGaps(t *testing.T) {
	st := newScrapeStub(t, map[string]string{
		"/movie/1": `{"id":1,"title":"补全影片","overview":"新简介","poster_path":"","backdrop_path":""}`,
		"/movie/2": `{"id":2,"title":"完整影片","overview":"不该被请求","poster_path":"","backdrop_path":""}`,
	})
	s, db, _ := newLibraryScrapeEnv(t, st)
	ctx := context.Background()
	for _, it := range []*store.Item{
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "缺简介", TmdbID: "1"},
		{ID: "m2", LibraryID: "lib", ParentID: "lib", Type: store.TypeMovie, Name: "完整", TmdbID: "2"},
	} {
		if err := db.UpsertItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE items SET overview='已有简介', image_path='images/m2-primary.jpg',
	   backdrop_path='images/m2b.jpg', genres='["剧情"]', community_rating=8, production_year=2020
	 WHERE id='m2'`); err != nil {
		t.Fatal(err)
	}
	n, err := s.ScrapeLibraryMissing("lib")
	if err != nil {
		t.Fatalf("ScrapeLibraryMissing: %v", err)
	}
	if n != 1 {
		t.Fatalf("scraped = %d, want 1", n)
	}
	if _, ok := st.detailRequest("/movie/2"); ok {
		t.Fatal("complete item should not be requested")
	}
	if _, ok := st.detailRequest("/movie/1"); !ok {
		t.Fatal("gap item should be requested")
	}
	got, _ := db.GetItem(ctx, "m1")
	if got.Overview != "新简介" {
		t.Fatalf("m1 overview = %q", got.Overview)
	}
	kept, _ := db.GetItem(ctx, "m2")
	if kept.Overview != "已有简介" {
		t.Fatalf("complete item changed: %q", kept.Overview)
	}
}
