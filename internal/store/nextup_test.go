package store

import (
	"strconv"
	"testing"
	"time"
)

func seedEpisode(t *testing.T, db *DB, id, seriesID, seasonID string, season, episode int) {
	t.Helper()
	if err := db.UpsertItem(&Item{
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
	items, _, err := db.NextUp(userID, 50, 0, seriesID, nil, 0)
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
	if err := db.SetPlayed("u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 1 || ids[0] != "e2" {
		t.Fatalf("after watching e1: %v, want [e2]", ids)
	}

	// e2 看到一半 → 还是 e2
	if err := db.UpsertPlaystate("u1", "e2", 6000, false); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 1 || ids[0] != "e2" {
		t.Fatalf("partial e2: %v, want [e2]", ids)
	}

	// 看完 e2 → e3
	if err := db.SetPlayed("u1", "e2", true); err != nil {
		t.Fatal(err)
	}
	if ids := nextUpIDs(t, db, "u1", ""); len(ids) != 1 || ids[0] != "e3" {
		t.Fatalf("after watching e2: %v, want [e3]", ids)
	}

	// 全看完 → 空
	if err := db.SetPlayed("u1", "e3", true); err != nil {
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

	if err := db.SetPlayed("u1", "e1", true); err != nil {
		t.Fatal(err)
	}

	items, total, err := db.NextUp("u1", 1, 0, "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("limit page: total=%d items=%v", total, items)
	}

	items, total, err = db.NextUp("u1", 1, 1, "", nil, 0)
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

	if err := db.SetPlayed("u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPlaystate("u1", "e2", 6000, false); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.NextUpQuery(NextUpOptions{UserID: "u1", Limit: 50, IncludeResumable: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("resumable=false should skip series, got %v", items)
	}

	// 官方默认 true 仍返回看到一半的 e2。
	items, _, err = db.NextUpQuery(NextUpOptions{UserID: "u1", Limit: 50, IncludeResumable: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "e2" {
		t.Fatalf("resumable=true = %v, want [e2]", items)
	}

	// e2 看完后，resumable=false 应该给出 e3。
	if err := db.SetPlayed("u1", "e2", true); err != nil {
		t.Fatal(err)
	}
	items, _, err = db.NextUpQuery(NextUpOptions{UserID: "u1", Limit: 50, IncludeResumable: false})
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
		if err := db.SetPlayed("u1", id, true); err != nil {
			t.Fatal(err)
		}
	}

	items, _, err := db.NextUpQuery(NextUpOptions{UserID: "u1", Limit: 50})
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
	items, _, err = db.NextUpQuery(NextUpOptions{UserID: "u1", Limit: 50, IncludeRewatching: true})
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
	if err := db.SetPlayed("u1", "e1", true); err != nil {
		t.Fatal(err)
	}

	items, _, err := db.NextUpQuery(NextUpOptions{
		UserID: "u1", Limit: 50, DateCutoff: time.Now().Unix() + 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("future cutoff = %v, want empty", items)
	}

	items, _, err = db.NextUpQuery(NextUpOptions{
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
	if err := db.SetPlayed("u1", "e1", true); err != nil {
		t.Fatal(err)
	}
	items, _, err := db.NextUpQuery(NextUpOptions{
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
