package store

import (
	"context"
	"fmt"
	"testing"
)

// MediaSourcesByItems 传入超过单批上限的 ID 时仍能完整返回，按块查询不丢数据。
func TestMediaSourcesByItemsChunked(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, 450)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 450; i++ {
		id := fmt.Sprintf("i%03d", i)
		ids = append(ids, id)
		if _, err := tx.Exec(`INSERT INTO items (id, library_id, parent_id, type, name, sort_name, created_at, updated_at)
VALUES (?,?,?,?,?,?,0,0)`, id, lib.ID, lib.ID, TypeMovie, id, id); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO media_sources (id, item_id, strm_path, url, updated_at)
VALUES (?,?,?,?,0)`, "s"+id, id, "/strm/"+id+".strm", "http://cdn/"+id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got, err := db.MediaSourcesByItems(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(ids) {
		t.Fatalf("got %d items, want %d", len(got), len(ids))
	}
	if srcs := got["i449"]; len(srcs) != 1 || srcs[0].ID != "si449" {
		t.Fatalf("i449 = %+v", srcs)
	}
}
