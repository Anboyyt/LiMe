package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// 容器 healthcheck 用这个端点：数据库能应答才算健康，同时带一份运行时快照。
func TestDeepHealth(t *testing.T) {
	f := newUserFixture(t)
	rr := f.do(http.MethodGet, "/health/deep", nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var res struct {
		Status string `json:"status"`
		DB     struct {
			OK        bool  `json:"ok"`
			LatencyMs int64 `json:"latency_ms"`
		} `json:"db"`
		Goroutines int `json:"goroutines"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "ok" || !res.DB.OK {
		t.Fatalf("deep health = %+v", res)
	}
	if res.Goroutines <= 0 {
		t.Fatalf("goroutines = %d", res.Goroutines)
	}
}

// 上一次 DB 探测还卡着时，新的 /health/deep 等满自己的超时后降级返回，
// 且不会为每个等待方新建查询。
func TestDeepHealthWaitsForInflightPing(t *testing.T) {
	f := newUserFixture(t)
	call := &dbPingCall{done: make(chan struct{})}
	f.env.api.dbPingMu.Lock()
	f.env.api.dbPingCall = call
	f.env.api.dbPingMu.Unlock()

	// 用短超时直接测 dbPing：卡住的探测不返回时按 timeout 判超时。
	start := time.Now()
	ok, _, timedOut := f.env.api.dbPing(context.Background(), 40*time.Millisecond)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("dbPing waited %v, want ~40ms", elapsed)
	}
	if ok || !timedOut {
		t.Fatalf("dbPing while stuck = ok %v, timedOut %v", ok, timedOut)
	}
	// 上面直接传 Background，dbPing 必须按 timeout 自己兜底超时，不能永久阻塞。

	// 探测结束时等待方拿到真实结果。
	done := make(chan struct{})
	var gotOK, gotTimedOut bool
	go func() {
		gotOK, _, gotTimedOut = f.env.api.dbPing(context.Background(), time.Second)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	call.latency = 3 * time.Millisecond
	call.ok = true
	close(call.done)
	<-done
	if !gotOK || gotTimedOut {
		t.Fatalf("dbPing after release = ok %v, timedOut %v", gotOK, gotTimedOut)
	}
}

// 并发健康检查共享同一个 SELECT 1：同一时刻只跑一个探测，所有调用方
// 都拿到同一个结果（修复并发时一半请求误报 503）。
func TestDeepHealthConcurrentPingCoalesced(t *testing.T) {
	f := newUserFixture(t)
	h := f.env.api
	const n = 8
	results := make(chan bool, n)
	for i := 0; i < n; i++ {
		go func() {
			ok, _, timedOut := h.dbPing(context.Background(), 2*time.Second)
			results <- ok && !timedOut
		}()
	}
	for i := 0; i < n; i++ {
		if !<-results {
			t.Fatalf("concurrent dbPing #%d failed", i)
		}
	}
	h.dbPingMu.Lock()
	leftover := h.dbPingCall
	h.dbPingMu.Unlock()
	if leftover != nil {
		t.Fatalf("dbPingCall not cleared after completion")
	}
}
