package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Jellyfin 12.0 的 GET /Items/{id}/Collections 必须返回 QueryResult JSON。
// 没注册时会落到 Go 默认 404 text/plain，Flow（jellyfin-sdk-kotlin）解析失败。
func TestItemCollectionsReturnsQueryResult(t *testing.T) {
	env, _, tok := newAuthedEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/Items/whatever/Collections", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	var res struct {
		Items            []any `json:"Items"`
		TotalRecordCount int   `json:"TotalRecordCount"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("not JSON: %v, body = %s", err, rr.Body.String())
	}
	if res.Items == nil || len(res.Items) != 0 || res.TotalRecordCount != 0 {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
}
