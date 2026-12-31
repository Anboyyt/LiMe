package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"lime/internal/dto"
	"lime/internal/store"
)

// 管理类接口必须要求管理员，普通用户返回 403。
func TestAdminOnlyManagementEndpoints(t *testing.T) {
	f := newUserFixture(t)

	paths := []string{
		"/Library/Refresh",
		"/Library/Media/Updated",
		"/web/api/scan",
		"/web/api/scrape",
	}
	for _, p := range paths {
		if rr := f.do(http.MethodPost, p, nil, f.bobTok); rr.Code != http.StatusForbidden {
			t.Errorf("%s non-admin = %d, want 403", p, rr.Code)
		}
	}
}

// 普通用户拉 /Users 只能看到自己。
func TestListUsersScopedForNonAdmin(t *testing.T) {
	f := newUserFixture(t)

	rr := f.do(http.MethodGet, "/Users", nil, f.bobTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var users []struct{ Name string }
	if err := json.Unmarshal(rr.Body.Bytes(), &users); err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Name != "bob" {
		t.Fatalf("users = %+v, want only bob", users)
	}

	rr = f.do(http.MethodGet, "/Users", nil, f.adminTok)
	if err := json.Unmarshal(rr.Body.Bytes(), &users); err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 {
		t.Fatalf("admin sees %d users, want 2", len(users))
	}
}

// 普通用户配置库权限后，/Views 只返回授权的库。
func TestLibraryAccessScoping(t *testing.T) {
	f := newUserFixture(t)

	lib1, err := f.env.db.CreateLibrary(context.Background(), "库一", []string{"/tmp/lib1"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	lib2, err := f.env.db.CreateLibrary(context.Background(), "库二", []string{"/tmp/lib2"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	for i, lib := range []*store.Library{lib1, lib2} {
		if err := f.env.db.UpsertItem(context.Background(), &store.Item{
			ID: "m" + strconv.Itoa(i), LibraryID: lib.ID, ParentID: lib.ID,
			Type: store.TypeMovie, Name: "电影" + strconv.Itoa(i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 未配置：默认两个库都可见。
	rr := f.do(http.MethodGet, "/Users/"+f.bob.ID+"/Views", nil, f.bobTok)
	var views dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views.Items) != 2 {
		t.Fatalf("default views = %d, want 2", len(views.Items))
	}

	// 只授权库一。
	if err := f.env.db.SetLibraryAccess(context.Background(), f.bob.ID, []string{lib1.ID}); err != nil {
		t.Fatal(err)
	}
	rr = f.do(http.MethodGet, "/Users/"+f.bob.ID+"/Views", nil, f.bobTok)
	if err := json.Unmarshal(rr.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views.Items) != 1 || views.Items[0].Id != lib1.ID {
		t.Fatalf("scoped views = %+v", views.Items)
	}

	// 统计接口也只算授权的库。
	rr = f.do(http.MethodGet, "/Items/Counts", nil, f.bobTok)
	var counts map[string]int
	if err := json.Unmarshal(rr.Body.Bytes(), &counts); err != nil {
		t.Fatal(err)
	}
	if counts["MovieCount"] != 1 {
		t.Fatalf("scoped MovieCount = %d, want 1", counts["MovieCount"])
	}
}

// 家长控制：受限用户看不到超过最高分级的条目，详情也返回 404。
func TestParentalRatingScoping(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.CreateLibrary(context.Background(), "电影", []string{"/tmp/movies"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "g", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "G"},
		{ID: "pg13", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "PG13"},
		{ID: "r", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "R"},
		{ID: "none", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "None"},
	} {
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	_ = f.env.db.UpdateItemRating(context.Background(), "g", "G")
	_ = f.env.db.UpdateItemRating(context.Background(), "pg13", "PG-13")
	_ = f.env.db.UpdateItemRating(context.Background(), "r", "R")

	if err := f.env.db.SetUserMaxRating(context.Background(), f.bob.ID, 3); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Items?ParentId="+lib.ID+"&Recursive=true", nil, f.bobTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var res dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.TotalRecordCount != 3 {
		t.Fatalf("total = %d, want 3 (R hidden)", res.TotalRecordCount)
	}
	for _, it := range res.Items {
		if it.Id == "r" {
			t.Fatal("R-rated item should be hidden")
		}
	}

	if rr := f.do(http.MethodGet, "/Items/r", nil, f.bobTok); rr.Code != http.StatusNotFound {
		t.Fatalf("R detail = %d, want 404", rr.Code)
	}
	if rr := f.do(http.MethodGet, "/Items/r", nil, f.adminTok); rr.Code != http.StatusOK {
		t.Fatalf("admin R detail = %d, want 200", rr.Code)
	}
}

// 播放进度上报也要校验库权限，不能给看不到的条目写状态。
func TestProgressRejectsInaccessibleLibrary(t *testing.T) {
	f := newUserFixture(t)
	lib1, err := f.env.db.CreateLibrary(context.Background(), "库一", []string{"/tmp/lib1"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	lib2, err := f.env.db.CreateLibrary(context.Background(), "库二", []string{"/tmp/lib2"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "hidden", LibraryID: lib2.ID, ParentID: lib2.ID,
		Type: store.TypeMovie, Name: "隐藏电影", SortName: "隐藏电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.SetLibraryAccess(context.Background(), f.bob.ID, []string{lib1.ID}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodPost, "/Sessions/Playing",
		map[string]any{"ItemId": "hidden", "PositionTicks": 100}, f.bobTok)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("progress on hidden item = %d, want 404", rr.Code)
	}
	if states, _ := f.env.db.Playstates(context.Background(), f.bob.ID, []string{"hidden"}); len(states) != 0 {
		t.Fatal("playstate should not be written for inaccessible item")
	}

	// 授权后恢复正常。
	if err := f.env.db.SetLibraryAccess(context.Background(), f.bob.ID, []string{lib1.ID, lib2.ID}); err != nil {
		t.Fatal(err)
	}
	rr = f.do(http.MethodPost, "/Sessions/Playing",
		map[string]any{"ItemId": "hidden", "PositionTicks": 100}, f.bobTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("progress after grant = %d, want 204", rr.Code)
	}
}

// 图片接口：匿名仍可读（客户端 <img> 不带 token），但无效 token 不能被放行。
func TestImageRejectsInvalidToken(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.CreateLibrary(context.Background(), "库", []string{"/tmp/lib"}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	rel := "images/p.jpg"
	full := filepath.Join(f.env.cfg.DataDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("JPEGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "p1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeMovie, Name: "片", SortName: "片", ImagePath: rel,
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/Items/p1/Images/Primary", nil)
	req.Header.Set("X-Emby-Token", "bogus-token")
	rr := httptest.NewRecorder()
	f.env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("invalid token image = %d, want 404", rr.Code)
	}

	rr = f.do(http.MethodGet, "/Items/p1/Images/Primary", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("anonymous image = %d, want 200", rr.Code)
	}
}
