package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/store"
)

// 剧集列表（/Shows/{id}/Episodes）要带轨道信息：SenPlayer 这类客户端
// 打开单集详情时直接用列表里这条渲染「媒体信息」，只给空 MediaStreams
// 会让剧集页永远只有文件名、没有视频/音频参数。
func TestShowEpisodesCarriesMediaStreams(t *testing.T) {
	f := newUserFixture(t)

	lib, err := f.env.db.UpsertLibrary(context.Background(), "动漫", "/strm/动漫", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "series1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "剧集", SortName: "剧集"},
		{ID: "season1", LibraryID: lib.ID, ParentID: "series1", SeriesID: "series1", Type: store.TypeSeason, Name: "Season 1", SortName: "Season 1"},
		{ID: "ep1", LibraryID: lib.ID, ParentID: "season1", SeriesID: "series1", SeasonID: "season1",
			Type: store.TypeEpisode, Name: "第一集", SortName: "第一集"},
	}
	for _, it := range items {
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src-ep1", ItemID: "ep1", StrmPath: "/strm/动漫/剧集/ep1.strm", URL: "http://example",
		Container: "mp4", FileName: "ep1.mp4", VersionName: "2160p",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.ReplaceMediaStreams(context.Background(), "src-ep1", []store.MediaStream{
		{Index: 0, Type: "Video", Codec: "h264", Width: 3840, Height: 2160, Profile: "High",
			ColorSpace: "bt709", PixelFormat: "yuv420p", FrameRate: 23.998},
		{Index: 1, Type: "Audio", Codec: "aac", Channels: 2, SampleRate: 48000, Language: "chi"},
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Shows/series1/Episodes", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}

	var res struct {
		Items []struct {
			Id           string `json:"Id"`
			MediaSources []struct {
				Name            string `json:"Name"`
				Path            string `json:"Path"`
				DirectStreamUrl string `json:"DirectStreamUrl"`
				MediaStreams    []struct {
					Type      string   `json:"Type"`
					Codec     string   `json:"Codec"`
					Height    int      `json:"Height"`
					Profile   string   `json:"Profile"`
					Channels  int      `json:"Channels"`
					FrameRate *float64 `json:"RealFrameRate"`
				} `json:"MediaStreams"`
			} `json:"MediaSources"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d", len(res.Items))
	}
	srcs := res.Items[0].MediaSources
	if len(srcs) != 1 {
		t.Fatalf("media sources = %d", len(srcs))
	}
	if len(srcs[0].MediaStreams) != 2 {
		t.Fatalf("media streams = %+v", srcs[0].MediaStreams)
	}
	v, a := srcs[0].MediaStreams[0], srcs[0].MediaStreams[1]
	if v.Type != "Video" || v.Codec != "h264" || v.Height != 2160 || v.Profile != "High" {
		t.Fatalf("video stream = %+v", v)
	}
	if v.FrameRate == nil || *v.FrameRate != 23.998 {
		t.Fatalf("video frame rate = %v", v.FrameRate)
	}
	if a.Type != "Audio" || a.Codec != "aac" || a.Channels != 2 {
		t.Fatalf("audio stream = %+v", a)
	}
	// 有轨道时 Name 用「4K · 2160p …」这种描述，而不是 STRM 文件名。
	if srcs[0].Name == "" || srcs[0].Name == "2160p" {
		t.Fatalf("media source name = %q", srcs[0].Name)
	}
	// 列表里的 Path/DirectStreamUrl 必须是播放器能直接请求的 URL。
	// VidHub 优先读 DirectStreamUrl，缺失时会自己拼地址并多探测几轮。
	wantURL := "http://example.com/Videos/ep1/stream?static=true&MediaSourceId=src-ep1"
	// 后面还会追加 DeviceId（token 反查），用前缀比对。
	if !strings.HasPrefix(srcs[0].Path, wantURL) {
		t.Fatalf("Path = %q, want prefix %q", srcs[0].Path, wantURL)
	}
	if !strings.HasPrefix(srcs[0].DirectStreamUrl, wantURL) {
		t.Fatalf("DirectStreamUrl = %q, want prefix %q", srcs[0].DirectStreamUrl, wantURL)
	}
}

// 剧集列表也要带外挂字幕：SenPlayer 打开单集详情直接用 Episodes 列表里这条
// 渲染「媒体信息」，缺外挂字幕时媒体信息只有视频/音频；默认字幕索引也要和
// 详情页一致，方便客户端直接选中文字幕。
func TestShowEpisodesCarriesExternalSubtitles(t *testing.T) {
	f := newUserFixture(t)
	dir := t.TempDir()
	strmPath := filepath.Join(dir, "ep1.strm")
	for name, body := range map[string]string{
		"ep1.strm":    "http://example",
		"ep1.chs.srt": "sub",
		"ep1.eng.ass": "sub",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := f.env.db.UpsertLibrary(context.Background(), "动漫", "/strm/动漫", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "series1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "剧集", SortName: "剧集"},
		{ID: "season1", LibraryID: lib.ID, ParentID: "series1", SeriesID: "series1", Type: store.TypeSeason, Name: "Season 1", SortName: "Season 1"},
		{ID: "ep1", LibraryID: lib.ID, ParentID: "season1", SeriesID: "series1", SeasonID: "season1",
			Type: store.TypeEpisode, Name: "第一集", SortName: "第一集"},
	} {
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src-ep1", ItemID: "ep1", StrmPath: strmPath, URL: "http://example",
		Container: "mp4", FileName: "ep1.mp4",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.ReplaceMediaStreams(context.Background(), "src-ep1", []store.MediaStream{
		{Index: 0, Type: "Video", Codec: "h264", Height: 1080},
		{Index: 1, Type: "Audio", Codec: "aac", Channels: 2, Language: "chi"},
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Shows/series1/Episodes", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}

	var res struct {
		Items []struct {
			MediaSources []struct {
				DefaultAudioStreamIndex    *int `json:"DefaultAudioStreamIndex"`
				DefaultSubtitleStreamIndex *int `json:"DefaultSubtitleStreamIndex"`
				MediaStreams               []struct {
					Type           string `json:"Type"`
					Index          int    `json:"Index"`
					Codec          string `json:"Codec"`
					Language       string `json:"Language"`
					Title          string `json:"Title"`
					IsExternal     bool   `json:"IsExternal"`
					DeliveryMethod string `json:"DeliveryMethod"`
					DeliveryURL    string `json:"DeliveryUrl"`
					IsDefault      bool   `json:"IsDefault"`
				} `json:"MediaStreams"`
			} `json:"MediaSources"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || len(res.Items[0].MediaSources) != 1 {
		t.Fatalf("items/sources = %+v", res.Items)
	}
	src := res.Items[0].MediaSources[0]
	want := map[int]struct {
		language, title, codec, url string
		isDefault                   bool
	}{
		10000: {"chi", "chs", "srt", "/Videos/ep1/src-ep1/Subtitles/10000/Stream.srt", true},
		10001: {"eng", "eng", "ass", "/Videos/ep1/src-ep1/Subtitles/10001/Stream.ass", false},
	}
	got := 0
	for _, m := range src.MediaStreams {
		if m.Type != "Subtitle" || !m.IsExternal {
			continue
		}
		w, ok := want[m.Index]
		if !ok || m.DeliveryMethod != "External" || m.Language != w.language ||
			m.Title != w.title || m.Codec != w.codec || m.IsDefault != w.isDefault ||
			!strings.Contains(m.DeliveryURL, w.url) {
			t.Fatalf("external subtitle stream = %+v", m)
		}
		got++
	}
	if got != len(want) {
		t.Fatalf("external subtitle count = %d, want %d", got, len(want))
	}
	if src.DefaultSubtitleStreamIndex == nil || *src.DefaultSubtitleStreamIndex != 10000 {
		t.Fatalf("default subtitle index = %v, want 10000", src.DefaultSubtitleStreamIndex)
	}
	if src.DefaultAudioStreamIndex == nil || *src.DefaultAudioStreamIndex != 1 {
		t.Fatalf("default audio index = %v, want 1", src.DefaultAudioStreamIndex)
	}
}

// 电影库网格这类片源分散在很多目录的列表不扫外挂字幕，避免一页上百次目录读取；
// 同目录多集（一季）只算一个目录，正常扫描。
func TestListAllowsExternalSubtitlesDirBudget(t *testing.T) {
	manyDirs := func(n int) map[string][]*store.MediaSource {
		m := make(map[string][]*store.MediaSource, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("m%d", i)
			m[id] = []*store.MediaSource{{
				ID:       "src-" + id,
				StrmPath: filepath.Join("strm", "movies", id, "movie.strm"),
			}}
		}
		return m
	}
	if !listAllowsExternalSubtitles(manyDirs(maxListSubtitleDirs)) {
		t.Fatalf("%d dirs should be scanned", maxListSubtitleDirs)
	}
	if listAllowsExternalSubtitles(manyDirs(maxListSubtitleDirs + 1)) {
		t.Fatalf("%d dirs should skip external subtitles", maxListSubtitleDirs+1)
	}

	sameDir := map[string][]*store.MediaSource{
		"e1": {{ID: "s1", StrmPath: filepath.Join("strm", "动漫", "S01", "e1.strm")}},
		"e2": {{ID: "s2", StrmPath: filepath.Join("strm", "动漫", "S01", "e2.strm")}},
	}
	if !listAllowsExternalSubtitles(sameDir) {
		t.Fatal("episodes in one season dir should be scanned")
	}
	if listAllowsExternalSubtitles(map[string][]*store.MediaSource{"m": {{ID: "s"}}}) {
		t.Fatal("source without local strm path should not be scanned")
	}
}

// Yamby 会把服务器地址和 DirectStreamUrl 直接拼接；绝对地址会变成
// /embyhttps://cdn... 导致 404，所以这两个接口对它必须返回相对路径。
func TestYambyGetsRelativeStreamURL(t *testing.T) {
	f := newUserFixture(t)

	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeMovie, Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src1", ItemID: "m1", StrmPath: "/strm/电影/m1.strm", URL: "http://example",
		Container: "mkv", FileName: "m1.mkv",
	}); err != nil {
		t.Fatal(err)
	}

	const yambyUA = "Yamby/2.1.0.11(Android 16)"
	want := "/Videos/m1/stream?static=true&MediaSourceId=src1"

	for _, path := range []string{
		"/Items/m1/PlaybackInfo",
		"/Items/m1?Fields=MediaSources",
	} {
		rr := f.doUA(http.MethodGet, path, nil, yambyUA, f.adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", path, rr.Code, rr.Body.String())
		}
		var res struct {
			MediaSources []struct {
				DirectStreamUrl string `json:"DirectStreamUrl"`
			} `json:"MediaSources"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if len(res.MediaSources) != 1 {
			t.Fatalf("%s media sources = %d", path, len(res.MediaSources))
		}
		// PlaybackInfo 的地址会多带一个 PlaySessionId，用前缀比对。
		if got := res.MediaSources[0].DirectStreamUrl; !strings.HasPrefix(got, want) {
			t.Fatalf("%s DirectStreamUrl = %q, want prefix %q", path, got, want)
		}
	}
}
