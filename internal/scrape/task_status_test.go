package scrape

import (
	"errors"
	"testing"
	"time"
)

// 图片回填失败后再次成功，必须清掉 LastError，否则面板会一直显示上次失败。
func TestBackfillSuccessClearsLastError(t *testing.T) {
	s := &Scraper{}
	s.backdropMu.Lock()
	s.poster = BackfillStatus{Running: true, LastError: "boom"}
	s.backdrop = BackfillStatus{Running: true, LastError: "boom"}
	s.still = BackfillStatus{Running: true, LastError: "boom"}
	s.backdropMu.Unlock()

	s.finishPoster(errors.New("first")) // 失败保留错误
	s.finishPoster(nil)                 // 成功清掉
	if st := s.PosterStatus(); st.LastError != "" || st.Running {
		t.Fatalf("poster status = %+v, want cleared error and not running", st)
	}

	s.finishBackdrop(errors.New("first"))
	s.finishBackdrop(nil)
	if st := s.BackdropStatus(); st.LastError != "" || st.Running {
		t.Fatalf("backdrop status = %+v, want cleared error and not running", st)
	}

	s.finishStill(errors.New("first"))
	s.finishStill(nil)
	if st := s.StillStatus(); st.LastError != "" || st.Running {
		t.Fatalf("still status = %+v, want cleared error and not running", st)
	}
}

func TestBackfillContextHonorsTimeout(t *testing.T) {
	s := &Scraper{timeout: 2 * time.Hour}
	ctx, cancel := s.newBackfillContext()
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 2*time.Hour || time.Until(deadline) < time.Hour {
		t.Fatalf("deadline = %v ok=%v, want ~2h", deadline, ok)
	}
}
