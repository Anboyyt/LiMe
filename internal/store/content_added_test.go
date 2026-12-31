package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func testItem(id, typ, seriesID string, createdAt int64) *Item {
	it := &Item{
		ID: id, LibraryID: "lib", ParentID: "lib", Type: typ, Name: id, SortName: id,
		SeriesID: seriesID, UpdatedAt: time.Unix(createdAt, 0),
	}
	if typ == TypeSeries {
		it.ParentID = "lib"
	}
	if typ == TypeEpisode {
		it.ParentID = "se1"
		it.SeasonID = "se1"
	}
	return it
}

func lastEpisodeAt(t *testing.T, db *DB, id string) int64 {
	t.Helper()
	var v int64
	if err := db.QueryRow(`SELECT last_episode_at FROM items WHERE id = ?`, id).Scan(&v); err != nil {
		t.Fatalf("query last_episode_at %s: %v", id, err)
	}
	return v
}

// last_episode_at 跟随单集新增、改时间、换剧和删除变化，供 DateLastContentAdded 排序。
func TestLastEpisodeAtMaintainedByTriggers(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)

	base := int64(1700000000)
	mustUpsert := func(it *Item) {
		t.Helper()
		it.CreatedAt = time.Unix(it.UpdatedAt.Unix(), 0)
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}

	mustUpsert(testItem("s1", TypeSeries, "", base+50))
	mustUpsert(testItem("s2", TypeSeries, "", base+60))
	// 先有单集再补剧集，剧集插入触发器也要取到已有的最新单集时间。
	mustUpsert(testItem("e0", TypeEpisode, "s3", base+400))
	mustUpsert(testItem("s3", TypeSeries, "", base+70))
	if got := lastEpisodeAt(t, db, "s3"); got != base+400 {
		t.Fatalf("series inserted after episode: last_episode_at=%d, want %d", got, base+400)
	}

	mustUpsert(testItem("e1", TypeEpisode, "s1", base+100))
	mustUpsert(testItem("e2", TypeEpisode, "s1", base+200))
	if got := lastEpisodeAt(t, db, "s1"); got != base+200 {
		t.Fatalf("after inserts: last_episode_at=%d, want %d", got, base+200)
	}

	// 最新一集往前改时间，必须重新算 MAX，而不是只增不减。
	if _, err := db.Exec(`UPDATE items SET created_at = ? WHERE id = 'e2'`, base+150); err != nil {
		t.Fatal(err)
	}
	if got := lastEpisodeAt(t, db, "s1"); got != base+150 {
		t.Fatalf("after lowering latest: last_episode_at=%d, want %d", got, base+150)
	}

	// 把 e2 换到 s2，两边都要重算。
	if _, err := db.Exec(`UPDATE items SET series_id = 's2' WHERE id = 'e2'`); err != nil {
		t.Fatal(err)
	}
	if got := lastEpisodeAt(t, db, "s1"); got != base+100 {
		t.Fatalf("old series after move: last_episode_at=%d, want %d", got, base+100)
	}
	if got := lastEpisodeAt(t, db, "s2"); got != base+150 {
		t.Fatalf("new series after move: last_episode_at=%d, want %d", got, base+150)
	}

	// 删除最新一集后回退到剩余单集。
	if _, err := db.Exec(`DELETE FROM items WHERE id = 'e0'`); err != nil {
		t.Fatal(err)
	}
	if got := lastEpisodeAt(t, db, "s3"); got != 0 {
		t.Fatalf("empty series after deleting only episode: last_episode_at=%d, want 0", got)
	}
}

// 没有单集的剧与单集时间的语义和旧 SQL 一致：以最新单集为准，没有才回退自身 created_at。
func TestDateLastContentAddedUsesMaintainedColumn(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	base := int64(1700000000)

	items := []*Item{
		testItem("s1", TypeSeries, "", base+100),
		testItem("s2", TypeSeries, "", base+500),
		testItem("s3", TypeSeries, "", base+300),
		testItem("m1", TypeMovie, "", base+200),
		testItem("e1", TypeEpisode, "s1", base+400),
		testItem("e2", TypeEpisode, "s3", base+100),
	}
	for _, it := range items {
		it.CreatedAt = time.Unix(it.UpdatedAt.Unix(), 0)
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatalf("upsert %s: %v", it.ID, err)
		}
	}

	got, total, err := db.QueryItems(context.Background(), ItemQuery{
		ParentID:   "lib",
		Recursive:  true,
		Types:      []string{TypeSeries, TypeMovie},
		SortBy:     []string{"DateLastContentAdded", "DateCreated", "SortName"},
		Descending: true,
		Limit:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("total=%d, want 4", total)
	}
	ids := make([]string, 0, len(got))
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	// s2 无单集取自身 500；s1 取最新单集 400；m1 取自身 200；s3 的最早单集 100 也按单集算。
	want := []string{"s2", "s1", "m1", "s3"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", ids, want)
	}
}
