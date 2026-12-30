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

// 多个独占任务排队时按先来后到交接，不能靠抢；Queue 暴露排队顺序。
func TestGateWaitersAreFIFO(t *testing.T) {
	g := NewGate()
	if !g.AttemptLock("holder") {
		t.Fatal("holder lock failed")
	}
	order := make(chan string, 3)
	for _, owner := range []string{"scan", "scrape", "covers"} {
		go func(owner string) {
			if !g.Lock(context.Background(), owner) {
				order <- "failed:" + owner
				return
			}
			time.Sleep(5 * time.Millisecond)
			order <- owner
			g.Unlock(owner)
		}(owner)
		// 逐个启动并等它进入队列，保证排队顺序确定。
		deadline := time.Now().Add(time.Second)
		for {
			q := g.Queue()
			if len(q) > 0 && q[len(q)-1] == owner {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s did not queue: %v", owner, q)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if q := g.Queue(); len(q) != 3 || q[0] != "scan" || q[1] != "scrape" || q[2] != "covers" {
		t.Fatalf("queue = %v", q)
	}
	g.Unlock("holder")
	for i, want := range []string{"scan", "scrape", "covers"} {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("order[%d] = %q, want %q", i, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("waiter %s did not finish", want)
		}
	}
}

// 队中某个等待者取消后，锁仍按顺序交给后面的等待者，不能卡死。
func TestGateCanceledWaiterDoesNotBlockQueue(t *testing.T) {
	g := NewGate()
	if !g.AttemptLock("holder") {
		t.Fatal("holder lock failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan bool, 1)
	go func() { first <- g.Lock(ctx, "artwork") }()
	deadline := time.Now().Add(time.Second)
	for len(g.Queue()) < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	second := make(chan bool, 1)
	go func() { second <- g.Lock(context.Background(), "covers") }()
	for len(g.Queue()) < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if <-first {
		t.Fatal("canceled waiter should return false")
	}
	if q := g.Queue(); len(q) != 1 || q[0] != "covers" {
		t.Fatalf("queue after cancel = %v", q)
	}
	g.Unlock("holder")
	if !<-second {
		t.Fatal("second waiter should acquire lock")
	}
	if g.Owner() != "covers" {
		t.Fatalf("owner = %q", g.Owner())
	}
	g.Unlock("covers")
	if g.Owner() != "" || len(g.Queue()) != 0 {
		t.Fatalf("gate not empty: owner=%q queue=%v", g.Owner(), g.Queue())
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
