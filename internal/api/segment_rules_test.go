package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lime/internal/store"
)

func TestApplySegmentRuleOffsetsAndClamp(t *testing.T) {
	rule := store.DefaultLibrarySegmentRule("lib")
	rule.IntroStartOffsetSec = 5
	rule.IntroEndOffsetSec = 10
	segs := []store.MediaSegment{{
		ID: "i1", ItemID: "e1", Type: store.SegmentIntro,
		StartTicks: 10 * segmentTicksPerSecond, EndTicks: 80 * segmentTicksPerSecond,
		Source: "chapter",
	}}
	got := applySegmentRule("e1", segs, rule, 100*segmentTicksPerSecond)
	if len(got) != 1 || got[0].StartTicks != 15*segmentTicksPerSecond ||
		got[0].EndTicks != 90*segmentTicksPerSecond {
		t.Fatalf("offset result = %+v", got)
	}
	rule.IntroEndOffsetSec = 60
	got = applySegmentRule("e1", segs, rule, 100*segmentTicksPerSecond)
	if len(got) != 1 || got[0].EndTicks != 100*segmentTicksPerSecond {
		t.Fatalf("clamp result = %+v", got)
	}
}

func TestApplySegmentRuleManualWins(t *testing.T) {
	rule := store.DefaultLibrarySegmentRule("lib")
	rule.IntroStartOffsetSec = 30
	segs := []store.MediaSegment{
		{ID: "m", ItemID: "e1", Type: store.SegmentIntro, StartTicks: 1, EndTicks: 2, Source: "manual"},
		{ID: "a", ItemID: "e1", Type: store.SegmentIntro, StartTicks: 10, EndTicks: 20, Source: "chapter"},
	}
	got := applySegmentRule("e1", segs, rule, 0)
	if len(got) != 1 || got[0].Source != "manual" || got[0].StartTicks != 1 {
		t.Fatalf("manual priority result = %+v", got)
	}
}

func TestApplySegmentRuleFixedAndOff(t *testing.T) {
	rule := store.DefaultLibrarySegmentRule("lib")
	rule.IntroMode = "fixed"
	rule.IntroFixedStartSec = 10
	rule.IntroFixedEndSec = 90
	rule.OutroMode = "fixed"
	rule.OutroFixedSec = 120
	segs := []store.MediaSegment{
		{ID: "i", ItemID: "e1", Type: store.SegmentIntro, StartTicks: 1, EndTicks: 2, Source: "chapter"},
		{ID: "o", ItemID: "e1", Type: store.SegmentOutro, StartTicks: 3, EndTicks: 4, Source: "chapter"},
	}
	got := applySegmentRule("e1", segs, rule, 3600*segmentTicksPerSecond)
	if len(got) != 2 {
		t.Fatalf("fixed result = %+v", got)
	}
	if got[0].Type != store.SegmentIntro || got[0].StartTicks != 10*segmentTicksPerSecond ||
		got[0].EndTicks != 90*segmentTicksPerSecond {
		t.Fatalf("fixed intro = %+v", got[0])
	}
	if got[1].Type != store.SegmentOutro || got[1].StartTicks != 3480*segmentTicksPerSecond ||
		got[1].EndTicks != 3600*segmentTicksPerSecond {
		t.Fatalf("fixed outro = %+v", got[1])
	}

	rule.IntroMode = "off"
	got = applySegmentRule("e1", segs, rule, 3600*segmentTicksPerSecond)
	if len(got) != 1 || got[0].Type != store.SegmentOutro {
		t.Fatalf("off result = %+v", got)
	}
}

func TestParseSegmentLibraryRule(t *testing.T) {
	if _, msg := parseSegmentLibraryRule("lib", segmentLibraryRuleDto{
		Extract: "inherit", IntroMode: "auto", OutroMode: "auto",
	}); msg != "" {
		t.Fatalf("valid rule rejected: %s", msg)
	}
	if _, msg := parseSegmentLibraryRule("lib", segmentLibraryRuleDto{
		IntroMode: "fixed", IntroFixedStartSec: 90, IntroFixedEndSec: 10,
	}); msg == "" {
		t.Fatal("invalid fixed intro accepted")
	}
	if _, msg := parseSegmentLibraryRule("lib", segmentLibraryRuleDto{
		Extract: "off", OutroMode: "fixed", OutroFixedSec: 0,
	}); msg == "" {
		t.Fatal("invalid fixed outro accepted")
	}
	if _, msg := parseSegmentLibraryRule("lib", segmentLibraryRuleDto{
		IntroStartOffsetSec: 601,
	}); msg == "" {
		t.Fatal("oversized offset accepted")
	}
}

func TestWebSegmentLibrariesRuleAPI(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "segadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	lib, err := env.db.CreateLibrary(context.Background(), "测试库", []string{t.TempDir()}, "tvshows")
	if err != nil {
		t.Fatal(err)
	}

	get := func() map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/web/api/segments/libraries", nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	get()

	body := `{"Extract":"off","IntroMode":"fixed","IntroFixedStartSec":5,"IntroFixedEndSec":60,"OutroMode":"auto","IntroStartOffsetSec":2}`
	req := httptest.NewRequest(http.MethodPut, "/web/api/segments/libraries/"+lib.ID, strings.NewReader(body))
	req.Header.Set("X-Emby-Token", tok)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body = %s", rr.Code, rr.Body.String())
	}
	rule, err := env.db.GetLibrarySegmentRule(context.Background(), lib.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rule.ExtractEnabled == nil || *rule.ExtractEnabled || rule.IntroMode != "fixed" ||
		rule.IntroFixedEndSec != 60 || rule.OutroMode != "auto" {
		t.Fatalf("saved rule = %+v", rule)
	}

	req = httptest.NewRequest(http.MethodDelete, "/web/api/segments/libraries/"+lib.ID, nil)
	req.Header.Set("X-Emby-Token", tok)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d", rr.Code)
	}
	rule, _ = env.db.GetLibrarySegmentRule(context.Background(), lib.ID)
	if rule.IntroMode != "auto" || rule.ExtractEnabled != nil {
		t.Fatalf("reset rule = %+v", rule)
	}
}
