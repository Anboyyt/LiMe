package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lime/internal/nightly"
)

// 全局门等待队列要映射到面板任务行：排队中的任务标 queued 并给出位次。
func TestAnnotateTaskQueue(t *testing.T) {
	ctx := context.Background()
	if !nightly.Lock(ctx, "scan") {
		t.Fatal("lock scan")
	}
	locked := true
	defer func() {
		if locked {
			nightly.Unlock("scan")
		}
	}()
	doneCol := make(chan struct{})
	go func() {
		defer close(doneCol)
		if nightly.Lock(ctx, "collection") {
			nightly.Unlock("collection")
		}
	}()
	waitQueued(t, "collection")
	doneArt := make(chan struct{})
	go func() {
		defer close(doneArt)
		if nightly.Lock(ctx, "artwork") {
			nightly.Unlock("artwork")
		}
	}()
	waitQueued(t, "artwork")

	tasks := []taskActivity{
		{Key: "collection", State: "idle", Detail: "尚未运行"},
		{Key: "artwork", State: "idle"},
		{Key: "scan", State: "running", Detail: "扫描中"},
	}
	annotateTaskQueue(tasks)
	if !tasks[0].GateQueued || tasks[0].QueuePosition != 1 || tasks[0].State != "queued" || !strings.Contains(tasks[0].Detail, "排队中") {
		t.Fatalf("collection task = %+v", tasks[0])
	}
	if !tasks[1].GateQueued || tasks[1].QueuePosition != 2 || tasks[1].State != "queued" {
		t.Fatalf("artwork task = %+v", tasks[1])
	}
	if tasks[2].GateQueued || tasks[2].State != "running" {
		t.Fatalf("scan task should be untouched: %+v", tasks[2])
	}

	nightly.Unlock("scan")
	locked = false
	for _, ch := range []chan struct{}{doneCol, doneArt} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("waiter did not get lock after release")
		}
	}
	if q := nightly.Queue(); len(q) != 0 {
		t.Fatalf("queue not empty after waiters done: %v", q)
	}
}

func waitQueued(t *testing.T, owner string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		for _, o := range nightly.Queue() {
			if o == owner {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue never contained %q: %v", owner, nightly.Queue())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 设置页返回调度提示：固定说明夜间链顺序，同一时刻多个任务给出错峰建议。
func TestScheduleHints(t *testing.T) {
	env := newTestEnv(t)
	tok := adminToken(t, env)
	_ = env.db.SetSetting(context.Background(), "scan_daily_at", "03:00")
	_ = env.db.SetSetting(context.Background(), "scrape_daily_at", "03:00")
	_ = env.db.SetSetting(context.Background(), "backup_daily_at", "off")

	req := httptest.NewRequest(http.MethodGet, "/web/api/settings", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET settings = %d: %s", rr.Code, rr.Body.String())
	}
	var out struct {
		ScheduleHints  []string
		CoverDailyAt   string
		BackupCompress bool
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.ScheduleHints) < 2 {
		t.Fatalf("ScheduleHints = %v", out.ScheduleHints)
	}
	if !strings.Contains(out.ScheduleHints[0], "缺图回填 → 封面预生成 → 合集回填") {
		t.Fatalf("chain hint = %q", out.ScheduleHints[0])
	}
	conflict := ""
	for _, h := range out.ScheduleHints[1:] {
		if strings.Contains(h, "每日扫描") && strings.Contains(h, "每日刮削") && strings.Contains(h, "03:00") {
			conflict = h
		}
	}
	if conflict == "" {
		t.Fatalf("missing conflict hint in %v", out.ScheduleHints)
	}
	if out.CoverDailyAt == "" {
		t.Fatal("CoverDailyAt missing")
	}
}

// 备份压缩开关经设置接口持久化到 backup_compress。
func TestBackupCompressSetting(t *testing.T) {
	env := newTestEnv(t)
	tok := adminToken(t, env)
	put := func(body string) int {
		req := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr.Code
	}
	get := func() bool {
		req := httptest.NewRequest(http.MethodGet, "/web/api/settings", nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		var out struct{ BackupCompress bool }
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.BackupCompress
	}
	if get() {
		t.Fatal("default BackupCompress should be false")
	}
	if code := put(`{"BackupCompress":true}`); code != http.StatusNoContent {
		t.Fatalf("PUT true = %d", code)
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_compress"); v != "1" || !get() {
		t.Fatalf("after enable: setting=%q view=%v", v, get())
	}
	if code := put(`{"BackupCompress":false}`); code != http.StatusNoContent {
		t.Fatalf("PUT false = %d", code)
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_compress"); v != "0" || get() {
		t.Fatalf("after disable: setting=%q view=%v", v, get())
	}
}

// latest 封面样式没有可预生成的封面：不等全局门、不排队，只记一条任务记录。
func TestPreGenerateCoversLatestSkipsGate(t *testing.T) {
	env := newTestEnv(t)
	_ = env.db.SetSetting(context.Background(), "library_cover_style", "latest")
	ctx := context.Background()
	if !nightly.Lock(ctx, "scan") {
		t.Fatal("lock scan")
	}
	defer nightly.Unlock("scan")
	gen := NewCoverGenerator(env.cfg, env.db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	done := make(chan struct{})
	go func() {
		gen.RunPreGenerateCovers("测试")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("latest cover style blocked on gate")
	}
	for _, o := range nightly.Queue() {
		if o == "covers" {
			t.Fatal("covers should not queue for latest style")
		}
	}
	runs, err := env.db.TaskRuns(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range runs {
		if r.Kind == "covers" {
			found = true
			if r.Detail != "当前封面样式无需预生成" || r.Status != "ok" {
				t.Fatalf("covers task run = %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("no covers task run recorded: %+v", runs)
	}
}
