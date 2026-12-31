package api

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"lime/internal/webui"
)

func TestSecurityHeadersApplied(t *testing.T) {
	h := withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if got := rec.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
		t.Fatalf("CSP = %q", got)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" ||
		rec.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("security headers missing: %v", rec.Header())
	}
	if rec.Body.String() != "ok" {
		t.Fatalf("body changed: %q", rec.Body.String())
	}
}

// CSP 是 script-src 'self'，两套界面的入口页里不能残留内联脚本或 on* 事件属性。
func TestEntryPagesAvoidInlineScript(t *testing.T) {
	inlineScript := regexp.MustCompile(`(?i)<script(?:\s+[^>]*)?>\s*[^<\s]`)
	inlineHandler := regexp.MustCompile(`(?i)\son(load|error|click|change|input|submit)\s*=`)

	appFS, err := webui.AppFS()
	if err != nil {
		t.Fatalf("AppFS: %v", err)
	}
	appIndex, err := fs.ReadFile(appFS, "index.html")
	if err != nil {
		t.Fatalf("read app index: %v", err)
	}
	opsIndex, err := fs.ReadFile(webui.OpsFS, "index.html")
	if err != nil {
		t.Fatalf("read ops index: %v", err)
	}

	for name, html := range map[string][]byte{
		"媒体界面 index.html": appIndex,
		"运维面板 index.html": opsIndex,
	} {
		if inlineScript.Match(html) {
			t.Errorf("%s 里还有内联 <script>，会被 CSP 拦截，应拆成 /app/*.js", name)
		}
		if inlineHandler.Match(html) {
			t.Errorf("%s 里还有内联 on* 属性，会被 CSP 拦截", name)
		}
	}
}
