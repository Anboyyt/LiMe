package store

import (
	"context"
	"testing"
)

func TestLibrarySegmentRuleSaveAndDefault(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	r, err := db.GetLibrarySegmentRule(context.Background(), "lib")
	if err != nil {
		t.Fatal(err)
	}
	if r.IntroMode != "auto" || r.OutroMode != "auto" || !r.ExtractionEnabled() {
		t.Fatalf("default rule = %+v", r)
	}

	off := false
	r.ExtractEnabled = &off
	r.IntroMode = "fixed"
	r.IntroFixedStartSec = 5
	r.IntroFixedEndSec = 90
	r.OutroMode = "off"
	r.OutroStartOffsetSec = -5
	if err := db.SaveLibrarySegmentRule(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetLibrarySegmentRule(context.Background(), "lib")
	if err != nil {
		t.Fatal(err)
	}
	if got.ExtractEnabled == nil || *got.ExtractEnabled || got.IntroMode != "fixed" ||
		got.IntroFixedEndSec != 90 || got.OutroMode != "off" || got.OutroStartOffsetSec != -5 {
		t.Fatalf("saved rule = %+v", got)
	}
	if got.NeedsAutoExtraction() {
		t.Fatal("disabled extraction should not need auto extraction")
	}

	if err := db.DeleteLibrarySegmentRule(context.Background(), "lib"); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetLibrarySegmentRule(context.Background(), "lib")
	if got.IntroMode != "auto" || got.ExtractEnabled != nil {
		t.Fatalf("reset rule = %+v", got)
	}
}

func TestLibraryIDForSeries(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	id, err := db.LibraryIDForSeries(context.Background(), "s1")
	if err != nil || id != "lib" {
		t.Fatalf("library = %q err = %v", id, err)
	}
}
