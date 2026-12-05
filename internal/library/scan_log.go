package library

import (
	"context"
	"runtime"
	"time"
)

// setScanPhase 记录扫描当前处于哪个阶段。面板和日志心跳都靠它区分
// 「在遍历目录」和「卡在数据库提交」。
func (s *Scanner) setScanPhase(phase string) {
	s.mu.Lock()
	if s.scanPhase != phase {
		s.scanPhase = phase
		s.scanLastProgress = time.Now()
	}
	s.mu.Unlock()
}

// noteScanProgress 每 100 条更新一次面板进度，同时记下最后处理的路径。
// 不能每条都拿锁：大库扫描时主循环是热点。
func (s *Scanner) noteScanProgress(current int, lastPath string) {
	s.mu.Lock()
	s.scanCurrent = current
	if lastPath != "" {
		s.scanLastPath = lastPath
	}
	s.scanLastProgress = time.Now()
	s.mu.Unlock()
}

// startScanHeartbeat 启动扫描心跳。正常时每 30 秒一条，超过 60 秒没有
// 进度打 WARN；超过 2 分钟仍没动，额外打一次全 goroutine 堆栈。
func (s *Scanner) startScanHeartbeat(ctx context.Context, libName string, total int) func() {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		lastStallLog := time.Time{}
		stackLogged := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				s.mu.Lock()
				running := s.running
				current := s.scanCurrent
				phase := s.scanPhase
				lastPath := s.scanLastPath
				lastProgress := s.scanLastProgress
				s.mu.Unlock()
				if !running {
					return
				}
				idle := time.Since(lastProgress)
				if idle < 60*time.Second {
					s.log.Info("scan heartbeat", "event", "scan.heartbeat",
						"library", libName, "current", current, "total", total,
						"phase", phase, "last_path", lastPath)
					continue
				}
				if time.Since(lastStallLog) < 30*time.Second {
					continue
				}
				lastStallLog = time.Now()
				s.log.Warn("scan stalled", "event", "scan.stalled",
					"library", libName, "current", current, "total", total,
					"phase", phase, "idle_s", int(idle.Seconds()), "last_path", lastPath)
				if idle >= 2*time.Minute && !stackLogged {
					stackLogged = true
					buf := make([]byte, 64<<10)
					n := runtime.Stack(buf, true)
					s.log.Warn("scan goroutine dump", "event", "scan.stall_stack",
						"library", libName, "current", current, "phase", phase,
						"stack", string(buf[:n]))
				}
			}
		}
	}()
	return func() { close(done) }
}
