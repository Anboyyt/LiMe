package probe

import (
	"testing"

	"lime/internal/activity"
)

func TestLowPriorityLimitDropsWhenPlaying(t *testing.T) {
	p := &Prober{
		workers:  8,
		queue:    make(chan probeJob, 8),
		lowQueue: make(chan probeJob, 8),
		lowWake:  make(chan struct{}, 1),
	}
	p.SetConcurrency(8, 2)
	activity.Reset()
	t.Cleanup(activity.Reset)

	if got := p.lowLimit(); got != 8 {
		t.Fatalf("idle low limit = %d, want 8", got)
	}
	activity.Mark()
	if got := p.lowLimit(); got != 6 {
		t.Fatalf("playing low limit = %d, want 6", got)
	}

	n := 0
	for p.tryLow() {
		n++
	}
	if n != 6 {
		t.Fatalf("low slots = %d, want 6", n)
	}
	for i := 0; i < n; i++ {
		p.releaseLow()
	}
}
