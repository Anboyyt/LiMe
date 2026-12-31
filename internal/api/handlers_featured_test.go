package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"lime/internal/store"
)

// 首页大图候选：只返回有背景图的条目，按入库时间倒序，2:3 海报不算。
func TestWebFeaturedRequiresBackdrop(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1700000000, 0)
	items := []*store.Item{
		{ID: "m-old", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
			Name: "老片", SortName: "老片", ImagePath: "img/old.jpg", BackdropPath: "img/old-bd.jpg",
			CommunityRating: 9, CreatedAt: base.Add(-48 * time.Hour)},
		{ID: "m-new", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
			Name: "新片", SortName: "新片", ImagePath: "img/new.jpg", BackdropPath: "img/new-bd.jpg",
			CommunityRating: 5, CreatedAt: base},
		{ID: "m-poster", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
			Name: "只有海报", SortName: "只有海报", ImagePath: "img/poster.jpg",
			CommunityRating: 10, CreatedAt: base.Add(24 * time.Hour)},
	}
	for _, it := range items {
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}

	rr := f.do(http.MethodGet, "/web/api/featured?limit=8", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Items []struct {
			Id string `json:"Id"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2（无背景图应被排除）", len(res.Items))
	}
	if res.Items[0].Id != "m-new" {
		t.Fatalf("first = %s, want m-new（按入库时间倒序）", res.Items[0].Id)
	}
	if res.Items[1].Id != "m-old" {
		t.Fatalf("second = %s, want m-old", res.Items[1].Id)
	}
}

// 全库都没有背景图时返回空数组，前端直接不显示 hero。
func TestWebFeaturedEmptyWithoutBackdrop(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "只有海报", SortName: "只有海报", ImagePath: "img/poster.jpg",
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/web/api/featured", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Items []json.RawMessage `json:"Items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %d, want 0", len(res.Items))
	}
	if res.Items == nil {
		t.Fatal("Items 必须是 []，不能是 null")
	}
}
