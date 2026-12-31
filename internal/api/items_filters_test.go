package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"lime/internal/store"
)

func TestItemsEmbyCompatFilters(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "库", "/strm/lib", "mixed")
	if err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "剧 A", SortName: "剧 A"},
		{ID: "e1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeEpisode, Name: "第 1 集",
			SortName: "0001", SeriesID: "s1", SeasonID: "s1", IndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeEpisode, Name: "第 2 集",
			SortName: "0002", SeriesID: "s1", SeasonID: "s1", IndexNumber: 2},
		{ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "电影",
			SortName: "电影", TmdbID: "310818"},
	}
	for _, it := range items {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}

	get := func(rawQuery string) (int, []map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/Items?"+rawQuery, nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", rawQuery, rr.Code, rr.Body.String())
		}
		var res struct {
			Items []map[string]any `json:"Items"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return rr.Code, res.Items
	}

	// SeriesId：只返回该剧的集。
	_, eps := get("SeriesId=s1&IncludeItemTypes=Episode&Recursive=true")
	if len(eps) != 2 {
		t.Fatalf("SeriesId episodes = %d: %+v", len(eps), eps)
	}
	for _, ep := range eps {
		if ep["SeriesId"] != "s1" {
			t.Fatalf("SeriesId leaked: %+v", ep)
		}
	}

	// AnyProviderIdEquals=tmdb.<id>：精确定位。
	_, byTmdb := get("AnyProviderIdEquals=" + url.QueryEscape("tmdb.310818") + "&Recursive=true")
	if len(byTmdb) != 1 || byTmdb[0]["Id"] != "m1" {
		t.Fatalf("tmdb filter = %+v", byTmdb)
	}
	// 不认识的 provider 不能退化成整库。
	_, none := get("AnyProviderIdEquals=imdb.tt123&Recursive=true")
	if len(none) != 0 {
		t.Fatalf("unknown provider returned %d items", len(none))
	}

	// Emby 入库通知依赖 DateModified/DateLastSaved 非空。
	_, all := get("Recursive=true")
	if len(all) == 0 {
		t.Fatal("no items")
	}
	for _, it := range all {
		if it["DateModified"] == nil || it["DateModified"] == "" {
			t.Fatalf("DateModified empty: %+v", it)
		}
		if it["DateLastSaved"] == nil || it["DateLastSaved"] == "" {
			t.Fatalf("DateLastSaved empty: %+v", it)
		}
	}
}
