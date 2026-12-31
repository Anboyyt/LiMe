package logbuf

import (
	"testing"
	"time"
)

func testEntries(t *testing.T) *Buffer {
	t.Helper()
	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	b := &Buffer{max: 50}
	b.Append(Entry{Time: base.Add(0 * time.Second), Level: "INFO", Message: "scan started", Attrs: map[string]string{"component": "library"}})
	b.Append(Entry{Time: base.Add(1 * time.Second), Level: "WARN", Message: "probe failed", Attrs: map[string]string{"component": "probe", "item": "ep-1"}})
	b.Append(Entry{Time: base.Add(2 * time.Second), Level: "ERROR", Message: "tmdb timeout", Attrs: map[string]string{"component": "scrape", "status": "503"}})
	b.Append(Entry{Time: base.Add(3 * time.Second), Level: "INFO", Message: "probe ok", Attrs: map[string]string{"component": "probe", "item": "ep-2"}})
	return b
}

func messages(es []Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Message
	}
	return out
}

func TestQueryFiltersByComponent(t *testing.T) {
	b := testEntries(t)
	got := b.Query(Filter{Component: "PROBE"})
	want := []string{"probe ok", "probe failed"}
	if ms := messages(got); len(ms) != 2 || ms[0] != want[0] || ms[1] != want[1] {
		t.Fatalf("component filter = %v, want %v", ms, want)
	}
}

func TestQueryKeywordMatchesMessageAndAttrs(t *testing.T) {
	b := testEntries(t)

	byMsg := b.Query(Filter{Q: "TIMEOUT"})
	if ms := messages(byMsg); len(ms) != 1 || ms[0] != "tmdb timeout" {
		t.Fatalf("message keyword = %v", ms)
	}
	// 关键词也要能命中属性：item=ep-2 / status=503
	byAttr := b.Query(Filter{Q: "ep-2"})
	if ms := messages(byAttr); len(ms) != 1 || ms[0] != "probe ok" {
		t.Fatalf("attr keyword = %v", ms)
	}
	byKV := b.Query(Filter{Q: "status=503"})
	if ms := messages(byKV); len(ms) != 1 || ms[0] != "tmdb timeout" {
		t.Fatalf("kv keyword = %v", ms)
	}
}

func TestQueryAfterReturnsOnlyNewerEntries(t *testing.T) {
	b := testEntries(t)
	cut := time.Date(2026, 12, 31, 12, 0, 1, 0, time.UTC)

	got := b.Query(Filter{After: cut})
	if ms := messages(got); len(ms) != 2 || ms[0] != "probe ok" || ms[1] != "tmdb timeout" {
		t.Fatalf("after filter = %v", ms)
	}

	// 恰好等于 After 的那条不算「晚于」，不能重复返回给跟随轮询。
	last := got[0]
	if again := b.Query(Filter{After: last.Time}); len(again) != 0 {
		t.Fatalf("after last entry should be empty, got %v", messages(again))
	}
}

func TestQueryCombinesFiltersAndLimit(t *testing.T) {
	b := testEntries(t)
	got := b.Query(Filter{Limit: 1, Level: "WARN"})
	if ms := messages(got); len(ms) != 1 || ms[0] != "tmdb timeout" {
		t.Fatalf("level+limit = %v", ms)
	}
	if got := b.Query(Filter{Component: "library", Q: "timeout"}); len(got) != 0 {
		t.Fatalf("combined mismatch = %v", messages(got))
	}
	// Snapshot 仍是「从新到旧、按最低级别」，不能因为重构走样。
	if got := b.Snapshot(10, "WARN"); len(got) != 2 || got[0].Message != "tmdb timeout" || got[1].Message != "probe failed" {
		t.Fatalf("snapshot regression = %v", messages(got))
	}
}
