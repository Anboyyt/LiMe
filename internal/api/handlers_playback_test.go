package api

import (
	"context"
	"net/http"
	"os/exec"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/store"
)

// 客户端直接用列表里的直链播放时不会经过 PlaybackInfo/stream，
// 进度上报必须兜底把当前条目的片源排进探测队列。
func TestProgressQueuesProbeForPlayedItem(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ProbeEnabled = true
		c.ProbeWorkers = 1
		c.ProbeTimeout = 2 * time.Second
		c.ProbeSyncWait = 0
	})
	if !f.env.api.prober.Enabled() {
		t.Skip("prober disabled")
	}
	it := playbackItem(t, f, "e-probe")
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src-probe", ItemID: it.ID, StrmPath: "/strm/tv/ep-probe.strm",
		URL: "http://127.0.0.1:1/never.mp4", Cloud: "115",
	}); err != nil {
		t.Fatal(err)
	}

	f.do(http.MethodPost, "/Sessions/Playing", map[string]any{
		"ItemId": it.ID, "MediaSourceId": "src-probe",
		"PlaySessionId": "sess-probe", "PositionTicks": 0,
	}, f.bobTok)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		srcs, err := f.env.db.MediaSourcesByItem(context.Background(), it.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(srcs) > 0 && srcs[0].ProbeStatus != "none" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("playback progress did not enqueue probe for current item")
}

func playbackItem(t *testing.T, f *userFixture, id string) *store.Item {
	t.Helper()
	lib, err := f.env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	it := &store.Item{
		ID: id, LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeEpisode, Name: "第 1 集", SortName: "0001",
		// 50 分钟：89% 时离结尾还有 5.5 分钟，超出 3 分钟的尾部容差，
		// 仍能验证「89% 不算看完」；短片会被容差规则判成已看，不适合做边界。
		RunTimeTicks: 3000 * 10_000_000,
	}
	if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
		t.Fatal(err)
	}
	return it
}

// 进度心跳到 90% 就应标记已播，不能只等 Stopped。
func TestProgressAt90PercentMarksPlayed(t *testing.T) {
	f := newUserFixture(t)
	it := playbackItem(t, f, "e90")
	session := "sess-90"

	f.do(http.MethodPost, "/Sessions/Playing", map[string]any{
		"ItemId": it.ID, "PlaySessionId": session, "PositionTicks": 0,
	}, f.bobTok)

	f.do(http.MethodPost, "/Sessions/Playing/Progress", map[string]any{
		"ItemId": it.ID, "PlaySessionId": session,
		"PositionTicks": it.RunTimeTicks * 89 / 100,
	}, f.bobTok)
	states, err := f.env.db.Playstates(context.Background(), f.bob.ID, []string{it.ID})
	if err != nil {
		t.Fatal(err)
	}
	if states[it.ID].Played {
		t.Fatal("89% should not be marked played")
	}

	f.do(http.MethodPost, "/Sessions/Playing/Progress", map[string]any{
		"ItemId": it.ID, "PlaySessionId": session,
		"PositionTicks": it.RunTimeTicks * 90 / 100,
	}, f.bobTok)
	states, err = f.env.db.Playstates(context.Background(), f.bob.ID, []string{it.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !states[it.ID].Played {
		t.Fatal("90% should be marked played")
	}
}

// 客户端 Stopped 里 PositionTicks=0 时，用最后一次进度判断是否已播。
func TestStopWithZeroPositionUsesLastProgress(t *testing.T) {
	f := newUserFixture(t)
	it := playbackItem(t, f, "e96")
	session := "sess-96"

	if err := f.env.db.UpsertPlaystate(context.Background(), f.bob.ID, it.ID, it.RunTimeTicks*96/100, false); err != nil {
		t.Fatal(err)
	}
	f.do(http.MethodPost, "/Sessions/Playing/Stopped", map[string]any{
		"ItemId": it.ID, "PlaySessionId": session, "PositionTicks": 0,
	}, f.bobTok)

	states, err := f.env.db.Playstates(context.Background(), f.bob.ID, []string{it.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !states[it.ID].Played {
		t.Fatal("stop at 0 should fall back to last position and mark played")
	}
}

// 客户端缓存了已删除条目的 ID 时，进度上报不应返回 404，
// 否则部分播放器会整页报「连接失败」。
func TestSessionPlayingUnknownItemReturnsNoContent(t *testing.T) {
	f := newUserFixture(t)

	rr := f.do(http.MethodPost, "/emby/Sessions/Playing", map[string]any{
		"ItemId":        "deleted-item-id",
		"PositionTicks": 0,
	}, f.bobTok)

	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s, want 204", rr.Code, rr.Body.String())
	}
}

// 剧/季本身没有播放进度，客户端上报也要吞掉，不能落库。
func TestProgressIgnoresSeriesItems(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "剧集2", "/strm/tv2", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "srv1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeSeries, Name: "某某剧", SortName: "某某剧",
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodPost, "/Sessions/Playing", map[string]any{
		"ItemId": "srv1", "PlaySessionId": "sess-series", "PositionTicks": 100,
	}, f.bobTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
	states, err := f.env.db.Playstates(context.Background(), f.bob.ID, []string{"srv1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 0 {
		t.Fatalf("series should not get a playstate: %+v", states)
	}
}

// Flow（jellyfin-sdk-kotlin）会把 32 位 ID 当 UUID 解析后带横线发回来。
// 进度上报体里的 ItemId 必须同样还原，否则会被当作未知条目丢弃。
func TestProgressAcceptsDashedUUIDItemID(t *testing.T) {
	f := newUserFixture(t)
	const raw = "46d4ecc38e17db7364cd65f858dba61a"
	const dashed = "46d4ecc3-8e17-db73-64cd65f858dba61a"
	it := playbackItem(t, f, raw)
	session := "sess-flow"

	f.do(http.MethodPost, "/Sessions/Playing", map[string]any{
		"ItemId": dashed, "PlaySessionId": session, "PositionTicks": 0,
	}, f.bobTok)
	f.do(http.MethodPost, "/Sessions/Playing/Progress", map[string]any{
		"ItemId": dashed, "PlaySessionId": session, "PositionTicks": 600 * 10_000_000,
	}, f.bobTok)

	states, err := f.env.db.Playstates(context.Background(), f.bob.ID, []string{it.ID})
	if err != nil {
		t.Fatal(err)
	}
	ps, ok := states[it.ID]
	if !ok {
		t.Fatalf("dashed item id should be normalized, got no playstate")
	}
	if ps.PositionTicks != 600*10_000_000 {
		t.Fatalf("position = %d, want %d", ps.PositionTicks, 600*10_000_000)
	}
}
