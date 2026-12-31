package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lime/internal/scrape"
	"lime/internal/store"
)

func coverRequest(t *testing.T, env *testEnv, tok, method, path string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	if tok != "" {
		req.Header.Set("X-Emby-Token", tok)
	}
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	return rr
}

func seedCoverLibrary(t *testing.T, env *testEnv) {
	t.Helper()
	lib, err := env.db.UpsertLibrary(context.Background(), "影视", "/strm", "mixed")
	if err != nil {
		t.Fatal(err)
	}
	const tmdbPosterA = "images/0123456789abcdef01234567.jpg"
	const tmdbBackA = "images/111111111111111111111111.jpg"
	for _, it := range []*store.Item{
		{ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "电影", SortName: "电影", TmdbID: "123",
			ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "剧", SortName: "剧", TmdbID: "456",
			ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", TmdbID: "456",
			ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 1 集", SeriesID: "s1", SeasonID: "se1", TmdbID: "456",
			ImagePath: tmdbPosterA, BackdropPath: tmdbBackA},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 2 集", SeriesID: "s1", SeasonID: "se1", TmdbID: "456",
			ImagePath: "images/333333333333333333333333.jpg", BackdropPath: tmdbBackA},
	} {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}
}

// 上传电影/剧集封面：置锁、级联剧集的季/单集继承图、换图后 ImageTag 变化；删除清锁并级联。
func TestUploadItemImageLocksAndCascades(t *testing.T) {
	env, tok := newUploadAdminEnv(t)
	seedCoverLibrary(t, env)
	png1 := pngBytes(t)

	if rr := uploadImage(t, env, tok, "/emby/Items/s1/Images/Primary", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("series poster upload = %d %s", rr.Code, rr.Body.String())
	}
	s1, _ := env.db.GetItem(context.Background(), "s1")
	if !s1.PosterLocked || !strings.HasPrefix(s1.ImagePath, "images/s1-primary-") {
		t.Fatalf("series poster not locked/custom: %+v", s1)
	}
	tag1 := imageTag(s1.ImagePath)
	for _, id := range []string{"se1", "e1"} {
		it, _ := env.db.GetItem(context.Background(), id)
		if it.ImagePath != s1.ImagePath {
			t.Fatalf("%s image_path = %q, want %q", id, it.ImagePath, s1.ImagePath)
		}
	}
	e2, _ := env.db.GetItem(context.Background(), "e2")
	if e2.ImagePath != "images/333333333333333333333333.jpg" {
		t.Fatalf("episode own still changed: %q", e2.ImagePath)
	}

	// 同一秒连续上传两张：路径不同、tag 不同，不会互相覆盖。
	if rr := uploadImage(t, env, tok, "/emby/Items/s1/Images/Primary", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("second upload = %d", rr.Code)
	}
	s1, _ = env.db.GetItem(context.Background(), "s1")
	if imageTag(s1.ImagePath) == tag1 {
		t.Fatalf("image tag did not change after re-upload: %s", tag1)
	}
	if it, _ := env.db.GetItem(context.Background(), "e1"); it.ImagePath != s1.ImagePath {
		t.Fatalf("episode not re-cascaded: %q vs %q", it.ImagePath, s1.ImagePath)
	}

	// 背景图上传同样置锁并级联。
	if rr := uploadImage(t, env, tok, "/emby/Items/s1/Images/Backdrop", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("series backdrop upload = %d %s", rr.Code, rr.Body.String())
	}
	s1, _ = env.db.GetItem(context.Background(), "s1")
	if !s1.BackdropLocked || !strings.HasPrefix(s1.BackdropPath, "images/s1-backdrop-") {
		t.Fatalf("series backdrop not locked: %+v", s1)
	}
	for _, id := range []string{"se1", "e1", "e2"} {
		it, _ := env.db.GetItem(context.Background(), id)
		if it.BackdropPath != s1.BackdropPath {
			t.Fatalf("%s backdrop = %q, want %q", id, it.BackdropPath, s1.BackdropPath)
		}
	}

	// 电影上传同样加锁。
	if rr := uploadImage(t, env, tok, "/emby/Items/m1/Images/Primary", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("movie poster upload = %d", rr.Code)
	}
	m1, _ := env.db.GetItem(context.Background(), "m1")
	if !m1.PosterLocked || !strings.HasPrefix(m1.ImagePath, "images/m1-primary-") {
		t.Fatalf("movie poster not locked: %+v", m1)
	}

	// 详情接口的 ImageTags 跟着新路径走（客户端据此刷新缓存）。
	detail := coverRequest(t, env, tok, http.MethodGet, "/Items/s1", nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail = %d", detail.Code)
	}
	var dto struct {
		ImageTags map[string]string
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.ImageTags["Primary"] != imageTag(s1.ImagePath) {
		t.Fatalf("detail ImageTags.Primary = %q, want %q", dto.ImageTags["Primary"], imageTag(s1.ImagePath))
	}

	// DELETE：清锁并级联清空子项。
	if rr := coverRequest(t, env, tok, http.MethodDelete, "/Items/s1/Images/Primary", nil); rr.Code != http.StatusNoContent {
		t.Fatalf("delete poster = %d %s", rr.Code, rr.Body.String())
	}
	s1, _ = env.db.GetItem(context.Background(), "s1")
	if s1.ImagePath != "" || s1.PosterLocked {
		t.Fatalf("series poster after delete = %q locked=%v", s1.ImagePath, s1.PosterLocked)
	}
	for _, id := range []string{"se1", "e1"} {
		it, _ := env.db.GetItem(context.Background(), id)
		if it.ImagePath != "" {
			t.Fatalf("%s image_path not cleared: %q", id, it.ImagePath)
		}
	}

	// 非管理员不能上传。
	hash, _ := store.HashPassword("pw")
	u, err := env.db.CreateUser(context.Background(), "plain-user", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	utok, _ := env.db.CreateToken(context.Background(), u.ID, "plain-dev")
	if rr := uploadImage(t, env, utok, "/Items/m1/Images/Primary", png1); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin upload = %d, want 403", rr.Code)
	}
}

func newCoverScraperEnv(t *testing.T, srv *httptest.Server) (*testEnv, string) {
	t.Helper()
	env, tok := newUploadAdminEnv(t)
	cfg := env.cfg
	cfg.TMDBAPIKeys = []string{"test-key"}
	cfg.TMDBLanguage = "zh-CN"
	cfg.TMDBBaseURL = srv.URL
	cfg.TMDBImageBase = srv.URL
	env.api.scraper = scrape.New(cfg, env.db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return env, tok
}

func TestWebCoverStateListAndReset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/movie/123":
			_, _ = w.Write([]byte(`{"id":123,"title":"电影","poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`))
		case r.URL.Path == "/tv/456":
			_, _ = w.Write([]byte(`{"id":456,"name":"剧","poster_path":"/tp.jpg","backdrop_path":"/tb.jpg"}`))
		case strings.HasSuffix(r.URL.Path, ".jpg"):
			_, _ = w.Write([]byte("IMG"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	env, tok := newCoverScraperEnv(t, srv)
	seedCoverLibrary(t, env)
	for _, spec := range []struct{ id, kind, rel string }{
		{"m1", "primary", "images/m1-primary-1.png"},
		{"s1", "primary", "images/s1-primary-1.png"},
	} {
		if _, err := env.db.ReplaceArtwork(context.Background(), spec.id, spec.kind, spec.rel, true); err != nil {
			t.Fatal(err)
		}
	}

	// 状态接口
	rr := coverRequest(t, env, tok, http.MethodGet, "/web/api/covers/m1", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("state = %d %s", rr.Code, rr.Body.String())
	}
	var st coverState
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.PosterLocked || st.PosterSource != "custom" || !st.CanManage || !st.CanReset || st.PosterUrl == "" {
		t.Fatalf("movie cover state = %+v", st)
	}
	if st.BackdropLocked || st.BackdropSource != "tmdb" || st.BackdropUrl == "" {
		t.Fatalf("movie backdrop state = %+v", st)
	}

	// 已自定义列表
	rr = coverRequest(t, env, tok, http.MethodGet, "/web/api/covers", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
	var list struct {
		Items []coverListItem
		Total int
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 2 {
		t.Fatalf("custom list total = %d (%+v)", list.Total, list.Items)
	}

	// 恢复默认：解锁并回到 TMDB 图。
	rr = coverRequest(t, env, tok, http.MethodPost, "/web/api/covers/m1/reset?kind=poster", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("reset = %d %s", rr.Code, rr.Body.String())
	}
	var after coverState
	if err := json.Unmarshal(rr.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.PosterLocked || after.PosterSource != "tmdb" || after.PosterUrl == st.PosterUrl {
		t.Fatalf("state after reset = %+v (old url %q)", after, st.PosterUrl)
	}
	m1, _ := env.db.GetItem(context.Background(), "m1")
	if m1.PosterLocked || !store.TMDBImagePath(m1.ImagePath) {
		t.Fatalf("m1 after reset = %q locked=%v", m1.ImagePath, m1.PosterLocked)
	}

	// 剧集恢复默认：季/单集的继承图同步。
	rr = coverRequest(t, env, tok, http.MethodPost, "/web/api/covers/s1/reset?kind=poster", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("series reset = %d %s", rr.Code, rr.Body.String())
	}
	s1, _ := env.db.GetItem(context.Background(), "s1")
	se1, _ := env.db.GetItem(context.Background(), "se1")
	if s1.PosterLocked || s1.ImagePath == "images/s1-primary-1.png" || se1.ImagePath != s1.ImagePath {
		t.Fatalf("series reset: s1=%q locked=%v se1=%q", s1.ImagePath, s1.PosterLocked, se1.ImagePath)
	}

	// 季不支持恢复默认；不带管理员 token 403。
	if rr := coverRequest(t, env, tok, http.MethodPost, "/web/api/covers/se1/reset?kind=poster", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("season reset = %d, want 400", rr.Code)
	}
	if rr := coverRequest(t, env, "", http.MethodPost, "/web/api/covers/m1/reset?kind=poster", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous reset = %d, want 401", rr.Code)
	}
}

func TestWebCoverResetWithoutScraper(t *testing.T) {
	env, tok := newUploadAdminEnv(t)
	seedCoverLibrary(t, env)
	// 没配 TMDB Key：仍可上传自定义封面，但「恢复默认」不可用。
	rr := coverRequest(t, env, tok, http.MethodGet, "/web/api/covers/m1", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("state = %d %s", rr.Code, rr.Body.String())
	}
	var st coverState
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.CanManage || st.CanReset {
		t.Fatalf("state without scraper = %+v", st)
	}
	if rr := coverRequest(t, env, tok, http.MethodPost, "/web/api/covers/m1/reset?kind=poster", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("reset without scraper = %d, want 400", rr.Code)
	}

	// 没有 TMDB ID 的电影：可上传，但恢复默认返回 400 而不是 502。
	lib, err := env.db.UpsertLibrary(context.Background(), "无 ID 库", "/strm2", "movie")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "无 ID 电影", SortName: "无 ID 电影",
	}); err != nil {
		t.Fatal(err)
	}
	rr = coverRequest(t, env, tok, http.MethodGet, "/web/api/covers/m2", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("state m2 = %d %s", rr.Code, rr.Body.String())
	}
	st = coverState{}
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.CanManage || st.CanReset || st.TmdbId != "" {
		t.Fatalf("movie without tmdb = %+v", st)
	}
	if rr := coverRequest(t, env, tok, http.MethodPost, "/web/api/covers/m2/reset?kind=poster", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("reset without tmdb = %d, want 400", rr.Code)
	}
}

// 季/单集上传图片保持原逻辑（不置锁），避免影响客户端写回单集剧照。
func TestUploadChildImageKeepsUnlocked(t *testing.T) {
	env, tok := newUploadAdminEnv(t)
	seedCoverLibrary(t, env)
	png1 := pngBytes(t)
	if rr := uploadImage(t, env, tok, "/emby/Items/e1/Images/Primary", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("episode still upload = %d %s", rr.Code, rr.Body.String())
	}
	e1, _ := env.db.GetItem(context.Background(), "e1")
	if e1.PosterLocked || !strings.HasPrefix(e1.ImagePath, "images/e1-primary-") {
		t.Fatalf("episode still = %+v", e1)
	}
	still := e1.ImagePath
	if rr := uploadImage(t, env, tok, "/emby/Items/se1/Images/Backdrop", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("season backdrop upload = %d %s", rr.Code, rr.Body.String())
	}
	se1, _ := env.db.GetItem(context.Background(), "se1")
	if se1.BackdropLocked || !strings.HasPrefix(se1.BackdropPath, "images/se1-backdrop-") {
		t.Fatalf("season backdrop = %+v", se1)
	}
	// 剧集换封面时，单集自己的剧照不被级联覆盖。
	if rr := uploadImage(t, env, tok, "/emby/Items/s1/Images/Primary", png1); rr.Code != http.StatusNoContent {
		t.Fatalf("series poster upload = %d", rr.Code)
	}
	e1, _ = env.db.GetItem(context.Background(), "e1")
	if e1.ImagePath != still || e1.PosterLocked {
		t.Fatalf("episode still changed by series cascade: %+v (want %q)", e1, still)
	}
}
