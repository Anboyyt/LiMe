package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSourcesForProbeWarmup(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // 有 s1/e1/e2 + m1，library=lib

	now := time.Now()
	// 新条目：应该被预热
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "new1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "新电影", SortName: "新电影", CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "src-new", ItemID: "new1", URL: "http://example/1", ProbeStatus: "none",
	}); err != nil {
		t.Fatal(err)
	}
	// 老条目但有观看进度：应该被预热
	if _, err := db.Exec(`UPDATE items SET created_at = ? WHERE id = 'e1'`, now.Add(-90*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "src-progress", ItemID: "e1", URL: "http://example/2", ProbeStatus: "none",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), "u1", "e1", 1200, false); err != nil {
		t.Fatal(err)
	}
	// 老条目无进度：不该被预热
	if _, err := db.Exec(`UPDATE items SET created_at = ? WHERE id = 'e2'`, now.Add(-90*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "src-old", ItemID: "e2", URL: "http://example/3", ProbeStatus: "none",
	}); err != nil {
		t.Fatal(err)
	}
	// 已探测：不该再出现
	if err := db.UpsertMediaSource(context.Background(), &MediaSource{
		ID: "src-done", ItemID: "m1", URL: "http://example/4", ProbeStatus: "done",
	}); err != nil {
		t.Fatal(err)
	}

	srcs, err := db.SourcesForProbeWarmup(context.Background(), now.Add(-7*24*time.Hour).Unix(), 10, "recent")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range srcs {
		got[s.ID] = true
	}
	if !got["src-new"] || !got["src-progress"] {
		t.Fatalf("missing warmup sources: %v", got)
	}
	if got["src-old"] || got["src-done"] {
		t.Fatalf("unexpected warmup sources: %v", got)
	}
}

// 收藏范围：收藏的电影/单集，以及收藏剧集下的单集，其他不选。
func TestSourcesForProbeWarmupFavorites(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // s1 + e1/e2 + m1

	for _, src := range []*MediaSource{
		{ID: "src-ep1", ItemID: "e1", URL: "http://example/e1", ProbeStatus: "none"},
		{ID: "src-ep2", ItemID: "e2", URL: "http://example/e2", ProbeStatus: "none"},
		{ID: "src-movie", ItemID: "m1", URL: "http://example/m1", ProbeStatus: "none"},
	} {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}
	// 收藏 s1 -> e1/e2 都应入选；m1 未收藏不选
	if err := db.SetFavorite(context.Background(), "u1", "s1", true); err != nil {
		t.Fatal(err)
	}
	srcs, err := db.SourcesForProbeWarmup(context.Background(), 0, 10, "favorites")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range srcs {
		got[s.ID] = true
	}
	if !got["src-ep1"] || !got["src-ep2"] || got["src-movie"] {
		t.Fatalf("favorite scope wrong: %v", got)
	}

	// 全库范围（since=0, favoriteOnly=false）三个都在
	srcs, err = db.SourcesForProbeWarmup(context.Background(), 0, 10, "all")
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 3 {
		t.Fatalf("all scope got %d, want 3", len(srcs))
	}
}

// 在追范围：某部剧有未看完进度，整部剧的单集都加入预热。
func TestSourcesForProbeWarmupWatching(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // s1 + e1/e2 + m1

	for _, src := range []*MediaSource{
		{ID: "src-ep1", ItemID: "e1", URL: "http://example/e1", ProbeStatus: "none"},
		{ID: "src-ep2", ItemID: "e2", URL: "http://example/e2", ProbeStatus: "none"},
		{ID: "src-movie", ItemID: "m1", URL: "http://example/m1", ProbeStatus: "none"},
	} {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}
	// e1 有观看进度 -> s1 算在追
	if err := db.UpsertPlaystate(context.Background(), "u1", "e1", 1200, false); err != nil {
		t.Fatal(err)
	}

	srcs, err := db.SourcesForProbeWarmup(context.Background(), 0, 10, "watching")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range srcs {
		got[s.ID] = true
	}
	if !got["src-ep1"] || !got["src-ep2"] {
		t.Fatalf("watching scope missing series episodes: %v", got)
	}
	if got["src-movie"] {
		t.Fatalf("watching scope should not include unfavorited movie: %v", got)
	}

	// 只看收藏时，未收藏的剧集不应出现
	srcs, err = db.SourcesForProbeWarmup(context.Background(), 0, 10, "favorites")
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 0 {
		t.Fatalf("favorites scope = %d items, want 0", len(srcs))
	}
}

