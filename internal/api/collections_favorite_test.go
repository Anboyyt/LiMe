package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"lime/internal/store"
)

// 播放器（如 SenPlayer）的收藏页会按 IncludeItemTypes=BoxSet + Filters=IsFavorite
// 查收藏合集。合集不在 items 表、收藏也不在 playstates，以前这两条路径都拿不到
// 收藏状态，FavoriteOnly 被忽略，收藏页就冒出了全库所有合集。
func TestCollectionFavoritesOnlyListFavorited(t *testing.T) {
	env, viewer, vtok := newAuthedEnv(t)
	ctx := context.Background()
	hash, _ := store.HashPassword("pw")
	other, err := env.db.CreateUser(ctx, "other", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	otok, err := env.db.CreateToken(ctx, other.ID, "dev")
	if err != nil {
		t.Fatal(err)
	}

	lib, err := env.db.UpsertLibrary(ctx, "A", "/strm/a", "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*store.Item{
		{ID: "cf1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "收藏合集甲1", SortName: "甲1", PremiereDate: "2001-01-01"},
		{ID: "cf2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "收藏合集甲2", SortName: "甲2", PremiereDate: "2002-01-01"},
		{ID: "cf3", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "收藏合集乙1", SortName: "乙1", PremiereDate: "2003-01-01"},
		{ID: "cf4", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "收藏合集乙2", SortName: "乙2", PremiereDate: "2004-01-01"},
	} {
		if err := env.db.UpsertItem(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// 普通收藏一部电影：收藏页仍要正常返回它。
	if err := env.db.SetFavorite(ctx, viewer.ID, "cf1", true); err != nil {
		t.Fatal(err)
	}
	c1, err := env.db.CreateManualCollection(ctx, "合集甲", "", []string{"cf1", "cf2"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := env.db.CreateManualCollection(ctx, "合集乙", "", []string{"cf3", "cf4"})
	if err != nil {
		t.Fatal(err)
	}

	favPaths := []string{
		"/Items?IncludeItemTypes=BoxSet&Filters=IsFavorite",
		"/Users/" + viewer.ID + "/Items?IncludeItemTypes=BoxSet&Filters=IsFavorite",
		"/Users/" + viewer.ID + "/Items?IncludeItemTypes=BoxSet&IsFavorite=true",
		"/Items?ParentId=collections&Filters=IsFavorite",
		"/Items?ParentId=" + lib.ID + "&IncludeItemTypes=BoxSet&Filters=IsFavorite",
		"/Users/" + viewer.ID + "/FavoriteItems?IncludeItemTypes=BoxSet",
		"/Users/" + viewer.ID + "/FavoriteItems?ParentId=collections",
	}
	listIDs := func(path, tok string) ([]string, float64) {
		t.Helper()
		got := colDecode(t, colDo(t, env, http.MethodGet, path, tok, ""))
		ids := make([]string, 0, 4)
		for _, it := range colItems(t, got) {
			ids = append(ids, it["Id"].(string))
		}
		total, _ := got["TotalRecordCount"].(float64)
		return ids, total
	}

	// 没收藏任何合集：这些查询都必须为空，不能返回全库合集。
	for _, path := range favPaths {
		if ids, total := listIDs(path, vtok); len(ids) != 0 || total != 0 {
			t.Fatalf("%s before bookmark = %v (total %v), want empty", path, ids, total)
		}
	}
	// 不带收藏筛选的合集列表不受影响。
	if ids, total := listIDs("/Items?IncludeItemTypes=BoxSet", vtok); len(ids) != 2 || total != 2 {
		t.Fatalf("all collections = %v (total %v), want 2", ids, total)
	}
	// 普通电影收藏仍在（收藏页的电影分区）。
	movies, _ := listIDs("/Users/"+viewer.ID+"/Items?IncludeItemTypes=Movie&Recursive=true&Filters=IsFavorite", vtok)
	if len(movies) != 1 || movies[0] != "cf1" {
		t.Fatalf("favorite movies = %v, want cf1", movies)
	}

	// 播放器常用的收藏开关：POST /Users/{userId}/FavoriteItems/{collectionId}。
	rr := colDo(t, env, http.MethodPost, "/Users/"+viewer.ID+"/FavoriteItems/"+c1.ID, vtok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("favorite collection status = %d body = %s", rr.Code, rr.Body.String())
	}
	var ud map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &ud); err != nil {
		t.Fatal(err)
	}
	if ud["IsFavorite"] != true || ud["Key"] != c1.ID || ud["ItemId"] != c1.ID {
		t.Fatalf("favorite collection userdata = %v", ud)
	}

	// 收藏页各种查询都只返回被收藏的那个合集。
	for _, path := range favPaths {
		ids, total := listIDs(path, vtok)
		if len(ids) != 1 || ids[0] != c1.ID || total != 1 {
			t.Fatalf("%s after bookmark = %v (total %v), want [%s]", path, ids, total, c1.ID)
		}
	}
	// 合集列表、合集详情都带 IsFavorite 状态。
	all := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, ""))
	for _, it := range colItems(t, all) {
		ud, _ := it["UserData"].(map[string]any)
		want := it["Id"] == c1.ID
		if ud == nil || ud["IsFavorite"] != want {
			t.Fatalf("collection %v UserData.IsFavorite = %v, want %v", it["Id"], ud, want)
		}
	}
	detail := colDecode(t, colDo(t, env, http.MethodGet, "/Items/"+c1.ID, vtok, ""))
	if ud, _ := detail["UserData"].(map[string]any); ud == nil || ud["IsFavorite"] != true {
		t.Fatalf("collection detail userdata = %v", detail["UserData"])
	}

	// 收藏状态按用户隔离：other 的收藏页看不到 viewer 收藏的合集。
	if ids, total := listIDs(favPaths[0], otok); len(ids) != 0 || total != 0 {
		t.Fatalf("other favorites = %v (total %v), want empty", ids, total)
	}
	// 继续观看筛选不会把合集列出来。
	if ids, _ := listIDs("/Items?IncludeItemTypes=BoxSet&Filters=IsResumable", vtok); len(ids) != 0 {
		t.Fatalf("resumable collections = %v, want empty", ids)
	}

	// Jellyfin 的 UserData 新接口也能读写合集收藏。
	rr = colDo(t, env, http.MethodGet, "/UserItems/"+c1.ID+"/UserData?userId="+viewer.ID, vtok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("get collection userdata status = %d body = %s", rr.Code, rr.Body.String())
	}
	ud = map[string]any{}
	if err := json.Unmarshal(rr.Body.Bytes(), &ud); err != nil || ud["IsFavorite"] != true {
		t.Fatalf("get collection userdata = %v, err = %v", ud, err)
	}
	rr = colDo(t, env, http.MethodPost, "/UserItems/"+c2.ID+"/UserData?userId="+viewer.ID, vtok, `{"IsFavorite":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("update collection userdata status = %d body = %s", rr.Code, rr.Body.String())
	}
	ud = map[string]any{}
	if err := json.Unmarshal(rr.Body.Bytes(), &ud); err != nil || ud["IsFavorite"] != true {
		t.Fatalf("update collection userdata = %v, err = %v", ud, err)
	}
	if ids, _ := listIDs(favPaths[0], vtok); len(ids) != 2 {
		t.Fatalf("favorites after second bookmark = %v, want 2", ids)
	}

	// 取消收藏（DELETE）后从收藏页消失；DTO 也回到 IsFavorite=false。
	rr = colDo(t, env, http.MethodDelete, "/Users/"+viewer.ID+"/FavoriteItems/"+c1.ID, vtok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("unfavorite collection status = %d body = %s", rr.Code, rr.Body.String())
	}
	ud = map[string]any{}
	if err := json.Unmarshal(rr.Body.Bytes(), &ud); err != nil || ud["IsFavorite"] != false {
		t.Fatalf("unfavorite collection userdata = %v, err = %v", ud, err)
	}
	if ids, _ := listIDs(favPaths[0], vtok); len(ids) != 1 || ids[0] != c2.ID {
		t.Fatalf("favorites after unfavorite = %v, want [%s]", ids, c2.ID)
	}
	detail = colDecode(t, colDo(t, env, http.MethodGet, "/Items/"+c1.ID, vtok, ""))
	if ud, _ := detail["UserData"].(map[string]any); ud == nil || ud["IsFavorite"] != false {
		t.Fatalf("collection detail userdata after unfavorite = %v", detail["UserData"])
	}

	// 合集内成员查询也服从收藏/已看筛选：/Items?ParentId={合集}&Filters=IsFavorite
	// 不能把合集里未收藏的成员带出来。
	memberFav := colDecode(t, colDo(t, env, http.MethodGet, "/Items?ParentId="+c1.ID+"&Filters=IsFavorite", vtok, ""))
	if got := colItems(t, memberFav); len(got) != 1 || got[0]["Id"] != "cf1" {
		t.Fatalf("favorite members of %s = %v, want [cf1]", c1.ID, got)
	}
	if total, _ := memberFav["TotalRecordCount"].(float64); total != 1 {
		t.Fatalf("favorite members total = %v, want 1", total)
	}

	// 已看/未看筛选按成员聚合；收藏开关返回的 UserData 也要带聚合后的已看状态。
	if rr = colDo(t, env, http.MethodPost, "/Users/"+viewer.ID+"/PlayedItems/cf1", vtok, ""); rr.Code != http.StatusOK {
		t.Fatalf("mark cf1 played status = %d body = %s", rr.Code, rr.Body.String())
	}
	if ids, _ := listIDs("/Items?IncludeItemTypes=BoxSet&Filters=IsPlayed", vtok); len(ids) != 0 {
		t.Fatalf("played collections after 1/2 members = %v, want empty", ids)
	}
	if rr = colDo(t, env, http.MethodPost, "/Users/"+viewer.ID+"/PlayedItems/cf2", vtok, ""); rr.Code != http.StatusOK {
		t.Fatalf("mark cf2 played status = %d body = %s", rr.Code, rr.Body.String())
	}
	if ids, _ := listIDs("/Items?IncludeItemTypes=BoxSet&Filters=IsPlayed", vtok); len(ids) != 1 || ids[0] != c1.ID {
		t.Fatalf("played collections = %v, want [%s]", ids, c1.ID)
	}
	if ids, _ := listIDs("/Items?IncludeItemTypes=BoxSet&Filters=IsUnplayed", vtok); len(ids) != 1 || ids[0] != c2.ID {
		t.Fatalf("unplayed collections = %v, want [%s]", ids, c2.ID)
	}
	if ids, _ := listIDs("/Items?ParentId="+c1.ID+"&Filters=IsPlayed", vtok); len(ids) != 2 {
		t.Fatalf("played members of %s = %v, want 2", c1.ID, ids)
	}
	if ids, _ := listIDs("/Items?ParentId="+c1.ID+"&Filters=IsUnplayed", vtok); len(ids) != 0 {
		t.Fatalf("unplayed members of %s = %v, want empty", c1.ID, ids)
	}
	rr = colDo(t, env, http.MethodPost, "/Users/"+viewer.ID+"/FavoriteItems/"+c1.ID, vtok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("refavorite collection status = %d body = %s", rr.Code, rr.Body.String())
	}
	ud = map[string]any{}
	if err := json.Unmarshal(rr.Body.Bytes(), &ud); err != nil {
		t.Fatal(err)
	}
	if ud["Played"] != true || ud["IsFavorite"] != true {
		t.Fatalf("favorite collection userdata after all played = %v", ud)
	}

	// 不存在的合集 / 对合集调用已看开关仍返回 404。
	if rr = colDo(t, env, http.MethodPost, "/Users/"+viewer.ID+"/FavoriteItems/not-a-collection", vtok, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("favorite missing collection status = %d, want 404", rr.Code)
	}
	if rr = colDo(t, env, http.MethodPost, "/Users/"+viewer.ID+"/PlayedItems/"+c2.ID, vtok, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("played collection status = %d, want 404", rr.Code)
	}
}
