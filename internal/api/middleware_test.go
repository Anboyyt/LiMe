package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"lime/internal/store"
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

func TestVideoColorRange(t *testing.T) {
	cases := []struct {
		name      string
		st        store.MediaStream
		wantRange string
		wantType  string
	}{
		{"sdr", store.MediaStream{VideoRange: "SDR"}, "SDR", "SDR"},
		{"hdr10", store.MediaStream{VideoRange: "HDR10"}, "HDR", "HDR10"},
		{"hdr10+", store.MediaStream{VideoRange: "HDR10+"}, "HDR", "HDR10Plus"},
		{"hlg", store.MediaStream{VideoRange: "HLG"}, "HDR", "HLG"},
		{"hdr", store.MediaStream{VideoRange: "HDR"}, "HDR", "HDR10"},
		{"weird", store.MediaStream{VideoRange: "weird"}, "", ""},
		{"empty", store.MediaStream{}, "", ""},
		{"legacy dovi", store.MediaStream{VideoRange: "DoVi"}, "HDR", "DOVI"},
		// 没有 DOVI 配置记录时不再凭 PQ 猜成 DOVIWithHDR10（P5 同样是 PQ）。
		{"legacy dovi pq", store.MediaStream{VideoRange: "DoVi", ColorTransfer: "smpte2084"}, "HDR", "DOVI"},
		{"probed no record pq", store.MediaStream{VideoRange: "DoVi", DvProfile: -1, ColorTransfer: "smpte2084"}, "HDR", "DOVI"},
		{"probed no record bt709", store.MediaStream{VideoRange: "DoVi", DvProfile: -1, ColorTransfer: "bt709"}, "SDR", "DOVI"},
		{"profile5", store.MediaStream{VideoRange: "DoVi", DvProfile: 5, RpuPresentFlag: 1, BlPresentFlag: 1}, "HDR", "DOVI"},
		{
			"profile8 hdr10", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1,
				DvBlSignalCompatibilityID: 1, ColorTransfer: "smpte2084", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020",
			}, "HDR", "DOVIWithHDR10",
		},
		{
			"profile8 hdr10+", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1,
				DvBlSignalCompatibilityID: 1, ColorTransfer: "smpte2084", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020",
				Hdr10PlusPresent: true,
			}, "HDR", "DOVIWithHDR10Plus",
		},
		{
			"profile8 sdr", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1,
				DvBlSignalCompatibilityID: 2,
			}, "SDR", "DOVIWithSDR",
		},
		{
			"profile8 hlg", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1,
				DvBlSignalCompatibilityID: 4, ColorTransfer: "arib-std-b67", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020",
			}, "HDR", "DOVIWithHLG",
		},
		{
			"profile8 bad color", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1,
				DvBlSignalCompatibilityID: 1, ColorTransfer: "bt709",
			}, "SDR", "DOVIInvalid",
		},
		{
			"profile7", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 7, RpuPresentFlag: 1, BlPresentFlag: 1,
				ColorTransfer: "smpte2084", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020",
			}, "HDR", "DOVIWithEL",
		},
		{
			"profile10 compat0", store.MediaStream{
				VideoRange: "DoVi", DvProfile: 10, RpuPresentFlag: 1, BlPresentFlag: 1,
			}, "HDR", "DOVI",
		},
	}
	for _, c := range cases {
		gotRange, gotType := videoColorRange(&c.st)
		if gotRange != c.wantRange || gotType != c.wantType {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, gotRange, gotType, c.wantRange, c.wantType)
		}
	}
	if got := embeddedSubtitleMethod("Subtitle"); got != "Embed" {
		t.Errorf("embedded subtitle method = %q", got)
	}
	if got := embeddedSubtitleMethod("Video"); got != "" {
		t.Errorf("video delivery method should be empty, got %q", got)
	}
}

