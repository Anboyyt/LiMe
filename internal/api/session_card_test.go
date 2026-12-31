package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lime/internal/store"
)

// 面板「正在播放」卡片依赖：NowPlayingItem.SeriesName/IndexNumber、
// ApplicationVersion、RemoteEndPoint。缺任何一项都会退回「第 N 集」或空值。
func TestSessionSnapshotIncludesCardFields(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/shows", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	mustUpsert := func(it *store.Item) {
		t.Helper()
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	mustUpsert(&store.Item{
		ID: "series1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries,
		Name: "Rick and Morty", SortName: "Rick and Morty",
	})
	mustUpsert(&store.Item{
		ID: "season1", LibraryID: lib.ID, ParentID: "series1", Type: store.TypeSeason,
		Name: "第 7 季", SortName: "Season 07", IndexNumber: 7, SeriesID: "series1",
	})
	mustUpsert(&store.Item{
		ID: "ep1", LibraryID: lib.ID, ParentID: "season1", Type: store.TypeEpisode,
		Name: "Air Force Wong", SortName: "0003", IndexNumber: 3, ParentIndexNumber: 7,
		SeriesID: "series1", SeasonID: "season1", RunTimeTicks: 22 * 60 * int64(10_000_000),
	})

	if err := env.db.UpsertDevice(context.Background(), user.ID, "dev1", "SenPlayer", "iPhone", "192.168.0.102", "6.4.1"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaybackSession(context.Background(), &store.PlaybackSession{
		ID: "sess1", UserID: user.ID, DeviceID: "dev1", ItemID: "ep1",
		PositionTicks: 0, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/Sessions", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}

	var sessions []struct {
		Client             string
		ApplicationVersion string
		RemoteEndPoint     string
		NowPlayingItem     struct {
			SeriesName        string
			Name              string
			IndexNumber       *int
			ParentIndexNumber *int
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &sessions); err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d: %s", len(sessions), rr.Body.String())
	}
	s := sessions[0]
	if s.Client != "SenPlayer" || s.ApplicationVersion != "6.4.1" || s.RemoteEndPoint != "192.168.0.102" {
		t.Fatalf("session device info = %+v", s)
	}
	if s.NowPlayingItem.SeriesName != "Rick and Morty" || s.NowPlayingItem.Name != "Air Force Wong" {
		t.Fatalf("now playing = %+v", s.NowPlayingItem)
	}
	if s.NowPlayingItem.IndexNumber == nil || *s.NowPlayingItem.IndexNumber != 3 ||
		s.NowPlayingItem.ParentIndexNumber == nil || *s.NowPlayingItem.ParentIndexNumber != 7 {
		t.Fatalf("episode numbers = %+v", s.NowPlayingItem)
	}
}
