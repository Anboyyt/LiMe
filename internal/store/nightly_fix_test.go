package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEpisodeRecheckDue(t *testing.T) {
	now := time.Now().Unix()
	day := int64(24 * time.Hour / time.Second)
	oldSeries := now - 90*day
	newSeries := now - 5*day

	cases := []struct {
		name      string
		checkedAt int64
		createdAt int64
		want      bool
	}{
		{"从未检查", 0, oldSeries, true},
		{"新剧 6 天未到期", now - 6*day, newSeries, false},
		{"新剧 8 天到期", now - 8*day, newSeries, true},
		{"老剧 20 天未到期", now - 20*day, oldSeries, false},
		{"老剧 31 天到期", now - 31*day, oldSeries, true},
		{"时间戳在未来视为未到期", now + day, oldSeries, false},
	}
	for _, c := range cases {
		if got := EpisodeRecheckDue(c.checkedAt, c.createdAt, now); got != c.want {
			t.Errorf("%s: EpisodeRecheckDue = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSeasonsWithUnscrapedEpisodesCooldown(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	now := time.Now()
	if _, err := db.Exec(`UPDATE items SET tmdb_id = '99' WHERE id = 'se1'`); err != nil {
		t.Fatal(err)
	}
	// 老剧：剧集条目 60 天前入库，走 30 天冷却。
	oldCreated := now.AddDate(0, 0, -60).Unix()
	if _, err := db.Exec(`UPDATE items SET created_at = ? WHERE id = 's1'`, oldCreated); err != nil {
		t.Fatal(err)
	}

	groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].EpisodeIDs) != 2 {
		t.Fatalf("groups = %+v, want one season with 2 episodes", groups)
	}

	// 标记为刚检查过：老剧 30 天内不再进入候选。
	stamp := now.Unix()
	if err := db.MarkEpisodesChecked(context.Background(), []string{"e1", "e2"}, stamp); err != nil {
		t.Fatal(err)
	}
	if groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now); err != nil || len(groups) != 0 {
		t.Fatalf("cooling groups = %+v, %v; want none", groups, err)
	}
	if groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now.Add(20*24*time.Hour)); err != nil || len(groups) != 0 {
		t.Fatalf("old series should wait 30 days: %+v, %v", groups, err)
	}
	if groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now.Add(31*24*time.Hour)); err != nil || len(groups) != 1 {
		t.Fatalf("old series should be due after 30 days: %+v, %v", groups, err)
	}

	// 新剧 7 天冷却：同样标记后 8 天即到期。
	freshCreated := now.AddDate(0, 0, -2).Unix()
	if _, err := db.Exec(`UPDATE items SET created_at = ? WHERE id = 's1'`, freshCreated); err != nil {
		t.Fatal(err)
	}
	if groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now.Add(8*24*time.Hour)); err != nil || len(groups) != 1 {
		t.Fatalf("new series should be due after 7 days: %+v, %v", groups, err)
	}
	if groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now.Add(3*24*time.Hour)); err != nil || len(groups) != 0 {
		t.Fatalf("new series should still be cooling after 3 days: %+v, %v", groups, err)
	}

	// 已刮削的单集不参与；EpisodeIDsBySeason 只返回该季单集。
	if _, err := db.Exec(`UPDATE items SET scraped_at = ? WHERE id IN ('e1','e2')`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if groups, err := db.SeasonsWithUnscrapedEpisodesAt(context.Background(), now.Add(31*24*time.Hour)); err != nil || len(groups) != 0 {
		t.Fatalf("scraped episodes should be excluded: %+v, %v", groups, err)
	}
	ids, err := db.EpisodeIDsBySeason(context.Background(), "se1")
	if err != nil || len(ids) != 2 {
		t.Fatalf("EpisodeIDsBySeason = %v, %v", ids, err)
	}
}

func TestStampItemRatingCheck(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	if err := db.UpdateItemRating(context.Background(), "m1", ""); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-10 * 24 * time.Hour).Unix()
	if err := db.StampItemRatingCheck(context.Background(), "m1", stamp); err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := db.QueryRow(`SELECT rating_checked_at FROM items WHERE id = 'm1'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != stamp {
		t.Fatalf("rating_checked_at = %d, want %d", got, stamp)
	}
}

func TestBackupToGzip(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	dir := t.TempDir()
	dest := filepath.Join(dir, "lime.db.bak-20261230-000000.gz")
	if err := db.BackupToGzip(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	defer zr.Close()
	data, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 16 || string(data[:15]) != "SQLite format 3" {
		t.Fatalf("decompressed backup is not a sqlite database (%d bytes)", len(data))
	}
	if _, err := os.Stat(dest + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
}
