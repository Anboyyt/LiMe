package store

import (
	"context"
	"testing"
	"time"
)

func TestBackfillPageQueries(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	if _, err := db.Exec(`UPDATE items SET tmdb_id='1', image_path='' WHERE id='m1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET tmdb_id='2', image_path='' WHERE id='s1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE items SET image_path='', backdrop_path='' WHERE id IN ('m1','s1')`); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	first, err := db.MissingArtworkCandidatesPage(context.Background(), now-100, now-100, "", 1)
	if err != nil || len(first) != 1 {
		t.Fatalf("artwork page1 = %+v, %v", first, err)
	}
	second, err := db.MissingArtworkCandidatesPage(context.Background(), now-100, now-100, first[0].ID, 10)
	if err != nil || len(second) != 1 || second[0].ID <= first[0].ID {
		t.Fatalf("artwork page2 = %+v, %v", second, err)
	}
	if n, err := db.CountMissingArtworkCandidates(context.Background(), now-100, now-100); err != nil || n != 2 {
		t.Fatalf("artwork count = %d, %v", n, err)
	}

	poster1, err := db.PosterBackfillItemsPage(context.Background(), "", 1)
	if err != nil || len(poster1) != 1 {
		t.Fatalf("poster page1 = %+v, %v", poster1, err)
	}
	poster2, err := db.PosterBackfillItemsPage(context.Background(), poster1[0].ID, 10)
	if err != nil || len(poster2) != 1 || poster2[0].ID <= poster1[0].ID {
		t.Fatalf("poster page2 = %+v, %v", poster2, err)
	}

	backdrop1, err := db.BackdropBackfillItemsPage(context.Background(), "", 1)
	if err != nil || len(backdrop1) != 1 {
		t.Fatalf("backdrop page1 = %+v, %v", backdrop1, err)
	}
	backdrop2, err := db.BackdropBackfillItemsPage(context.Background(), backdrop1[0].ID, 10)
	if err != nil || len(backdrop2) != 1 || backdrop2[0].ID <= backdrop1[0].ID {
		t.Fatalf("backdrop page2 = %+v, %v", backdrop2, err)
	}

	if err := db.RecordScrapeFailure(context.Background(), "m1", FailureNotFound, "x"); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordScrapeFailure(context.Background(), "s1", FailureAPI, "y"); err != nil {
		t.Fatal(err)
	}
	fail1, err := db.FailedScrapeItemsPage(context.Background(), "", 1)
	if err != nil || len(fail1) != 1 {
		t.Fatalf("failed page1 = %+v, %v", fail1, err)
	}
	fail2, err := db.FailedScrapeItemsPage(context.Background(), fail1[0].ID, 10)
	if err != nil || len(fail2) != 1 || fail2[0].ID <= fail1[0].ID {
		t.Fatalf("failed page2 = %+v, %v", fail2, err)
	}
	if n, err := db.CountFailedScrapeItems(context.Background()); err != nil || n != 2 {
		t.Fatalf("failed count = %d, %v", n, err)
	}

	// 单集已刮削且有剧集 TMDB ID 时进入剧照回填分页。
	if _, err := db.Exec(`UPDATE items SET scraped_at=1 WHERE id IN ('s1','e1','e2')`); err != nil {
		t.Fatal(err)
	}
	stills, err := db.SeriesSeasonsForStillsPage(context.Background(), "", 10)
	if err != nil || len(stills) != 1 || stills[0].SeasonID != "se1" {
		t.Fatalf("stills page = %+v, %v", stills, err)
	}
	if n, err := db.CountSeriesSeasonsForStills(context.Background()); err != nil || n != 1 {
		t.Fatalf("stills count = %d, %v", n, err)
	}
}
