package store

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func seedEpisode(t *testing.T, db *DB, id, seriesID, seasonID string, season, episode int) {
	t.Helper()
	if err := db.UpsertItem(context.Background(), &Item{
		ID:                id,
		LibraryID:         "lib",
		ParentID:          seasonID,
		Type:              TypeEpisode,
		Name:              "第 " + strconv.Itoa(episode) + " 集",
		SortName:          "0" + strconv.Itoa(episode),
		SeriesID:          seriesID,
		SeasonID:          seasonID,
		IndexNumber:       episode,
		ParentIndexNumber: season,
	}); err != nil {
		t.Fatal(err)
	}
}

func nextUpIDs(t *testing.T, db *DB, userID, seriesID string) []string {
	t.Helper()
	items, _, err := db.NextUp(context.Background(), userID, 50, 0, seriesID, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestNextUp(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)

	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 0 {
		t.Fatalf("no progress should give empty next up, got %v", ids)
	}

	// 看完 e1 → 下一集 e2
	if err := db.SetPlayed(context.Background(), "u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 1 || ids[0] != "e2" {
		t.Fatalf("after watching e1: %v, want [e2]", ids)
	}

	// e2 看到一半 → 还是 e2
	if err := db.UpsertPlaystate(context.Background(), "u1", "e2", 6000, false); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 1 || ids[0] != "e2" {
		t.Fatalf("partial e2: %v, want [e2]", ids)
	}

	// 看完 e2 → e3
	if err := db.SetPlayed(context.Background(), "u1", "e2", true); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 1 || ids[0] != "e3" {
		t.Fatalf("after watching e2: %v, want [e3]", ids)
	}

	// 全看完 → 空
	if err := db.SetPlayed(context.Background(), "u1", "e3", true); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 0 {
		t.Fatalf("all watched: %v, want []", ids)
	}

	// 指定剧集过滤
	if ids := nextUpIDs(t, db, "u1", "other-series"); len(ids) != 0 {
		t.Fatalf("series filter: %v, want []", ids)
	}
}

func TestNextUpLimit(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)

	if err := db.SetPlayed(context.Background(), "u1", "e1", true); err != nil {
		t.Fatal(err)
	}

	items, total, err := db.NextUp(context.Background(), "u1", 1, 0, "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("limit page: total=%d items=%v", total, items)
	}

	items, total, err = db.NextUp(context.Background(), "u1", 1, 1, "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 0 {
		t.Fatalf("second page: total=%d items=%v, want empty", total, items)
	}
}

// EnableResumable=false 时，下一集看到一半就跳过整部剧，
// 避免「接下来观看」和「继续观看」出现同一条目。
func TestNextUpResumable(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)

	if err := db.SetPlayed(context.Background(), "u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate(context.Background(), "u1", "e2", 6000, false); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 50, IncludeResumable: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("resumable=false should skip series, got %v", items)
	}

	// 官方默认 true 仍返回看到一半的 e2。
	items, _, err = db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 50, IncludeResumable: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("resumable=true = %v, want [e2]", items)
	}

	// e2 看完后，resumable=false 应该给出 e3。
	if err := db.SetPlayed(context.Background(), "u1", "e2", true); err != nil {
		t.Fatal(err)
	}
	items, _, err = db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 50, IncludeResumable: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "e3" {
		t.Fatalf("after e2 = %v, want [e3]", items)
	}
}

// 全剧看完后默认不出现；EnableRewatching 按最近一次播放继续往后找。
func TestNextUpRewatching(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)
	for _, id := range []string{"e1", "e2", "e3"} {
		if err := db.SetPlayed(context.Background(), "u1", id, true); err != nil {
			t.Fatal(err)
		}
	}

	items, _, err := db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("fully watched without rewatching = %v, want empty", items)
	}

	// 模拟最近重看了 e1：按播放时间排在 e3 之后，下一集是 e2。
	if _, err := db.Exec(`UPDATE playstates SET updated_at = ? WHERE user_id = 'u1' AND item_id = 'e1'`,
		time.Now().Unix()+10); err != nil {
		t.Fatal(err)
	}
	items, _, err = db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 50, IncludeRewatching: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("rewatching = %v, want [e2]", items)
	}
}

