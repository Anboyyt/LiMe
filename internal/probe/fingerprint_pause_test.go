package probe

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"lime/internal/activity"
)

func newFingerprintTestProber() *Prober {
	p := &Prober{
		enabled:        true,
		ffmpegBin:      "ffmpeg",
		log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		fpSeasonLast:   make(map[string]time.Time),
		fpSeasonFocus:  make(map[string]map[string]bool),
		fpRetryPending: make(map[string]map[string]bool),
	}
	p.segmentsOn.Store(true)
	return p
}

// 播放中不应启动整季指纹，而是进入延迟重试队列。
func TestFingerprintDeferredDuringPlayback(t *testing.T) {
	activity.Reset()
	t.Cleanup(activity.Reset)
	p := newFingerprintTestProber()
	activity.Mark()

	if p.startSeasonFingerprint("s1", 1, nil) {
		t.Fatal("fingerprint started during active playback")
	}
	if p.fpRunning.Load() {
		t.Fatal("fpRunning set during active playback")
	}
	p.fpMu.Lock()
	_, pending := p.fpRetryPending["s1|1"]
	p.fpMu.Unlock()
	if !pending {
		t.Fatal("deferred season not scheduled for retry")
	}

	// 关闭片头片尾应清空待重试队列。
	p.SetSegmentsEnabled(false)
	p.fpMu.Lock()
	n := len(p.fpRetryPending)
	p.fpMu.Unlock()
	if n != 0 {
		t.Fatalf("retry queue after disable = %d, want 0", n)
	}
}

// 关闭片头片尾时必须立即取消正在跑的指纹任务。
func TestSetSegmentsEnabledCancelsFingerprint(t *testing.T) {
	p := newFingerprintTestProber()
	cancelled := false
	p.fpCancel = func() { cancelled = true }
	p.fpRetryPending["s1|1"] = map[string]bool{"e1": true}

	p.SetSegmentsEnabled(false)
	if !cancelled {
		t.Fatal("running fingerprint was not cancelled")
	}
	if p.segmentsOn.Load() {
		t.Fatal("segmentsOn still true")
	}
	if len(p.fpRetryPending) != 0 {
		t.Fatal("pending retries not cleared")
	}
}

func TestFingerprintAbortReason(t *testing.T) {
	activity.Reset()
	t.Cleanup(activity.Reset)
	p := newFingerprintTestProber()

	if err := p.fingerprintAbort(context.Background()); err != nil {
		t.Fatalf("idle abort = %v, want nil", err)
	}

	activity.Mark()
	if err := p.fingerprintAbort(context.Background()); !errors.Is(err, errFingerprintPlayback) {
		t.Fatalf("playing abort = %v, want playback", err)
	}

	activity.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.fingerprintAbort(ctx); !errors.Is(err, errFingerprintStopped) {
		t.Fatalf("cancelled abort = %v, want stopped", err)
	}

	p.segmentsOn.Store(false)
	if err := p.fingerprintAbort(context.Background()); !errors.Is(err, errFingerprintStopped) {
		t.Fatalf("disabled abort = %v, want stopped", err)
	}
}

// 播放开始后 audioEnvelope 在启动 ffmpeg 前就返回，不产生任何远程读取。
func TestAudioEnvelopeAbortsDuringPlayback(t *testing.T) {
	activity.Reset()
	t.Cleanup(activity.Reset)
	p := newFingerprintTestProber()
	activity.Mark()

	_, err := p.audioEnvelope(context.Background(), "http://127.0.0.1:1/never.mp4", 0, 60)
	if !errors.Is(err, errFingerprintPlayback) {
		t.Fatalf("audioEnvelope err = %v, want playback abort", err)
	}
}
