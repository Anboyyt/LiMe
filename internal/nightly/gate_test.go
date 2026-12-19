package nightly

import (
	"context"
	"testing"
	"time"
)

func TestGateExclusiveSharedAndWriterPriority(t *testing.T) {
	g := NewGate()
	if !g.RLock(context.Background(), "probe") {
		t.Fatal("shared lock failed")
	}
	if g.AttemptLock("scan") {
		t.Fatal("exclusive acquired while shared held")
	}
	done := make(chan bool, 1)
	go func() {
		done <- g.Lock(context.Background(), "scan")
	}()
	// 等独占任务进入等待队列，此时新的共享锁必须被挡住（写者优先）。
	deadline := time.Now().Add(time.Second)
	for !g.ExclusiveBusy() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !g.ExclusiveBusy() {
		t.Fatal("writer did not start waiting")
	}
	rlockDone := make(chan bool, 1)
	go func() { rlockDone <- g.RLock(context.Background(), "probe") }()
	select {
	case <-rlockDone:
		t.Fatal("new shared lock should wait for pending writer")
	case <-time.After(30 * time.Millisecond):
	}
	g.RUnlock()
	if !<-done {
		t.Fatal("exclusive lock failed")
	}
	if g.Owner() != "scan" {
		t.Fatalf("owner = %q", g.Owner())
	}
	g.Unlock("other") // owner 不匹配不能释放
	if g.Owner() != "scan" {
		t.Fatal("wrong owner unlocked gate")
	}
	g.Unlock("scan")
	if !<-rlockDone {
		t.Fatal("shared lock should proceed after exclusive release")
	}
	g.RUnlock()
}

func TestGateContextCancelWhileWaiting(t *testing.T) {
	g := NewGate()
	if !g.AttemptLock("scan") {
		t.Fatal("lock failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if g.Lock(ctx, "scrape") {
		t.Fatal("canceled lock should fail")
	}
	if g.RLock(ctx, "probe") {
		t.Fatal("canceled shared lock should fail")
	}
	g.Unlock("scan")
}
