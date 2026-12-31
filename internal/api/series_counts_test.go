package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/store"
)

// seriesCountsEnv 建一部 3 集的剧，并标记前两集已看。
func seriesCountsEnv(t *testing.T) (*testEnv, *store.User, string) {
	t.Helper()
	env, user, tok := newAuthedEnv(t)

	lib, err := env.db.UpsertLibrary(context.Background(), "TV", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "测试剧"},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 1 集",
			SeriesID: "s1", SeasonID: "se1", ParentIndexNumber: 1, IndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 2 集",
			SeriesID: "s1", SeasonID: "se1", ParentIndexNumber: 1, IndexNumber: 2},
		{ID: "e3", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 3 集",
			SeriesID: "s1", SeasonID: "se1", ParentIndexNumber: 1, IndexNumber: 3},
	} {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	for _, ep := range []string{"e1", "e2"} {
		if err := env.db.SetPlayed(context.Background(), user.ID, ep, true); err != nil {
			t.Fatal(err)
		}
	}
	return env, user, tok
}

func decodeItem(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSeriesTotalAndUnplayedCounts(t *testing.T) {
	env, user, tok := seriesCountsEnv(t)
	f := &userFixture{env: env, bob: user, bobTok: tok}

	got := decodeItem(t, f.do(http.MethodGet, "/Items/s1", nil, tok))
	if got["ChildCount"] != float64(1) {
		t.Errorf("ChildCount = %v, want 1 season", got["ChildCount"])
	}
	if got["RecursiveItemCount"] != float64(3) {
		t.Errorf("RecursiveItemCount = %v, want 3 episodes", got["RecursiveItemCount"])
	}
	ud, _ := got["UserData"].(map[string]any)
	if ud == nil {
		t.Fatal("missing UserData")
	}
	if ud["UnplayedItemCount"] != float64(1) {
		t.Errorf("UnplayedItemCount = %v, want 1", ud["UnplayedItemCount"])
	}
	if ud["Played"] != false {
		t.Errorf("Played = %v, want false", ud["Played"])
	}
}

func TestSeasonCountsAndClientCompatFields(t *testing.T) {
	env, user, tok := seriesCountsEnv(t)
	f := &userFixture{env: env, bob: user, bobTok: tok}

	got := decodeItem(t, f.do(http.MethodGet, "/Items/se1", nil, tok))
	if got["ChildCount"] != float64(3) {
		t.Errorf("ChildCount = %v, want 3 episodes", got["ChildCount"])
	}
	// 部分客户端统一读 RecursiveItemCount，季也要给。
	if got["RecursiveItemCount"] != float64(3) {
		t.Errorf("RecursiveItemCount = %v, want 3", got["RecursiveItemCount"])
	}
	ud, _ := got["UserData"].(map[string]any)
	if ud == nil {
		t.Fatal("missing UserData")
	}
	if ud["UnplayedItemCount"] != float64(1) {
		t.Errorf("UnplayedItemCount = %v, want 1", ud["UnplayedItemCount"])
	}
}

func TestSeriesCountsAfterAllWatched(t *testing.T) {
	env, user, tok := seriesCountsEnv(t)
	if err := env.db.SetPlayed(context.Background(), user.ID, "e3", true); err != nil {
		t.Fatal(err)
	}
	f := &userFixture{env: env, bob: user, bobTok: tok}

	got := decodeItem(t, f.do(http.MethodGet, "/Items/s1", nil, tok))
	ud, _ := got["UserData"].(map[string]any)
	if ud == nil {
		t.Fatal("missing UserData")
	}
	if ud["Played"] != true {
		t.Errorf("Played = %v, want true", ud["Played"])
	}
	// 全看完时未看数是 0，不能被 omitempty 吞掉。
	if v, ok := ud["UnplayedItemCount"]; !ok || v != float64(0) {
		t.Errorf("UnplayedItemCount = %v (present=%v), want 0", v, ok)
	}
}

func TestUIConfigSeriesView(t *testing.T) {
	env, user, tok := seriesCountsEnv(t)
	f := &userFixture{env: env, bob: user, bobTok: tok}

	got := decodeItem(t, f.do(http.MethodGet, "/web/api/ui-config", nil, tok))
	if got["SeriesView"] != "seasons" {
		t.Errorf("default SeriesView = %v, want seasons", got["SeriesView"])
	}

	if err := env.db.SetSetting(context.Background(), "series_view", "episodes"); err != nil {
		t.Fatal(err)
	}
	got = decodeItem(t, f.do(http.MethodGet, "/web/api/ui-config", nil, tok))
	if got["SeriesView"] != "episodes" {
		t.Errorf("SeriesView = %v, want episodes", got["SeriesView"])
	}
}

func TestNormalizeSeriesView(t *testing.T) {
	cases := map[string]string{
		"":           "seasons",
		"seasons":    "seasons",
		"episodes":   "episodes",
		" EPISODES ": "episodes", //nolint:gocritic // 故意带首尾空格，验证 normalizeSeriesView 会 Trim
		"weird":      "seasons",
	}
	for in, want := range cases {
		if got := normalizeSeriesView(in); got != want {
			t.Errorf("normalizeSeriesView(%q) = %q, want %q", in, got, want)
		}
	}
}
