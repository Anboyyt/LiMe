package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseWebhookEvents(t *testing.T) {
	if got := ParseWebhookEvents(""); !got["start"] || !got["ingest"] || !got["scan_done"] {
		t.Fatalf("empty should enable all: %v", got)
	}
	got := ParseWebhookEvents("ingest,scan_done")
	if len(got) != 2 || !got["ingest"] || !got["scan_done"] {
		t.Fatalf("parse = %v", got)
	}
	if s := WebhookEventsString(got); s != "ingest,scan_done" {
		t.Fatalf("string = %q", s)
	}
	if WebhookEventsString(ParseWebhookEvents("none")) != "none" {
		t.Fatal("none should stay none")
	}
}

func TestWebhookSendNowSignature(t *testing.T) {
	var body []byte
	var event, sig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		event = r.Header.Get("X-LiMe-Event")
		sig = r.Header.Get("X-LiMe-Signature")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	w := NewWebhook(WebhookConfig{
		URL: srv.URL, Secret: "s3cr3t", Enabled: true,
		Events: ParseWebhookEvents("ingest"),
	}, slog.Default())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.SendNow(ctx, "ingest", map[string]any{"event": "ingest", "count": 2}); err != nil {
		t.Fatal(err)
	}
	if event != "ingest" {
		t.Fatalf("event header = %q", event)
	}
	mac := hmac.New(sha256.New, []byte("s3cr3t"))
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if sig != want {
		t.Fatalf("signature = %q, want %q", sig, want)
	}
	if !w.EventEnabled("ingest") || w.EventEnabled("start") {
		t.Fatal("event filter broken")
	}
}
