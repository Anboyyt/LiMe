package store

import (
	"context"
	"reflect"
	"testing"
)

func TestSourcePreferenceEffectiveOrder(t *testing.T) {
	db := newTestDB(t)

	if got := db.EffectiveSourcePreference(context.Background(), "u1"); !reflect.DeepEqual(got, DefaultSourcePreference()) {
		t.Fatalf("default = %+v", got)
	}

	global := SourcePreference{
		RangeOrder: []string{"sdr", "dv"},
		Resolution: "range",
		MaxHeight:  1080,
	}
	if err := db.SetSourcePreference(context.Background(), SourcePreferenceGlobal, "", global); err != nil {
		t.Fatal(err)
	}
	got := db.EffectiveSourcePreference(context.Background(), "u1")
	want := SourcePreference{
		RangeOrder: []string{"sdr", "dv", "hdr10+", "hdr10", "hlg", "hdr"},
		Resolution: "range",
		MaxHeight:  1080,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("global effective = %+v, want %+v", got, want)
	}

	user := SourcePreference{
		RangeOrder: []string{"dv", "hdr10+", "hdr10", "hlg", "hdr", "sdr"},
		Resolution: "first",
	}
	if err := db.SetSourcePreference(context.Background(), SourcePreferenceUser, "u1", user); err != nil {
		t.Fatal(err)
	}
	if got := db.EffectiveSourcePreference(context.Background(), "u1"); !reflect.DeepEqual(got, user) {
		t.Fatalf("user effective = %+v, want %+v", got, user)
	}

	if err := db.DeleteSourcePreference(context.Background(), SourcePreferenceUser, "u1"); err != nil {
		t.Fatal(err)
	}
	if got := db.EffectiveSourcePreference(context.Background(), "u1"); got.Resolution != "range" || got.MaxHeight != 1080 {
		t.Fatalf("after delete = %+v, want global", got)
	}
}

func TestSourcePreferenceRejectsUnknownRange(t *testing.T) {
	db := newTestDB(t)
	err := db.SetSourcePreference(context.Background(), SourcePreferenceGlobal, "", SourcePreference{
		RangeOrder: []string{"dv", "imax"},
	})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestSourcePreferenceMalformedFallsBack(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec(`
INSERT INTO source_preferences (scope, scope_id, prefs, updated_at)
VALUES (?, ?, ?, 0)`, SourcePreferenceUser, "u1", `{"RangeOrder":["bogus"]}`); err != nil {
		t.Fatal(err)
	}
	if got := db.EffectiveSourcePreference(context.Background(), "u1"); !reflect.DeepEqual(got, DefaultSourcePreference()) {
		t.Fatalf("malformed = %+v, want default", got)
	}
}
