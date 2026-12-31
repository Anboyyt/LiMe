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

// 管理员 API Key + ?userId= 要按目标用户过滤演员；普通用户不能指定别人。
func TestPersonsScopedByUserId(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := env.db.CreateUser(context.Background(), "viewer", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	adminTok, _ := env.db.CreateToken(context.Background(), admin.ID, "admin-dev")
	viewerTok, _ := env.db.CreateToken(context.Background(), viewer.ID, "viewer-dev")

	libA, _ := env.db.UpsertLibrary(context.Background(), "A", "/strm/a", "movies")
	libB, _ := env.db.UpsertLibrary(context.Background(), "B", "/strm/b", "movies")
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, []string{libA.ID}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.EnsureItemPersonsIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "a1", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "a1", SortName: "a1",
			People: `[{"Name":"甲演员","Type":"Actor"}]`},
		{ID: "b1", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "b1", SortName: "b1",
			People: `[{"Name":"乙演员","Type":"Actor"}]`},
	} {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.db.BackfillPersonsFromItems(context.Background()); err != nil {
		t.Fatal(err)
	}

	get := func(path, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	// 管理员指定 viewer：只应看到 viewer 有权访问的库里的演员。
	rr := get("/Persons?userId="+viewer.ID, adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Items []struct{ Name string } `json:"Items"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &res)
	if len(res.Items) != 1 || res.Items[0].Name != "甲演员" {
		t.Fatalf("scoped persons = %+v", res.Items)
	}

	// 不传 userId：管理员看全部。
	rr = get("/Persons", adminTok)
	_ = json.Unmarshal(rr.Body.Bytes(), &res)
	if len(res.Items) != 2 {
		t.Fatalf("admin unscoped = %+v", res.Items)
	}

	// 管理员 Key + userId 查 Views 也要按目标用户的库权限收缩。
	rr = get("/Users/"+viewer.ID+"/Views?userId="+viewer.ID, adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("views status = %d", rr.Code)
	}
	var views struct {
		Items []struct{ Name string } `json:"Items"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &views)
	if len(views.Items) != 1 || views.Items[0].Name != "A" {
		t.Fatalf("scoped views = %+v", views.Items)
	}

	// 普通用户指定别人：403。
	rr = get("/Persons?userId="+admin.ID, viewerTok)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer impersonation status = %d", rr.Code)
	}
}

func TestIngestWebhookToken(t *testing.T) {
	env := newTestEnv(t)
	if err := env.db.SetSetting(context.Background(), ingestWebhookTokenKey, "tok-123"); err != nil {
		t.Fatal(err)
	}

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	if rr := post("/api/webhook/ingest?token=bad", `{"paths":["/strm/x"]}`); rr.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d", rr.Code)
	}
	if rr := post("/api/webhook/ingest?token=tok-123", `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("empty paths status = %d", rr.Code)
	}
	if rr := post("/api/webhook/ingest?token=tok-123", `{"paths":["/strm/x"]}`); rr.Code != http.StatusAccepted {
		t.Fatalf("valid status = %d: %s", rr.Code, rr.Body.String())
	}
}
