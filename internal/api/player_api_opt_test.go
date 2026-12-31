package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/config"
	"lime/internal/dto"
	"lime/internal/store"
)

// 开启流鉴权时外挂字幕的 DeliveryUrl 也必须带 api_key，且字幕端点要像
// 视频流一样校验播放权限/库权限/分级。
func TestSubtitleStreamAuthAndSourceQuery(t *testing.T) {
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.StreamRequireAuth = true
	})
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	strmPath := filepath.Join(dir, "movie.strm")
	if err := os.WriteFile(strmPath, []byte("http://example"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "movie.chs.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src1", ItemID: "m1", StrmPath: strmPath, URL: "http://example",
		Container: "mkv", FileName: "movie.mkv",
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("playback info = %d: %s", rr.Code, rr.Body.String())
	}
	var info dto.PlaybackInfoResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	var delivery string
	for _, s := range info.MediaSources[0].MediaStreams {
		if s.Type == "Subtitle" && s.IsExternal {
			delivery = s.DeliveryUrl
		}
	}
	if delivery == "" || !strings.Contains(delivery, "api_key=") {
		t.Fatalf("delivery url = %q, want api_key", delivery)
	}

	// 无 token 拒绝；query 里的 api_key + MediaSourceId 也能取到字幕。
	path := "/Videos/m1/Subtitles/10000/Stream.srt"
	if rr := f.do(http.MethodGet, path, nil, ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", rr.Code)
	}
	rr = f.do(http.MethodGet, path+"?MediaSourceId=src1&api_key="+f.adminTok, nil, "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "00:00:01") {
		t.Fatalf("subtitle status/body = %d / %q", rr.Code, rr.Body.String())
	}

	// Yamby 拼接服务器地址，字幕 DeliveryUrl 同样要给相对路径。
	rr = f.doUA(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, "Yamby/2.1.0.11(Android 16)", f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("yamby playback info = %d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	for _, s := range info.MediaSources[0].MediaStreams {
		if s.Type == "Subtitle" && s.IsExternal {
			if !strings.HasPrefix(s.DeliveryUrl, "/Videos/") || !strings.Contains(s.DeliveryUrl, "api_key=") {
				t.Fatalf("yamby delivery url = %q", s.DeliveryUrl)
			}
		}
	}
}

// Emby 客户端有时请求 /Videos/{id}/original 或 original.mkv，应与 stream 等价。
func TestStreamOriginalAction(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src1", ItemID: "m1", StrmPath: "/strm/m1.strm",
		URL: "http://example/movie.mkv", Container: "mkv", FileName: "movie.mkv",
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/Videos/m1/original",
		"/Videos/m1/src1/original.mkv",
	} {
		rr := f.do(http.MethodGet, path, nil, f.adminTok)
		if rr.Code != http.StatusFound {
			t.Fatalf("%s = %d, want 302", path, rr.Code)
		}
		if got := rr.Header().Get("Location"); got != "http://example/movie.mkv" {
			t.Fatalf("%s location = %q", path, got)
		}
	}
}

// 客户端不传 PlaySessionId/SessionId 时，进度心跳要复用同一个会话，
// 否则每次心跳都新建一行，Stopped 也删不掉旧会话。
func TestProgressWithoutPlaySessionIDReusesSession(t *testing.T) {
	f := newUserFixture(t)
	it := playbackItem(t, f, "e-nosession")

	f.do(http.MethodPost, "/Sessions/Playing", map[string]any{
		"ItemId": it.ID, "PositionTicks": 0,
	}, f.bobTok)
	f.do(http.MethodPost, "/Sessions/Playing/Progress", map[string]any{
		"ItemId": it.ID, "PositionTicks": 60 * 10_000_000,
	}, f.bobTok)
	f.do(http.MethodPost, "/Sessions/Playing/Progress", map[string]any{
		"ItemId": it.ID, "PositionTicks": 120 * 10_000_000,
	}, f.bobTok)

	sessions, err := f.env.db.ListPlaybackSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1 reused session: %+v", len(sessions), sessions)
	}
	if sessions[0].PositionTicks != 120*10_000_000 {
		t.Fatalf("position = %d", sessions[0].PositionTicks)
	}

	f.do(http.MethodPost, "/Sessions/Playing/Stopped", map[string]any{
		"ItemId": it.ID, "PositionTicks": 120 * 10_000_000,
	}, f.bobTok)
	sessions, err = f.env.db.ListPlaybackSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("sessions after stop = %+v, want empty", sessions)
	}
}

// 筛选接口支持 ParentId：只统计该媒体库的题材/年份，不存在的父级返回空。
func TestFiltersRespectParentID(t *testing.T) {
	f := newUserFixture(t)
	lib1, err := f.env.db.UpsertLibrary(context.Background(), "库1", "/strm/1", "movies")
	if err != nil {
		t.Fatal(err)
	}
	lib2, err := f.env.db.UpsertLibrary(context.Background(), "库2", "/strm/2", "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "m1", LibraryID: lib1.ID, ParentID: lib1.ID, Type: store.TypeMovie,
			Name: "电影1", SortName: "电影1", ProductionYear: 2024},
		{ID: "m2", LibraryID: lib2.ID, ParentID: lib2.ID, Type: store.TypeMovie,
			Name: "电影2", SortName: "电影2", ProductionYear: 2025},
	} {
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.env.db.UpdateItemMetadata(context.Background(), "m1", store.MetadataUpdate{Genres: `["动画"]`}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpdateItemMetadata(context.Background(), "m2", store.MetadataUpdate{Genres: `["动作"]`}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Items/Filters?ParentId="+lib1.ID, nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("filters = %d: %s", rr.Code, rr.Body.String())
	}
	var filters struct {
		Genres []string
		Years  []int
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &filters); err != nil {
		t.Fatal(err)
	}
	if len(filters.Genres) != 1 || filters.Genres[0] != "动画" || len(filters.Years) != 1 || filters.Years[0] != 2024 {
		t.Fatalf("filters = %+v", filters)
	}

	rr = f.do(http.MethodGet, "/Items/Filters2?ParentId="+lib2.ID, nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("filters2 = %d: %s", rr.Code, rr.Body.String())
	}
	var filters2 struct {
		Genres []struct {
			Name string
			Id   string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &filters2); err != nil {
		t.Fatal(err)
	}
	if len(filters2.Genres) != 1 || filters2.Genres[0].Name != "动作" {
		t.Fatalf("filters2 = %+v", filters2.Genres)
	}

	rr = f.do(http.MethodGet, "/Genres?ParentId="+lib1.ID, nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("genres = %d: %s", rr.Code, rr.Body.String())
	}
	var genres dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &genres); err != nil {
		t.Fatal(err)
	}
	if genres.TotalRecordCount != 1 || len(genres.Items) != 1 || genres.Items[0].Name != "动画" {
		t.Fatalf("genres = %+v", genres)
	}

	rr = f.do(http.MethodGet, "/Items/Filters?ParentId=does-not-exist", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("unknown parent = %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"Genres":[]`) || strings.Contains(rr.Body.String(), "null") {
		t.Fatalf("unknown parent body = %s", rr.Body.String())
	}
}
