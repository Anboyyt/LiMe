package api

import (
	"testing"

	"lime/internal/library"
	"lime/internal/scrape"
)

func TestBuildAlerts(t *testing.T) {
	const gb = 1 << 30

	// 一切正常 → 空数组，前端不显示红点。
	ok := buildAlerts(library.Status{}, scrape.Status{}, healthMetrics{
		DiskFreeBytes:  50 * gb,
		DiskTotalBytes: 100 * gb,
		DBLatencyMs:    3,
	})
	if len(ok) != 0 {
		t.Fatalf("healthy should have no alerts: %v", ok)
	}

	// 磁盘只剩 4%
	lowDisk := buildAlerts(library.Status{}, scrape.Status{}, healthMetrics{
		DiskFreeBytes:  4 * gb,
		DiskTotalBytes: 100 * gb,
		DBLatencyMs:    3,
	})
	if len(lowDisk) != 1 {
		t.Fatalf("low disk alerts = %v", lowDisk)
	}

	// DB 慢
	slowDB := buildAlerts(library.Status{}, scrape.Status{}, healthMetrics{
		DiskFreeBytes:  50 * gb,
		DiskTotalBytes: 100 * gb,
		DBLatencyMs:    1500,
	})
	if len(slowDB) != 1 {
		t.Fatalf("slow db alerts = %v", slowDB)
	}

	// 扫描/刮削失败
	failed := buildAlerts(
		library.Status{LastError: "boom"},
		scrape.Status{LastError: "tmdb 401"},
		healthMetrics{DiskFreeBytes: 50 * gb, DiskTotalBytes: 100 * gb},
	)
	if len(failed) != 2 {
		t.Fatalf("failure alerts = %v", failed)
	}
}