// NextUpDateCutoff 只保留最后观看时间在窗口内的剧。
func TestNextUpDateCutoff(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)
	if err := db.SetPlayed(context.Background(), "u1", "e1", true); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.NextUpQuery(context.Background(), NextUpOptions{
		UserID: "u1", Limit: 50, DateCutoff: time.Now().Unix() + 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("future cutoff = %v, want empty", items)
	}

	items, _, err = db.NextUpQuery(context.Background(), NextUpOptions{
		UserID: "u1", Limit: 50, DateCutoff: time.Now().Unix() - 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("past cutoff = %v, want [e2]", items)
	}
}

// 指定 SeriesId 时不应受 NextUpDateCutoff 影响，详情页才能继续显示老剧的下一集。
func TestNextUpSeriesIgnoresCutoff(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)
	if err := db.SetPlayed(context.Background(), "u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	items, _, err := db.NextUpQuery(context.Background(), NextUpOptions{
		UserID: "u1", Limit: 50, SeriesID: "s1",
		DateCutoff: time.Now().Unix() + 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("series-scoped cutoff = %v, want [e2]", items)
	}
}

// 多部剧走批量查询时：顺序按最近播放倒序，每部剧各自找到正确的下一集。
func TestNextUpBatchSeriesOrder(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)
	for _, sid := range []string{"s2", "s3"} {
		if err := db.UpsertItem(context.Background(), &Item{ID: sid, LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: sid, SortName: sid}); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertItem(context.Background(), &Item{ID: sid + "se", LibraryID: "lib", ParentID: sid, Type: TypeSeason, Name: "第 1 季", SeriesID: sid, IndexNumber: 1}); err != nil {
			t.Fatal(err)
		}
		seedEpisode(t, db, sid+"e1", sid, sid+"se", 1, 1)
		seedEpisode(t, db, sid+"e2", sid, sid+"se", 1, 2)
	}
	now := time.Now().Unix()
	steps := []struct {
		item string
		at   int64
	}{
		{"e1", now - 300},
		{"s2e1", now - 200},
		{"s3e1", now - 100},
	}
	for _, st := range steps {
		if err := db.SetPlayed(context.Background(), "u1", st.item, true); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE playstates SET updated_at = ? WHERE user_id = 'u1' AND item_id = ?`, st.at, st.item); err != nil {
			t.Fatal(err)
		}
	}

	items, total, err := db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(items) != 3 {
		t.Fatalf("total=%d items=%d, want 3", total, len(items))
	}
	want := []string{"s3e2", "s2e2", "e2"}
	for i, id := range want {
		if items[i].ID != id {
			t.Fatalf("order = [%s %s %s], want %v", items[0].ID, items[1].ID, items[2].ID, want)
		}
	}
}

// 多部剧全看完时，重看分支按各自最近播放的集往后找。
func TestNextUpBatchRewatching(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedEpisode(t, db, "e3", "s1", "se1", 1, 3)
	for _, sid := range []string{"s2"} {
		if err := db.UpsertItem(context.Background(), &Item{ID: sid, LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: sid, SortName: sid}); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertItem(context.Background(), &Item{ID: sid + "se", LibraryID: "lib", ParentID: sid, Type: TypeSeason, Name: "第 1 季", SeriesID: sid, IndexNumber: 1}); err != nil {
			t.Fatal(err)
		}
		seedEpisode(t, db, sid+"e1", sid, sid+"se", 1, 1)
		seedEpisode(t, db, sid+"e2", sid, sid+"se", 1, 2)
	}
	for _, id := range []string{"e1", "e2", "e3", "s2e1", "s2e2"} {
		if err := db.SetPlayed(context.Background(), "u1", id, true); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	// 每集给不同时间戳：s1 最近重看 e2 → 下一集 e3；s2 最近重看 s2e1 → 下一集 s2e2。
	// s2 最近活动更晚，排序在前。
	updates := []struct {
		item string
		at   int64
	}{
		{"e1", now - 300},
		{"e3", now - 200},
		{"e2", now - 50},
		{"s2e2", now - 200},
		{"s2e1", now - 40},
	}
	for _, u := range updates {
		if _, err := db.Exec(`UPDATE playstates SET updated_at = ? WHERE user_id = 'u1' AND item_id = ?`, u.at, u.item); err != nil {
			t.Fatal(err)
		}
	}

	items, total, err := db.NextUpQuery(context.Background(), NextUpOptions{UserID: "u1", Limit: 10, IncludeRewatching: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(items) != 2 {
		t.Fatalf("total=%d items=%d, want 2", total, len(items))
	}
	if items[0].ID != "s2e2" || items[1].ID != "e3" {
		t.Fatalf("rewatch batch = [%s %s], want [s2e2 e3]", items[0].ID, items[1].ID)
	}
}
