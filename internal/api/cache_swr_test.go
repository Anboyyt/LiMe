package api

import (
	"testing"
	"time"

	"lime/internal/store"
)

func waitCacheRefreshed(t *testing.T, name string, refreshing func() bool, cachedAt func() time.Time) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if !refreshing() && time.Since(cachedAt()) < time.Minute {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s background refresh did not finish", name)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 缓存过期时先返回旧值并后台刷新，避免面板空闲后首次打开同步卡 2-3 秒。
func TestCachedStatsServesStaleWhileRefreshing(t *testing.T) {
	env := newTestEnv(t)
	env.api.statsMu.Lock()
	env.api.statsCache = &store.Stats{TotalItems: 999}
	env.api.statsCacheAt = time.Now().Add(-2 * time.Minute)
	env.api.statsMu.Unlock()

	got, err := env.api.cachedStats()
	if err != nil {
		t.Fatalf("cachedStats: %v", err)
	}
	if got == nil || got.TotalItems != 999 {
		t.Fatalf("first call should return stale cache, got %+v", got)
	}
	waitCacheRefreshed(t, "stats",
		func() bool {
			env.api.statsMu.Lock()
			defer env.api.statsMu.Unlock()
			return env.api.statsRefreshing
		},
		func() time.Time {
			env.api.statsMu.Lock()
			defer env.api.statsMu.Unlock()
			return env.api.statsCacheAt
		})

	got, err = env.api.cachedStats()
	if err != nil {
		t.Fatalf("cachedStats after refresh: %v", err)
	}
	if got.TotalItems != 0 {
		t.Fatalf("refreshed stats TotalItems = %d, want 0", got.TotalItems)
	}
}

func TestCachedFailureSummaryServesStaleWhileRefreshing(t *testing.T) {
	env := newTestEnv(t)
	env.api.failureMu.Lock()
	env.api.failureCache = map[string]int{"poster": 7}
	env.api.failureHealth = store.ScrapeHealth{NoTmdbID: 5}
	env.api.failureAt = time.Now().Add(-2 * time.Minute)
	env.api.failureMu.Unlock()

	counts, health, err := env.api.cachedFailureSummary()
	if err != nil {
		t.Fatalf("cachedFailureSummary: %v", err)
	}
	if counts["poster"] != 7 || health.NoTmdbID != 5 {
		t.Fatalf("first call should return stale cache, got counts=%v health=%+v", counts, health)
	}
	waitCacheRefreshed(t, "failure summary",
		func() bool {
			env.api.failureMu.Lock()
			defer env.api.failureMu.Unlock()
			return env.api.failureRefreshing
		},
		func() time.Time {
			env.api.failureMu.Lock()
			defer env.api.failureMu.Unlock()
			return env.api.failureAt
		})

	counts, health, err = env.api.cachedFailureSummary()
	if err != nil {
		t.Fatalf("cachedFailureSummary after refresh: %v", err)
	}
	if len(counts) != 0 || health.NoTmdbID != 0 {
		t.Fatalf("refreshed summary counts=%v health=%+v, want empty", counts, health)
	}
}

func TestCachedDuplicateCountServesStaleWhileRefreshing(t *testing.T) {
	env := newTestEnv(t)
	env.api.failureMu.Lock()
	env.api.failureCache = map[string]int{}
	env.api.failureAt = time.Now()
	env.api.dupCount = 3
	env.api.dupAt = time.Now().Add(-2 * time.Minute)
	env.api.failureMu.Unlock()

	n, err := env.api.cachedDuplicateCount()
	if err != nil {
		t.Fatalf("cachedDuplicateCount: %v", err)
	}
	if n != 3 {
		t.Fatalf("first call = %d, want stale 3", n)
	}
	waitCacheRefreshed(t, "duplicate count",
		func() bool {
			env.api.failureMu.Lock()
			defer env.api.failureMu.Unlock()
			return env.api.failureRefreshing
		},
		func() time.Time {
			env.api.failureMu.Lock()
			defer env.api.failureMu.Unlock()
			return env.api.dupAt
		})

	n, err = env.api.cachedDuplicateCount()
	if err != nil {
		t.Fatalf("cachedDuplicateCount after refresh: %v", err)
	}
	if n != 0 {
		t.Fatalf("refreshed duplicate count = %d, want 0", n)
	}
}
