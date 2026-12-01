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
	var event, sig, sigV2, ts, nonce, delivery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		event = r.Header.Get("X-LiMe-Event")
		sig = r.Header.Get("X-LiMe-Signature")
		sigV2 = r.Header.Get("X-LiMe-Signature-V2")
		ts = r.Header.Get("X-LiMe-Timestamp")
		nonce = r.Header.Get("X-LiMe-Nonce")
		delivery = r.Header.Get("X-LiMe-Delivery")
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
	macV2 := hmac.New(sha256.New, []byte("s3cr3t"))
	macV2.Write([]byte(ts + "." + nonce + "."))
	macV2.Write(body)
	wantV2 := "sha256=" + hex.EncodeToString(macV2.Sum(nil))
	if sigV2 != wantV2 || ts == "" {
		t.Fatalf("v2 signature = %q, want %q (ts %q)", sigV2, wantV2, ts)
	}
	if len(delivery) != 32 {
		t.Fatalf("delivery id = %q", delivery)
	}
	if len(nonce) != 32 {
		t.Fatalf("nonce = %q", nonce)
	}
	if !w.EventEnabled("ingest") || w.EventEnabled("start") {
		t.Fatal("event filter broken")
	}
}

func TestWebhook4xxDoesNotRetry(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "bad payload", http.StatusBadRequest)
	}))
	defer srv.Close()

	w := NewWebhook(WebhookConfig{
		URL: srv.URL, Enabled: true,
		Events: ParseWebhookEvents("ingest"),
	}, slog.Default())
	result, err := w.SendNowResult(context.Background(), "ingest", map[string]any{"x": 1})
	if err == nil {
		t.Fatal("expected error")
	}
	if hits != 1 {
		t.Fatalf("4xx should not retry, hits = %d", hits)
	}
	if result == nil || result.Status != http.StatusBadRequest || result.Body == "" {
		t.Fatalf("result = %+v", result)
	}
}