func TestVideoDoViTitle(t *testing.T) {
	cases := []struct {
		name string
		st   store.MediaStream
		want string
	}{
		{"profile8.1", store.MediaStream{DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1, DvBlSignalCompatibilityID: 1},
			"Dolby Vision Profile 8.1 (HDR10)"},
		{"profile5", store.MediaStream{DvProfile: 5, RpuPresentFlag: 1, BlPresentFlag: 1},
			"Dolby Vision Profile 5"},
		{"no rpu", store.MediaStream{DvProfile: 8, BlPresentFlag: 1, DvBlSignalCompatibilityID: 1}, ""},
		// 旧记录/占位轨没有 DOVI 配置记录，至少给出通用标题。
		{"legacy unknown", store.MediaStream{VideoRange: "DoVi"}, "Dolby Vision"},
		{"probed no record", store.MediaStream{VideoRange: "DoVi", DvProfile: -1}, "Dolby Vision"},
		// 文件名推断的 profile（三个标志全 0）也能生成完整标题。
		{"name hint profile5", store.MediaStream{VideoRange: "DoVi", DvProfile: 5}, "Dolby Vision Profile 5"},
		{"name hint profile8.1", store.MediaStream{VideoRange: "DoVi", DvProfile: 8, DvBlSignalCompatibilityID: 1}, "Dolby Vision Profile 8.1 (HDR10)"},
		{"non dovi", store.MediaStream{VideoRange: "HDR10"}, ""},
	}
	for _, c := range cases {
		if got := videoDoViTitle(&c.st); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestStreamDisplayTitleDoViPlaceholder(t *testing.T) {
	// 占位轨也能显示杜比视界，而不是退回 "4K DoVi HEVC"。
	st := store.MediaStream{Type: "Video", Height: 2160, Codec: "hevc", VideoRange: "DoVi"}
	if got := streamDisplayTitle(&st); got != "4K HEVC Dolby Vision" {
		t.Fatalf("placeholder display title = %q", got)
	}
	if got := streamDisplayTitleWithDoVi(&st, "Dolby Vision Profile 5"); got != "4K HEVC Dolby Vision Profile 5" {
		t.Fatalf("placeholder display title with profile = %q", got)
	}
}

// TestResolveVideoRange 覆盖占位 / 旧探测 / 完整探测 与各动态范围类型的输出矩阵，
// 以及 Emby 口径下 VideoRange 统一写 DOVI 的兼容行为。
func TestResolveVideoRange(t *testing.T) {
	srcPlaceholderP5 := &store.MediaSource{ProbeStatus: "none", FileName: "Movie.2025.2160p.DoVi.P5.HEVC.mkv"}
	srcPlaceholder := &store.MediaSource{ProbeStatus: "none", FileName: "Movie.2025.2160p.DoVi.HEVC.mkv"}
	srcProbed := &store.MediaSource{ProbeStatus: "done", FileName: "Movie.2025.2160p.DoVi.HEVC.mkv"}

	cases := []struct {
		name      string
		st        store.MediaStream
		src       *store.MediaSource
		wantRange string
		wantType  string
		wantTitle string
	}{
		// 占位轨（未探测）
		{"placeholder p5 name", store.MediaStream{Type: "Video", VideoRange: "DoVi"}, srcPlaceholderP5, "HDR", "DOVI", "Dolby Vision Profile 5"},
		{"placeholder generic", store.MediaStream{Type: "Video", VideoRange: "DoVi"}, srcPlaceholder, "HDR", "DOVI", "Dolby Vision"},
		{"placeholder p8.1 name", store.MediaStream{Type: "Video", VideoRange: "DoVi"}, &store.MediaSource{ProbeStatus: "failed", FileName: "Movie.2025.DoVi.P8.1.HDR.mkv"}, "HDR", "DOVI", "Dolby Vision Profile 8.1 (HDR10)"},
		// 旧探测记录：只有 DoVi 标记，没有 DOVI 记录
		{"old probe pq", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 0, ColorTransfer: "smpte2084"}, srcProbed, "HDR", "DOVI", "Dolby Vision"},
		{"old probe hlg", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 0, ColorTransfer: "arib-std-b67"}, srcProbed, "HDR", "DOVI", "Dolby Vision"},
		// 完整探测：有 DOVI 配置记录
		{"full p5", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 5, RpuPresentFlag: 1, BlPresentFlag: 1}, srcProbed, "HDR", "DOVI", "Dolby Vision Profile 5"},
		{"full p8.1", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1, DvBlSignalCompatibilityID: 1, ColorTransfer: "smpte2084", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020"}, srcProbed, "HDR", "DOVIWithHDR10", "Dolby Vision Profile 8.1 (HDR10)"},
		{"full p8.2", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1, DvBlSignalCompatibilityID: 2}, srcProbed, "SDR", "DOVIWithSDR", "Dolby Vision Profile 8.2 (SDR)"},
		{"full p8.4", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 8, RpuPresentFlag: 1, BlPresentFlag: 1, DvBlSignalCompatibilityID: 4, ColorTransfer: "arib-std-b67", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020"}, srcProbed, "HDR", "DOVIWithHLG", "Dolby Vision Profile 8.4 (HLG)"},
		{"full p7", store.MediaStream{Type: "Video", VideoRange: "DoVi", DvProfile: 7, RpuPresentFlag: 1, ElPresentFlag: 1, BlPresentFlag: 1, ColorTransfer: "smpte2084", ColorSpace: "bt2020nc", ColorPrimaries: "bt2020"}, srcProbed, "HDR", "DOVIWithEL", "Dolby Vision Profile 7"},
		// 非杜比视界
		{"hdr10", store.MediaStream{Type: "Video", VideoRange: "HDR10", ColorTransfer: "smpte2084"}, srcProbed, "HDR", "HDR10", ""},
		{"hdr10+", store.MediaStream{Type: "Video", VideoRange: "HDR10+", ColorTransfer: "smpte2084"}, srcProbed, "HDR", "HDR10Plus", ""},
		{"hlg", store.MediaStream{Type: "Video", VideoRange: "HLG", ColorTransfer: "arib-std-b67"}, srcProbed, "HDR", "HLG", ""},
		{"sdr", store.MediaStream{Type: "Video", VideoRange: "SDR", ColorTransfer: "bt709"}, srcProbed, "SDR", "SDR", ""},
		{"empty", store.MediaStream{Type: "Video"}, srcProbed, "", "", ""},
	}
	for _, c := range cases {
		st := c.st
		got := resolveVideoRange(&st, c.src, false)
		if got.Range != c.wantRange || got.RangeType != c.wantType || got.DoViTitle != c.wantTitle {
			t.Errorf("%s: got (%q, %q, %q), want (%q, %q, %q)", c.name,
				got.Range, got.RangeType, got.DoViTitle, c.wantRange, c.wantType, c.wantTitle)
		}
		// Emby 口径：所有 DOVI 类型的 VideoRange 都写 DOVI，细分类型保持不变。
		emby := resolveVideoRange(&st, c.src, true)
		wantEmbyRange := c.wantRange
		if strings.HasPrefix(c.wantType, "DOVI") {
			wantEmbyRange = "DOVI"
		}
		if emby.Range != wantEmbyRange || emby.RangeType != c.wantType {
			t.Errorf("%s (emby): got (%q, %q), want (%q, %q)", c.name, emby.Range, emby.RangeType, wantEmbyRange, c.wantType)
		}
	}
}

func TestVideoRangeEmbySelection(t *testing.T) {
	h := &Handler{}
	plain := httptest.NewRequest(http.MethodGet, "/Items", nil)
	if h.videoRangeEmby(plain) {
		t.Fatal("plain request should use jellyfin range")
	}
	embyReq := httptest.NewRequest(http.MethodGet, "/Items", nil)
	embyReq = embyReq.WithContext(context.WithValue(embyReq.Context(), embyCompatKey, true))
	if !h.videoRangeEmby(embyReq) {
		t.Fatal("/emby request should use emby range")
	}
	// 面板打开「全部客户端输出 DOVI」后，普通请求也走 Emby 口径。
	h.doviRangeAll.Store(true)
	if !h.videoRangeEmby(plain) {
		t.Fatal("always mode should apply to plain requests")
	}
}
