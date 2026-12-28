package probe

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lime/internal/store"
)

func TestConvertIntroDBSegments(t *testing.T) {
	start := int64(30000)
	end := int64(90000)
	runtimeTicks := int64(2700) * 10_000_000 // 45 min
	raw := &theIntroDBResponse{
		Intro: []theIntroDBSegment{
			{StartMS: nil, EndMS: &end},                  // start null = 0
			{StartMS: &start, EndMS: &end},               // 30s-90s
			{StartMS: &start, EndMS: &start},             // invalid zero length
			{StartMS: &start, EndMS: int64Ptr(99999999)}, // way past runtime
		},
		Credits: []theIntroDBSegment{
			{StartMS: int64Ptr(2640000), EndMS: nil}, // 44min -> end of media
		},
	}
	segs := convertIntroDBSegments(raw, runtimeTicks)
	if len(segs) != 3 {
		t.Fatalf("segments = %+v, want 3 valid", segs)
	}
	var intro, outro int
	for _, s := range segs {
		switch s.Type {
		case store.SegmentIntro:
			intro++
		case store.SegmentOutro:
			outro++
			if s.EndTicks != runtimeTicks {
				t.Fatalf("null end should clamp to runtime, got %d", s.EndTicks)
			}
		default:
			t.Fatalf("unexpected type %q", s.Type)
		}
	}
	if intro != 2 || outro != 1 {
		t.Fatalf("intro=%d outro=%d", intro, outro)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestFetchTheIntroDBRequestAndResponse(t *testing.T) {
	if theIntroDBBaseURL != "https://api.theintrodb.org/v4/media" {
		t.Skip("base url overridden by another test")
	}
	var gotPath, gotQuery, gotAuth, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/media":
			if r.URL.Query().Get("tmdb_id") == "404" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"no_submissions"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"intro":[{"start_ms":30000,"end_ms":90000}],"credits":[{"start_ms":2000000,"end_ms":null}]}`))
		}
	}))
	defer srv.Close()
	old := theIntroDBBaseURL
	theIntroDBBaseURL = srv.URL + "/media"
	t.Cleanup(func() { theIntroDBBaseURL = old })

	runtime := int64(2400) * 10_000_000
	segs, err := fetchTheIntroDB(context.Background(), srv.Client(), "sk-test", "1399", 1, 1, runtime)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 {
		t.Fatalf("segments = %+v, want 2", segs)
	}
	if gotAuth != "Bearer sk-test" || gotUA != "LiMe" {
		t.Fatalf("headers auth=%q ua=%q", gotAuth, gotUA)
	}
	if gotPath != "/media" || gotQuery == "" {
		t.Fatalf("path=%q query=%q", gotPath, gotQuery)
	}
	// 404 视为“没有数据”而不是错误。
	if segs, err := fetchTheIntroDB(context.Background(), srv.Client(), "", "404", 1, 1, runtime); err != nil || len(segs) != 0 {
		t.Fatalf("404 result = %+v, %v; want empty nil", segs, err)
	}
}

func TestExternalRateLimiterDailyCap(t *testing.T) {
	r := &externalRateLimiter{dayCount: 4500, day: time.Now().Format("2006-01-02")}
	if err := r.wait(context.Background(), false); !errors.Is(err, errExternalDailyCap) {
		t.Fatalf("daily cap err = %v, want %v", err, errExternalDailyCap)
	}
}

// 连续失败会进入全局退避；退避期间后台查询直接返回，不再每集等一次慢请求。
func TestExternalBackoffRemaining(t *testing.T) {
	r := &externalRateLimiter{}
	if d := r.backoffRemaining(); d != 0 {
		t.Fatalf("initial backoff = %v, want 0", d)
	}
	r.noteFailure(0)
	if d := r.backoffRemaining(); d <= 0 {
		t.Fatalf("backoff after failure = %v, want > 0", d)
	}
	r.noteSuccess()
	// noteSuccess 只清零连续失败计数，不撤销已经设置的退避窗口；
	// 退避到点后自然恢复（这里直接把时间拨回过去验证）。
	r.mu.Lock()
	r.backoffUntil = time.Now().Add(-time.Second)
	r.mu.Unlock()
	if d := r.backoffRemaining(); d != 0 {
		t.Fatalf("expired backoff = %v, want 0", d)
	}
}

// 带 duration_ms 遇到 5xx 时自动去掉时长重试一次（TheIntroDB 曾出现该参数导致 500）。
func TestFetchTheIntroDBRetriesWithoutDurationOn5xx(t *testing.T) {
	if theIntroDBBaseURL != "https://api.theintrodb.org/v4/media" {
		t.Skip("base url overridden by another test")
	}
	var calls int
	var sawDuration, sawNoDuration bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("duration_ms") != "" {
			sawDuration = true
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"failed to check usage limits"}`))
			return
		}
		sawNoDuration = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"intro":[{"start_ms":30000,"end_ms":90000}]}`))
	}))
	defer srv.Close()
	old := theIntroDBBaseURL
	theIntroDBBaseURL = srv.URL + "/media"
	t.Cleanup(func() { theIntroDBBaseURL = old })

	runtime := int64(2400) * 10_000_000
	segs, err := fetchTheIntroDB(context.Background(), srv.Client(), "", "1399", 1, 1, runtime)
	if err != nil {
		t.Fatalf("retry without duration failed: %v", err)
	}
	if calls != 2 || !sawDuration || !sawNoDuration {
		t.Fatalf("calls=%d sawDuration=%v sawNoDuration=%v, want 2 (with then without)", calls, sawDuration, sawNoDuration)
	}
	if len(segs) != 1 || segs[0].Type != store.SegmentIntro {
		t.Fatalf("segments = %+v, want 1 intro", segs)
	}
}
