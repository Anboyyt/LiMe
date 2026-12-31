package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lime/internal/store"
)

func TestWebSegmentTargetsListAndAdd(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "segadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	lib, err := env.db.CreateLibrary(context.Background(), "测试库", []string{t.TempDir()}, "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "测试剧", SortName: "测试剧"},
		{ID: "e1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeEpisode, Name: "第 1 集", SeriesID: "s1", IndexNumber: 1, ParentIndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeEpisode, Name: "第 2 集", SeriesID: "s1", IndexNumber: 2, ParentIndexNumber: 1},
	}
	for _, it := range items {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert item %s: %v", it.ID, err)
		}
	}
	for _, id := range []string{"e1", "e2"} {
		if err := env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
			ID: "src-" + id, ItemID: id, URL: "http://example/" + id,
		}); err != nil {
			t.Fatalf("upsert source %s: %v", id, err)
		}
	}

	do := func(method, path, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, path, nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
		}
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	rr := do(http.MethodGet, "/web/api/segments/series?q=测试&limit=10", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("search status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var search struct {
		Series []store.SeriesHit
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &search); err != nil {
		t.Fatal(err)
	}
	if len(search.Series) != 1 || search.Series[0].PendingSeasons != 1 {
		t.Fatalf("search = %+v, want one series with 1 pending season", search.Series)
	}

	rr = do(http.MethodPost, "/web/api/segments/targets", `{"SeriesIds":["s1"]}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("add status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var added struct {
		Added, Series, Skipped int
		Enabled                bool
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	if added.Added != 1 || added.Series != 1 || added.Skipped != 0 {
		t.Fatalf("add = %+v, want Added=1 Series=1 Skipped=0", added)
	}

	rr = do(http.MethodGet, "/web/api/segments/targets", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var list struct {
		Queued  int
		Targets []store.SegmentTargetInfo
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Queued != 1 || len(list.Targets) != 1 ||
		list.Targets[0].SeriesName != "测试剧" || list.Targets[0].Season != 1 ||
		list.Targets[0].Status != "queued" {
		t.Fatalf("list = %+v", list)
	}

	// 每一集都有 Intro 和 Outro 才算覆盖完成；只看一集不够。
	for _, id := range []string{"e1", "e2"} {
		if err := env.db.ReplaceMediaSegments(context.Background(), id, []store.MediaSegment{
			{ItemID: id, Type: store.SegmentIntro, StartTicks: 1, EndTicks: 2, Source: "chapter"},
			{ItemID: id, Type: store.SegmentOutro, StartTicks: 8, EndTicks: 9, Source: "chapter"},
		}, "chapter", ""); err != nil {
			t.Fatal(err)
		}
	}
	rr = do(http.MethodPost, "/web/api/segments/targets", `{"SeriesIds":["s1"]}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("add covered status = %d, body = %s", rr.Code, rr.Body.String())
	}
	added = struct {
		Added, Series, Skipped int
		Enabled                bool
	}{}
	if err := json.Unmarshal(rr.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	if added.Added != 0 || added.Skipped != 1 {
		t.Fatalf("add covered = %+v, want Added=0 Skipped=1", added)
	}
}
