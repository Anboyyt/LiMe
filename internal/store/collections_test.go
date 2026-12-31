package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func seedCollectionFixture(t *testing.T, db *DB) (libA, libB *Library) {
	t.Helper()
	var err error
	libA, err = db.UpsertLibrary(context.Background(), "A", "/strm/a", "movies")
	if err != nil {
		t.Fatal(err)
	}
	libB, err = db.UpsertLibrary(context.Background(), "B", "/strm/b", "movies")
	if err != nil {
		t.Fatal(err)
	}
	movies := []*Item{
		{ID: "m1", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeMovie, Name: "第一部", TmdbID: "11", PremiereDate: "2001-01-01"},
		{ID: "m2", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeMovie, Name: "第二部", TmdbID: "12", PremiereDate: "2002-01-01", RatingScore: 80},
		{ID: "m3", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeMovie, Name: "第三部", TmdbID: "13", PremiereDate: "2003-01-01"},
		{ID: "m4", LibraryID: libB.ID, ParentID: libB.ID, Type: TypeMovie, Name: "第四部", TmdbID: "14", PremiereDate: "2004-01-01"},
		{ID: "m5", LibraryID: libB.ID, ParentID: libB.ID, Type: TypeMovie, Name: "第五部", TmdbID: "15", PremiereDate: "2005-01-01"},
		{ID: "s1", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeSeries, Name: "不是电影"},
	}
	for _, m := range movies {
		if err := db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	// rating_score 由刮削写入，UpsertItem 不带这一列，测试里直接补上。
	if _, err := db.Exec(`UPDATE items SET rating_score = 80 WHERE id = 'm2'`); err != nil {
		t.Fatal(err)
	}
	return libA, libB
}

func TestCollectionListFiltersAndVisibility(t *testing.T) {
	db := newTestDB(t)
	libA, libB := seedCollectionFixture(t, db)
	_ = libA

	// TMDB 自动合集：跨 A/B 两个库，成员 m1,m2,m3,m4,m5。
	c1, err := db.UpsertTMDBCollection(context.Background(), "100", "哈利·波特", "/p.jpg", "/b.jpg")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m1", "m2", "m3", "m4", "m5"} {
		if err := db.LinkItemCollection(context.Background(), id, c1.ID, CollectionSourceTMDB); err != nil {
			t.Fatal(err)
		}
	}
	// 只有 1 部影片的自动合集：不应出现在列表里。
	cSingle, err := db.UpsertTMDBCollection(context.Background(), "200", "孤片合集", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.LinkItemCollection(context.Background(), "m3", cSingle.ID, CollectionSourceTMDB); err != nil {
		t.Fatal(err)
	}
	// 手动合集：m2（A 库）+ m5（B 库）。
	cManual, err := db.CreateManualCollection(context.Background(), "测试合集", "手动简介", []string{"m2", "m5", "s1", "not-exist"})
	if err != nil {
		t.Fatal(err)
	}
	// 非电影条目和不存在条目不能进合集。
	if ids, err := db.CollectionMemberIDs(context.Background(), cManual.ID); err != nil || len(ids) != 2 {
		t.Fatalf("manual members = %v, err = %v", ids, err)
	}

	all, total, err := db.ListCollections(context.Background(), CollectionFilter{
		IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(all) != 2 {
		t.Fatalf("all collections total = %d, len = %d", total, len(all))
	}
	byID := map[string]*Collection{}
	for _, c := range all {
		byID[c.ID] = c
	}
	if got := byID[c1.ID]; got == nil || got.MemberCount != 5 {
		t.Fatalf("c1 = %+v, want 5 members", got)
	}
	if got := byID[cManual.ID]; got == nil || got.MemberCount != 2 {
		t.Fatalf("manual = %+v, want 2 members", got)
	}

	// 只看 B 库：c1 在 B 库有 2 部可见 → 出现；手动合集只有 m5 1 部 → 隐藏。
	scoped, total, err := db.ListCollections(context.Background(), CollectionFilter{
		LibraryIDs: []string{libB.ID}, IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(scoped) != 1 || scoped[0].ID != c1.ID || scoped[0].MemberCount != 2 {
		t.Fatalf("scoped = %+v total = %d", scoped, total)
	}

	// 家长分级 50：m2(80) 被过滤，c1 仍可见（4 部），手动合集只剩 m5 1 部 → 隐藏。
	rated, total, err := db.ListCollections(context.Background(), CollectionFilter{
		MaxRating: 50, IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rated) != 1 || rated[0].ID != c1.ID || rated[0].MemberCount != 4 {
		t.Fatalf("rated = %+v total = %d", rated, total)
	}
	// 按库 + 分级叠加：B 库里 m4/m5 都不超分级，手动合集 1 部仍隐藏。
	if _, total, err := db.ListCollections(context.Background(), CollectionFilter{
		LibraryIDs: []string{libB.ID}, MaxRating: 50, IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 1 {
		t.Fatalf("scoped+rated total = %d, err = %v", total, err)
	}

	// 搜索名称（大小写不敏感 + 拼音全拼）。
	if got, total, err := db.ListCollections(context.Background(), CollectionFilter{
		Search: "哈利", IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 1 || got[0].ID != c1.ID {
		t.Fatalf("search 哈利 = %v total = %d err = %v", got, total, err)
	}
	if _, total, err := db.ListCollections(context.Background(), CollectionFilter{
		Search: "ceshi", IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 1 {
		t.Fatalf("search pinyin total = %d err = %v", total, err)
	}

	// 关闭自动合集：只剩手动合集。
	if got, total, err := db.ListCollections(context.Background(), CollectionFilter{
		IncludeAuto: false, IncludeManual: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 1 || len(got) != 1 || got[0].ID != cManual.ID {
		t.Fatalf("manual only = %v total = %d err = %v", got, total, err)
	}

	// 隐藏单个合集。
	if err := db.SetCollectionHidden(context.Background(), c1.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ListCollections(context.Background(), CollectionFilter{
		IncludeAuto: true, IncludeManual: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 1 {
		t.Fatalf("after hide total = %d err = %v", total, err)
	}
	if _, total, err := db.ListCollections(context.Background(), CollectionFilter{
		IncludeAuto: true, IncludeManual: true, IncludeHidden: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 2 {
		t.Fatalf("include hidden total = %d err = %v", total, err)
	}

	// 成员顺序按上映日期升序。
	members, err := db.CollectionMembers(context.Background(), c1.ID, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 5 || members[0].ID != "m1" || members[4].ID != "m5" {
		t.Fatalf("members order = %v", memberIDs(members))
	}
	// 按库过滤成员。
	if members, err := db.CollectionMembers(context.Background(), c1.ID, []string{libB.ID}, 0); err != nil || len(members) != 2 {
		t.Fatalf("members in B = %d, err = %v", len(members), err)
	}
	if n, err := db.CollectionVisibleCount(context.Background(), c1.ID, []string{libB.ID}, 50); err != nil || n != 2 {
		t.Fatalf("visible count = %d, err = %v", n, err)
	}

	// 条目 → 合集映射（含单成员合集，是否展示由调用方过滤）。
	byItem, err := db.CollectionsForItems(context.Background(), []string{"m3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byItem["m3"]) != 2 {
		t.Fatalf("m3 collections = %d, want 2", len(byItem["m3"]))
	}

	// 统计：自动 2 个、手动 1 个、隐藏 1 个。
	auto, manual, hidden, err := db.CollectionStats(context.Background())
	if err != nil || auto != 2 || manual != 1 || hidden != 1 {
		t.Fatalf("stats = %d/%d/%d err = %v", auto, manual, hidden, err)
	}
}

func memberIDs(items []*Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestManualCollectionCRUDAndFallbackArtwork(t *testing.T) {
	db := newTestDB(t)
	_, _ = seedCollectionFixture(t, db)

	// 只给 m1 设海报，合集本身没有图 → 兜底取第一部有图的成员。
	m1, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	m1.ImagePath = "images/m1.jpg"
	if err := db.UpsertItem(context.Background(), m1); err != nil {
		t.Fatal(err)
	}

	c, err := db.CreateManualCollection(context.Background(), "系列", "简介", []string{"m2", "m1"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != CollectionSourceManual || c.ID == "" || c.TmdbID != "" {
		t.Fatalf("created = %+v", c)
	}
	art, err := db.CollectionFallbackArtwork(context.Background(), []string{c.ID}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if art[c.ID].PosterPath != "images/m1.jpg" {
		t.Fatalf("fallback artwork = %+v", art[c.ID])
	}
	// 分级过滤后唯一带图的 m1 被排除（给 m1 加个超分级值验证）。
	if _, err := db.Exec(`UPDATE items SET rating_score = 90 WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	art, err = db.CollectionFallbackArtwork(context.Background(), []string{c.ID}, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	if art[c.ID].PosterPath != "" {
		t.Fatalf("fallback should respect rating, got %+v", art[c.ID])
	}

	// 改名 / 简介 / 隐藏。
	newName := "新名字"
	newOverview := "新简介"
	hidden := true
	if err := db.UpdateCollectionMeta(context.Background(), c.ID, &newName, &newOverview, &hidden); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetCollection(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != newName || got.Overview != newOverview || !got.Hidden {
		t.Fatalf("updated = %+v", got)
	}

	// 成员增删。
	if n, err := db.AddCollectionItems(context.Background(), c.ID, []string{"m3", "s1", "nope"}, CollectionSourceManual); err != nil || n != 1 {
		t.Fatalf("added = %d, err = %v", n, err)
	}
	if n, err := db.RemoveCollectionItems(context.Background(), c.ID, []string{"m2"}); err != nil || n != 1 {
		t.Fatalf("removed = %d, err = %v", n, err)
	}
	// 整体替换。
	if err := db.ReplaceManualCollectionItems(context.Background(), c.ID, []string{"m4", "m5"}); err != nil {
		t.Fatal(err)
	}
	ids, err := db.CollectionMemberIDs(context.Background(), c.ID)
	if err != nil || len(ids) != 2 {
		t.Fatalf("members after replace = %v, err = %v", ids, err)
	}
	if members, _ := db.CollectionMembers(context.Background(), c.ID, nil, 0); len(members) != 2 || members[0].ID != "m4" {
		t.Fatalf("members order after replace = %v", memberIDs(members))
	}

	// 删除合集，映射级联清理。
	if err := db.DeleteCollection(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetCollection(context.Background(), c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get deleted err = %v", err)
	}
	if byItem, err := db.CollectionsForItems(context.Background(), []string{"m4"}); err != nil || len(byItem["m4"]) != 0 {
		t.Fatalf("links after delete = %v, err = %v", byItem, err)
	}
}

func TestCollectionImageRefsIncludedAndCleared(t *testing.T) {
	db := newTestDB(t)
	c, err := db.UpsertTMDBCollection(context.Background(), "300", "带图合集", "images/col-poster.jpg", "images/col-backdrop.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCollectionDetails(context.Background(), c.ID, "带图合集", "简介", "images/col-poster.jpg", "images/col-backdrop.jpg"); err != nil {
		t.Fatal(err)
	}
	refs, err := db.ReferencedImagePaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := refs["images/col-poster.jpg"]; !ok {
		t.Fatal("collection poster missing from ReferencedImagePaths")
	}
	if _, ok := refs["images/col-backdrop.jpg"]; !ok {
		t.Fatal("collection backdrop missing from ReferencedImagePaths")
	}

	// 清理不存在的文件引用后，合集图片字段被清空且详情标记复位（下次回填会重下）。
	n, err := db.ClearImageRefs(context.Background(), []string{"images/col-poster.jpg", "images/col-backdrop.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("cleared = %d, want 2", n)
	}
	got, err := db.GetCollection(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PosterPath != "" || got.BackdropPath != "" || got.MetadataChecked {
		t.Fatalf("collection after clear = %+v", got)
	}
	// 详情标记复位后重新进入待补详情队列。
	if n, err := db.CountCollectionsNeedingDetails(context.Background()); err != nil || n != 1 {
		t.Fatalf("needing details = %d, err = %v", n, err)
	}
}

func TestCollectionChecksAndBackfillCandidates(t *testing.T) {
	db := newTestDB(t)
	libA, _ := seedCollectionFixture(t, db)
	// seedCollectionFixture 建了 5 部电影，全部待检查。
	if n, err := db.CountMoviesMissingCollectionCheck(context.Background()); err != nil || n != 5 {
		t.Fatalf("missing checks = %d, err = %v", n, err)
	}
	cands, err := db.MoviesMissingCollectionCheck(context.Background(), "", 2)
	if err != nil || len(cands) != 2 {
		t.Fatalf("candidates = %v, err = %v", cands, err)
	}
	// 游标分页：从第一页最后一条之后继续。
	next, err := db.MoviesMissingCollectionCheck(context.Background(), cands[1].ID, 10)
	if err != nil || len(next) != 3 {
		t.Fatalf("next page = %d, err = %v", len(next), err)
	}
	for _, id := range []string{"m1", "m2"} {
		if err := db.MarkItemCollectionChecked(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := db.CountMoviesMissingCollectionCheck(context.Background()); err != nil || n != 3 {
		t.Fatalf("after mark = %d, err = %v", n, err)
	}
	// 重新识别/重置刮削后清掉检查标记，回填会重新处理。
	if err := db.ClearItemCollectionCheck(context.Background(), "m1"); err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountMoviesMissingCollectionCheck(context.Background()); err != nil || n != 4 {
		t.Fatalf("after clear = %d, err = %v", n, err)
	}
	// 电影才检查，剧集不算。
	if _, err := db.Exec(`INSERT INTO item_collection_checks (item_id, checked_at) SELECT id, ? FROM items WHERE type <> 'Movie'`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountMoviesMissingCollectionCheck(context.Background()); err != nil || n != 4 {
		t.Fatalf("series should be ignored, missing = %d, err = %v", n, err)
	}
	_ = libA
}

func TestCollectionAdminListIncludesSmallCollections(t *testing.T) {
	db := newTestDB(t)
	_, _ = seedCollectionFixture(t, db)

	empty, err := db.CreateManualCollection(context.Background(), "空合集", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	single, err := db.CreateManualCollection(context.Background(), "单成员合集", "", []string{"m1"})
	if err != nil {
		t.Fatal(err)
	}

	// 客户端口径：成员 < 2 的合集不出现。
	if _, total, err := db.ListCollections(context.Background(), CollectionFilter{
		IncludeManual: true, UserID: "u1", Limit: 50,
	}); err != nil || total != 0 {
		t.Fatalf("client list total = %d, err = %v", total, err)
	}
	// 管理端口径（MinMembers < 0）：空合集和单成员合集都要列出来，成员数为真实值。
	cols, total, err := db.ListCollections(context.Background(), CollectionFilter{
		IncludeManual: true, UserID: "u1", MinMembers: -1, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(cols) != 2 {
		t.Fatalf("admin list total = %d, len = %d", total, len(cols))
	}
	byID := map[string]*Collection{}
	for _, c := range cols {
		byID[c.ID] = c
	}
	if got := byID[empty.ID]; got == nil || got.MemberCount != 0 {
		t.Fatalf("empty collection = %+v", got)
	}
	if got := byID[single.ID]; got == nil || got.MemberCount != 1 {
		t.Fatalf("single collection = %+v", got)
	}
	// 管理端带库过滤时，空合集因没有成员被过滤，单成员合集仍按其成员所在库保留。
	m1, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ListCollections(context.Background(), CollectionFilter{
		LibraryIDs: []string{m1.LibraryID}, IncludeManual: true, UserID: "u1", MinMembers: -1, Limit: 50,
	}); err != nil || total != 1 {
		t.Fatalf("admin list with library filter total = %d, err = %v", total, err)
	}
}

func TestCollectionNameLockedAndAtomicSet(t *testing.T) {
	db := newTestDB(t)
	_, _ = seedCollectionFixture(t, db)

	// 独立影片先建一个手动合集映射，验证自动映射替换不会动手动映射。
	manual, err := db.CreateManualCollection(context.Background(), "手动合集", "", []string{"m1"})
	if err != nil {
		t.Fatal(err)
	}

	// 回填写入归属（事务内建合集 + 映射 + 已检查）。
	if err := db.SetItemTMDBCollection(context.Background(), "m1", "400", "系列原名"); err != nil {
		t.Fatal(err)
	}
	byItem, err := db.CollectionsForItems(context.Background(), []string{"m1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byItem["m1"]) != 2 {
		t.Fatalf("m1 should belong to manual + tmdb, got %d", len(byItem["m1"]))
	}
	var tmdbCol *Collection
	for _, c := range byItem["m1"] {
		if c.Source == CollectionSourceTMDB {
			tmdbCol = c
		}
	}
	if tmdbCol == nil || tmdbCol.Name != "系列原名" {
		t.Fatalf("tmdb collection = %+v", tmdbCol)
	}
	if n, err := db.CountMoviesMissingCollectionCheck(context.Background()); err != nil || n != 4 {
		t.Fatalf("missing checks = %d, err = %v", n, err)
	}

	// 管理员改名后锁定：后续 TMDB 回填/详情刷新/重刮都不覆盖名称。
	custom := "自定义名称"
	if err := db.UpdateCollectionMeta(context.Background(), tmdbCol.ID, &custom, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetCollection(context.Background(), tmdbCol.ID); err != nil || !got.NameLocked || got.Name != custom {
		t.Fatalf("after rename = %+v, err = %v", got, err)
	}
	if _, err := db.UpsertTMDBCollection(context.Background(), "400", "TMDB 新名", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCollectionDetails(context.Background(), tmdbCol.ID, "TMDB 新名", "简介", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.SetItemTMDBCollection(context.Background(), "m1", "400", "TMDB 新名"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetCollection(context.Background(), tmdbCol.ID); err != nil || got.Name != custom || got.Overview != "简介" {
		t.Fatalf("locked name overwritten = %+v, err = %v", got, err)
	}
	// 未锁定前照常跟随 TMDB 改名。
	other, err := db.UpsertTMDBCollection(context.Background(), "401", "旧名", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetItemTMDBCollection(context.Background(), "m2", "401", "新名"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetCollection(context.Background(), other.ID); err != nil || got.Name != "新名" {
		t.Fatalf("unlocked rename = %+v, err = %v", got, err)
	}

	// 影片变成独立影片：只清自动映射，手动映射保留；空掉的自动合集被清理。
	if err := db.SetItemTMDBCollection(context.Background(), "m1", "", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := db.DeleteEmptyTMDBCollections(context.Background()); err != nil || n != 1 {
		t.Fatalf("deleted empty = %d, err = %v", n, err)
	}
	if _, err := db.GetCollection(context.Background(), tmdbCol.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty tmdb collection should be deleted, err = %v", err)
	}
	byItem, err = db.CollectionsForItems(context.Background(), []string{"m1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byItem["m1"]) != 1 || byItem["m1"][0].ID != manual.ID {
		t.Fatalf("m1 after unlink = %+v", byItem["m1"])
	}
	// 有成员的自动合集不会被清理。
	if n, err := db.DeleteEmptyTMDBCollections(context.Background()); err != nil || n != 0 {
		t.Fatalf("deleted non-empty = %d, err = %v", n, err)
	}
}

func TestUpdateManualCollectionAtomic(t *testing.T) {
	db := newTestDB(t)
	_, _ = seedCollectionFixture(t, db)
	c, err := db.CreateManualCollection(context.Background(), "旧名", "旧简介", []string{"m1", "m2"})
	if err != nil {
		t.Fatal(err)
	}
	newName := "新名"
	if err := db.UpdateManualCollection(context.Background(), c.ID, &newName, nil, nil, []string{"m3"}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetCollection(context.Background(), c.ID)
	if err != nil || got.Name != newName {
		t.Fatalf("updated = %+v, err = %v", got, err)
	}
	if ids, err := db.CollectionMemberIDs(context.Background(), c.ID); err != nil || len(ids) != 1 || ids[0] != "m3" {
		t.Fatalf("members = %v, err = %v", ids, err)
	}
	// 合集不存在时返回 ErrNotFound，且不产生半截修改。
	if err := db.UpdateManualCollection(context.Background(), "no-such-id", &newName, nil, nil, []string{"m4"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing collection err = %v", err)
	}
}

func TestCollectionDetailsVersionAndArtwork(t *testing.T) {
	db := newTestDB(t)
	c, err := db.UpsertTMDBCollection(context.Background(), "500", "系列", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCollectionDetails(context.Background(), c.ID, "系列", "简介", "images/p1.jpg", "images/b1.jpg"); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetCollection(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.MetadataChecked || got.DetailsVersion != CollectionDetailsVersion {
		t.Fatalf("details flags = %+v", got)
	}
	if got.PosterPath != "images/p1.jpg" || got.BackdropPath != "images/b1.jpg" || got.Overview != "简介" {
		t.Fatalf("details = %+v", got)
	}
	if n, err := db.CountCollectionsNeedingDetails(context.Background()); err != nil || n != 0 {
		t.Fatalf("needing details = %d, err = %v", n, err)
	}
	// 旧版本合集即使已标记同步，也要重新拉详情（中文图重刷）。
	if _, err := db.Exec(`UPDATE collections SET details_version = 0 WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountCollectionsNeedingDetails(context.Background()); err != nil || n != 1 {
		t.Fatalf("old version needing details = %d, err = %v", n, err)
	}
	pending, err := db.CollectionsNeedingDetails(context.Background(), 0, "", 10)
	if err != nil || len(pending) != 1 || pending[0].ID != c.ID || pending[0].DetailsVersion != 0 {
		t.Fatalf("pending = %+v, err = %v", pending, err)
	}
	// 404 标记同样推进版本，不会反复重拉。
	if err := db.MarkCollectionDetailsChecked(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountCollectionsNeedingDetails(context.Background()); err != nil || n != 0 {
		t.Fatalf("after 404 mark needing details = %d, err = %v", n, err)
	}
	// 图片单独更新：尊重自定义图锁定，空参数不覆盖已有图。
	if err := db.SetCollectionImage(context.Background(), c.ID, "primary", "custom/p.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCollectionArtwork(context.Background(), c.ID, "images/new.jpg", "images/newb.jpg"); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetCollection(context.Background(), c.ID)
	if got.PosterPath != "custom/p.jpg" || got.BackdropPath != "images/newb.jpg" {
		t.Fatalf("after artwork update = %+v", got)
	}
	if err := db.UpdateCollectionArtwork(context.Background(), c.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetCollection(context.Background(), c.ID)
	if got.PosterPath != "custom/p.jpg" || got.BackdropPath != "images/newb.jpg" {
		t.Fatalf("empty artwork should keep old = %+v", got)
	}
}
