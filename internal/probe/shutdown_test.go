package probe

import (
	"context"
	"testing"
	"time"

	"lime/internal/store"
)

func TestShutdownStopsWorkersAndRejectsEnqueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Prober{
		ctx:           ctx,
		cancel:        cancel,
		enabled:       true,
		queue:         make(chan probeJob, 1),
		criticalQueue: make(chan probeJob, 1),
		lowQueue:      make(chan probeJob, 1),
		lowWake:       make(chan struct{}, 1),
		inflight:      make(map[string]chan struct{}),
	}
	p.wg.Add(1)
	go p.worker()

	sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer scancel()
	if err := p.Shutdown(sctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// 重复调用保持幂等。
	if err := p.Shutdown(sctx); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}

	src := &store.MediaSource{ID: "s1", URL: "http://x/1", ProbeStatus: "none"}
	if ch := p.EnqueueLow(src); ch != nil {
		t.Fatal("EnqueueLow after Shutdown should return nil")
	}
	if n := p.WarmIngestedItems([]string{"m1"}); n != 0 {
		t.Fatalf("WarmIngestedItems after Shutdown = %d, want 0", n)
	}
}
