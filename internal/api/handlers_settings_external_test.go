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

func TestWebSettingsSegmentExternal(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "extadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, "/web/api/settings", nil)
		} else {
			req = httptest.NewRequest(method, "/web/api/settings", strings.NewReader(body))
		}
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}
	get := func() map[string]any {
		rr := do(http.MethodGet, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("GET status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	rr := do(http.MethodPut, `{"SegmentExternalEnabled":true,"SegmentExternalKey":"sk-test-123456","SegmentExternalRefreshDays":0}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got := get()
	if got["SegmentExternalEnabled"] != true || got["SegmentExternalKeySet"] != true ||
		got["SegmentExternalRefreshDays"] != float64(0) || got["SegmentExternalKeyHint"] == "" {
		t.Fatalf("settings after save = %+v", got)
	}
	ext, _ := got["SegmentExternal"].(map[string]any)
	if ext == nil || ext["DailyLimit"] == nil {
		t.Fatalf("external status missing = %+v", got["SegmentExternal"])
	}

	rr = do(http.MethodPut, `{"SegmentExternalRefreshDays":366}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid days status = %d, body = %s", rr.Code, rr.Body.String())
	}

	rr = do(http.MethodPut, `{"ClearSegmentExternalKey":true}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("clear key status = %d, body = %s", rr.Code, rr.Body.String())
	}
	got = get()
	if got["SegmentExternalKeySet"] != false {
		t.Fatalf("key should be cleared: %+v", got)
	}
}
