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

// 慢盘上 SQLite 可能不响应 context 取消；probeWithTimeout 必须按时返回，
// 不能跟着卡住的查询一起挂住。
func TestProbeWithTimeout(t *testing.T) {
	ctx := context.Background()
	if err, timedOut := probeWithTimeout(ctx, time.Second, func(context.Context) error { return nil }); err != nil || timedOut {
		t.Fatalf("fast probe = err %v, timedOut %v", err, timedOut)
	}

	release := make(chan struct{})
	start := time.Now()
	err, timedOut := probeWithTimeout(ctx, 30*time.Millisecond, func(context.Context) error {
		<-release
		return nil
	})
	if !timedOut || err != nil {
		t.Fatalf("blocking probe = err %v, timedOut %v", err, timedOut)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("probeWithTimeout waited %v, want ~30ms", elapsed)
	}
	// 卡住的探测结束后不能阻塞在发送结果上（通道带缓冲）。
	close(release)
	time.Sleep(20 * time.Millisecond)
}

// 上一次 DB 探测还卡着时，/health/deep 立即降级返回，不再堆积查询。
func TestDeepHealthRejectsConcurrentPing(t *testing.T) {
	f := newUserFixture(t)
	f.env.api.dbPingBusy.Store(true)
	start := time.Now()
	rr := f.do(http.MethodGet, "/health/deep", nil, "")
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("deep health took %v while ping busy", elapsed)
	}
	var res struct {
		Status string `json:"status"`
		DB     struct {
			OK      bool `json:"ok"`
			Timeout bool `json:"timeout"`
		} `json:"db"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "degraded" || res.DB.OK || !res.DB.Timeout {
		t.Fatalf("deep health = %+v", res)
	}
}
