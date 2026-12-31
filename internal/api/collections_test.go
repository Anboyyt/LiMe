package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/store"
)

// Jellyfin 12.0 的 GET /Items/{id}/Collections 必须返回 QueryResult JSON。
// 没注册时会落到 Go 默认 404 text/plain，Flow（jellyfin-sdk-kotlin）解析失败。
func TestItemCollectionsReturnsQueryResult(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/Items/whatever/Collections", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	var res struct {
		Items            []any `json:"Items"`
		TotalRecordCount int   `json:"TotalRecordCount"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("not JSON: %v, body = %s", err, rr.Body.String())
	}
	if res.Items == nil || len(res.Items) != 0 || res.TotalRecordCount != 0 {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
}

func colDo(t *testing.T, env *testEnv, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	if token != "" {
		req.Header.Set("X-Emby-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	return rr
}

func colDecode(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rr.Code != http.StatusOK && rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	out := map[string]any{}
	if rr.Body.Len() > 0 {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v, body = %s", err, rr.Body.String())
		}
	}
	return out
}

func colItems(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	raw, _ := m["Items"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		if mm, ok := it.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

func TestCollectionFeatureEndToEnd(t *testing.T) {
	env, viewer, vtok := newAuthedEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin", hash, true)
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
	movies := []*store.Item{
		{ID: "m1", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "第一部", SortName: "第一部", PremiereDate: "2001-01-01"},
		{ID: "m2", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "第二部", SortName: "第二部", PremiereDate: "2002-01-01"},
		{ID: "m3", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "第三部", SortName: "第三部", PremiereDate: "2003-01-01"},
		{ID: "m4", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "第四部", SortName: "第四部", PremiereDate: "2004-01-01"},
	}
	for _, m := range movies {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 管理端新建手动合集（跨库 m1 + m2）。
	rr := colDo(t, env, http.MethodPost, "/web/api/collections", atok,
		`{"Name":"我的合集","Overview":"手动简介","ItemIds":["m1","m2"]}`)
	created := colDecode(t, rr)
	item, _ := created["Item"].(map[string]any)
	cid, _ := item["Id"].(string)
	if cid == "" || item["Source"] != "manual" || item["MemberCount"].(float64) != 2 || item["ClientVisible"] != true {
		t.Fatalf("created collection = %v", created)
	}

	// 2. 管理端列表带开关状态与统计。
	list := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections", atok, ""))
	if len(colItems(t, list)) != 1 || list["CollectionsEnabled"] != true || list["CollectionsAutoEnabled"] != true {
		t.Fatalf("admin list = %v", list)
	}
	if list["ManualCount"].(float64) != 1 {
		t.Fatalf("manual count = %v", list["ManualCount"])
	}

	// 3. 客户端（Jellyfin 语义）列出合集：BoxSet 类型、成员数、可搜索。
	boxList := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, ""))
	boxes := colItems(t, boxList)
	if len(boxes) != 1 || boxes[0]["Id"] != cid || boxes[0]["Type"] != "BoxSet" ||
		boxes[0]["IsFolder"] != true || boxes[0]["ChildCount"].(float64) != 2 || boxes[0]["Name"] != "我的合集" {
		t.Fatalf("boxset list = %v", boxList)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet&SearchTerm=不存在", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("search should be empty: %v", got)
	}
	// ParentId=collections（合集视图）与 IncludeItemTypes=BoxSet 等价。
	viaView := colDecode(t, colDo(t, env, http.MethodGet, "/Items?ParentId=collections", vtok, ""))
	if len(colItems(t, viaView)) != 1 || colItems(t, viaView)[0]["Id"] != cid {
		t.Fatalf("collections view list = %v", viaView)
	}

	// 4. 合集详情。
	detail := colDecode(t, colDo(t, env, http.MethodGet, "/Items/"+cid, vtok, ""))
	if detail["Type"] != "BoxSet" || detail["CollectionType"] != "boxsets" || detail["Overview"] != "手动简介" ||
		detail["ChildCount"].(float64) != 2 || detail["IsFolder"] != true {
		t.Fatalf("boxset detail = %v", detail)
	}
	// 合集视图本身也能按 ID 请求。
	if v := colDecode(t, colDo(t, env, http.MethodGet, "/Items/collections", vtok, "")); v["Id"] != "collections" || v["CollectionType"] != "boxsets" {
		t.Fatalf("collections view detail = %v", v)
	}

	// 5. 合集成员：按上映日期升序。
	members := colDecode(t, colDo(t, env, http.MethodGet, "/Items?ParentId="+cid, vtok, ""))
	mList := colItems(t, members)
	if len(mList) != 2 || mList[0]["Id"] != "m1" || mList[1]["Id"] != "m2" ||
		members["TotalRecordCount"].(float64) != 2 || mList[0]["Type"] != "Movie" {
		t.Fatalf("members = %v", members)
	}
	// 分页。
	page := colDecode(t, colDo(t, env, http.MethodGet, "/Items?ParentId="+cid+"&StartIndex=1&Limit=1", vtok, ""))
	if p := colItems(t, page); len(p) != 1 || p[0]["Id"] != "m2" || page["TotalRecordCount"].(float64) != 2 {
		t.Fatalf("members page = %v", page)
	}

	// 6. 条目所属合集（Jellyfin Included In）。
	belongs := colDecode(t, colDo(t, env, http.MethodGet, "/Items/m1/Collections", vtok, ""))
	if b := colItems(t, belongs); len(b) != 1 || b[0]["Id"] != cid || b[0]["Type"] != "BoxSet" {
		t.Fatalf("item collections = %v", belongs)
	}

	// 7. /Items/Counts 的 BoxSetCount。
	counts := colDecode(t, colDo(t, env, http.MethodGet, "/Items/Counts", vtok, ""))
	if counts["BoxSetCount"].(float64) != 1 || counts["MovieCount"].(float64) != 4 {
		t.Fatalf("counts = %v", counts)
	}

	// 8. /Views 带「合集」CollectionFolder，且受限用户也保留。
	views := colDecode(t, colDo(t, env, http.MethodGet, "/Users/"+viewer.ID+"/Views", vtok, ""))
	foundView := false
	for _, v := range colItems(t, views) {
		if v["Id"] == "collections" {
			foundView = v["CollectionType"] == "boxsets" && v["Type"] == "CollectionFolder"
		}
	}
	if !foundView {
		t.Fatalf("views missing collections folder: %v", views)
	}

	// 9. 合集图片：合集没有自己的图时用成员图兜底；有海报时按海报返回。
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "m1.jpg"), []byte("POSTER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE items SET image_path = 'images/m1.jpg' WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	img := colDo(t, env, http.MethodGet, "/Items/"+cid+"/Images/Primary", "", "")
	if img.Code != http.StatusOK || img.Body.String() != "POSTER" {
		t.Fatalf("fallback poster status = %d body = %q", img.Code, img.Body.String())
	}
	if err := env.db.UpdateCollectionDetails(context.Background(), cid, "我的合集", "手动简介", "images/m1.jpg", ""); err != nil {
		t.Fatal(err)
	}
	img = colDo(t, env, http.MethodGet, "/Items/"+cid+"/Images/Primary", vtok, "")
	if img.Code != http.StatusOK || img.Body.String() != "POSTER" {
		t.Fatalf("collection poster status = %d body = %q", img.Code, img.Body.String())
	}
	if miss := colDo(t, env, http.MethodGet, "/Items/"+cid+"/Images/Logo", "", ""); miss.Code != http.StatusNotFound {
		t.Fatalf("logo should 404, got %d", miss.Code)
	}

	// 10. 库权限：受限账号只看到 1 部成员 → 合集隐藏。
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, []string{libB.ID}); err != nil {
		t.Fatal(err)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("restricted list should be empty: %v", got)
	}
	if rr := colDo(t, env, http.MethodGet, "/Items/"+cid, vtok, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("restricted detail status = %d", rr.Code)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items/m1/Collections", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("restricted belongs should be empty: %v", got)
	}
	if c := colDecode(t, colDo(t, env, http.MethodGet, "/Items/Counts", vtok, "")); c["BoxSetCount"].(float64) != 0 {
		t.Fatalf("restricted counts = %v", c)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", atok, "")); len(colItems(t, got)) != 1 {
		t.Fatalf("admin should still see collection: %v", got)
	}
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, nil); err != nil {
		t.Fatal(err)
	}

	// 11. 单个合集隐藏 / 恢复。
	colDecode(t, colDo(t, env, http.MethodPut, "/web/api/collections/"+cid, atok, `{"Hidden":true}`))
	if adminList := colItems(t, colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?search=我的合集", atok, ""))); len(adminList) != 1 || adminList[0]["ClientVisible"] != false {
		t.Fatalf("hidden collection should not be client visible: %v", adminList)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("hidden list should be empty: %v", got)
	}
	if rr := colDo(t, env, http.MethodGet, "/Items/"+cid, vtok, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("hidden detail status = %d", rr.Code)
	}
	colDecode(t, colDo(t, env, http.MethodPut, "/web/api/collections/"+cid, atok, `{"Hidden":false}`))
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 1 {
		t.Fatalf("unhidden list = %v", got)
	}

	// 12. 总开关关闭：所有入口返回空/404，数据保留；重新开启恢复。
	rr = colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsEnabled":false}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("save settings status = %d body = %s", rr.Code, rr.Body.String())
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("disabled list should be empty: %v", got)
	}
	if rr := colDo(t, env, http.MethodGet, "/Items/"+cid, vtok, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("disabled detail status = %d", rr.Code)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items/m1/Collections", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("disabled belongs should be empty: %v", got)
	}
	if c := colDecode(t, colDo(t, env, http.MethodGet, "/Items/Counts", vtok, "")); c["BoxSetCount"].(float64) != 0 {
		t.Fatalf("disabled counts = %v", c)
	}
	views = colDecode(t, colDo(t, env, http.MethodGet, "/Users/"+viewer.ID+"/Views", vtok, ""))
	for _, v := range colItems(t, views) {
		if v["Id"] == "collections" {
			t.Fatalf("disabled views still contain collections: %v", views)
		}
	}
	uiCfg := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/ui-config", vtok, ""))
	if uiCfg["CollectionsEnabled"] != false {
		t.Fatalf("ui-config = %v", uiCfg)
	}
	colDecode(t, colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsEnabled":true}`))
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 1 {
		t.Fatalf("re-enabled list = %v", got)
	}

	// 13. Jellyfin 写接口：POST /Collections 建合集、增删成员。
	rr = colDo(t, env, http.MethodPost, "/Collections", atok, `{"Name":"客户端合集","Ids":["m1","m3","m4"]}`)
	jc := colDecode(t, rr)
	jid, _ := jc["Id"].(string)
	if jid == "" {
		t.Fatalf("jellyfin create = %v", jc)
	}
	if rr := colDo(t, env, http.MethodPost, "/Collections/"+jid+"/Items?ids=m2", atok, ""); rr.Code != http.StatusNoContent {
		t.Fatalf("jellyfin add items status = %d body = %s", rr.Code, rr.Body.String())
	}
	adminDetail := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections/"+jid, atok, ""))
	if adminDetail["Item"].(map[string]any)["MemberCount"].(float64) != 4 || len(colItems(t, adminDetail)) != 4 {
		t.Fatalf("jellyfin collection detail = %v", adminDetail)
	}
	if rr := colDo(t, env, http.MethodDelete, "/Collections/"+jid+"/Items?ids=m4", atok, ""); rr.Code != http.StatusNoContent {
		t.Fatalf("jellyfin remove items status = %d", rr.Code)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 2 {
		t.Fatalf("two collections expected: %v", got)
	}
	// 非管理员不能建合集。
	if rr := colDo(t, env, http.MethodPost, "/Collections", vtok, `{"Name":"x"}`); rr.Code != http.StatusForbidden && rr.Code != http.StatusUnauthorized {
		t.Fatalf("viewer create status = %d", rr.Code)
	}

	// 14. 删除手动合集。
	if rr := colDo(t, env, http.MethodDelete, "/web/api/collections/"+cid, atok, ""); rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d body = %s", rr.Code, rr.Body.String())
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 1 {
		t.Fatalf("after delete list = %v", got)
	}

	// 15. 自动合集：自动开关关闭后不出现；自动合集不能删除（只能隐藏）。
	tc, err := env.db.UpsertTMDBCollection(context.Background(), "500", "自动系列", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m1", "m3"} {
		if err := env.db.LinkItemCollection(context.Background(), id, tc.ID, store.CollectionSourceTMDB); err != nil {
			t.Fatal(err)
		}
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 2 {
		t.Fatalf("auto collection should be listed: %v", got)
	}
	colDecode(t, colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsAutoEnabled":false}`))
	got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, ""))
	if len(colItems(t, got)) != 1 || colItems(t, got)[0]["Id"] != jid {
		t.Fatalf("auto disabled should hide only tmdb collections: %v", got)
	}
	if rr := colDo(t, env, http.MethodDelete, "/web/api/collections/"+tc.ID, atok, ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("delete auto collection status = %d", rr.Code)
	}
	colDecode(t, colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsAutoEnabled":true}`))

	// 16. 普通媒体查询不受影响。
	moviesRes := colDecode(t, colDo(t, env, http.MethodGet, "/Items?Recursive=true&IncludeItemTypes=Movie", vtok, ""))
	if len(colItems(t, moviesRes)) != 4 {
		t.Fatalf("movie query = %v", moviesRes)
	}
}

// 合集权限与边界修复的回归测试：管理端可见小合集、图片兜底按权限过滤、
// 合集视图按用户过滤、条目归属接口校验条目可见性、POST /Collections 返回完整 DTO。
func TestCollectionScopeFixes(t *testing.T) {
	env, viewer, vtok := newAuthedEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "coladmin", hash, true)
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
	movies := []*store.Item{
		{ID: "a1", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "A1", PremiereDate: "2001-01-01"},
		{ID: "a2", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "A2", PremiereDate: "2002-01-01"},
		{ID: "b1", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "B1", PremiereDate: "2003-01-01"},
		{ID: "b2", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "B2", PremiereDate: "2004-01-01"},
	}
	for _, m := range movies {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	webCreate := func(body string) string {
		t.Helper()
		created := colDecode(t, colDo(t, env, http.MethodPost, "/web/api/collections", atok, body))
		item, _ := created["Item"].(map[string]any)
		id, _ := item["Id"].(string)
		if id == "" {
			t.Fatalf("create collection failed: %v", created)
		}
		return id
	}

	// 1. 管理端列表能看到空合集和单成员合集（客户端列表仍按 ≥2 成员隐藏）。
	webCreate(`{"Name":"空合集"}`)
	singleID := webCreate(`{"Name":"单成员","ItemIds":["a1"]}`)
	list := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections", atok, ""))
	items := colItems(t, list)
	if len(items) != 2 || list["TotalRecordCount"].(float64) != 2 {
		t.Fatalf("admin list should include small collections: %v", list)
	}
	counts := map[string]float64{}
	visible := map[string]bool{}
	for _, it := range items {
		counts[it["Name"].(string)] = it["MemberCount"].(float64)
		cv, _ := it["ClientVisible"].(bool)
		visible[it["Name"].(string)] = cv
	}
	if counts["空合集"] != 0 || counts["单成员"] != 1 {
		t.Fatalf("small collection counts = %v", counts)
	}
	// 单成员/空合集在客户端详情会 404，管理端必须标记为不可点，避免死链。
	if visible["空合集"] || visible["单成员"] {
		t.Fatalf("small collections should not be client visible: %v", visible)
	}
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items?IncludeItemTypes=BoxSet", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("client list should hide small collections: %v", got)
	}

	// 2. 图片兜底按用户库权限过滤：跨库合集 a1(A)+b1(B)，A 有图 B 没图。
	crossID := webCreate(`{"Name":"跨库","ItemIds":["a1","b1"]}`)
	crossList := colItems(t, colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?search=跨库", atok, "")))
	if len(crossList) != 1 || crossList[0]["ClientVisible"] != true {
		t.Fatalf("multi-member collection should be client visible: %v", crossList)
	}
	imgDir := filepath.Join(env.cfg.DataDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "a1.jpg"), []byte("APOSTER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE items SET image_path = 'images/a1.jpg' WHERE id = 'a1'`); err != nil {
		t.Fatal(err)
	}
	if rr := colDo(t, env, http.MethodGet, "/Items/"+crossID+"/Images/Primary", "", ""); rr.Code != http.StatusOK || rr.Body.String() != "APOSTER" {
		t.Fatalf("anonymous fallback = %d %q", rr.Code, rr.Body.String())
	}
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, []string{libB.ID}); err != nil {
		t.Fatal(err)
	}
	if rr := colDo(t, env, http.MethodGet, "/Items/"+crossID+"/Images/Primary", vtok, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("restricted user must not see A-library fallback poster: %d %q", rr.Code, rr.Body.String())
	}
	if err := os.WriteFile(filepath.Join(imgDir, "b1.jpg"), []byte("BPOSTER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE items SET image_path = 'images/b1.jpg' WHERE id = 'b1'`); err != nil {
		t.Fatal(err)
	}
	if rr := colDo(t, env, http.MethodGet, "/Items/"+crossID+"/Images/Primary", vtok, ""); rr.Code != http.StatusOK || rr.Body.String() != "BPOSTER" {
		t.Fatalf("restricted fallback should use visible member poster: %d %q", rr.Code, rr.Body.String())
	}

	// 3. /Views 的合集视图按用户过滤：受限账号没有任何可见合集时不出现。
	views := colDecode(t, colDo(t, env, http.MethodGet, "/Users/"+viewer.ID+"/Views", vtok, ""))
	for _, v := range colItems(t, views) {
		if v["Id"] == "collections" {
			t.Fatalf("viewer without visible collections should not get collections view: %v", views)
		}
	}
	webCreate(`{"Name":"B库合集","ItemIds":["b1","b2"]}`)
	views = colDecode(t, colDo(t, env, http.MethodGet, "/Users/"+viewer.ID+"/Views", vtok, ""))
	hasView := false
	for _, v := range colItems(t, views) {
		if v["Id"] == "collections" {
			hasView = true
		}
	}
	if !hasView {
		t.Fatalf("viewer with visible collection should get collections view: %v", views)
	}

	// 4. /Items/{id}/Collections 校验条目本身可见：a2(A) + b1,b2(B) 的合集对受限账号可见，
	//    但不能借 a2 反查合集。
	mixedID := webCreate(`{"Name":"混合合集","ItemIds":["a2","b1","b2"]}`)
	if got := colDecode(t, colDo(t, env, http.MethodGet, "/Items/a2/Collections", vtok, "")); len(colItems(t, got)) != 0 {
		t.Fatalf("restricted item collections should be empty: %v", got)
	}
	belongs := colItems(t, colDecode(t, colDo(t, env, http.MethodGet, "/Items/b1/Collections", vtok, "")))
	foundMixed := false
	for _, c := range belongs {
		if c["Id"] == mixedID {
			foundMixed = true
		}
	}
	if !foundMixed {
		t.Fatalf("visible item should list mixed collection: %v", belongs)
	}
	if got := colItems(t, colDecode(t, colDo(t, env, http.MethodGet, "/Items/a2/Collections", atok, ""))); len(got) != 1 || got[0]["Id"] != mixedID {
		t.Fatalf("admin item collections = %v", got)
	}

	// 5. Jellyfin POST /Collections 返回完整 BoxSet DTO。
	jc := colDecode(t, colDo(t, env, http.MethodPost, "/Collections", atok, `{"Name":"客户端合集","Ids":["b1","b2"]}`))
	if jc["Id"] == "" || jc["Name"] != "客户端合集" || jc["Type"] != "BoxSet" || jc["ChildCount"].(float64) != 2 {
		t.Fatalf("jellyfin create dto = %v", jc)
	}
	_ = singleID
}

func TestWebCollectionsPagingAndSearch(t *testing.T) {
	env, _, _ := newAuthedEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	atok, err := env.db.CreateToken(context.Background(), admin.ID, "dev")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Pager A", "Pager B", "Pager C", "Pager D", "Pager E"} {
		colDecode(t, colDo(t, env, http.MethodPost, "/web/api/collections", atok, `{"Name":"`+name+`"}`))
	}
	if _, err := env.db.UpsertTMDBCollection(context.Background(), "999001", "TMDB Special", "", ""); err != nil {
		t.Fatal(err)
	}

	// 1. 默认分页：每页 2 个，总计 6 个（5 个手动 + 1 个 TMDB），越界页返回空但总数不变。
	page1 := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?limit=2&start=0", atok, ""))
	if total := page1["TotalRecordCount"].(float64); total != 6 {
		t.Fatalf("total = %v", total)
	}
	if items := colItems(t, page1); len(items) != 2 {
		t.Fatalf("page1 len = %d", len(items))
	}
	page3 := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?limit=2&start=4", atok, ""))
	if items := colItems(t, page3); len(items) != 2 || page3["TotalRecordCount"].(float64) != 6 {
		t.Fatalf("page3 = %v", page3)
	}
	empty := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?limit=2&start=6", atok, ""))
	if items := colItems(t, empty); len(items) != 0 || empty["TotalRecordCount"].(float64) != 6 {
		t.Fatalf("empty page = %v", empty)
	}

	// 2. 名称搜索与来源筛选走服务端，不再只过滤当前页。
	byName := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?search=Pager&limit=50", atok, ""))
	if items := colItems(t, byName); len(items) != 5 || byName["TotalRecordCount"].(float64) != 5 {
		t.Fatalf("search by name = %v", byName)
	}
	// TMDB 合集 ID 也能直接搜。
	byTmdb := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?search=999001", atok, ""))
	if items := colItems(t, byTmdb); len(items) != 1 || items[0]["Name"] != "TMDB Special" || byTmdb["TotalRecordCount"].(float64) != 1 {
		t.Fatalf("search by tmdb id = %v", byTmdb)
	}
	manual := colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?source=manual&limit=50", atok, ""))
	if items := colItems(t, manual); len(items) != 5 {
		t.Fatalf("manual filter = %v", manual)
	}
}

