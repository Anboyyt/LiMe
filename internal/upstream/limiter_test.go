package upstream

import (
	"context"
	"testing"
	"time"
)

func TestLimiterSharedCap(t *testing.T) {
	l := New(3, 0, func() bool { return false })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if !l.Acquire(ctx, Background) {
			t.Fatalf("acquire %d failed", i)
		}
	}
	if l.TryAcquire(Background) {
		t.Fatal("background should be capped at total when reserve=0")
	}
	// Critical 也只能用到总并发，不能突破硬上限。
	if l.TryAcquire(Critical) {
		t.Fatal("critical should not exceed total")
	}
	l.Release()
	if !l.TryAcquire(Critical) {
		t.Fatal("critical should get the released slot")
	}
}

func TestLimiterPlaybackReserve(t *testing.T) {
	playing := false
	l := New(4, 1, func() bool { return playing })
	ctx := context.Background()

	// 无论是否判定为播放中，后台都只能用到 total-reserve，给起播留槽位。
	for i := 0; i < 3; i++ {
		if !l.Acquire(ctx, Background) {
			t.Fatalf("idle background acquire %d failed", i)
		}
	}
	if l.TryAcquire(Background) {
		t.Fatal("background should always leave one reserved slot")
	}
	if !l.TryAcquire(Critical) {
		t.Fatal("critical should use the reserved slot")
	}
	if l.TryAcquire(Critical) {
		t.Fatal("critical should not exceed total")
	}
	for i := 0; i < 4; i++ {
		l.Release()
	}

	playing = true
	for i := 0; i < 3; i++ {
		if !l.Acquire(ctx, Background) {
			t.Fatalf("playing background acquire %d failed", i)
		}
	}
	if l.TryAcquire(Background) {
		t.Fatal("background should leave one reserved slot while playing")
	}
	if !l.TryAcquire(Critical) {
		t.Fatal("critical should use the reserved slot")
	}
}

func TestLimiterWaiterWakes(t *testing.T) {
	l := New(1, 0, func() bool { return false })
	if !l.Acquire(context.Background(), Background) {
		t.Fatal("initial acquire failed")
	}
	done := make(chan bool, 1)
	go func() {
		done <- l.Acquire(context.Background(), Background)
	}()
	time.Sleep(20 * time.Millisecond)
	if got := l.Stats().Waiting; got != 1 {
		t.Fatalf("waiting = %d, want 1", got)
	}
	l.Release()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("waiter acquire failed")
		}
	case <-time.After(time.Second):
		t.Fatal("waiter did not wake")
	}
}
