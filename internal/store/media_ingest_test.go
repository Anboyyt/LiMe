package store

import (
	"context"
	"testing"
)

// 同一路径因为条目/来源 ID 变化被重写时，ingested_at/notified_at 必须保留，
// 否则每次容器重启 reconcile 重入库都会再次触发入库通知。
func TestUpsertMediaSourcePreservesNotifyStateByPath(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.UpsertLibrary(context.Background(), "库", "/strm/lib", "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "item1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: TypeMovie, Name: "片", SortName: "片",
	}); err != nil {
		t.Fatal(err)
	}

	first := &MediaSource{
		ID: "srcA", ItemID: "item1", StrmPath: "/strm/lib/a.strm",
		URL: "http://host/a", Size: 1,
	}
	if err := db.UpsertMediaSource(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE media_sources SET ingested_at=111, notified_at=222 WHERE id='srcA'`); err != nil {
		t.Fatal(err)
	}

	// 同路径、不同 source ID（目录改名/条目 ID 变化后会出现）。
	second := &MediaSource{
		ID: "srcB", ItemID: "item1", StrmPath: "/strm/lib/a.strm",
		URL: "http://host/a2", Size: 2,
	}
	if err := db.UpsertMediaSource(context.Background(), second); err != nil {
		t.Fatal(err)
	}

	var ingested, notified int64
	if err := db.QueryRow(`SELECT ingested_at, notified_at FROM media_sources WHERE id='srcB'`).
		Scan(&ingested, &notified); err != nil {
		t.Fatal(err)
	}
	if ingested != 111 || notified != 222 {
		t.Fatalf("notify state = (%d,%d), want (111,222)", ingested, notified)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM media_sources WHERE strm_path='/strm/lib/a.strm'`).
		Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("path rows = %d, want 1", rows)
	}
}
