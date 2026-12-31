package store

import (
	"context"
	"testing"
)

// 手动识别过的 ID 不能被后续扫描用目录里的旧 ID 覆盖，也不能被空 ID 清空。
func TestUpsertPreservesLockedTmdbID(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	m, err := db.GetItem(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	m.TmdbID = "wrong"
	if err := db.UpsertItem(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if err := db.SetItemTmdbID(context.Background(), "m1", "right"); err != nil {
		t.Fatal(err)
	}

	// 模拟重扫：目录名又带回了旧 ID。
	again, _ := db.GetItem(context.Background(), "m1")
	again.TmdbID = "wrong"
	if err := db.UpsertItem(context.Background(), again); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetItem(context.Background(), "m1")
	if got.TmdbID != "right" {
		t.Fatalf("locked id overwritten: %q", got.TmdbID)
	}

	// 目录/NFO 没有 ID 时也不能把已有 ID 清空。
	again, _ = db.GetItem(context.Background(), "m1")
	again.TmdbID = ""
	if err := db.UpsertItem(context.Background(), again); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetItem(context.Background(), "m1")
	if got.TmdbID != "right" {
		t.Fatalf("empty path id cleared tmdb_id: %q", got.TmdbID)
	}
}

// 同一个条目有多种失败时，一键重试只处理一次。
func TestFailedScrapeItemsDedup(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.RecordScrapeFailure(context.Background(), "m1", FailureNotFound, "404"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScrapeFailure(context.Background(), "m1", FailurePoster, "poster"); err != nil {
		t.Fatal(err)
	}
	items, err := db.FailedScrapeItems(context.Background())
	if err != nil || len(items) != 1 || items[0].ID != "m1" {
		t.Fatalf("items = %+v, %v", items, err)
	}
}

// 剧集手动识别要把 ID 同步到所有季和单集，否则 scrapeSeason 还会拿旧 ID。
func TestSetSeriesTmdbIDPropagates(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if err := db.SetSeriesTmdbID(context.Background(), "s1", "456"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s1", "se1", "e1", "e2"} {
		it, err := db.GetItem(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if it.TmdbID != "456" {
			t.Errorf("%s tmdb_id = %q, want 456", id, it.TmdbID)
		}
	}
	var locked int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM items WHERE id IN ('s1','se1','e1','e2') AND tmdb_locked = 1`,
	).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if locked != 4 {
		t.Fatalf("locked = %d, want 4", locked)
	}
}
