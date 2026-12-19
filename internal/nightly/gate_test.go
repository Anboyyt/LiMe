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

// 多个独占任务同时排队时必须逐个放行，不能互相等待死锁。
func TestGateMultipleWaitingWritersDoNotDeadlock(t *testing.T) {
	g := NewGate()
	if !g.AttemptLock("holder") {
		t.Fatal("holder lock failed")
	}
	done := make(chan string, 2)
	for _, owner := range []string{"scan", "scrape"} {
		go func(owner string) {
			if !g.Lock(context.Background(), owner) {
				done <- "failed:" + owner
				return
			}
			done <- owner
			g.Unlock(owner)
		}(owner)
	}
	deadline := time.Now().Add(time.Second)
	for {
		_, waiting, _ := g.Stats()
		if waiting >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("writers did not queue: waiting=%d", waiting)
		}
		time.Sleep(time.Millisecond)
	}
	g.Unlock("holder")

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case name := <-done:
			got[name] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("writers deadlocked after releasing holder; got=%v", got)
		}
	}
	if !got["scan"] || !got["scrape"] {
		t.Fatalf("writers = %v, want scan and scrape", got)
	}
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
