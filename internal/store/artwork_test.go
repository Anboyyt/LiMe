package store

import (
	"context"
	"testing"
	"time"
)

// 新条目（近期入库或近期上映）无图时只按短冷却复查，不被老条目的 30 天
// 无图冷却挡住；老条目仍按 30 天冷却。
func TestMissingArtworkFreshItemShortCooldown(t *testing.T) {
	db := newTestDB(t)
	now := time.Now().Unix()
	if _, err := db.Exec(`INSERT INTO libraries (id, name, path, kind, created_at) VALUES ('lib','测试','/strm','mixed',?)`, now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m-old", "m-fresh", "m-fresh-date"} {
		it := &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: id, SortName: id, TmdbID: "123", ScrapedAt: 100,
		}
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	twoDaysAgo := now - 2*86400
	// 老条目：一年前入库、两年前上映，两天前确认无图 → 仍在 30 天冷却内。
	if _, err := db.Exec(`UPDATE items SET created_at = ?, premiere_date = ?, art_missing = 1, art_checked_at = ? WHERE id = 'm-old'`,
		now-365*86400, "2024-01-01", twoDaysAgo); err != nil {
		t.Fatal(err)
	}
	// 新条目：昨天入库 → 短冷却已到期。
	if _, err := db.Exec(`UPDATE items SET created_at = ?, premiere_date = '', art_missing = 1, art_checked_at = ? WHERE id = 'm-fresh'`,
		now-86400, twoDaysAgo); err != nil {
		t.Fatal(err)
	}
	// 老库新片：入库很久但上映日期在窗口内 → 同样按短冷却复查。
	if _, err := db.Exec(`UPDATE items SET created_at = ?, premiere_date = ?, art_missing = 1, art_checked_at = ? WHERE id = 'm-fresh-date'`,
		now-365*86400, time.Unix(now-3*86400, 0).Format("2006-01-02"), twoDaysAgo); err != nil {
		t.Fatal(err)
	}

	cd := ArtworkCooldown{
		NoSourceBefore: now - 30*86400,
		RetryBefore:    now - 86400,
		FreshSince:     now - 15*86400,
		FreshDate:      time.Unix(now-15*86400, 0).Format("2006-01-02"),
	}
	items, err := db.MissingArtworkCandidates(context.Background(), cd)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, it := range items {
		got[it.ID] = true
	}
	if got["m-old"] {
		t.Fatalf("old item should stay in 30-day cooldown: %+v", items)
	}
	if !got["m-fresh"] || !got["m-fresh-date"] {
		t.Fatalf("fresh items should be candidates after 24h: %+v", items)
	}
	if n, err := db.CountMissingArtworkCandidates(context.Background(), cd); err != nil || n != 2 {
		t.Fatalf("count = %d, %v, want 2", n, err)
	}
	page, err := db.MissingArtworkCandidatesPage(context.Background(), cd, "", 10)
	if err != nil || len(page) != 2 {
		t.Fatalf("page = %+v, %v, want 2", page, err)
	}
}

// artworkCooldown 构造不启用新条目短冷却的冷却配置（保持老测试语义）。
func artworkCooldown(noSourceBefore, retryBefore int64) ArtworkCooldown {
	return ArtworkCooldown{NoSourceBefore: noSourceBefore, RetryBefore: retryBefore}
}

// 缺图回填写入 art_missing 后，待处理列表和缺图计数都不再反复统计它；
// 冷却到期后又能重新进入候选。
func TestMissingArtworkCandidatesAndMark(t *testing.T) {
	db := newTestDB(t)
	now := time.Now().Unix()
	if _, err := db.Exec(`INSERT INTO libraries (id, name, path, kind, created_at) VALUES ('lib','测试','/strm','mixed',?)`, now); err != nil {
		t.Fatal(err)
	}
	it := &Item{
		ID: "m-art", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "缺图电影", SortName: "缺图电影", TmdbID: "123", ScrapedAt: 100,
	}
	if err := db.UpsertItem(context.Background(), it); err != nil {
		t.Fatal(err)
	}

	items, err := db.MissingArtworkCandidates(context.Background(), artworkCooldown(now-30*86400, now-86400))
	if err != nil || len(items) != 1 || items[0].ID != "m-art" {
		t.Fatalf("candidates = %+v, %v", items, err)
	}

	health, err := db.ScrapeHealth(context.Background())
	if err != nil || health.MissingArtwork != 1 || health.NoArtwork != 0 {
		t.Fatalf("health before = %+v, %v", health, err)
	}

	if err := db.MarkArtworkChecked(context.Background(), "m-art", true); err != nil {
		t.Fatal(err)
	}
	art, err := db.ItemsMissingArtwork(context.Background(), 50)
	if err != nil || len(art) != 0 {
		t.Fatalf("checked item should be hidden, got %+v %v", art, err)
	}
	health, err = db.ScrapeHealth(context.Background())
	if err != nil || health.MissingArtwork != 0 || health.NoArtwork != 1 {
		t.Fatalf("health after = %+v, %v", health, err)
	}

	// 30 天冷却内不重复处理，冷却到期后重新进入候选。
	items, err = db.MissingArtworkCandidates(context.Background(), artworkCooldown(now+30*86400, now+86400))
	if err != nil || len(items) != 1 {
		t.Fatalf("candidate after cooldown = %+v, %v", items, err)
	}
	items, err = db.MissingArtworkCandidates(context.Background(), artworkCooldown(now-30*86400, now-86400))
	if err != nil || len(items) != 0 {
		t.Fatalf("candidate during cooldown = %+v, %v", items, err)
	}
}
