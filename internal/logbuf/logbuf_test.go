package logbuf

import (
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestHandlerCapturesAndFilters(t *testing.T) {
	buf := &Buffer{max: 3}
	log := slog.New(NewHandler(slog.NewTextHandler(io.Discard, nil), buf))

	log.Info("a", "k", 1)
	log.Warn("b")
	log.Error("c")

	all := buf.Snapshot(10, "")
	if len(all) != 3 || all[0].Message != "c" || all[2].Message != "a" {
		t.Fatalf("snapshot = %+v", all)
	}
	if all[2].Attrs["k"] != "1" {
		t.Fatalf("attrs = %+v", all[2].Attrs)
	}

	warn := buf.Snapshot(10, "WARN")
	if len(warn) != 2 || warn[0].Message != "c" || warn[1].Message != "b" {
		t.Fatalf("warn snapshot = %+v", warn)
	}

	// 超过容量后丢最旧的。
	log.Info("d")
	all = buf.Snapshot(10, "")
	if len(all) != 3 || all[0].Message != "d" || all[2].Message != "b" {
		t.Fatalf("ring snapshot = %+v", all)
	}
}

func TestHandlerRedactsSecrets(t *testing.T) {
	buf := &Buffer{max: 10}
	log := slog.New(NewHandler(slog.NewTextHandler(io.Discard, nil), buf))
	log.Warn("request", "token", "abc123", "url", "https://x/?api_key=secret&x=1",
		"auth", "Bearer abcdef", "password", "pw",
		"media", "http://x/p?pickcode=pick999&sha1=DEADBEEF&file_name=a.mp4")

	e := buf.Snapshot(1, "")[0]
	for k, v := range map[string]string{
		"token": e.Attrs["token"], "url": e.Attrs["url"],
		"auth": e.Attrs["auth"], "password": e.Attrs["password"],
		"media": e.Attrs["media"],
	} {
		if v == "" {
			t.Fatalf("missing %s: %+v", k, e.Attrs)
		}
		if v == "abc123" || v == "pw" || strings.Contains(v, "secret") || strings.Contains(v, "abcdef") ||
			strings.Contains(v, "pick999") || strings.Contains(v, "DEADBEEF") {
			t.Fatalf("secret leaked in %s: %q", k, v)
		}
	}
	if !strings.Contains(e.Attrs["media"], "file_name=a.mp4") {
		t.Fatalf("non-secret query removed: %q", e.Attrs["media"])
	}
}
