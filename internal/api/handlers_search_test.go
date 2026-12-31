package api

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"lime/internal/store"
)

// Emby 客户端（VidHub / SenPlayer）的演员接口是 /People，
// 必须和 /Persons 返回同样的结构。
func TestPeopleAlias(t *testing.T) {
	env, tok := seedPersonsEnv(t)

	var res struct {
		Items            []map[string]any
		TotalRecordCount int
	}
	getJSON(t, env, tok, "/People?SearchTerm=Tom", &res)
	if res.TotalRecordCount != 1 || len(res.Items) != 1 {
		t.Fatalf("people total=%d items=%d, want 1", res.TotalRecordCount, len(res.Items))
	}
	if res.Items[0]["Name"] != "Tom Hanks" || res.Items[0]["Type"] != "Person" {
		t.Fatalf("person = %v", res.Items[0])
	}

	pid := store.PersonID("Tom Hanks")
	var person map[string]any
	getJSON(t, env, tok, "/People/"+pid, &person)
	if person["Id"] != pid || person["Name"] != "Tom Hanks" {
		t.Fatalf("people by id = %v", person)
	}

	getJSON(t, env, tok, "/People/"+url.PathEscape("Tom Hanks"), &person)
	if person["Name"] != "Tom Hanks" {
		t.Fatalf("people by name = %v", person)
	}
}

// Android TV 的演员分组会请求 /Items?IncludeItemTypes=Person。
// 演员不在 items 表里，必须转给 /Persons 的查询。
func TestItemsIncludePersonType(t *testing.T) {
	env, tok := seedPersonsEnv(t)

	var res struct {
		Items            []map[string]any
		TotalRecordCount int
	}
	getJSON(t, env, tok, "/Items?IncludeItemTypes=Person&SearchTerm=Tom", &res)
	if res.TotalRecordCount != 1 || len(res.Items) != 1 {
		t.Fatalf("person items total=%d items=%d, want 1", res.TotalRecordCount, len(res.Items))
	}
	if res.Items[0]["Type"] != "Person" || res.Items[0]["Name"] != "Tom Hanks" {
		t.Fatalf("person item = %v", res.Items[0])
	}

	// 不带搜索词时返回全部演员，不能退化成空。
	getJSON(t, env, tok, "/Items?IncludeItemTypes=Person&Limit=10", &res)
	if res.TotalRecordCount != 2 {
		t.Fatalf("all persons total=%d, want 2", res.TotalRecordCount)
	}
}

// /Search/Hints 同时承担媒体联想和人物搜索：
// - IncludePeople=true 时带人物 hint
// - 不传 IncludePeople 时只返回媒体（Jellyfin 默认）
func TestSearchHints(t *testing.T) {
	env, tok := seedPersonsEnv(t)

	var res struct {
		SearchHints      []map[string]any
		TotalRecordCount int
	}

	// 媒体命中：「汤姆」匹配《有汤姆》《无汤姆》《汤姆的剧》。
	getJSON(t, env, tok, "/Search/Hints?SearchTerm="+url.QueryEscape("汤姆"), &res)
	if len(res.SearchHints) != 3 || res.TotalRecordCount != 3 {
		t.Fatalf("media hints = %d total=%d, want 3", len(res.SearchHints), res.TotalRecordCount)
	}
	for _, h := range res.SearchHints {
		if h["Type"] == "Person" {
			t.Fatalf("unexpected person hint without IncludePeople: %v", h)
		}
		if h["ItemId"] == nil || h["Id"] == nil {
			t.Fatalf("hint missing ids: %v", h)
		}
	}

	// 人物命中：SearchTerm=Tom + IncludePeople=true。
	res.SearchHints = nil
	getJSON(t, env, tok, "/Search/Hints?SearchTerm=Tom&IncludePeople=true", &res)
	if len(res.SearchHints) != 1 || res.SearchHints[0]["Type"] != "Person" {
		t.Fatalf("person hints = %v", res.SearchHints)
	}
	if res.SearchHints[0]["Name"] != "Tom Hanks" {
		t.Fatalf("person hint = %v", res.SearchHints[0])
	}

	// IncludeMedia=false 时只返回人物。
	res.SearchHints = nil
	getJSON(t, env, tok, "/Search/Hints?SearchTerm=Tom&IncludePeople=true&IncludeMedia=false", &res)
	if len(res.SearchHints) != 1 || res.SearchHints[0]["Type"] != "Person" {
		t.Fatalf("person-only hints = %v", res.SearchHints)
	}

	// 只传 IncludeItemTypes=Person 的客户端也要拿到人物，且不能混进媒体。
	res.SearchHints = nil
	getJSON(t, env, tok, "/Search/Hints?SearchTerm=Tom&IncludeItemTypes=Person", &res)
	if len(res.SearchHints) != 1 || res.SearchHints[0]["Type"] != "Person" {
		t.Fatalf("IncludeItemTypes=Person hints = %v", res.SearchHints)
	}

	// Jellyfin 官方客户端发 camelCase，中间件要补成 PascalCase。
	res.SearchHints = nil
	getJSON(t, env, tok, "/Search/Hints?searchTerm=Tom&includePeople=true", &res)
	if len(res.SearchHints) != 1 || res.SearchHints[0]["Type"] != "Person" {
		t.Fatalf("camelCase hints = %v", res.SearchHints)
	}
}

