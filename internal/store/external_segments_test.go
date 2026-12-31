package store

import (
	"context"
	"testing"
	"time"
)

func TestExternalCheckUpsert(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if got, err := db.GetExternalCheck(context.Background(), "e1", SegmentSourceTheIntroDB); err != nil || got != nil {
		t.Fatalf("missing check = %+v, %v; want nil", got, err)
	}
	now := time.Now().Unix()
	if err := db.SetExternalCheck(context.Background(), ExternalCheck{
		ItemID: "e1", Provider: SegmentSourceTheIntroDB,
		Status: ExternalStatusNone, CheckedAt: now, ExpiresAt: now + 3600,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetExternalCheck(context.Background(), "e1", SegmentSourceTheIntroDB)
	if err != nil || got == nil || got.Status != ExternalStatusNone || got.ExpiresAt != now+3600 {
		t.Fatalf("check = %+v, %v", got, err)
	}
	if err := db.SetExternalCheck(context.Background(), ExternalCheck{
		ItemID: "e1", Provider: SegmentSourceTheIntroDB,
		Status: ExternalStatusFound, ExpiresAt: 0,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetExternalCheck(context.Background(), "e1", SegmentSourceTheIntroDB)
	if err != nil || got == nil || got.Status != ExternalStatusFound || got.ExpiresAt != 0 {
		t.Fatalf("updated check = %+v, %v", got, err)
	}
}

func TestApplyExternalSegmentsPreservesManualAndBlocksChapter(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	segs := []MediaSegment{
		{Type: SegmentIntro, StartTicks: 10_000_000, EndTicks: 100_000_000},
		{Type: SegmentIntro, StartTicks: 300_000_000, EndTicks: 400_000_000},
		{Type: SegmentOutro, StartTicks: 800_000_000, EndTicks: 900_000_000},
	}
	applied, err := db.ApplyExternalSegments(context.Background(), "e1", segs, SegmentSourceTheIntroDB, "theintrodb:3")
	if err != nil || !applied {
		t.Fatalf("apply = %v, %v; want true", applied, err)
	}
	got, err := db.MediaSegmentsForItem(context.Background(), "e1", nil)
	if err != nil {
		t.Fatal(err)
	}
	intros := 0
	for _, s := range got {
		if s.Source != SegmentSourceTheIntroDB {
			t.Fatalf("source = %q, want external", s.Source)
		}
		if s.Type == SegmentIntro {
			intros++
		}
	}
	if len(got) != 3 || intros != 2 {
		t.Fatalf("segments = %+v, want 3 rows / 2 intros", got)
	}

	// 外部结果再次写入时替换旧的外部片段，保留手动标记。
	if err := db.SetManualSegments(context.Background(), "e1", []MediaSegment{{
		Type: SegmentOutro, StartTicks: 700_000_000, EndTicks: 900_000_000,
	}}); err != nil {
		t.Fatal(err)
	}
	// SetManualSegments 清掉了全部片段并写了手动片尾；再写外部片头时手动片尾不能被覆盖。
	applied, err = db.ApplyExternalSegments(context.Background(), "e1", []MediaSegment{{
		Type: SegmentIntro, StartTicks: 5_000_000, EndTicks: 50_000_000,
	}, {
		Type: SegmentOutro, StartTicks: 800_000_000, EndTicks: 900_000_000,
	}}, SegmentSourceTheIntroDB, "theintrodb:2")
	if err != nil || !applied {
		t.Fatalf("apply with manual = %v, %v", applied, err)
	}
	got, err = db.MediaSegmentsForItem(context.Background(), "e1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var manualOutro, externalIntro int
	for _, s := range got {
		if s.Type == SegmentOutro && s.Source == "manual" {
			manualOutro++
		}
		if s.Type == SegmentIntro && s.Source == SegmentSourceTheIntroDB {
			externalIntro++
		}
		if s.Type == SegmentOutro && s.Source == SegmentSourceTheIntroDB {
			t.Fatal("external outro should not replace manual outro")
		}
	}
	if manualOutro != 1 || externalIntro != 1 {
		t.Fatalf("manualOutro=%d externalIntro=%d segments=%+v", manualOutro, externalIntro, got)
	}

	// 已有章节片段时外部结果不能覆盖。
	if _, err := db.Exec(`DELETE FROM media_segments WHERE item_id = 'e2'`); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMediaSegments(context.Background(), "e2", []MediaSegment{{
		ItemID: "e2", Type: SegmentIntro, StartTicks: 1, EndTicks: 2, Source: "chapter",
	}}, "chapter", ""); err != nil {
		t.Fatal(err)
	}
	applied, err = db.ApplyExternalSegments(context.Background(), "e2", []MediaSegment{{
		Type: SegmentIntro, StartTicks: 3, EndTicks: 4,
	}}, SegmentSourceTheIntroDB, "theintrodb:1")
	if err != nil || applied {
		t.Fatalf("apply over chapter = %v, %v; want false", applied, err)
	}
}

func TestSeasonEpisodesNeedingExternalAndCoverage(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	seedSourcesForFingerprint(t, db)

	now := time.Now().Unix()
	ids, err := db.SeasonEpisodesNeedingExternal(context.Background(), "s1", 1, SegmentSourceTheIntroDB, now, 1, 10)
	if err != nil || len(ids) != 2 {
		t.Fatalf("needing = %v, %v; want 2 episodes", ids, err)
	}
	total, covered, err := db.SeasonSegmentCoverage(context.Background(), "s1", 1)
	if err != nil || total != 2 || covered != 0 {
		t.Fatalf("coverage = %d/%d, %v", covered, total, err)
	}

	// 外部命中后不再需要查询；覆盖计数 +1。
	if applied, err := db.ApplyExternalSegments(context.Background(), "e1", []MediaSegment{{
		Type: SegmentIntro, StartTicks: 1_000_000, EndTicks: 20_000_000,
	}}, SegmentSourceTheIntroDB, "theintrodb:1"); err != nil || !applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	if err := db.SetExternalCheck(context.Background(), ExternalCheck{
		ItemID: "e1", Provider: SegmentSourceTheIntroDB,
		Status: ExternalStatusFound, CheckedAt: now, ExpiresAt: 0,
	}); err != nil {
		t.Fatal(err)
	}
	ids, err = db.SeasonEpisodesNeedingExternal(context.Background(), "s1", 1, SegmentSourceTheIntroDB, now, 1, 10)
	if err != nil || len(ids) != 1 || ids[0] != "e2" {
		t.Fatalf("needing after e1 = %v, %v; want e2", ids, err)
	}
	total, covered, err = db.SeasonSegmentCoverage(context.Background(), "s1", 1)
	if err != nil || total != 2 || covered != 1 {
		t.Fatalf("coverage after e1 = %d/%d, %v", covered, total, err)
	}

	// 负缓存过期后重新值得查询。
	if err := db.SetExternalCheck(context.Background(), ExternalCheck{
		ItemID: "e2", Provider: SegmentSourceTheIntroDB,
		Status: ExternalStatusNone, CheckedAt: now - 100, ExpiresAt: now + 3600,
	}); err != nil {
		t.Fatal(err)
	}
	if ids, _ = db.SeasonEpisodesNeedingExternal(context.Background(), "s1", 1, SegmentSourceTheIntroDB, now, 1, 10); len(ids) != 0 {
		t.Fatalf("needing with fresh negative = %v, want none", ids)
	}
	if err := db.SetExternalCheck(context.Background(), ExternalCheck{
		ItemID: "e2", Provider: SegmentSourceTheIntroDB,
		Status: ExternalStatusNone, CheckedAt: now - 100, ExpiresAt: now - 1,
	}); err != nil {
		t.Fatal(err)
	}
	if ids, _ = db.SeasonEpisodesNeedingExternal(context.Background(), "s1", 1, SegmentSourceTheIntroDB, now, 1, 10); len(ids) != 1 {
		t.Fatalf("needing with expired negative = %v, want e2", ids)
	}
}
