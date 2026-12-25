package api

import (
	"testing"
	"time"
)

// prewarmFilterOptions 在后台填充 "all" 缓存，调用方不阻塞；重复调用复用缓存。
func TestPrewarmFilterOptions(t *testing.T) {
	env, _, _ := newAuthedEnv(t)

	start := time.Now()
	env.api.prewarmFilterOptions()
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("prewarm blocked caller for %v", d)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		env.api.filterMu.Lock()
		entry, ok := env.api.filterCache["all"]
		inflight := env.api.filterInflight["all"]
		env.api.filterMu.Unlock()
		if ok && !inflight && !entry.at.IsZero() {
			// 再次预热命中 TTL 内缓存，直接返回。
			env.api.prewarmFilterOptions()
			env.api.filterMu.Lock()
			again := env.api.filterCache["all"].at
			env.api.filterMu.Unlock()
			if !again.Equal(entry.at) {
				t.Fatalf("fresh cache was refreshed again: %v -> %v", entry.at, again)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("prewarm did not populate cache: ok=%v inflight=%v", ok, inflight)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
