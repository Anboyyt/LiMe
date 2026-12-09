package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCanonicalAPIPath(t *testing.T) {
	cases := map[string]string{
		"/videos/x/stream.mkv":    "/Videos/x/stream.mkv",
		"/Videos/x/stream":        "/Videos/x/stream",
		"/emby/videos/x/stream":   "/emby/videos/x/stream", // 前缀由 stripEmbyPrefix 处理
		"/items/x/Similar":        "/Items/x/Similar",
		"/Users/x/Images/Primary": "/Users/x/Images/Primary",
		"/web/":                   "/web/",
		"/app/app.js":             "/app/app.js",
		"/health":                 "/health",
		"/":                       "/",
	}
	for in, want := range cases {
		if got := canonicalAPIPath(in); got != want {
			t.Errorf("canonicalAPIPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLowercaseEmbyVideoRoute(t *testing.T) {
	h := newTestHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/emby/videos/missing/stream.mkv?static=true", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	// 路由命中了 handler；不是 Go mux 的默认 404 文本。
	if strings.Contains(rr.Body.String(), "404 page not found") {
		t.Fatalf("lowercase route did not match: %s", rr.Body.String())
	}
}

// panic 不能只断连接：能补 500 就补，并记录堆栈。
func TestWithRecoveryReturns500(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := withRecovery(log, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
}

// 已经写过响应头时不能再补 500（否则会重复写 header）。
func TestWithRecoveryAfterHeadersWritten(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := withRecovery(log, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		panic("boom")
	}))

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want original 200", rr.Code)
	}
}

func TestNormalizeDashedIDs(t *testing.T) {
	const hexID = "46d4ecc38e17db7364cd65f858dba61a"
	const dashID = "46d4ecc3-8e17-db73-64cd65f858dba61a"

	var gotPath, gotQuery string
	h := normalizeDashedIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
	}))
	req := httptest.NewRequest(http.MethodGet,
		"/Users/"+dashID+"/Items?userId="+dashID+"&ParentId="+dashID+"&SortBy=Random", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)

	if want := "/Users/" + hexID + "/Items"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
	for _, key := range []string{"userId", "ParentId"} {
		v, err := url.ParseQuery(gotQuery)
		if err != nil {
			t.Fatal(err)
		}
		if got := v.Get(key); got != hexID {
			t.Errorf("%s = %q, want %q", key, got, hexID)
		}
	}
	if !strings.Contains(gotQuery, "SortBy=Random") {
		t.Errorf("non-ID params lost: %q", gotQuery)
	}
}

func TestNormalizeDashedIDsLeavesOtherValuesAlone(t *testing.T) {
	// GenreIds 本身就是带横线的 UUID，不能被还原。
	const path = "/Items?Date=2026-12-09&Name=a-b-c&GenreIds=4a519e7b-a208-51ea-9cca-a4d067fb0d8b"
	var gotPath, gotQuery string
	h := normalizeDashedIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
	}))
	req := httptest.NewRequest(http.MethodGet, path, nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if gotPath != "/Items" || gotQuery != "Date=2026-12-09&Name=a-b-c&GenreIds=4a519e7b-a208-51ea-9cca-a4d067fb0d8b" {
		t.Fatalf("request was rewritten: path=%q query=%q", gotPath, gotQuery)
	}
}

func TestNormalizeStandardUUIDID(t *testing.T) {
	const hexID = "46d4ecc38e17db7364cd65f858dba61a"
	const uuidID = "46d4ecc3-8e17-db73-64cd-65f858dba61a"
	var got string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /Users/{userId}", func(w http.ResponseWriter, r *http.Request) {
		got = r.PathValue("userId")
	})
	h := normalizeDashedIDs(mux)
	req := httptest.NewRequest(http.MethodGet, "/Users/"+uuidID, nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got != hexID {
		t.Fatalf("PathValue userId = %q, want %q", got, hexID)
	}
}

func TestVideoRangeEnums(t *testing.T) {
	cases := map[string]string{
		"HDR10+": "HDR10Plus",
		"HDR10":  "HDR10",
		"HLG":    "HLG",
		"SDR":    "SDR",
		"HDR":    "HDR10",
		"DOVI":   "DOVI",
		"weird":  "",
		"":       "",
	}
	for in, want := range cases {
		if got := videoRangeType(in); got != want {
			t.Errorf("videoRangeType(%q) = %q, want %q", in, got, want)
		}
	}
	vr := map[string]string{
		"SDR": "SDR", "HDR": "HDR", "HDR10": "HDR", "HLG": "HDR",
		"DOVI": "HDR", "": "", "weird": "",
	}
	for in, want := range vr {
		if got := videoRange(in); got != want {
			t.Errorf("videoRange(%q) = %q, want %q", in, got, want)
		}
	}
	if got := embeddedSubtitleMethod("Subtitle"); got != "Embed" {
		t.Errorf("embedded subtitle method = %q", got)
	}
	if got := embeddedSubtitleMethod("Video"); got != "" {
		t.Errorf("video delivery method should be empty, got %q", got)
	}
}
