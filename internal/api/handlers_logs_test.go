package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lime/internal/logbuf"
	"lime/internal/store"
)

func TestWebLogsEndpoint(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "logadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(logbuf.NewHandler(slog.NewTextHandler(io.Discard, nil), logbuf.Default()))
	logger.Info("logs endpoint probe", "k", "v")

	req := httptest.NewRequest(http.MethodGet, "/web/api/logs?limit=50", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var out struct {
		Entries []logbuf.Entry
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	var found bool
	for _, e := range out.Entries {
		if e.Message == "logs endpoint probe" && e.Attrs["k"] == "v" {
			found = true
		}
	}
	if !found {
		t.Fatalf("probe log not found: %+v", out.Entries)
	}
}

// 非管理员不能看运行日志。
func TestWebLogsRequiresAdmin(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/web/api/logs", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rr.Code)
	}
}

func TestWebLogsExportEndpoint(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "logexport", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(logbuf.NewHandler(slog.NewTextHandler(io.Discard, nil), logbuf.Default()))
	logger.Warn("export probe", "k", "v")

	req := httptest.NewRequest(http.MethodGet, "/web/api/logs/export", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/zip") {
		t.Fatalf("content-type = %q", ct)
	}
	if cd := rr.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("content-disposition = %q", cd)
	}
	zr, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = string(raw)
	}
	for _, name := range []string{"summary.txt", "config.txt", "logs.txt", "logs-file.txt", "status.json"} {
		if _, ok := files[name]; !ok {
			t.Fatalf("missing %s in %v", name, files)
		}
	}
	if !strings.Contains(files["logs.txt"], "export probe k=v") {
		t.Fatalf("logs.txt missing probe: %s", files["logs.txt"])
	}
	if !strings.Contains(files["summary.txt"], "LiMe 诊断包") {
		t.Fatalf("summary missing header: %s", files["summary.txt"])
	}
}

// 非管理员不能导出日志。
func TestWebLogsExportRequiresAdmin(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/web/api/logs/export", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rr.Code)
	}
}

func TestWebLogsDebugEndpoint(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "logdebug", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logbuf.SetBaseLevel(slog.LevelInfo) })

	req := httptest.NewRequest(http.MethodPost, "/web/api/logs/debug", strings.NewReader(`{"Minutes":1}`))
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("enable status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if logbuf.LevelName(logbuf.LevelVar().Level()) != "DEBUG" {
		t.Fatalf("level = %s, want DEBUG", logbuf.LevelName(logbuf.LevelVar().Level()))
	}

	req = httptest.NewRequest(http.MethodDelete, "/web/api/logs/debug", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("disable status = %d", rr.Code)
	}
	if logbuf.LevelName(logbuf.LevelVar().Level()) != "INFO" {
		t.Fatalf("level after disable = %s", logbuf.LevelName(logbuf.LevelVar().Level()))
	}
}
