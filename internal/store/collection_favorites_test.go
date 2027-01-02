package store

import (
	"context"
	"testing"
)

func TestCollectionFavoritesFilterAndIsolation(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	seedCollectionFixture(t, db)
	alice, err := db.CreateUser(ctx, "alice", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := db.CreateUser(ctx, "bob", "x", false)
	if err != nil {
		t.Fatal(err)
	}

	c1, err := db.UpsertTMDBCollection(ctx, "100", "系列一", "", "")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := db.UpsertTMDBCollection(ctx, "200", "系列二", "", "")
	if err != nil {
		t.Fatal(err)
	}
	c3, err := db.UpsertTMDBCollection(ctx, "300", "系列三", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range [][2]string{
		{"m1", c1.ID}, {"m2", c1.ID},
		{"m3", c2.ID}, {"m4", c2.ID},
		{"m4", c3.ID}, {"m5", c3.ID},
	} {
		if err := db.LinkItemCollection(ctx, link[0], link[1], CollectionSourceTMDB); err != nil {
			t.Fatal(err)
		}
	}
	_ = alice

	list := func(userID string, favOnly bool) (map[string]bool, int) {
		t.Helper()
		cols, total, err := db.ListCollections(ctx, CollectionFilter{
			IncludeAuto: true, IncludeManual: true, FavoriteOnly: favOnly,
			UserID: userID, Limit: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, c := range cols {
			got[c.ID] = true
		}
		return got, total
	}

	// 未收藏时，收藏筛选一个合集都不返回；不带筛选仍是 3 个。
	if got, total := list(alice.ID, true); total != 0 || len(got) != 0 {
		t.Fatalf("favorites before bookmark = %v (total %d)", got, total)
	}
	if got, total := list(alice.ID, false); total != 3 || len(got) != 3 {
		t.Fatalf("all collections = %v (total %d)", got, total)
	}

	if err := db.SetCollectionFavorite(ctx, alice.ID, c2.ID, true); err != nil {
		t.Fatal(err)
	}
	// 重复收藏幂等。
	if err := db.SetCollectionFavorite(ctx, alice.ID, c2.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SetCollectionFavorite(ctx, alice.ID, c3.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, total := list(alice.ID, true); total != 2 || !got[c2.ID] || !got[c3.ID] {
		t.Fatalf("alice favorites = %v (total %d)", got, total)
	}
	favs, err := db.CollectionFavoriteIDs(ctx, alice.ID, []string{c1.ID, c2.ID, c3.ID})
	if err != nil || len(favs) != 2 || !favs[c2.ID] || !favs[c3.ID] || favs[c1.ID] {
		t.Fatalf("alice favorite ids = %v, err = %v", favs, err)
	}
	// 收藏按用户隔离：bob 看不到 alice 的收藏，也只有自己的。
	if got, total := list(bob.ID, true); total != 0 || len(got) != 0 {
		t.Fatalf("bob favorites = %v (total %d)", got, total)
	}
	if err := db.SetCollectionFavorite(ctx, bob.ID, c1.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, total := list(bob.ID, true); total != 1 || !got[c1.ID] {
		t.Fatalf("bob favorites after bookmark = %v (total %d)", got, total)
	}

	// 取消收藏后从收藏筛选里消失，不影响其他用户。
	if err := db.SetCollectionFavorite(ctx, alice.ID, c3.ID, false); err != nil {
		t.Fatal(err)
	}
	if got, total := list(alice.ID, true); total != 1 || !got[c2.ID] {
		t.Fatalf("alice favorites after unbookmark = %v (total %d)", got, total)
	}
	if got, total := list(bob.ID, true); total != 1 || !got[c1.ID] {
		t.Fatalf("bob favorites after alice unbookmark = %v (total %d)", got, total)
	}

	// 收藏筛选与搜索、分级等条件叠加时同时生效。
	cols, total, err := db.ListCollections(ctx, CollectionFilter{
		IncludeAuto: true, IncludeManual: true, FavoriteOnly: true,
		Search: "系列一", UserID: bob.ID, Limit: 50,
	})
	if err != nil || total != 1 || len(cols) != 1 || cols[0].ID != c1.ID {
		t.Fatalf("search + favorites = %v (total %d), err = %v", cols, total, err)
	}
	if _, total, err := db.ListCollections(ctx, CollectionFilter{
		IncludeAuto: true, IncludeManual: true, FavoriteOnly: true,
		Search: "系列一", UserID: alice.ID, Limit: 50,
	}); err != nil || total != 0 {
		t.Fatalf("alice search + favorites total = %d, err = %v", total, err)
	}

	// 已看/未看筛选按成员聚合：c1 的两个成员都看完才算已看。
	if err := db.SetPlayed(ctx, alice.ID, "m1", true); err != nil {
		t.Fatal(err)
	}
	// 只看完一部时 c1 还不算已看。
	if _, total, err := db.ListCollections(ctx, CollectionFilter{
		IncludeAuto: true, IncludeManual: true, PlayedOnly: true, UserID: alice.ID, Limit: 50,
	}); err != nil || total != 0 {
		t.Fatalf("partly played total = %d, err = %v", total, err)
	}
	if err := db.SetPlayed(ctx, alice.ID, "m2", true); err != nil {
		t.Fatal(err)
	}
	played, total, err := db.ListCollections(ctx, CollectionFilter{
		IncludeAuto: true, IncludeManual: true, PlayedOnly: true, UserID: alice.ID, Limit: 50,
	})
	if err != nil || total != 1 || len(played) != 1 || played[0].ID != c1.ID || played[0].PlayedCount != 2 {
		t.Fatalf("played collections = %v (total %d), err = %v", played, total, err)
	}
	unplayed, total, err := db.ListCollections(ctx, CollectionFilter{
		IncludeAuto: true, IncludeManual: true, UnplayedOnly: true, UserID: alice.ID, Limit: 50,
	})
	if err != nil || total != 2 || len(unplayed) != 2 {
		t.Fatalf("unplayed collections = %v (total %d), err = %v", unplayed, total, err)
	}
	for _, c := range unplayed {
		if c.ID == c1.ID {
			t.Fatalf("fully played collection %s should not be in unplayed list", c.ID)
		}
	}
	// 别人的观看状态不影响 alice 的统计：bob 没看过任何成员。
	if _, total, err := db.ListCollections(ctx, CollectionFilter{
		IncludeAuto: true, IncludeManual: true, PlayedOnly: true, UserID: bob.ID, Limit: 50,
	}); err != nil || total != 0 {
		t.Fatalf("bob played collections total = %d, err = %v", total, err)
	}
}
