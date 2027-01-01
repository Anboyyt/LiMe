package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"lime/internal/activity"
	"lime/internal/config"
	"lime/internal/dto"
	"lime/internal/store"
	"lime/internal/upstream"
)

func waitResolvedLink(t *testing.T, raw, ua, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if got, ok := lookupResolvedLink(raw, ua); ok && got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("resolved link not warmed for %s (ua=%s)", raw, ua)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 打开电影详情页应后台预热首选片源的 PanSave → CDN 直链；
// 随后 PlaybackInfo 直接命中缓存拿到 CDN 直链，不再回源；详情页再次打开也能带上直链。
func TestDetailPrewarmMovie(t *testing.T) {
	var hits atomic.Int32
	const cdn = "https://cdn.example/movie.mp4"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", cdn)
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
		c.PlaybackDirectURL = true
		c.PlaybackDirectURLAuto = true
	})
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
		ID: "src1", ItemID: "m1", URL: srv.URL + "/strm/115/drive?pickcode=m1", Container: "mkv",
	}); err != nil {
		t.Fatal(err)
	}

	ua := "SenPlayer/1.0"
	raw := srv.URL + "/strm/115/drive?pickcode=m1"
	rr := f.doUA(http.MethodGet, "/Items/m1", nil, ua, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", rr.Code, rr.Body.String())
	}
	waitResolvedLink(t, raw, ua, cdn)
	if n := hits.Load(); n != 1 {
		t.Fatalf("upstream hits after detail = %d, want 1", n)
	}

	rr = f.doUA(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, ua, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("playbackinfo status = %d: %s", rr.Code, rr.Body.String())
	}
	var info dto.PlaybackInfoResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 || info.MediaSources[0].DirectStreamUrl != cdn {
		t.Fatalf("playback direct url = %+v, want %s", info.MediaSources, cdn)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("PlaybackInfo should hit warmed cache, upstream hits = %d", n)
	}

	// 缓存已命中后，详情响应里的 DirectStreamUrl 也直接给 CDN 直链。
	rr = f.doUA(http.MethodGet, "/Items/m1", nil, ua, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("second detail status = %d", rr.Code)
	}
	var detail dto.BaseItemDto
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.MediaSources) != 1 || detail.MediaSources[0].DirectStreamUrl != cdn {
		t.Fatalf("detail direct url = %+v, want %s", detail.MediaSources, cdn)
	}
}

// 几千集的剧打开某一集详情：只预热当前这一集的片源，不会拉起其他集。
func TestDetailPrewarmEpisodeOnlyCurrentItem(t *testing.T) {
	var hits atomic.Int32
	const cdn = "https://cdn.example/episode.mp4"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", cdn)
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
	})
	lib, err := f.env.db.UpsertLibrary(context.Background(), "剧集", "/strm/剧集", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	mustUpsert := func(it *store.Item) {
		t.Helper()
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	mustUpsert(&store.Item{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "长剧", SortName: "长剧"})
	mustUpsert(&store.Item{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1})
	const episodes = 30
	for i := 1; i <= episodes; i++ {
		epID := "ep" + strconv.Itoa(i)
		raw := srv.URL + "/strm/115/drive?pickcode=" + epID
		mustUpsert(&store.Item{
			ID: epID, LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
			Name: epID, SortName: epID, SeriesID: "s1", SeasonID: "se1",
			IndexNumber: i, ParentIndexNumber: 1,
		})
		if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
			ID: "src-" + epID, ItemID: epID, URL: raw, Container: "mkv",
		}); err != nil {
			t.Fatal(err)
		}
	}

	ua := "SenPlayer/1.0"
	rr := f.doUA(http.MethodGet, "/Items/ep5", nil, ua, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", rr.Code, rr.Body.String())
	}
	waitResolvedLink(t, srv.URL+"/strm/115/drive?pickcode=ep5", ua, cdn)
	time.Sleep(150 * time.Millisecond)
	if n := hits.Load(); n != 1 {
		t.Fatalf("upstream hits = %d, want only 1 (current episode)", n)
	}
	for i := 1; i <= episodes; i++ {
		if i == 5 {
			continue
		}
		if _, ok := lookupResolvedLink(srv.URL+"/strm/115/drive?pickcode=ep"+strconv.Itoa(i), ua); ok {
			t.Fatalf("episode %d should not be prewarmed", i)
		}
	}
}

