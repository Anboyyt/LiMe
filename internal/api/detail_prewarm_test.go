package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/dto"
	"lime/internal/store"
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
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", cdn)
		w.WriteHeader(http.StatusFound)
	}))
	defer upstream.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
		c.PlaybackDirectURL = true
		c.PlaybackDirectURLAuto = true
	})
	lib, err := f.env.db.UpsertLibrary("电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(&store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeMovie, Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(&store.MediaSource{
		ID: "src1", ItemID: "m1", URL: upstream.URL + "/strm/115/drive?pickcode=m1", Container: "mkv",
	}); err != nil {
		t.Fatal(err)
	}

	ua := "SenPlayer/1.0"
	raw := upstream.URL + "/strm/115/drive?pickcode=m1"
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
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Location", cdn)
		w.WriteHeader(http.StatusFound)
	}))
	defer upstream.Close()

	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.ResolveRedirect = true
		c.ResolveRedirectAuto = true
	})
	lib, err := f.env.db.UpsertLibrary("剧集", "/strm/剧集", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	mustUpsert := func(it *store.Item) {
		t.Helper()
		if err := f.env.db.UpsertItem(it); err != nil {
			t.Fatal(err)
		}
	}
	mustUpsert(&store.Item{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "长剧", SortName: "长剧"})
	mustUpsert(&store.Item{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1})
	const episodes = 30
	for i := 1; i <= episodes; i++ {
		epID := "ep" + strconv.Itoa(i)
		raw := upstream.URL + "/strm/115/drive?pickcode=" + epID
		mustUpsert(&store.Item{
			ID: epID, LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode,
			Name: epID, SortName: epID, SeriesID: "s1", SeasonID: "se1",
			IndexNumber: i, ParentIndexNumber: 1,
		})
		if err := f.env.db.UpsertMediaSource(&store.MediaSource{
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
	waitResolvedLink(t, upstream.URL+"/strm/115/drive?pickcode=ep5", ua, cdn)
	time.Sleep(150 * time.Millisecond)
	if n := hits.Load(); n != 1 {
		t.Fatalf("upstream hits = %d, want only 1 (current episode)", n)
	}
	for i := 1; i <= episodes; i++ {
		if i == 5 {
			continue
		}
		if _, ok := lookupResolvedLink(upstream.URL+"/strm/115/drive?pickcode=ep"+strconv.Itoa(i), ua); ok {
			t.Fatalf("episode %d should not be prewarmed", i)
		}
	}
}

// PlaybackInfo 缓存命中必须在查库之前返回：即使片源行暂时读不到，30 秒缓存仍可用。
func TestPlaybackInfoCacheHitBeforeSourceQuery(t *testing.T) {
	f := newUserFixtureWithConfig(t, nil)
	lib, err := f.env.db.UpsertLibrary("电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(&store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeMovie, Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(&store.MediaSource{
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
