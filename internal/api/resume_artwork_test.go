package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/store"
)

// 单集自己没有图（还没刮到/刮削失败）时，继续观看的横版卡片要继承剧集
// 背景图，并补上 Jellyfin 的 ParentBackdrop 字段；图片端点也要能回退。
func TestResumeEpisodeFallsBackToSeriesArtwork(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary("剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	series := &store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧",
		ImagePath: "images/series-poster.jpg", BackdropPath: "images/series-bd.jpg",
	}
	if err := env.db.UpsertItem(series); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(&store.Item{
		ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason,
		Name: "第 1 季", SortName: "Season 01", SeriesID: "s1", IndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(&store.Item{
		ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
		Name: "第 1 集", SortName: "0001", SeriesID: "s1", SeasonID: "se1",
		IndexNumber: 1, ParentIndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaystate(user.ID, "e1", 100, false); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "series-poster.jpg"), []byte("POSTER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "series-bd.jpg"), []byte("BACKDROP"), 0o644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/Users/"+user.ID+"/Items/Resume?Limit=5", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("resume status = %d body=%s", rr.Code, rr.Body.String())
	}
	var out struct {
		Items []struct {
			Id                      string
			ImageTags               map[string]string
			PrimaryImageTag         string
			PrimaryImageAspectRatio float64
			BackdropImageTags       []string
			ParentBackdropItemId    string
			ParentBackdropImageTags []string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(out.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(out.Items))
	}
	it := out.Items[0]
	if it.ImageTags["Primary"] == "" || it.PrimaryImageTag == "" {
		t.Fatalf("episode primary not inherited: %+v", it)
	}
	if len(it.BackdropImageTags) != 1 {
		t.Fatalf("episode backdrop not inherited: %+v", it)
	}
	if it.ParentBackdropItemId != "s1" || len(it.ParentBackdropImageTags) != 1 {
		t.Fatalf("parent backdrop fields = %q %v", it.ParentBackdropItemId, it.ParentBackdropImageTags)
	}

	for imageType, want := range map[string]string{"Backdrop": "BACKDROP", "Primary": "POSTER"} {
		req := httptest.NewRequest(http.MethodGet, "/Items/e1/Images/"+imageType, nil)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.String() != want {
			t.Fatalf("%s image = %d %q, want 200 %q", imageType, rr.Code, rr.Body.String(), want)
		}
	}
}

// 单集有自己的竖版封面但缺背景图时，背景图端点也要回退到剧集背景图。
func TestEpisodeBackdropFallsBackToSeries(t *testing.T) {
	env := newTestEnv(t)
	lib, err := env.db.UpsertLibrary("剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(&store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧", BackdropPath: "images/bd.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(&store.Item{
		ID: "e1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeEpisode,
		Name: "第 1 集", SortName: "0001", SeriesID: "s1", ImagePath: "images/own.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "bd.jpg"), []byte("BD"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/Items/e1/Images/Backdrop", nil)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "BD" {
		t.Fatalf("backdrop = %d %q, want 200 BD", rr.Code, rr.Body.String())
	}
}

// 单集批量写元数据不更新 updated_at；DateModified 要取 scraped_at 较大值，
// 否则客户端缓存看不到刮削后补上的图片字段。
func TestItemModifiedAtUsesScrapedAt(t *testing.T) {
	updated := time.Unix(100, 0)
	scraped := int64(200)
	it := &store.Item{UpdatedAt: updated, ScrapedAt: scraped}
	if got, want := itemModifiedAt(it), time.Unix(scraped, 0).UTC().Format(time.RFC3339Nano); got != want {
		t.Fatalf("modified = %q, want %q", got, want)
	}
	it = &store.Item{UpdatedAt: time.Unix(300, 0), ScrapedAt: scraped}
	if got, want := itemModifiedAt(it), time.Unix(300, 0).UTC().Format(time.RFC3339Nano); got != want {
		t.Fatalf("modified = %q, want %q", got, want)
	}
}
