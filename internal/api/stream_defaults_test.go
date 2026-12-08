package api

import (
	"testing"

	"lime/internal/dto"
)

func countDefaults(ms []dto.MediaStreamDto, typ string) int {
	n := 0
	for _, m := range ms {
		if m.Type == typ && m.IsDefault {
			n++
		}
	}
	return n
}

func TestNormalizeStreamDefaultsKeepsOrderAndPicksChinese(t *testing.T) {
	ms := []dto.MediaStreamDto{
		{Type: "Audio", Index: 1, Language: "eng", IsDefault: true},
		{Type: "Audio", Index: 2, Language: "chi", IsDefault: true}, // 容器里两条都标了默认
		{Type: "Subtitle", Index: 2, Language: "eng", IsDefault: true},
		{Type: "Subtitle", Index: 3, Language: "eng", Title: "BILI"},
		{Type: "Subtitle", Index: 4, Language: "chi", Title: "Simplified"},
		{Type: "Subtitle", Index: 5, Language: "chi", Title: "Traditional"},
		{Type: "Subtitle", Index: 6, Language: "fre"},
	}
	got, audio := normalizeStreamDefaults(ms)

	wantOrder := []int{1, 2, 2, 3, 4, 5, 6}
	for i, want := range wantOrder {
		if got[i].Index != want {
			t.Fatalf("stream order changed at %d: got %d want %d", i, got[i].Index, want)
		}
	}
	if audio == nil || *audio != 1 {
		t.Fatalf("default audio = %v, want 1", audio)
	}
	if n := countDefaults(got, "Audio"); n != 1 {
		t.Fatalf("audio default count = %d, want 1", n)
	}
	if n := countDefaults(got, "Subtitle"); n != 1 {
		t.Fatalf("subtitle default count = %d, want 1", n)
	}
	if !got[4].IsDefault {
		t.Fatalf("Simplified subtitle should be default: %+v", got[4])
	}
}

func TestNormalizeStreamDefaultsGenericChinese(t *testing.T) {
	ms := []dto.MediaStreamDto{
		{Type: "Subtitle", Index: 2, Language: "eng", IsDefault: true},
		{Type: "Subtitle", Index: 7, Language: "chi"},
	}
	got, _ := normalizeStreamDefaults(ms)
	if !got[1].IsDefault {
		t.Fatalf("generic Chinese subtitle should be default: %+v", got[1])
	}
	if got[0].IsDefault {
		t.Fatalf("English default should be cleared: %+v", got[0])
	}
}

func TestNormalizeStreamDefaultsNoChineseKeepsFileDefault(t *testing.T) {
	ms := []dto.MediaStreamDto{
		{Type: "Subtitle", Index: 2, Language: "eng", IsDefault: true},
		{Type: "Subtitle", Index: 3, Language: "eng", Title: "SDH"},
		{Type: "Subtitle", Index: 4, Language: "fre"},
	}
	got, _ := normalizeStreamDefaults(ms)
	if !got[0].IsDefault || got[1].IsDefault || got[2].IsDefault {
		t.Fatalf("file default subtitle should be preserved once: %+v", got)
	}
}

func TestNormalizeStreamDefaultsNoSubtitles(t *testing.T) {
	ms := []dto.MediaStreamDto{
		{Type: "Audio", Index: 3, Language: "jpn"},
		{Type: "Audio", Index: 4, Language: "chi"},
	}
	got, audio := normalizeStreamDefaults(ms)
	if audio == nil || *audio != 3 {
		t.Fatalf("default audio = %v, want first audio 3", audio)
	}
	if !got[0].IsDefault || got[1].IsDefault {
		t.Fatalf("first audio should be the only default: %+v", got)
	}
}
