package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/store"
)

func fieldsEnv(t *testing.T) (*testEnv, string) {
	t.Helper()
	env, _, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/movies", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影", Overview: "一段简介",
		People: `[{"Name":"演员甲","Role":"主角","Type":"Actor","ImageTag":"abc"}]`,
	}); err != nil {
		t.Fatal(err)
	}
	return env, tok
}

func getItems(t *testing.T, env *testEnv, tok, query string) []map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/emby/Items?"+query, nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Items []map[string]any `json:"Items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res.Items
}

// 详情接口即使客户端没点名 People 也要带演员表：
// Hills 打开详情不传 Fields=People，拿空数组就不显示演职人员。
func TestItemDetailAlwaysIncludesPeople(t *testing.T) {
	env, tok := fieldsEnv(t)

	var item map[string]any
	getJSON(t, env, tok, "/Items/m1?Fields=Overview", &item)
	people, _ := item["People"].([]any)
	if len(people) != 1 {
		t.Fatalf("detail People = %v", item["People"])
	}
	if item["Overview"] != "一段简介" {
		t.Fatalf("Overview = %v", item["Overview"])
	}
}

// Fields 拆成多个同名参数时（Fields=Overview&Fields=People）要合并，不能只看第一个。
func TestItemFieldsRepeatedParams(t *testing.T) {
	env, tok := fieldsEnv(t)

	var item map[string]any
	getJSON(t, env, tok, "/Items/m1?Fields=Overview&Fields=People", &item)
	if item["Overview"] != "一段简介" {
		t.Fatalf("Overview = %v", item["Overview"])
	}
	if people, _ := item["People"].([]any); len(people) != 1 {
		t.Fatalf("People = %v", item["People"])
	}
}

// 没传 Fields 时保持历史行为，简介和演员表都返回。
func TestItemFieldsDefaultsToFull(t *testing.T) {
	env, tok := fieldsEnv(t)
	items := getItems(t, env, tok, "Recursive=true&IncludeItemTypes=Movie")
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	if items[0]["Overview"] != "一段简介" {
		t.Errorf("Overview = %v", items[0]["Overview"])
	}
	if people, _ := items[0]["People"].([]any); len(people) != 1 {
		t.Errorf("People = %v", items[0]["People"])
	}
}

// People 这类重字段按 Fields 裁剪；Overview 是默认字段必须始终返回
// （Flow 首页大图依赖它）。
func TestItemFieldsFiltersHeavyFields(t *testing.T) {
	env, tok := fieldsEnv(t)
	items := getItems(t, env, tok, "Recursive=true&IncludeItemTypes=Movie&Fields=Name")
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	if items[0]["Overview"] != "一段简介" {
		t.Errorf("Overview must always be returned, got %v", items[0]["Overview"])
	}
	people, ok := items[0]["People"].([]any)
	if !ok || len(people) != 0 {
		t.Errorf("People = %v, want empty array", items[0]["People"])
	}
	if items[0]["Name"] != "电影" {
		t.Errorf("Name = %v", items[0]["Name"])
	}

	items = getItems(t, env, tok, "Recursive=true&IncludeItemTypes=Movie&Fields=Overview")
	if items[0]["Overview"] != "一段简介" {
		t.Errorf("requested Overview missing: %v", items[0]["Overview"])
	}
	if people, _ := items[0]["People"].([]any); len(people) != 0 {
		t.Errorf("People should be empty, got %v", items[0]["People"])
	}
}
