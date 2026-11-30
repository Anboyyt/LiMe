package api

import (
	"testing"

	"lime/internal/config"
)

func TestWebhookEventMapping(t *testing.T) {
	cases := map[string]struct {
		event string
		ntype string
	}{
		"start":  {"playback.start", "PlaybackStart"},
		"pause":  {"playback.pause", "PlaybackProgress"},
		"resume": {"playback.unpause", "PlaybackProgress"},
		"stop":   {"playback.stop", "PlaybackStop"},
		"ingest": {"library.new", "ItemAdded"},
		"stall":  {"playback.stall", ""},
		"health": {"system.health", ""},
		"test":   {"system.webhooktest", ""},
	}
	for in, want := range cases {
		if got := webhookEventName(in); got != want.event {
			t.Errorf("event %q = %q, want %q", in, got, want.event)
		}
		if got := webhookNotificationType(in); got != want.ntype {
			t.Errorf("type %q = %q, want %q", in, got, want.ntype)
		}
	}
}

func TestWebhookBaseEmbyShape(t *testing.T) {
	h := &Handler{cfg: config.Config{ServerName: "LiMe"}, serverID: "srv1"}
	p := h.webhookBase("start", "Playback Start")
	if p["Event"] != "playback.start" || p["NotificationType"] != "PlaybackStart" {
		t.Fatalf("payload = %+v", p)
	}
	if p["Title"] != "Playback Start" || p["Date"] == "" || p["Date"] == nil {
		t.Fatalf("payload = %+v", p)
	}
	srv, ok := p["Server"].(map[string]any)
	if !ok || srv["Name"] != "LiMe" || srv["Id"] != "srv1" {
		t.Fatalf("server = %+v", p["Server"])
	}
}
