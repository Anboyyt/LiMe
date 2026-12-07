package scrape

import "testing"

// 没在跑时停止接口必须返回 false，避免面板误报「已停止」。
func TestStopBackfillWhenIdle(t *testing.T) {
	s := &Scraper{}
	if s.StopBackdropBackfill() {
		t.Fatal("backdrop stop should be false when idle")
	}
	if s.StopPosterBackfill() {
		t.Fatal("poster stop should be false when idle")
	}
	if s.StopStillBackfill() {
		t.Fatal("still stop should be false when idle")
	}
	if s.StopArtworkBackfill() {
		t.Fatal("artwork stop should be false when idle")
	}
}
