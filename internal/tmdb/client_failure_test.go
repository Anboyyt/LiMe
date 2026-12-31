package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// 404 要能被调用方认成 NotFoundError（刮削据此跳过并停止重试），不能被包成普通错误。
func TestSearchNotFoundIsNotFoundError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"status_message":"not found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)

	_, err := c.Search(context.Background(), "movie", "x", "")
	var nf *NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("err = %v, want *NotFoundError", err)
	}
}

// 5xx 是暂时性故障：退避后重试一次应能成功，不能一次抖动就让整条刮削失败。
func TestSearchRetriesTransient5xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "upstream boom", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"id":42,"title":"Retry OK"}]}`))
	}))
	defer srv.Close()
	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)

	got, err := c.Search(context.Background(), "movie", "x", "")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 || got[0].ID != 42 {
		t.Fatalf("results = %+v", got)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
}

// 5xx 持续时，context 超时必须打断退避，不能把整批刮削拖住。
func TestSearchStopsRetryingWhenContextDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "still down", http.StatusBadGateway)
	}))
	defer srv.Close()
	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Search(ctx, "movie", "x", "")
	if err == nil {
		t.Fatal("want error when context is done")
	}
	// 首次退避是 400ms，ctx 120ms 到期就应返回；留足余量但必须远小于总重试时间（~3s）。
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Fatalf("Search took %v, context deadline was not honored", took)
	}
}

// 上游返回 200 但正文不是 JSON（网关错误页/截断），要返回解码错误而不是静默成功。
func TestSearchMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html>gateway</html>`))
	}))
	defer srv.Close()
	c := New([]string{"k"}, "zh-CN", srv.URL, srv.URL, "", nil)

	if _, err := c.Search(context.Background(), "movie", "x", ""); err == nil {
		t.Fatal("want decode error for non-JSON body")
	}
}

// 没有配置 Key 时直接失败，不发请求。
func TestSearchWithoutAPIKey(t *testing.T) {
	c := New(nil, "zh-CN", "http://127.0.0.1:1", "http://127.0.0.1:1", "", nil)
	if _, err := c.Search(context.Background(), "movie", "x", ""); err == nil {
		t.Fatal("want error when no api key configured")
	}
}
