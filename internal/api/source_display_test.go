package api

import (
	"strings"
	"testing"

	"lime/internal/store"
)

func TestSourceDisplayNameIncludesPlatformAndGroup(t *testing.T) {
	s := &store.MediaSource{
		FileName: "Netflix.WEB-DL.H.264.8bit.AAC2.0-MWeb.mkv",
		Size:     598_000_000,
	}
	streams := []*store.MediaStream{{
		Type: "Video", Height: 1080, VideoRange: "SDR", FrameRate: 29,
	}}
	got := sourceDisplayName(s, streams, 5_119_000)
	want := "SDR · 1080p · 29fps · 598MB · 5.1 Mbps · Netflix · MWeb"
	if got != want {
		t.Fatalf("name = %q, want %q", got, want)
	}

	s.FileName = "Viu.WEB-DL.H.264.8bit.AAC2.0-CHDWEB.mkv"
	got = sourceDisplayName(s, streams, 1_874_000)
	if !strings.HasSuffix(got, " · Viu · CHDWEB") {
		t.Fatalf("viu name = %q", got)
	}
}

func TestSourceDisplayNameWithoutLabelsKeepsOldFormat(t *testing.T) {
	s := &store.MediaSource{FileName: "Movie.2024.1080p.mkv", Size: 598_000_000}
	streams := []*store.MediaStream{{
		Type: "Video", Height: 1080, VideoRange: "SDR", FrameRate: 29,
	}}
	got := sourceDisplayName(s, streams, 5_119_000)
	want := "SDR · 1080p · 29fps · 598MB · 5.1 Mbps"
	if got != want {
		t.Fatalf("name = %q, want %q", got, want)
	}
}