// 收藏+在追+最近入库：在追/收藏照旧，另外最近 N 天入库的也入选，过期的老片不选。
func TestSourcesForProbeWarmupWatchingRecent(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // s1 + e1/e2 + m1

	now := time.Now()
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m-old", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "老电影", SortName: "老电影", CreatedAt: now.Add(-90 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	for _, src := range []*MediaSource{
		{ID: "src-ep1", ItemID: "e1", URL: "http://example/e1", ProbeStatus: "none"},
		{ID: "src-ep2", ItemID: "e2", URL: "http://example/e2", ProbeStatus: "none"},
		{ID: "src-movie", ItemID: "m1", URL: "http://example/m1", ProbeStatus: "none"},
		{ID: "src-old", ItemID: "m-old", URL: "http://example/old", ProbeStatus: "none"},
	} {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}
	// 只有 src-old 是 90 天前入库的，其余都是刚入库
	if _, err := db.Exec(`UPDATE media_sources SET ingested_at = ? WHERE id = 'src-old'`,
		now.Add(-90*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	// e1 有观看进度 -> s1 算在追
	if err := db.UpsertPlaystate(context.Background(), "u1", "e1", 1200, false); err != nil {
		t.Fatal(err)
	}

	since := now.Add(-7 * 24 * time.Hour).Unix()
	srcs, err := db.SourcesForProbeWarmup(context.Background(), since, 10, "watching_recent")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range srcs {
		got[s.ID] = true
	}
	if !got["src-ep1"] || !got["src-ep2"] || !got["src-movie"] {
		t.Fatalf("watching_recent missing sources: %v", got)
	}
	if got["src-old"] {
		t.Fatalf("watching_recent should skip old non-watching source: %v", got)
	}

	// 旧范围的语义不变：不包含未收藏、未在追的刚入库电影
	srcs, err = db.SourcesForProbeWarmup(context.Background(), 0, 10, "watching")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range srcs {
		if s.ID == "src-movie" {
			t.Fatalf("watching scope must not include recently ingested movie")
		}
	}
}

// 入库探测兜底：只返回最近入库且待探测的片源。
func TestSourcesRecentIngest(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // s1 + e1/e2 + m1

	now := time.Now()
	for _, src := range []*MediaSource{
		{ID: "src-new", ItemID: "m1", URL: "http://example/new", ProbeStatus: "none"},
		{ID: "src-old", ItemID: "e1", URL: "http://example/old", ProbeStatus: "none"},
		{ID: "src-done", ItemID: "e2", URL: "http://example/done", ProbeStatus: "done"},
	} {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE media_sources SET ingested_at = ? WHERE id = 'src-old'`,
		now.Add(-30*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	srcs, err := db.SourcesRecentIngest(context.Background(), now.Add(-24*time.Hour).Unix(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 1 || srcs[0].ID != "src-new" {
		t.Fatalf("recent ingest sources = %v", srcs)
	}
}

// 入库探测兜底查询必须命中 ingested_at 部分索引，否则大库会扫 29 万待探测行。
func TestRecentIngestQueryUsesPartialIndex(t *testing.T) {
	db := newTestDB(t)
	var warm int
	if err := db.QueryRow(`SELECT COUNT(*) FROM media_sources`).Scan(&warm); err != nil {
		t.Fatalf("warm connection: %v", err)
	}
	rows, err := db.Query(`EXPLAIN QUERY PLAN
SELECT ms.id, ms.item_id, ms.url, ms.duration_ticks, ms.probe_status, ms.updated_at
FROM media_sources ms INDEXED BY idx_media_sources_ingested_pending
WHERE ms.probe_status = 'none' AND ms.ingested_at > 0 AND ms.ingested_at >= ? AND ms.url <> ''
ORDER BY ms.ingested_at DESC
LIMIT ?`, time.Now().Add(-7*24*time.Hour).Unix(), 200)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	joined := strings.Join(plan, " | ")
	if !strings.Contains(joined, "idx_media_sources_ingested_pending") {
		t.Fatalf("recent ingest query should use partial index, got: %s", joined)
	}
}

func TestSourcesForSeriesWarm(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db) // s1 + e1/e2

	for _, src := range []*MediaSource{
		{ID: "s2", ItemID: "e2", URL: "http://example/2", ProbeStatus: "none"},
		{ID: "s1", ItemID: "e1", URL: "http://example/1", ProbeStatus: "none"},
	} {
		if err := db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}
	srcs, err := db.SourcesForSeriesWarm(context.Background(), "s1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 2 || srcs[0].ID != "s1" || srcs[1].ID != "s2" {
		t.Fatalf("order = %v", srcs)
	}

	// 探测过的要排除
	if _, err := db.Exec(`UPDATE media_sources SET probe_status='done' WHERE id='s1'`); err != nil {
		t.Fatal(err)
	}
	srcs, err = db.SourcesForSeriesWarm(context.Background(), "s1", 10)
	if err != nil || len(srcs) != 1 || srcs[0].ID != "s2" {
		t.Fatalf("after done = %v, %v", srcs, err)
	}
}

// 探测失败的片源 24 小时后允许重试；刚失败的不重复排队。
func TestSourcesForProbeWarmupRetriesFailedAfterCooldown(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	now := time.Now()
	for _, s := range []*MediaSource{
		{ID: "src-fail-old", ItemID: "m1", URL: "http://example/old", ProbeStatus: "failed"},
		{ID: "src-fail-new", ItemID: "e1", URL: "http://example/new", ProbeStatus: "failed"},
	} {
		if err := db.UpsertMediaSource(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE media_sources SET updated_at = ? WHERE id = 'src-fail-old'`, now.Add(-25*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE media_sources SET updated_at = ? WHERE id = 'src-fail-new'`, now.Add(-time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	srcs, err := db.SourcesForProbeWarmup(context.Background(), 0, 10, "all")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range srcs {
		got[s.ID] = true
	}
	if !got["src-fail-old"] {
		t.Fatalf("old failed source should be retried: %v", got)
	}
	if got["src-fail-new"] {
		t.Fatalf("recent failed source should be skipped: %v", got)
	}
}
