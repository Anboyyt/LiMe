package api

import (
	"context"
	"encoding/json"
	"math"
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
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	series := &store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧",
		ImagePath: "images/series-poster.jpg", BackdropPath: "images/series-bd.jpg",
	}
	if err := env.db.UpsertItem(context.Background(), series); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason,
		Name: "第 1 季", SortName: "Season 01", SeriesID: "s1", IndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
		Name: "第 1 集", SortName: "0001", SeriesID: "s1", SeasonID: "se1",
		IndexNumber: 1, ParentIndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaystate(context.Background(), user.ID, "e1", 100, false); err != nil {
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
			Id                       string
			ImageTags                map[string]string
			PrimaryImageTag          string
			PrimaryImageAspectRatio  float64
			BackdropImageTags        []string
			ParentBackdropItemId     string
			ParentBackdropImageTags  []string
			ThumbImageTag            string
			ThumbImageItemId         string
			SeriesPrimaryImageTag    string
			SeriesPrimaryImageItemId string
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
		t.Fatalf("episode primary missing: %+v", it)
	}
	if len(it.BackdropImageTags) != 1 {
		t.Fatalf("episode backdrop not inherited: %+v", it)
	}
	if it.ParentBackdropItemId != "s1" || len(it.ParentBackdropImageTags) != 1 {
		t.Fatalf("parent backdrop fields = %q %v", it.ParentBackdropItemId, it.ParentBackdropImageTags)
	}
	// 继承模式下单集的 Primary 应该是剧集背景图（16:9），不是竖版剧集海报；
	// Sen 的继续观看横版卡片取 Primary，拿到竖海报就会显示成竖图。
	if it.ImageTags["Primary"] != it.BackdropImageTags[0] {
		t.Fatalf("episode primary = %q, want series backdrop tag %q", it.ImageTags["Primary"], it.BackdropImageTags[0])
	}
	if it.SeriesPrimaryImageTag == "" || it.SeriesPrimaryImageTag == it.ImageTags["Primary"] {
		t.Fatalf("series poster tag = %q, should be exposed separately", it.SeriesPrimaryImageTag)
	}
	if math.Abs(it.PrimaryImageAspectRatio-16.0/9.0) > 1e-6 {
		t.Fatalf("episode primary aspect = %v, want 16:9", it.PrimaryImageAspectRatio)
	}
	if it.ImageTags["Thumb"] == "" || it.ImageTags["Thumb"] != it.ImageTags["Primary"] ||
		it.ThumbImageTag != it.ImageTags["Primary"] || it.ThumbImageItemId == "" {
		t.Fatalf("episode thumb fields = %+v", it)
	}

	for imageType, want := range map[string]string{"Backdrop": "BACKDROP", "Primary": "BACKDROP", "Thumb": "BACKDROP"} {
		req := httptest.NewRequest(http.MethodGet, "/Items/e1/Images/"+imageType, nil)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.String() != want {
			t.Fatalf("%s image = %d %q, want 200 %q", imageType, rr.Code, rr.Body.String(), want)
		}
	}
	// 剧集自己的海报端点不受影响，剧集卡片仍拿竖版海报。
	req = httptest.NewRequest(http.MethodGet, "/Items/s1/Images/Primary", nil)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "POSTER" {
		t.Fatalf("series primary = %d %q, want 200 POSTER", rr.Code, rr.Body.String())
	}
}

