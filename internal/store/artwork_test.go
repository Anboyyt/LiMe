package store

import (
	"context"
	"testing"
	"time"
)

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

	items, err := db.MissingArtworkCandidates(context.Background(), now-30*86400, now-86400)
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
	items, err = db.MissingArtworkCandidates(context.Background(), now+30*86400, now+86400)
	if err != nil || len(items) != 1 {
		t.Fatalf("candidate after cooldown = %+v, %v", items, err)
	}
	items, err = db.MissingArtworkCandidates(context.Background(), now-30*86400, now-86400)
	if err != nil || len(items) != 0 {
		t.Fatalf("candidate during cooldown = %+v, %v", items, err)
	}
}
