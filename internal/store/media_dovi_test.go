package store

import (
	"context"
	"testing"
)

func TestSourcesDoViReprobe(t *testing.T) {
	db := newTestDB(t)

	lib, err := db.UpsertLibrary(context.Background(), "测试", "/strm", "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{ID: "item", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "片", SortName: "片"}); err != nil {
		t.Fatal(err)
	}

	insert := func(id, fileName, videoRange string, dvProfile, updatedAt int64, status string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO media_sources (id, item_id, strm_path, url, cloud, drive_id,
			cloud_file_id, size, container, file_name, version_name, sort_rank, duration_ticks, probe_status,
			strm_mtime, strm_size, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, "item", "/strm/"+id+".strm", "http://x/"+id, "115", "", "", 0, "mkv", fileName, "", 0, 0, status,
			0, 0, updatedAt); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO media_streams (source_id, stream_index, type, codec, video_range, dv_profile)
			VALUES (?,?,?,?,?,?)`, id, 0, "Video", "hevc", videoRange, dvProfile); err != nil {
			t.Fatal(err)
		}
	}

	// 应重探的：
	insert("misclassified-mkv", "Movie.2025.2160p.DoVi.HEVC.mkv", "HDR10", 0, 1, "done")
	insert("misclassified-dv", "Movie.2025.2160p.DV.HDR.HEVC.mkv", "HDR10", 0, 2, "done")
	insert("misclassified-dolbyvision", "Movie.2025.Dolby.Vision.HEVC.mkv", "HDR10", 0, 3, "done")
	insert("legacy-renamed", "renamed.mkv", "DoVi", 0, 4, "done")
	// 不应重探的：
	insert("plain-hdr10", "Movie.2025.2160p.HDR10.HEVC.mkv", "HDR10", 0, 5, "done")
	insert("dvdr", "Movie.2025.DVDRip.x264.mkv", "SDR", 0, 6, "done")
	insert("already-inferred-p5", "Movie.2025.DoVi.P5.mkv", "DoVi", 5, 7, "done")
	insert("already-probed-none", "Movie.2025.DoVi.mkv", "DoVi", -1, 8, "done")
	insert("not-probed", "Movie.2025.DoVi.HEVC.mkv", "DoVi", 0, 9, "none")
	insert("no-url", "Movie.2025.DoVi.HEVC.mkv", "HDR10", 0, 10, "done")
	if _, err := db.Exec(`UPDATE media_sources SET url = '' WHERE id = 'no-url'`); err != nil {
		t.Fatal(err)
	}

	got, err := db.SourcesDoViReprobe(context.Background(), 50)
	if err != nil {
		t.Fatalf("SourcesDoViReprobe: %v", err)
	}
	ids := make(map[string]bool, len(got))
	for _, s := range got {
		ids[s.ID] = true
	}
	want := []string{"misclassified-mkv", "misclassified-dv", "misclassified-dolbyvision", "legacy-renamed"}
	for _, id := range want {
		if !ids[id] {
			t.Errorf("missing %s in reprobe list %v", id, ids)
		}
	}
	for _, id := range []string{"plain-hdr10", "dvdr", "already-inferred-p5", "already-probed-none", "not-probed", "no-url"} {
		if ids[id] {
			t.Errorf("%s should not be reprobed", id)
		}
	}
	// 按 updated_at 升序。
	for i := 1; i < len(got); i++ {
		if got[i-1].UpdatedAt.After(got[i].UpdatedAt) {
			t.Errorf("result not ordered by updated_at: %v", got)
		}
	}
}
