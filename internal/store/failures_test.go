package store

import (
	"context"
	"testing"
)

func TestScrapeFailuresCarriesSeriesName(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)

	for _, it := range []*Item{
		{ID: "s1", LibraryID: "lib", ParentID: "lib", Type: TypeSeries, Name: "某剧", SortName: "某剧"},
		{ID: "se1", LibraryID: "lib", ParentID: "s1", Type: TypeSeason, Name: "第 3 季", SeriesID: "s1"},
		{ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie, Name: "某电影", SortName: "某电影"},
	} {
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecordScrapeFailure(context.Background(), "se1", FailureNotFound, "404"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScrapeFailure(context.Background(), "m1", FailureNotFound, "404"); err != nil {
		t.Fatal(err)
	}

	fails, err := db.ScrapeFailures(context.Background(), 10)
	if err != nil || len(fails) != 2 {
		t.Fatalf("failures = %+v, %v", fails, err)
	}
	got := map[string]ScrapeFailure{}
	for _, f := range fails {
		got[f.ItemID] = f
	}
	if got["se1"].SeriesName != "某剧" {
		t.Fatalf("season series name = %q, want 某剧", got["se1"].SeriesName)
	}
	if got["m1"].SeriesName != "" {
		t.Fatalf("movie series name = %q, want empty", got["m1"].SeriesName)
	}
}