// 单集有自己的竖版封面但缺背景图时，背景图端点也要回退到剧集背景图。
func TestEpisodeBackdropFallsBackToSeries(t *testing.T) {
	env := newTestEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧", BackdropPath: "images/bd.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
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

// 探测成功只写 media_sources/media_streams，DateModified 要取 probed_at，
// 否则客户端缓存一直显示扫描时按文件名解析的基础轨道。
func TestItemModifiedAtUsesProbedAt(t *testing.T) {
	it := &store.Item{UpdatedAt: time.Unix(300, 0), ScrapedAt: 200, ProbedAt: 400}
	if got, want := itemModifiedAt(it), time.Unix(400, 0).UTC().Format(time.RFC3339Nano); got != want {
		t.Fatalf("modified = %q, want %q", got, want)
	}
	// 探测时间早于其它修改时间时不能把 DateModified 往回拨。
	it = &store.Item{UpdatedAt: time.Unix(500, 0), ScrapedAt: 200, ProbedAt: 400}
	if got, want := itemModifiedAt(it), time.Unix(500, 0).UTC().Format(time.RFC3339Nano); got != want {
		t.Fatalf("modified = %q, want %q", got, want)
	}
}

// 单集有自己的 16:9 剧照（单集封面=剧照模式）时，Primary/Thumb 都用剧照，
// 宽高比按 16:9 报，不能再写死 2:3。
func TestEpisodeOwnStillUsesLandscapePrimary(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧",
		ImagePath: "images/series-poster.jpg", BackdropPath: "images/series-bd.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason,
		Name: "第 1 季", SortName: "Season 01", SeriesID: "s1", IndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
		Name: "第 1 集", SortName: "0001", SeriesID: "s1", SeasonID: "se1",
		IndexNumber: 1, ParentIndexNumber: 1, ImagePath: "images/ep-still.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaystate(context.Background(), user.ID, "e1", 100, false); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"series-poster.jpg": "POSTER", "series-bd.jpg": "BACKDROP", "ep-still.jpg": "STILL"} {
		if err := os.WriteFile(filepath.Join(imgDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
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
			ThumbImageTag           string
			ThumbImageItemId        string
			SeriesPrimaryImageTag   string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(out.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(out.Items))
	}
	it := out.Items[0]
	if it.ImageTags["Primary"] == "" || it.ImageTags["Primary"] == it.SeriesPrimaryImageTag {
		t.Fatalf("episode primary = %q, want own still tag (series poster = %q)", it.ImageTags["Primary"], it.SeriesPrimaryImageTag)
	}
	if math.Abs(it.PrimaryImageAspectRatio-16.0/9.0) > 1e-6 {
		t.Fatalf("episode primary aspect = %v, want 16:9", it.PrimaryImageAspectRatio)
	}
	if it.ThumbImageTag != it.ImageTags["Primary"] || it.ImageTags["Thumb"] != it.ImageTags["Primary"] || it.ThumbImageItemId != "e1" {
		t.Fatalf("episode thumb fields = %+v", it)
	}
	for imageType, want := range map[string]string{"Primary": "STILL", "Thumb": "STILL", "Backdrop": "BACKDROP"} {
		req := httptest.NewRequest(http.MethodGet, "/Items/e1/Images/"+imageType, nil)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.String() != want {
			t.Fatalf("%s image = %d %q, want 200 %q", imageType, rr.Code, rr.Body.String(), want)
		}
	}
}

// 剧集连背景图都没有时，单集才退回剧集竖版海报（2:3），并且不暴露 Thumb。
func TestEpisodeWithoutBackdropFallsBackToSeriesPoster(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧", ImagePath: "images/poster.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "e1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeEpisode,
		Name: "第 1 集", SortName: "0001", SeriesID: "s1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaystate(context.Background(), user.ID, "e1", 100, false); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "poster.jpg"), []byte("POSTER"), 0o644); err != nil {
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
			ImageTags               map[string]string
			PrimaryImageAspectRatio float64
			ThumbImageTag           string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(out.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(out.Items))
	}
	it := out.Items[0]
	if it.ImageTags["Primary"] == "" {
		t.Fatalf("episode primary missing: %+v", it)
	}
	if math.Abs(it.PrimaryImageAspectRatio-2.0/3.0) > 1e-6 {
		t.Fatalf("aspect = %v, want 2:3 fallback", it.PrimaryImageAspectRatio)
	}
	if it.ImageTags["Thumb"] != "" || it.ThumbImageTag != "" {
		t.Fatalf("thumb should be empty without backdrop: %+v", it)
	}
	req = httptest.NewRequest(http.MethodGet, "/Items/e1/Images/Primary", nil)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "POSTER" {
		t.Fatalf("episode primary = %d %q, want 200 POSTER", rr.Code, rr.Body.String())
	}
}

// 季没有自己的图时继承剧集海报（Primary，2:3）、背景图（Backdrop）和 Thumb。
func TestSeasonInheritsSeriesArtwork(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "测试剧", SortName: "测试剧",
		ImagePath: "images/poster.jpg", BackdropPath: "images/bd.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason,
		Name: "第 1 季", SortName: "Season 01", SeriesID: "s1", IndexNumber: 1,
	}); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"poster.jpg": "POSTER", "bd.jpg": "BACKDROP"} {
		if err := os.WriteFile(filepath.Join(imgDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/Shows/s1/Seasons", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("seasons status = %d body=%s", rr.Code, rr.Body.String())
	}
	var out struct {
		Items []struct {
			ImageTags               map[string]string
			PrimaryImageTag         string
			PrimaryImageAspectRatio float64
			BackdropImageTags       []string
			ParentBackdropItemId    string
			ThumbImageTag           string
			ThumbImageItemId        string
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
		t.Fatalf("season primary not inherited: %+v", it)
	}
	if math.Abs(it.PrimaryImageAspectRatio-2.0/3.0) > 1e-6 {
		t.Fatalf("season primary aspect = %v, want 2:3", it.PrimaryImageAspectRatio)
	}
	if len(it.BackdropImageTags) != 1 || it.ParentBackdropItemId != "s1" {
		t.Fatalf("season backdrop fields = %+v", it)
	}
	if it.ThumbImageTag == "" || it.ImageTags["Thumb"] != it.ThumbImageTag || it.ThumbImageItemId != "s1" {
		t.Fatalf("season thumb fields = %+v", it)
	}
	for imageType, want := range map[string]string{"Primary": "POSTER", "Thumb": "BACKDROP", "Backdrop": "BACKDROP"} {
		req := httptest.NewRequest(http.MethodGet, "/Items/se1/Images/"+imageType, nil)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.String() != want {
			t.Fatalf("%s image = %d %q, want 200 %q", imageType, rr.Code, rr.Body.String(), want)
		}
	}
}

// 电影/剧集的横版缩略图（Thumb）直接用背景图，DTO 带 ThumbImageTag，端点可访问。
func TestMovieExposesThumbBackdrop(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/movies", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "测试电影", SortName: "测试电影",
		ImagePath: "images/m-poster.jpg", BackdropPath: "images/m-bd.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"m-poster.jpg": "POSTER", "m-bd.jpg": "BD"} {
		if err := os.WriteFile(filepath.Join(imgDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/Items/m1", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("item status = %d body=%s", rr.Code, rr.Body.String())
	}
	var out struct {
		ImageTags               map[string]string
		PrimaryImageAspectRatio float64
		ThumbImageTag           string
		ThumbImageItemId        string
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if out.ImageTags["Thumb"] == "" || out.ThumbImageTag != out.ImageTags["Thumb"] || out.ThumbImageItemId != "m1" {
		t.Fatalf("movie thumb fields = %+v", out)
	}
	if math.Abs(out.PrimaryImageAspectRatio-2.0/3.0) > 1e-6 {
		t.Fatalf("movie poster aspect = %v, want 2:3", out.PrimaryImageAspectRatio)
	}
	req = httptest.NewRequest(http.MethodGet, "/Items/m1/Images/Thumb", nil)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "BD" {
		t.Fatalf("thumb image = %d %q, want 200 BD", rr.Code, rr.Body.String())
	}
}