func TestCollectionLibraryScopedQuery(t *testing.T) {
	env, viewer, vtok := newAuthedEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "libcoladmin", hash, true)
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
		{ID: "a1", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "A1", PremiereDate: "2001-01-01"},
		{ID: "a2", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "A2", PremiereDate: "2002-01-01"},
		{ID: "b1", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "B1", PremiereDate: "2003-01-01"},
		{ID: "b2", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "B2", PremiereDate: "2004-01-01"},
		{ID: "t1", LibraryID: libTV.ID, ParentID: libTV.ID, Type: store.TypeSeries, Name: "T1"},
	} {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	create := func(name, items string) string {
		t.Helper()
		res := colDecode(t, colDo(t, env, http.MethodPost, "/web/api/collections", atok,
			`{"Name":"`+name+`","ItemIds":[`+items+`]}`))
		item, _ := res["Item"].(map[string]any)
		id, _ := item["Id"].(string)
		if id == "" {
			t.Fatalf("create %s failed: %v", name, res)
		}
		return id
	}
	colA := create("A合集", `"a1","a2"`)
	colB := create("B合集", `"b1","b2"`)
	colCross := create("跨库合集", `"a1","b1"`)
	colSingle := create("A单成员", `"a1"`)
	// 自动合集也遵守同样的库范围过滤。
	autoCol, err := env.db.UpsertTMDBCollection(context.Background(), "700", "A自动系列", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2"} {
		if err := env.db.LinkItemCollection(context.Background(), id, autoCol.ID, store.CollectionSourceTMDB); err != nil {
			t.Fatal(err)
		}
	}

	idsOf := func(query string, token string) map[string]bool {
		t.Helper()
		got := colDecode(t, colDo(t, env, http.MethodGet, query, token, ""))
		out := map[string]bool{}
		for _, it := range colItems(t, got) {
			out[it["Id"].(string)] = true
		}
		return out
	}

	// 按媒体库查合集：只返回该库内可见成员 ≥2 的合集（单成员、别库合集、
	// 跨库但本库只有 1 部成员的合集都不算）。
	gotA := idsOf("/Items?ParentId="+libA.ID+"&IncludeItemTypes=BoxSet", atok)
	if len(gotA) != 2 || !gotA[colA] || !gotA[autoCol.ID] {
		t.Fatalf("library A collections = %v, want A合集/A自动系列", gotA)
	}
	if gotA[colB] || gotA[colCross] || gotA[colSingle] {
		t.Fatalf("library A collections leaked: %v", gotA)
	}
	gotB := idsOf("/Items?ParentId="+libB.ID+"&IncludeItemTypes=BoxSet", atok)
	if len(gotB) != 1 || !gotB[colB] {
		t.Fatalf("library B collections = %v, want B合集 only", gotB)
	}
	// 全局合集视图仍返回所有可见合集（跨库合集全局有 2 部成员，仍可见）。
	gotAll := idsOf("/Items?IncludeItemTypes=BoxSet", atok)
	if len(gotAll) != 4 || !gotAll[colA] || !gotAll[colB] || !gotAll[colCross] || !gotAll[autoCol.ID] {
		t.Fatalf("global collections = %v", gotAll)
	}
	// 不存在的 ParentId 返回空，不能退化成全局列表。
	if got := idsOf("/Items?ParentId=no-such-library&IncludeItemTypes=BoxSet", atok); len(got) != 0 {
		t.Fatalf("unknown library collections = %v", got)
	}
	// 普通库内影片查询（显式关闭分组）不受影响。
	moviesA := colDecode(t, colDo(t, env, http.MethodGet, "/Items?ParentId="+libA.ID+"&Recursive=true&IncludeItemTypes=Movie&collapseBoxSetItems=false", atok, ""))
	if len(colItems(t, moviesA)) != 2 {
		t.Fatalf("library A movies = %v", moviesA)
	}

	// 受限账号：只能按有权库查合集；查无权库返回空。
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, []string{libB.ID}); err != nil {
		t.Fatal(err)
	}
	if got := idsOf("/Items?ParentId="+libA.ID+"&IncludeItemTypes=BoxSet", vtok); len(got) != 0 {
		t.Fatalf("restricted user library A collections = %v", got)
	}
	gotViewerB := idsOf("/Items?ParentId="+libB.ID+"&IncludeItemTypes=BoxSet", vtok)
	if len(gotViewerB) != 1 || !gotViewerB[colB] {
		t.Fatalf("restricted user library B collections = %v, want B合集 only", gotViewerB)
	}

	// 运维面板合集管理同样支持按库筛选（包含单成员，便于管理）。
	adminA := colItems(t, colDecode(t, colDo(t, env, http.MethodGet, "/web/api/collections?library="+libA.ID+"&limit=50", atok, "")))
	if len(adminA) != 4 {
		t.Fatalf("admin library A collections = %v", adminA)
	}
	for _, it := range adminA {
		if it["Id"] == colB {
			t.Fatalf("admin library A list leaked B collection: %v", adminA)
		}
	}
}