// SenPlayer 搜索时把人物和媒体混在同一批 IncludeItemTypes 里，
// 必须把 Person 条目拼进同一个结果。
func TestItemsMixedPersonSearch(t *testing.T) {
	env, tok := seedPersonsEnv(t)
	if err := env.db.SetSetting(context.Background(), "search_person_fallback", "false"); err != nil {
		t.Fatal(err)
	}

	var res struct {
		Items            []map[string]any
		TotalRecordCount int
	}
	getJSON(t, env, tok, "/Items?Recursive=true&IncludeItemTypes=Movie,Series,Video,Person&Limit=50&SearchTerm="+
		url.QueryEscape("Tom Hanks"), &res)
	if res.TotalRecordCount != 1 || len(res.Items) != 1 {
		t.Fatalf("mixed total=%d items=%d, want 1 person", res.TotalRecordCount, len(res.Items))
	}
	if res.Items[0]["Type"] != "Person" || res.Items[0]["Name"] != "Tom Hanks" {
		t.Fatalf("mixed item = %v", res.Items[0])
	}

	// 兜底默认开启：同一请求会额外带出他的作品（1 人物 + 2 部片）。
	if err := env.db.SetSetting(context.Background(), "search_person_fallback", "true"); err != nil {
		t.Fatal(err)
	}
	getJSON(t, env, tok, "/Items?Recursive=true&IncludeItemTypes=Movie,Series,Video,Person&Limit=50&SearchTerm="+
		url.QueryEscape("Tom Hanks"), &res)
	if res.TotalRecordCount != 3 || len(res.Items) != 3 {
		t.Fatalf("fallback mixed total=%d items=%d, want 3", res.TotalRecordCount, len(res.Items))
	}

	// 搜标题时只返回媒体，不能混进人物。
	getJSON(t, env, tok, "/Items?Recursive=true&IncludeItemTypes=Movie,Series,Video,Person&Limit=50&SearchTerm="+
		url.QueryEscape("汤姆"), &res)
	if len(res.Items) != 3 {
		t.Fatalf("title search items = %d, want 3", len(res.Items))
	}
	for _, it := range res.Items {
		if it["Type"] == "Person" {
			t.Fatalf("unexpected person in title search: %v", it)
		}
	}
}

// 搜索兜底默认开启；关掉后搜索词精确等于演员名时不再返回其作品。
func TestSearchPersonFallback(t *testing.T) {
	env, tok := seedPersonsEnv(t)
	term := url.QueryEscape("Tom Hanks")
	path := "/Items?Recursive=true&SearchTerm=" + term

	var res struct {
		Items            []map[string]any
		TotalRecordCount int
	}
	if err := env.db.SetSetting(context.Background(), "search_person_fallback", "false"); err != nil {
		t.Fatal(err)
	}
	getJSON(t, env, tok, path, &res)
	if res.TotalRecordCount != 0 {
		t.Fatalf("fallback off total=%d, want 0", res.TotalRecordCount)
	}

	if err := env.db.SetSetting(context.Background(), "search_person_fallback", "true"); err != nil {
		t.Fatal(err)
	}
	getJSON(t, env, tok, path, &res)
	if res.TotalRecordCount != 2 {
		t.Fatalf("fallback on total=%d, want 2 (movie+series)", res.TotalRecordCount)
	}
	for _, it := range res.Items {
		if it["Id"] == "m2" {
			t.Fatalf("unrelated item leaked: %v", it)
		}
	}

	// 部分匹配不算：搜「Tom」不能把 Tom Hanks 的全部作品带出来。
	getJSON(t, env, tok, "/Items?Recursive=true&SearchTerm=Tom", &res)
	if res.TotalRecordCount != 0 {
		t.Fatalf("partial term total=%d, want 0", res.TotalRecordCount)
	}
}

