package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lime/internal/store"
)

// Telegram 持续失败时按组指数退避，成功后清掉退避记录。
func TestIngestNotifyBackoffOnFailure(t *testing.T) {
	env := newTestEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "测试电影", SortName: "测试电影", ProductionYear: 2025, TmdbID: "1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src1", ItemID: "m1", StrmPath: "/strm/电影/测试电影/测试电影.strm",
		URL: "http://example/m1", Cloud: "115", Size: 1 << 30, FileName: "测试电影.2025.1080p.WEB-DL.mkv",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(
		`UPDATE media_sources SET ingested_at = ? WHERE ingested_at > 0`,
		time.Now().Add(-time.Minute).Unix(),
	); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"ingest_tg_enabled":   "true",
		"ingest_tg_mode":      "custom",
		"ingest_tg_bot_token": "123:test",
		"ingest_tg_chat_id":   "-1001",
		"ingest_tg_delay":     "10s",
	} {
		if err := env.db.SetSetting(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}

	var fail atomic.Bool
	fail.Store(true)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		if fail.Load() {
			http.Error(w, `{"ok":false,"description":"Bad Request"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	env.api.ingestNotifier.SetAPIBaseForTest(srv.URL)
	env.api.ingestNotifier.SetConfig(env.api.ingestTGConfig())

	env.api.processIngestNotifications()
	if got := requests.Load(); got != 1 {
		t.Fatalf("first failure requests = %d, want 1", got)
	}
	env.api.ingestRetryMu.Lock()
	st, ok := env.api.ingestRetry["movie|m1"]
	env.api.ingestRetryMu.Unlock()
	if !ok || st.failures != 1 {
		t.Fatalf("retry state = %+v ok=%v, want 1 failure", st, ok)
	}
	if n, err := env.db.CountPendingIngest(context.Background(), time.Now().Add(time.Hour).Unix()); err != nil || n != 1 {
		t.Fatalf("pending after failure = %d, %v; want 1", n, err)
	}

	// 退避期内再次处理不会重复请求。
	env.api.processIngestNotifications()
	if got := requests.Load(); got != 1 {
		t.Fatalf("during backoff requests = %d, want 1", got)
	}

	// 退避到期后再试一次，连续失败次数累加、退避翻倍。
	env.api.ingestRetryMu.Lock()
	st = env.api.ingestRetry["movie|m1"]
	st.next = time.Now().Add(-time.Second)
	env.api.ingestRetry["movie|m1"] = st
	env.api.ingestRetryMu.Unlock()
	env.api.processIngestNotifications()
	if got := requests.Load(); got != 2 {
		t.Fatalf("after backoff expiry requests = %d, want 2", got)
	}
	env.api.ingestRetryMu.Lock()
	st = env.api.ingestRetry["movie|m1"]
	env.api.ingestRetryMu.Unlock()
	if st.failures != 2 {
		t.Fatalf("failures = %d, want 2", st.failures)
	}
	if wait := time.Until(st.next); wait < 55*time.Second || wait > 65*time.Second {
		t.Fatalf("second backoff = %s, want ~60s", wait)
	}

	// 恢复成功后标记已通知并清掉退避状态。
	fail.Store(false)
	env.api.ingestRetryMu.Lock()
	st = env.api.ingestRetry["movie|m1"]
	st.next = time.Now().Add(-time.Second)
	env.api.ingestRetry["movie|m1"] = st
	env.api.ingestRetryMu.Unlock()
	env.api.processIngestNotifications()
	if got := requests.Load(); got != 3 {
		t.Fatalf("after recovery requests = %d, want 3", got)
	}
	if n, err := env.db.CountPendingIngest(context.Background(), time.Now().Add(time.Hour).Unix()); err != nil || n != 0 {
		t.Fatalf("pending after recovery = %d, %v; want 0", n, err)
	}
	env.api.ingestRetryMu.Lock()
	_, still := env.api.ingestRetry["movie|m1"]
	env.api.ingestRetryMu.Unlock()
	if still {
		t.Fatal("retry state should be cleared after success")
	}
}
