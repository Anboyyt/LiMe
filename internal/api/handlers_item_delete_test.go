package api

import (
	"context"
	"net/http"
	"testing"

	"lime/internal/store"
)

func TestWebItemDeleteAdminOnly(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src1", ItemID: "m1", StrmPath: "/strm/m1.strm", URL: "http://x/m1",
	}); err != nil {
		t.Fatal(err)
	}

	if rr := f.do(http.MethodDelete, "/web/api/items/m1", nil, f.bobTok); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin delete = %d, want 403", rr.Code)
	}
	if rr := f.do(http.MethodDelete, "/web/api/items/nope", nil, f.adminTok); rr.Code != http.StatusNotFound {
		t.Fatalf("missing item delete = %d, want 404", rr.Code)
	}
	if rr := f.do(http.MethodDelete, "/web/api/items/m1", nil, f.adminTok); rr.Code != http.StatusNoContent {
		t.Fatalf("admin delete = %d: %s", rr.Code, rr.Body.String())
	}
	if rr := f.do(http.MethodGet, "/Items/m1", nil, f.adminTok); rr.Code != http.StatusNotFound {
		t.Fatalf("deleted item get = %d, want 404", rr.Code)
	}
}