// 兜底开关是面板设置，GET /web/api/settings 要把它带出来。
func TestSettingsExposePersonFallback(t *testing.T) {
	f := newUserFixture(t)

	var settings map[string]any
	getJSON(t, f.env, f.adminTok, "/web/api/settings", &settings)
	if v, ok := settings["SearchPersonFallback"].(bool); !ok || !v {
		t.Fatalf("SearchPersonFallback = %v, want true by default", settings["SearchPersonFallback"])
	}

	rr := f.do(http.MethodPut, "/web/api/settings", map[string]any{"SearchPersonFallback": false}, f.adminTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("put status = %d: %s", rr.Code, rr.Body.String())
	}
	getJSON(t, f.env, f.adminTok, "/web/api/settings", &settings)
	if v, _ := settings["SearchPersonFallback"].(bool); v {
		t.Fatalf("SearchPersonFallback after put = %v, want false", settings["SearchPersonFallback"])
	}
	rr = f.do(http.MethodPut, "/web/api/settings", map[string]any{"SearchPersonFallback": true}, f.adminTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("put on status = %d: %s", rr.Code, rr.Body.String())
	}
	getJSON(t, f.env, f.adminTok, "/web/api/settings", &settings)
	if v, _ := settings["SearchPersonFallback"].(bool); !v {
		t.Fatalf("SearchPersonFallback after put on = %v, want true", settings["SearchPersonFallback"])
	}
}

// 演员名同时能命中片名里的两个字时，默认应该片名优先；
// 老实现里演员作品和片名「包含」同档，会被 DateCreated/名称排到前面。
func TestSearchMatchOrderActorVsTitle(t *testing.T) {
	env, tok := seedPersonsEnv(t)
	lib, err := env.db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	seed := func(items []*store.Item, persons []store.PersonImage) {
		t.Helper()
		for _, it := range items {
			it.LibraryID = lib.LibraryID
			it.ParentID = lib.ParentID
			if err := env.db.UpsertItem(context.Background(), it); err != nil {
				t.Fatal(err)
			}
		}
		if err := env.db.UpsertPersons(context.Background(), persons); err != nil {
			t.Fatal(err)
		}
	}
	seed([]*store.Item{
		{ID: "t1", Type: store.TypeMovie, Name: "回忆成龙", SortName: "回忆成龙"},
		{ID: "a1", Type: store.TypeMovie, Name: "A计划", SortName: "A计划",
			People: `[{"Name":"成龙","Role":"主演","Type":"Actor"}]`},
	}, []store.PersonImage{{ID: store.PersonID("成龙"), Name: "成龙"}})

	var res struct {
		Items []map[string]any
	}
	path := "/Items?Recursive=true&SearchTerm=" + url.QueryEscape("成龙") +
		"&SortBy=SortName&SortOrder=Ascending"

	getJSON(t, env, tok, path, &res)
	if len(res.Items) != 2 || res.Items[0]["Name"] != "回忆成龙" {
		t.Fatalf("default title-first = %v, want 回忆成龙 first", res.Items)
	}

	if err := env.db.SetSetting(context.Background(), "search_match_order", "person"); err != nil {
		t.Fatal(err)
	}
	res.Items = nil
	getJSON(t, env, tok, path, &res)
	if len(res.Items) != 2 || res.Items[0]["Name"] != "A计划" {
		t.Fatalf("person-first = %v, want A计划 first", res.Items)
	}
}

// 三个字的演员名同样不能靠「同档 + 名称排序」压过片名包含。
func TestSearchMatchOrderThreeCharActor(t *testing.T) {
	env, tok := seedPersonsEnv(t)
	lib, err := env.db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "t2", LibraryID: lib.LibraryID, ParentID: lib.ParentID, Type: store.TypeMovie, Name: "致敬周星驰", SortName: "致敬周星驰"},
		{ID: "a2", LibraryID: lib.LibraryID, ParentID: lib.ParentID, Type: store.TypeMovie, Name: "B喜剧之王", SortName: "B喜剧之王",
			People: `[{"Name":"周星驰","Role":"主演","Type":"Actor"}]`},
	} {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.db.UpsertPersons(context.Background(), []store.PersonImage{{ID: store.PersonID("周星驰"), Name: "周星驰"}}); err != nil {
		t.Fatal(err)
	}

	var res struct {
		Items []map[string]any
	}
	path := "/Items?Recursive=true&SearchTerm=" + url.QueryEscape("周星驰") +
		"&SortBy=SortName&SortOrder=Ascending"
	getJSON(t, env, tok, path, &res)
	if len(res.Items) != 2 || res.Items[0]["Name"] != "致敬周星驰" {
		t.Fatalf("three-char title-first = %v, want 致敬周星驰 first", res.Items)
	}
}
