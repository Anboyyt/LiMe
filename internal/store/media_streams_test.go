package store

import (
	"context"
	"fmt"
	"testing"
)

func TestMediaStreamsBySources(t *testing.T) {
	db := newTestDB(t)

	// 造 401 个片源，跨过 400 的分块边界，验证两块结果都合并回来。
	srcIDs := make([]string, 0, 401)
	for i := 0; i < 401; i++ {
		srcIDs = append(srcIDs, fmt.Sprintf("src-%03d", i))
	}

	lib, err := db.UpsertLibrary(context.Background(), "测试", "/strm", "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{ID: "item", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "片", SortName: "片"}); err != nil {
		t.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range srcIDs {
		if _, err := tx.Exec(`INSERT INTO media_sources (id, item_id, strm_path, url, cloud, drive_id,
			cloud_file_id, size, container, file_name, sort_rank, duration_ticks, probe_status,
			strm_mtime, strm_size, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, "item", "/strm/x.strm", "http://x", "115", "", "", 0, "mkv", "x.mkv", 0, 0, "none", 0, 0, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO media_streams (source_id, stream_index, type, codec, width, height)
			VALUES (?,?,?,?,?,?)`, id, 0, "Video", "hevc", 3840, 2160); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := tx.Exec(`INSERT INTO media_streams (source_id, stream_index, type, codec, channels)
				VALUES (?,?,?,?,?)`, id, 1, "Audio", "aac", 2); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got, err := db.MediaStreamsBySources(context.Background(), srcIDs)
	if err != nil {
		t.Fatalf("MediaStreamsBySources: %v", err)
	}
	if len(got) != len(srcIDs) {
		t.Fatalf("分组数 = %d, want %d", len(got), len(srcIDs))
	}
	if n := len(got["src-000"]); n != 2 {
		t.Fatalf("src-000 轨道数 = %d, want 2", n)
	}
	// 跨分块的那一条也要在。
	if n := len(got["src-400"]); n != 1 || got["src-400"][0].Height != 2160 {
		t.Fatalf("src-400 轨道 = %+v", got["src-400"])
	}

	// 没有轨道的片源不出现在 map 里，调用方按 nil 处理。
	empty, err := db.MediaStreamsBySources(context.Background(), []string{"nope"})
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("空结果 = %v", empty)
	}
	if _, err := db.MediaStreamsBySources(context.Background(), nil); err != nil {
		t.Fatalf("nil ids: %v", err)
	}
}

func TestSaveProbeSuccessWritesInOneTransaction(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.UpsertLibrary(context.Background(), "测试", "/strm", "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "item", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie,
		Name: "片", SortName: "片",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "src", ItemID: "item", StrmPath: "/strm/x.strm", URL: "http://x",
	}); err != nil {
		t.Fatal(err)
	}
	ticks := int64(100 * 10_000_000)
	if err := db.SaveProbeSuccess(context.Background(), "src", "item", []MediaStream{
		{Index: 0, Type: "Video", Codec: "hevc", Width: 3840, Height: 2160},
		{Index: 1, Type: "Audio", Codec: "aac", Channels: 2},
	}, ticks); err != nil {
		t.Fatal(err)
	}

	var status string
	var duration int64
	if err := db.QueryRow(`SELECT probe_status, duration_ticks FROM media_sources WHERE id='src'`).Scan(&status, &duration); err != nil {
		t.Fatal(err)
	}
	if status != "done" || duration != ticks {
		t.Fatalf("source = %s / %d", status, duration)
	}
	var runtime int64
	if err := db.QueryRow(`SELECT run_time_ticks FROM items WHERE id='item'`).Scan(&runtime); err != nil {
		t.Fatal(err)
	}
	if runtime != ticks {
		t.Fatalf("item runtime = %d, want %d", runtime, ticks)
	}
	if got, err := db.MediaStreamsBySources(context.Background(), []string{"src"}); err != nil || len(got["src"]) != 2 {
		t.Fatalf("streams = %v err=%v", got, err)
	}
	// 探测成功要刷新 items.probed_at，供客户端 DateModified 判断是否重新拉取详情。
	it, err := db.GetItem(context.Background(), "item")
	if err != nil {
		t.Fatal(err)
	}
	if it.ProbedAt <= 0 {
		t.Fatalf("probed_at not set: %+v", it)
	}
}
