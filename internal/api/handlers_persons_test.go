package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/config"
	"lime/internal/dto"
	"lime/internal/store"
)

// 头像第一次从 TMDB 下载并落盘，第二次直接读缓存（源站已关闭也能返回）。
func TestPersonImageDownloadAndServe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xd9})
	}))

	h := &Handler{
		cfg: config.Config{DataDir: t.TempDir()},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	p := &store.PersonImage{ID: "abcdef0123456789abcdef0123456789", Name: "Test", ImageURL: srv.URL}

	rr := httptest.NewRecorder()
	h.servePersonImageFile(rr, httptest.NewRequest(http.MethodGet, "/", nil), p)
	if rr.Code != http.StatusOK {
		t.Fatalf("first status = %d: %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("content type = %q", ct)
	}

	srv.Close()

	rr = httptest.NewRecorder()
	h.servePersonImageFile(rr, httptest.NewRequest(http.MethodGet, "/", nil), p)
	if rr.Code != http.StatusOK || rr.Body.Len() != 4 {
		t.Fatalf("cached status = %d len = %d", rr.Code, rr.Body.Len())
	}
}

// 收藏页会请求 /Persons?IsFavorite=true。LiMe 没有人物收藏数据，
// 必须返回空，不能把全部演员当成收藏。
// NGi 会带 ParentId 只取单个媒体库的演员；不带时会把全站演员都取走，
// 大库超过 NGi 的 10 万分页上限就会报“分页结果不完整”。
func TestPersonsScopedByParentId(t *testing.T) {
	f := newUserFixture(t)
	libA, err := f.env.db.CreateLibrary(context.Background(), "库A", []string{t.TempDir()}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	libB, err := f.env.db.CreateLibrary(context.Background(), "库B", []string{t.TempDir()}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		lib  string
		id   string
		name string
	}{
		{libA.ID, "parent-a", "演员A"},
		{libB.ID, "parent-b", "演员B"},
	} {
		if err := f.env.db.UpsertPersons(context.Background(), []store.PersonImage{
			{ID: store.PersonID(x.name), Name: x.name},
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.env.db.UpsertItem(context.Background(), &store.Item{
			ID: x.id, LibraryID: x.lib, ParentID: x.lib, Type: store.TypeMovie,
			Name: x.name, SortName: x.name,
			People: `[{"Name":"` + x.name + `","Type":"Actor"}]`,
		}); err != nil {
			t.Fatal(err)
		}
	}

	rr := f.do(http.MethodGet, "/Persons?ParentId="+libA.ID, nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var res dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.TotalRecordCount != 1 || len(res.Items) != 1 || res.Items[0].Name != "演员A" {
		t.Fatalf("parent scoped persons = %+v", res)
	}
	if res.Items[0].DateCreated == "" {
		t.Fatal("DateCreated should be set for NGi recent ordering")
	}
}

func TestPersonsFavoriteReturnsEmpty(t *testing.T) {
	f := newUserFixture(t)
	if err := f.env.db.UpsertPersons(context.Background(), []store.PersonImage{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Actor A"},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "Actor B"},
	}); err != nil {
		t.Fatal(err)
	}
	// /Persons 只列有演员署名的条目，这里补一条带演员的媒体。
	lib, err := f.env.db.CreateLibrary(context.Background(), "person-test", []string{t.TempDir()}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "person-test-movie", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "person test", SortName: "person test",
		People: `[{"Name":"Actor A","Type":"Actor"},{"Name":"Actor B","Type":"Actor"}]`,
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Persons?IsFavorite=true", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("favorite status = %d", rr.Code)
	}
	var res dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.TotalRecordCount != 0 || len(res.Items) != 0 {
		t.Fatalf("favorite persons = %+v", res)
	}

	// 不带收藏条件时仍然返回全部演员（演员浏览页）。
	rr = f.do(http.MethodGet, "/Persons?Limit=10", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("list status = %d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.TotalRecordCount != 2 {
		t.Fatalf("all persons total = %d", res.TotalRecordCount)
	}
}