// PlaybackInfo 缓存命中必须在查库之前返回：即使片源行暂时读不到，30 秒缓存仍可用。
func TestPlaybackInfoCacheHitBeforeSourceQuery(t *testing.T) {
	f := newUserFixtureWithConfig(t, nil)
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
		ID: "src1", ItemID: "m1", URL: "http://pansave.local/strm/115/drive?pickcode=m1", Container: "mkv",
	}); err != nil {
		t.Fatal(err)
	}

	ua := "SenPlayer/1.0"
	rr := f.doUA(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, ua, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("first playbackinfo status = %d: %s", rr.Code, rr.Body.String())
	}
	first := rr.Body.String()
	if _, err := f.env.db.Exec(`DELETE FROM media_sources WHERE item_id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	rr = f.doUA(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, ua, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("cached playbackinfo status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if rr.Body.String() != first {
		t.Fatalf("cached response changed:\nfirst=%s\nsecond=%s", first, rr.Body.String())
	}
}

func waitWarmIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		warmState.Lock()
		idle := !warmState.running && len(warmState.pending) == 0 && len(warmState.urgent) == 0
		warmState.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("warm queue did not become idle")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 剧集列表一次返回很多集时，单次请求最多预热 maxListDirectWarm 个片源，
// 不会把上千集全部排进后台解析。
func TestListPrewarmCap(t *testing.T) {
	activity.Reset()
	t.Cleanup(activity.Reset)
	waitWarmIdle(t)
	defer waitWarmIdle(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", "https://cdn.example"+r.URL.Path)
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
		c.PlaybackDirectURL = true
		c.PlaybackDirectURLAuto = true
	})
	lib, err := f.env.db.UpsertLibrary(context.Background(), "长剧", "/strm/长剧", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "长剧", SortName: "长剧"}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1}); err != nil {
		t.Fatal(err)
	}
	const total = 35
	for i := 1; i <= total; i++ {
		epID := "ep" + strconv.Itoa(i)
		if err := f.env.db.UpsertItem(context.Background(), &store.Item{
			ID: epID, LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
			Name: epID, SortName: epID, SeriesID: "s1", SeasonID: "se1",
			IndexNumber: i, ParentIndexNumber: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
			ID: "src-" + epID, ItemID: epID,
			URL: srv.URL + "/strm/115/drive?pickcode=" + epID, Container: "mkv",
		}); err != nil {
			t.Fatal(err)
		}
	}

	rr := f.doUA(http.MethodGet, "/Shows/s1/Episodes", nil, "SenPlayer/1.0", f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("episodes status = %d: %s", rr.Code, rr.Body.String())
	}
	waitWarmIdle(t)
	if n := hits.Load(); int(n) != maxListDirectWarm {
		t.Fatalf("warm hits = %d, want %d (capped)", n, maxListDirectWarm)
	}
}

// MediaPathStrm 生效时列表播放地址都指向 PanSave 反代，解析出的 CDN 直链
// 不会被使用；列表请求不能再往 PanSave 塞预热请求，否则会把起播的 STRM
// 解析堵在串行队列后面。
func TestListPrewarmSkippedUnderMediaPathStrm(t *testing.T) {
	waitWarmIdle(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", "https://cdn.example"+r.URL.Path)
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
		c.PlaybackDirectURL = true
		c.PlaybackDirectURLAuto = true
		c.MediaPathStrm = "true"
	})
	lib, err := f.env.db.UpsertLibrary(context.Background(), "长剧", "/strm/长剧", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "长剧", SortName: "长剧"}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		epID := "ep" + strconv.Itoa(i)
		if err := f.env.db.UpsertItem(context.Background(), &store.Item{
			ID: epID, LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
			Name: epID, SortName: epID, SeriesID: "s1", SeasonID: "se1",
			IndexNumber: i, ParentIndexNumber: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
			ID: "src-" + epID, ItemID: epID,
			URL: srv.URL + "/strm/115/drive?pickcode=" + epID, Container: "mkv",
		}); err != nil {
			t.Fatal(err)
		}
	}

	rr := f.doUA(http.MethodGet, "/Shows/s1/Episodes", nil, "SenPlayer/1.0", f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("episodes status = %d: %s", rr.Code, rr.Body.String())
	}
	waitWarmIdle(t)
	time.Sleep(100 * time.Millisecond)
	if n := hits.Load(); n != 0 {
		t.Fatalf("upstream hits under MediaPathStrm = %d, want 0", n)
	}
}

// 播放活动期间（最近 90 秒有播放上报）列表批量预热必须让路，不能继续往
// PanSave 塞 STRM 解析请求；播放空闲后队列恢复处理。
func TestListPrewarmPausesDuringPlayback(t *testing.T) {
	activity.Reset()
	t.Cleanup(activity.Reset)
	waitWarmIdle(t)
	defer waitWarmIdle(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", "https://cdn.example"+r.URL.Path)
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
		c.PlaybackDirectURL = true
		c.PlaybackDirectURLAuto = true
	})
	lib, err := f.env.db.UpsertLibrary(context.Background(), "长剧", "/strm/长剧", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "长剧", SortName: "长剧"}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		epID := "ep" + strconv.Itoa(i)
		if err := f.env.db.UpsertItem(context.Background(), &store.Item{
			ID: epID, LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
			Name: epID, SortName: epID, SeriesID: "s1", SeasonID: "se1",
			IndexNumber: i, ParentIndexNumber: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
			ID: "src-" + epID, ItemID: epID,
			URL: srv.URL + "/strm/115/drive?pickcode=" + epID, Container: "mkv",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 模拟正在播放：90 秒内有过播放上报。
	activity.Mark()
	rr := f.doUA(http.MethodGet, "/Shows/s1/Episodes", nil, "SenPlayer/1.0", f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("episodes status = %d: %s", rr.Code, rr.Body.String())
	}
	time.Sleep(800 * time.Millisecond)
	if n := hits.Load(); n != 0 {
		t.Fatalf("upstream hits during playback = %d, want 0 (paused)", n)
	}

	// 播放空闲后恢复预热。
	activity.Reset()
	waitWarmIdle(t)
	if n := hits.Load(); n != 3 {
		t.Fatalf("upstream hits after playback idle = %d, want 3", n)
	}
}

// 起播（Critical）不应被后台预热失败留下的负缓存挡住；后台仍遵守负缓存。
func TestCriticalResolveBypassesNegativeCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", "https://cdn.example/ok")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	raw := srv.URL + "/strm/115/drive?pickcode=neg"
	ua := "SenPlayer/1.0"
	key := raw + "\x00" + ua
	resolvedLinks.Lock()
	resolvedLinks.m[key] = resolvedLinkEntry{err: errors.New("warm timeout"), expires: time.Now().Add(30 * time.Second)}
	resolvedLinks.Unlock()
	t.Cleanup(func() {
		resolvedLinks.Lock()
		delete(resolvedLinks.m, key)
		resolvedLinks.Unlock()
	})

	if _, err := cachedResolveRedirect(context.Background(), raw, ua, nil, upstream.Background); err == nil {
		t.Fatal("background should still see the negative cache")
	}
	if hits.Load() != 0 {
		t.Fatalf("background hits = %d, want 0", hits.Load())
	}

	got, err := cachedResolveRedirect(context.Background(), raw, ua, nil, upstream.Critical)
	if err != nil {
		t.Fatalf("critical resolve err = %v", err)
	}
	if got != "https://cdn.example/ok" {
		t.Fatalf("critical resolve = %q, want CDN", got)
	}
	if hits.Load() != 1 {
		t.Fatalf("critical hits = %d, want 1", hits.Load())
	}
}

// 运维面板请求会刷新“管理员活跃”时间；无人访问超过窗口后后台统计轮询应跳过。
func TestAdminActiveWindow(t *testing.T) {
	f := newUserFixtureWithConfig(t, nil)
	if f.env.api.adminRecentlyActive(time.Now()) {
		t.Fatal("fresh handler should not be admin active")
	}
	rr := f.doUA(http.MethodGet, "/web/api/stats", nil, "", f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("stats status = %d: %s", rr.Code, rr.Body.String())
	}
	now := time.Now()
	if !f.env.api.adminRecentlyActive(now) {
		t.Fatal("admin API request should mark active")
	}
	if f.env.api.adminRecentlyActive(now.Add(adminIdleRefreshWindow + time.Second)) {
		t.Fatal("should be idle after window")
	}
}

func TestPlaybackProbeWaitCapped(t *testing.T) {
	h := &Handler{}
	if playbackProbeWaitMax != 3*time.Second || detailProbeWaitMax != 2*time.Second {
		t.Fatalf("waits = %v / %v, want 3s / 2s", playbackProbeWaitMax, detailProbeWaitMax)
	}
	h.cfg.ProbeSyncWait = 3 * time.Second
	if got := h.playbackProbeWait(); got != 3*time.Second {
		t.Fatalf("probe wait = %v, want 3s", got)
	}
	if got := h.detailProbeWait(); got != 2*time.Second {
		t.Fatalf("detail probe wait = %v, want 2s", got)
	}
	h.cfg.ProbeSyncWait = 5 * time.Second
	if got := h.playbackProbeWait(); got != 3*time.Second {
		t.Fatalf("probe wait = %v, want cap 3s", got)
	}
	if got := h.detailProbeWait(); got != 2*time.Second {
		t.Fatalf("detail probe wait = %v, want cap 2s", got)
	}
	h.cfg.ProbeSyncWait = 300 * time.Millisecond
	if got := h.playbackProbeWait(); got != 300*time.Millisecond {
		t.Fatalf("probe wait = %v, want 300ms", got)
	}
	if got := h.detailProbeWait(); got != 300*time.Millisecond {
		t.Fatalf("detail probe wait = %v, want 300ms", got)
	}
	h.cfg.ProbeSyncWait = 0
	if got := h.playbackProbeWait(); got != 0 {
		t.Fatalf("probe wait = %v, want 0 (disabled)", got)
	}
	if got := h.detailProbeWait(); got != 0 {
		t.Fatalf("detail probe wait = %v, want 0 (disabled)", got)
	}
}

// 原始地址直接 2xx（没有跳转）时也缓存结果，避免每次起播都再探测 CDN。
func TestCachedResolveCachesDirectNonRedirect(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	raw := srv.URL + "/strm/direct.mp4"
	ua := "SenPlayer/1.0"
	key := raw + "\x00" + ua
	t.Cleanup(func() {
		resolvedLinks.Lock()
		delete(resolvedLinks.m, key)
		resolvedLinks.Unlock()
	})

	for i := 0; i < 2; i++ {
		got, err := cachedResolveRedirect(context.Background(), raw, ua, nil, upstream.Critical)
		if err != nil || got != "" {
			t.Fatalf("call %d: got=%q err=%v, want empty/nil", i, got, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1 (second call should hit cache)", hits.Load())
	}
}
