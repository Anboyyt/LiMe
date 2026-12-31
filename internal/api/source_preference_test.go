package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"lime/internal/store"
)

func TestSourcePreferenceAPI(t *testing.T) {
	f := newUserFixture(t)

	rr := f.do(http.MethodGet, "/web/api/source-preference", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("get global = %d: %s", rr.Code, rr.Body.String())
	}
	var got sourcePreferenceResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Effective.RangeOrder[0] != "dv" || got.Global != nil {
		t.Fatalf("default response = %+v", got)
	}

	custom := store.SourcePreference{
		RangeOrder: []string{"sdr", "dv"},
		Resolution: "range",
		MaxHeight:  1080,
	}
	rr = f.do(http.MethodPut, "/web/api/source-preference", map[string]any{
		"Scope":      "user",
		"UserId":     f.bob.ID,
		"Preference": custom,
	}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("put user = %d: %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.User == nil || got.User.RangeOrder[0] != "sdr" || got.Effective.Resolution != "range" {
		t.Fatalf("user response = %+v", got)
	}
	// 缺省档位要补全，前端不用自己补。
	if len(got.User.RangeOrder) != len(store.SourceRangeTiers) {
		t.Fatalf("range order = %v", got.User.RangeOrder)
	}

	// 非管理员不能改。
	if rr := f.do(http.MethodPut, "/web/api/source-preference", map[string]any{
		"Scope": "user", "UserId": f.bob.ID, "Preference": custom,
	}, f.bobTok); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin put = %d, want 403", rr.Code)
	}

	// Preference=null 让用户恢复继承全局。
	rr = f.do(http.MethodPut, "/web/api/source-preference", map[string]any{
		"Scope": "user", "UserId": f.bob.ID, "Preference": nil,
	}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete user = %d: %s", rr.Code, rr.Body.String())
	}
	var cleared sourcePreferenceResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.User != nil {
		t.Fatalf("user still set: %+v", cleared.User)
	}
}

func TestPlaybackInfoUsesUserSourcePreference(t *testing.T) {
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
	// 默认 sort_rank 让 SDR 排第一；用户偏好 DV 后必须翻过来。
	sources := []*store.MediaSource{
		{ID: "src-sdr", ItemID: "m1", StrmPath: "/strm/sdr.strm", URL: "http://x/sdr", Container: "mkv", FileName: "sdr.mkv", SortRank: 0},
		{ID: "src-dv", ItemID: "m1", StrmPath: "/strm/dv.strm", URL: "http://x/dv", Container: "mkv", FileName: "dv.mkv", SortRank: 1000},
	}
	for _, s := range sources {
		if err := f.env.db.UpsertMediaSource(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.env.db.SaveProbeSuccess(context.Background(), "src-sdr", "m1", []store.MediaStream{
		{Index: 0, Type: "Video", Codec: "h264", Width: 1920, Height: 1080, VideoRange: "SDR"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.SaveProbeSuccess(context.Background(), "src-dv", "m1", []store.MediaStream{
		{Index: 0, Type: "Video", Codec: "hevc", Width: 3840, Height: 2160, VideoRange: "DoVi"},
	}, 0); err != nil {
		t.Fatal(err)
	}

	if err := f.env.db.SetSourcePreference(context.Background(), store.SourcePreferenceUser, f.bob.ID, store.SourcePreference{
		RangeOrder: []string{"dv", "hdr10+", "hdr10", "hlg", "hdr", "sdr"},
		Resolution: "range",
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, f.bobTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("playback info = %d: %s", rr.Code, rr.Body.String())
	}
	var info struct {
		MediaSources []struct {
			Id string `json:"Id"`
		} `json:"MediaSources"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 2 || info.MediaSources[0].Id != "src-dv" {
		t.Fatalf("media sources = %+v, want DV first", info.MediaSources)
	}

	// 显式指定版本仍然优先于用户排序。
	rr = f.do(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{"MediaSourceId": "src-sdr"}, f.bobTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("playback info source = %d: %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.MediaSources[0].Id != "src-sdr" {
		t.Fatalf("requested source not first: %+v", info.MediaSources)
	}
}

func TestCandidateForSourceFallsBackToVersionName(t *testing.T) {
	c := candidateForSource(&store.MediaSource{
		ID:          "src",
		VersionName: "2160p · HDR10 · HEVC · 5.6GB",
	}, nil)
	if c.Height != 2160 || c.VideoRange != "HDR10" {
		t.Fatalf("candidate = %+v", c)
	}
	c = candidateForSource(&store.MediaSource{ID: "src", VersionName: "DV · 1080p"}, nil)
	if c.Height != 1080 || c.VideoRange != "DoVi" {
		t.Fatalf("candidate dv = %+v", c)
	}
}
