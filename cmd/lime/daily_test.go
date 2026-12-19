package main

import (
	"testing"
	"time"
)

func TestNextDailyDue(t *testing.T) {
	now := time.Date(2026, 12, 19, 3, 5, 0, 0, time.Local)

	// 时间还没到：返回今天的计划时间。
	if due, key, next := nextDailyDue(now, "04:30", ""); due || key != "2026-12-19 04:30" || !next.Equal(time.Date(2026, 12, 19, 4, 30, 0, 0, time.Local)) {
		t.Fatalf("future: due=%v key=%q next=%v", due, key, next)
	}
	// 刚过定时点且没跑过：在补跑窗口内立即到期。
	if due, _, _ := nextDailyDue(now, "03:00", ""); !due {
		t.Fatal("should catch up within grace window")
	}
	// 今天已经跑过：排到明天。
	if due, _, next := nextDailyDue(now, "03:00", "2026-12-19 03:00"); due || !next.Equal(time.Date(2026, 12, 20, 3, 0, 0, 0, time.Local)) {
		t.Fatalf("already ran: due=%v next=%v", due, next)
	}
	// 超过补跑窗口：不补跑，排到明天。
	if due, _, next := nextDailyDue(now, "01:00", ""); due || !next.Equal(time.Date(2026, 12, 20, 1, 0, 0, 0, time.Local)) {
		t.Fatalf("expired: due=%v next=%v", due, next)
	}
}
