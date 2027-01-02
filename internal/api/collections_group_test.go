package api

import (
	"context"
	"net/http"
	"testing"

	"lime/internal/store"
)

// 电影库列表按 Emby GroupItemsIntoCollections / Jellyfin collapseBoxSetItems
// 把合集成员折叠成合集条目：默认跟随服务端开关（默认开启），客户端显式传参优先，
// 单成员/隐藏合集不参与折叠，分页按折叠后的列表计算。
func TestCollectionGroupedLibraryListing(t *testing.T) {
	env, viewer, vtok := newAuthedEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "groupadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	atok, err := env.db.CreateToken(context.Background(), admin.ID, "dev")
	if err != nil {
		t.Fatal(err)
	}
	libA, err := env.db.UpsertLibrary(context.Background(), "A", "/strm/a", "movies")
	if err != nil {
		t.Fatal(err)
	}
	libB, err := env.db.UpsertLibrary(context.Background(), "B", "/strm/b", "movies")
	if err != nil {
		t.Fatal(err)
	}
	libTV, err := env.db.UpsertLibrary(context.Background(), "TV", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*store.Item{
		{ID: "a1", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "Alpha One", SortName: "Alpha One", ProductionYear: 2001, PremiereDate: "2001-01-01"},
		{ID: "a2", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "Alpha Two", SortName: "Alpha Two", ProductionYear: 2002, PremiereDate: "2002-01-01"},
		{ID: "a4", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "Mid Movie", SortName: "Mid Movie", ProductionYear: 2004, PremiereDate: "2004-01-01"},
		{ID: "a3", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "Zeta Solo", SortName: "Zeta Solo", ProductionYear: 2003, PremiereDate: "2003-01-01"},
		{ID: "b1", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "Beta One", SortName: "Beta One", PremiereDate: "2011-01-01"},
		{ID: "b2", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "Beta Two", SortName: "Beta Two", PremiereDate: "2012-01-01"},
		{ID: "t1", LibraryID: libTV.ID, ParentID: libTV.ID, Type: store.TypeSeries, Name: "Show T1", SortName: "Show T1"},
	} {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	colAlpha, err := env.db.CreateManualCollection(context.Background(), "Alpha合集", "", []string{"a1", "a2"})
	if err != nil {
		t.Fatal(err)
	}
	// 只有 1 部成员的合集对客户端不可见，不参与折叠。
	if _, err := env.db.CreateManualCollection(context.Background(), "Zeta单部", "", []string{"a3"}); err != nil {
		t.Fatal(err)
	}
	colBeta, err := env.db.CreateManualCollection(context.Background(), "Beta合集", "", []string{"b1", "b2"})
	if err != nil {
		t.Fatal(err)
	}

	type listedItem struct {
		ID   string
		Type string
	}
	list := func(query, token string) ([]listedItem, int) {
		t.Helper()
		res := colDecode(t, colDo(t, env, http.MethodGet, query, token, ""))
		raw := colItems(t, res)
		out := make([]listedItem, 0, len(raw))
		for _, it := range raw {
			out = append(out, listedItem{ID: it["Id"].(string), Type: it["Type"].(string)})
		}
		total, _ := res["TotalRecordCount"].(float64)
		return out, int(total)
	}
	baseA := "/Items?ParentId=" + libA.ID + "&Recursive=true&IncludeItemTypes=Movie&SortBy=SortName&SortOrder=Ascending"
	wantGrouped := []listedItem{{ID: colAlpha.ID, Type: "BoxSet"}, {ID: "a4", Type: "Movie"}, {ID: "a3", Type: "Movie"}}
	check := func(name string, got []listedItem, total int, want []listedItem, wantTotal int) {
		t.Helper()
		if total != wantTotal {
			t.Fatalf("%s: total = %d, want %d (items=%v)", name, total, wantTotal, got)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: items = %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: items = %v, want %v", name, got, want)
			}
		}
	}
	wantRaw := []listedItem{{ID: "a1", Type: "Movie"}, {ID: "a2", Type: "Movie"}, {ID: "a4", Type: "Movie"}, {ID: "a3", Type: "Movie"}}

	// 默认（服务端开关开启、客户端未传参）：a1/a2 折叠成 Alpha合集，a4/a3 保留；
	// a3 的单部合集不可见，a3 仍以影片出现。
	got, total := list(baseA, atok)
	check("default grouped", got, total, wantGrouped, 3)

	// 合集条目带 ChildCount，客户端用它显示「N 部」。
	detail := colDecode(t, colDo(t, env, http.MethodGet, baseA, atok, ""))
	if items := colItems(t, detail); len(items) != 3 || items[0]["Name"] != "Alpha合集" || items[0]["ChildCount"].(float64) != 2 {
		t.Fatalf("grouped collection tile mismatch: %v", items)
	}

	// 显式关闭：Jellyfin collapseBoxSetItems=false / Emby GroupItemsIntoCollections=false。
	got, total = list(baseA+"&collapseBoxSetItems=false", atok)
	check("collapseBoxSetItems=false", got, total, wantRaw, 4)
	got, total = list(baseA+"&GroupItemsIntoCollections=false", atok)
	check("GroupItemsIntoCollections=false", got, total, wantRaw, 4)
	// Emby 兼容写法：旧参数 CollapseBoxSetItems=false + 新参数 true，以新参数为准。
	got, total = list(baseA+"&CollapseBoxSetItems=false&GroupItemsIntoCollections=true", atok)
	check("GroupItemsIntoCollections overrides legacy param", got, total, wantGrouped, 3)
	// 旧客户端只带 CollapseBoxSetItems=true；参数名大小写不敏感。
	got, total = list(baseA+"&CollapseBoxSetItems=true", atok)
	check("legacy CollapseBoxSetItems=true", got, total, wantGrouped, 3)
	got, total = list(baseA+"&groupitemsintocollections=True", atok)
	check("case-insensitive param", got, total, wantGrouped, 3)
	// 显式排除 BoxSet 的客户端不折叠，避免把合集条目塞进只想要影片的结果。
	got, total = list(baseA+"&ExcludeItemTypes=BoxSet", atok)
	check("exclude BoxSet", got, total, wantRaw, 4)

	// 分页按折叠后的列表：第 2、3 条分别是 a4、a3。
	got, total = list(baseA+"&StartIndex=1&Limit=1", atok)
	check("paging page 2", got, total, wantGrouped[1:2], 3)
	got, total = list(baseA+"&StartIndex=2&Limit=1", atok)
	check("paging page 3", got, total, wantGrouped[2:3], 3)
	// 不指定 IncludeItemTypes 也生效。
	got, total = list("/Items?ParentId="+libA.ID+"&Recursive=true&SortBy=SortName&SortOrder=Ascending", atok)
	check("no type filter", got, total, wantGrouped, 3)

	// 过滤条件命中合集内任意一部影片时输出合集条目。
	got, total = list(baseA+"&Years=2002", atok)
	check("year filter", got, total, []listedItem{{ID: colAlpha.ID, Type: "BoxSet"}}, 1)

	// 收藏页：有些播放器会带 ParentId=电影库 + Filters=IsFavorite 查收藏，
	// 这是按用户状态列条目而不是浏览电影库，必须原样返回被收藏的影片，
	// 不能把只收藏了其中一部的合集折叠出来（否则收藏页显示成合集）。
	if err := env.db.SetFavorite(context.Background(), admin.ID, "a1", true); err != nil {
		t.Fatal(err)
	}
	favWant := []listedItem{{ID: "a1", Type: "Movie"}}
	got, total = list(baseA+"&Filters=IsFavorite", atok)
	check("favorites filter", got, total, favWant, 1)
	got, total = list(baseA+"&IsFavorite=true", atok)
	check("IsFavorite param", got, total, favWant, 1)
	// 客户端显式要求分组也不折叠收藏列表。
	got, total = list(baseA+"&Filters=IsFavorite&collapseBoxSetItems=true", atok)
	check("favorites with explicit grouping", got, total, favWant, 1)
	// 播放器收藏页常见的 /Users/{id}/Items 入口同样不折叠。
	got, total = list("/Users/"+admin.ID+"/Items?ParentId="+libA.ID+"&Recursive=true&IncludeItemTypes=Movie&Filters=IsFavorite&SortBy=SortName&SortOrder=Ascending", atok)
	check("favorites via user items", got, total, favWant, 1)
	// /Users/{id}/FavoriteItems 也返回被收藏的影片本身。
	got, total = list("/Users/"+admin.ID+"/FavoriteItems", atok)
	if total != 1 || len(got) != 1 || got[0] != favWant[0] {
		t.Fatalf("FavoriteItems = %v / %d", got, total)
	}

	// 已看 / 未看同样是按用户状态列条目：已看只出已看影片，未看不会把没看过的
	// 同合集影片折进来。
	if err := env.db.SetPlayed(context.Background(), admin.ID, "a1", true); err != nil {
		t.Fatal(err)
	}
	got, total = list(baseA+"&IsPlayed=true", atok)
	check("played filter", got, total, favWant, 1)
	got, total = list(baseA+"&IsPlayed=false", atok)
	check("unplayed filter", got, total, []listedItem{{ID: "a2", Type: "Movie"}, {ID: "a4", Type: "Movie"}, {ID: "a3", Type: "Movie"}}, 3)

	// 服务端设置关闭后默认不折叠，但客户端显式 true 仍折叠。
	rr := colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsGroupInLibrary":false}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("save setting status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got, total = list(baseA, atok)
	check("setting off", got, total, wantRaw, 4)
	got, total = list(baseA+"&collapseBoxSetItems=true", atok)
	check("setting off + explicit true", got, total, wantGrouped, 3)
	colList := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?limit=1", atok, ""))
	if colList["CollectionsGroupInLibrary"] != false {
		t.Fatalf("collections api CollectionsGroupInLibrary = %v, want false", colList["CollectionsGroupInLibrary"])
	}
	rr = colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsGroupInLibrary":true}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("re-enable setting status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got, total = list(baseA, atok)
	check("setting re-enabled", got, total, wantGrouped, 3)

	// 隐藏合集不参与折叠。
	if err := env.db.SetCollectionHidden(context.Background(), colAlpha.ID, true); err != nil {
		t.Fatal(err)
	}
	got, total = list(baseA, atok)
	check("hidden collection", got, total, wantRaw, 4)
	if err := env.db.SetCollectionHidden(context.Background(), colAlpha.ID, false); err != nil {
		t.Fatal(err)
	}

	// 受限账号：只看得到有权限库里的合集；按库 B 折叠出 Beta合集。
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, []string{libB.ID}); err != nil {
		t.Fatal(err)
	}
	got, total = list("/Items?ParentId="+libB.ID+"&Recursive=true&IncludeItemTypes=Movie&SortBy=SortName&SortOrder=Ascending", vtok)
	check("viewer library B", got, total, []listedItem{{ID: colBeta.ID, Type: "BoxSet"}}, 1)
	if got, total = list(baseA, vtok); len(got) != 0 || total != 0 {
		t.Fatalf("viewer unauthorized library A = %v / %d", got, total)
	}

	// 显式查 BoxSet 列表仍是合集列表，不受电影分组影响。
	got, total = list("/Items?ParentId="+libA.ID+"&IncludeItemTypes=BoxSet", atok)
	if total != 1 || len(got) != 1 || got[0].ID != colAlpha.ID || got[0].Type != "BoxSet" {
		t.Fatalf("BoxSet-only query = %v / %d", got, total)
	}
	// 剧集库与剧集查询不受影响。
	got, total = list("/Items?ParentId="+libTV.ID+"&Recursive=true&IncludeItemTypes=Series", atok)
	if total != 1 || len(got) != 1 || got[0].ID != "t1" {
		t.Fatalf("tv library query = %v / %d", got, total)
	}
}
