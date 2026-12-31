package api

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"lime/internal/dto"
	"lime/internal/store"
)

func TestGenresFiltersAndItemMetadata(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影", TmdbID: "1", ProductionYear: 2024,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpdateItemMetadata(context.Background(), "m1", store.MetadataUpdate{
		Genres: `["动画","奇幻"]`,
		People: `[{"Name":"张三","Role":"主角","Type":"Actor"}]`,
	}); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Items/Filters", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("filters = %d: %s", rr.Code, rr.Body.String())
	}
	var filters struct {
		Genres []string
		Years  []int
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &filters); err != nil {
		t.Fatal(err)
	}
	if len(filters.Genres) != 2 || filters.Genres[0] != "动画" || len(filters.Years) != 1 || filters.Years[0] != 2024 {
		t.Fatalf("filters = %+v", filters)
	}

	rr = f.do(http.MethodGet, "/Genres", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("genres = %d: %s", rr.Code, rr.Body.String())
	}
	var genres dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &genres); err != nil {
		t.Fatal(err)
	}
	if genres.TotalRecordCount != 2 || len(genres.Items) != 2 || genres.Items[0].Type != "Genre" {
		t.Fatalf("genres = %+v", genres)
	}

	// 新版筛选接口：{Id, Name}，客户端拿 Id 走 GenreIds。
	rr = f.do(http.MethodGet, "/Items/Filters2", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("filters2 = %d: %s", rr.Code, rr.Body.String())
	}
	var filters2 struct {
		Genres []struct {
			Name string
			Id   string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &filters2); err != nil {
		t.Fatal(err)
	}
	if len(filters2.Genres) != 2 || len(filters2.Genres[0].Id) != 36 {
		t.Fatalf("filters2 = %+v (genre Id must be UUID form)", filters2)
	}
	genreID := ""
	for _, g := range filters2.Genres {
		if g.Name == "动画" {
			genreID = g.Id
		}
	}
	if genreID == "" {
		t.Fatalf("filters2 missing 动画: %+v", filters2.Genres)
	}

	// v1.9.31 之前缓存在客户端的 40 位 SHA1 类型 ID 也要继续能用。
	legacySum := sha1.Sum([]byte("genre:动画"))
	legacyID := hex.EncodeToString(legacySum[:])
	// 旧类型名 Sci-Fi & Fantasy 已被归一化成 科幻 + 奇幻，旧 ID 也要能解析。
	aliasSum := sha1.Sum([]byte("genre:Sci-Fi & Fantasy"))
	aliasID := hex.EncodeToString(aliasSum[:])

	// GenreIds、旧 SHA1 ID、管道分隔的 Genres、camelCase 别名和
	// 搜索词类型匹配都应该返回同一部片。
	for _, path := range []string{
		"/Items?Recursive=true&GenreIds=" + genreID,
		"/Items?Recursive=true&GenreIds=" + legacyID,
		"/Items?Recursive=true&GenreIds=" + aliasID,
		"/Items?Recursive=true&genreIds=" + genreID,
		"/Items?Recursive=true&Genres=" + url.QueryEscape("动画|奇幻"),
		"/Items?Recursive=true&SearchTerm=" + url.QueryEscape("动画"),
	} {
		rr = f.do(http.MethodGet, path, nil, f.adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", path, rr.Code, rr.Body.String())
		}
		var res dto.QueryResult
		if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.TotalRecordCount != 1 || len(res.Items) != 1 || res.Items[0].Id != "m1" {
			t.Fatalf("%s = total %d items %+v", path, res.TotalRecordCount, res.Items)
		}
	}

	// 解析不出来的 GenreId 必须返回空，不能退化成整库。
	rr = f.do(http.MethodGet, "/Items?Recursive=true&GenreIds=deadbeef", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("bad genre id = %d: %s", rr.Code, rr.Body.String())
	}
	var empty dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if empty.TotalRecordCount != 0 || len(empty.Items) != 0 {
		t.Fatalf("bad genre id returned %d items", len(empty.Items))
	}

	rr = f.do(http.MethodGet, "/Items/m1", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("item = %d: %s", rr.Code, rr.Body.String())
	}
	var item dto.BaseItemDto
	if err := json.Unmarshal(rr.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if len(item.Genres) != 2 || item.Genres[0] != "动画" ||
		len(item.People) != 1 || item.People[0].Name != "张三" || item.People[0].Id == "" {
		t.Fatalf("item metadata = %+v", item)
	}
}
