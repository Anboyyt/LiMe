package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lime/internal/store"
)

func TestVersionNewer(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v1.6.3", "v1.6.5", true},
		{"v1.6.3", "v1.6.3", false},
		{"v1.6.10", "v1.6.9", false},
		{"v1.6.9", "v1.6.10", true},
		{"v1.10.0", "v1.9.9", false},
		{"dev", "v9.9.9", false},
		{"", "v1.0.0", false},
		{"v1.6.3", "garbage", false},
		{"v1.6.3-rc1", "v1.6.3", false},
	}
	for _, c := range cases {
		if got := versionNewer(c.current, c.latest); got != c.want {
			t.Errorf("versionNewer(%q, %q) = %v, want %v", c.current, c.latest, got, c.want)
		}
	}
}

func TestParseVersion(t *testing.T) {
	v, ok := parseVersion("v1.6.3")
	if !ok || v != [3]int{1, 6, 3} {
		t.Fatalf("got %v ok=%v", v, ok)
	}
	if _, ok := parseVersion("1.6"); ok {
		t.Fatal("two-part version should fail")
	}
}

func resetUpdateCache() {
	updateCache.mu.Lock()
	updateCache.at = time.Time{}
	updateCache.info = updateInfo{}
	updateCache.refreshing = false
	updateCache.mu.Unlock()
}

func adminToken(t *testing.T, env *testEnv) string {
	t.Helper()
	hash, _ := store.HashPassword("pw")
	user, err := env.db.CreateUser(context.Background(), "admin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), user.ID, "dev")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// 过期缓存先返回旧值并后台刷新，不让面板请求等 GitHub。
func TestWebUpdateCheckServesStaleAndRefreshes(t *testing.T) {
	resetUpdateCache()
	t.Cleanup(resetUpdateCache)
	env := newTestEnv(t)
	tok := adminToken(t, env)

	fetched := make(chan struct{})
	release := make(chan struct{})
	orig := updateCheckFetch
	updateCheckFetch = func(*Handler) updateInfo {
		close(fetched)
		<-release
		return updateInfo{Current: "v1.0.0", Latest: "v1.2.0", HasUpdate: true}
	}
	t.Cleanup(func() { updateCheckFetch = orig })

	updateCache.mu.Lock()
	updateCache.at = time.Now().Add(-updateCheckTTL - time.Minute)
	updateCache.info = updateInfo{Current: "v1.0.0", Latest: "v1.1.0", HasUpdate: true}
	updateCache.mu.Unlock()

	start := time.Now()
	req := httptest.NewRequest(http.MethodGet, "/web/api/update-check", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if time.Since(start) > time.Second {
		t.Fatalf("stale response blocked for %v", time.Since(start))
	}
	var got updateInfo
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Latest != "v1.1.0" {
		t.Fatalf("stale latest = %q, want v1.1.0", got.Latest)
	}

	select {
	case <-fetched:
	case <-time.After(2 * time.Second):
		t.Fatal("background refresh did not start")
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for {
		updateCache.mu.Lock()
		latest := updateCache.info.Latest
		refreshing := updateCache.refreshing
		updateCache.mu.Unlock()
		if latest == "v1.2.0" && !refreshing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background refresh did not finish: latest=%q refreshing=%v", latest, refreshing)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 没有缓存时立即返回当前版本壳，不阻塞等待 GitHub。
func TestWebUpdateCheckColdCacheReturnsImmediately(t *testing.T) {
	resetUpdateCache()
	t.Cleanup(resetUpdateCache)
	env := newTestEnv(t)
	tok := adminToken(t, env)

	release := make(chan struct{})
	orig := updateCheckFetch
	updateCheckFetch = func(*Handler) updateInfo {
		<-release
		return updateInfo{Current: "v1.0.0", Latest: "v1.3.0"}
	}
	t.Cleanup(func() {
		close(release)
		<-time.After(50 * time.Millisecond)
		updateCheckFetch = orig
	})

	req := httptest.NewRequest(http.MethodGet, "/web/api/update-check", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	start := time.Now()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("cold response blocked for %v", time.Since(start))
	}
	var got updateInfo
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Current == "" || got.Latest != "" {
		t.Fatalf("cold response = %+v", got)
	}
}
