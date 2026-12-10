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
		s.scanPhaseCur = 0
		s.scanPhaseTot = 0
	}
	s.mu.Unlock()
	s.touch()
}

// clearScanPhase 在扫描结束时清掉阶段，避免空闲状态还显示
// 上一轮的「清理」「建索引」。
func (s *Scanner) clearScanPhase() {
	s.mu.Lock()
	s.scanPhase = ""
	s.scanPhaseCur = 0
	s.scanPhaseTot = 0
	s.scanLastPath = ""
	s.mu.Unlock()
}

// noteScanProgress 更新写库进度和最后处理的路径。
// 调用方按 500ms 节流，热路径不会每条都抢锁。
func (s *Scanner) noteScanProgress(current int, lastPath string) {
	s.mu.Lock()
	s.scanCurrent = current
	if lastPath != "" {
		s.scanLastPath = lastPath
	}
	s.mu.Unlock()
	s.touch()
}

// setPhaseProgress 上报收尾阶段（建索引/清理/优化）的进度。
// 这些阶段以前完全没有数字，进度条会停在 100% 或最后一条不动。
func (s *Scanner) setPhaseProgress(current, total int) {
	s.mu.Lock()
	s.scanPhaseCur = current
	s.scanPhaseTot = total
	s.mu.Unlock()
	s.touch()
}

// startScanHeartbeat 启动扫描心跳。正常时每 30 秒一条，超过 60 秒没有
// 任何计数进展打 WARN；超过 2 分钟仍没动，额外打一次 goroutine 堆栈。
//
// 进展判断用 lastActivity：遍历线程每 512 个目录项、每 128 个候选文件
// 都会刷新，不会再出现「正常遍历被误报卡死」。
func (s *Scanner) startScanHeartbeat(ctx context.Context, libName string) func() {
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
				s.mu.Unlock()
				if !running {
					return
				}
				st := s.Status()
				idle := time.Duration(st.IdleSeconds) * time.Second
				if idle < 60*time.Second {
					s.log.Info("scan heartbeat", "event", "scan.heartbeat",
						"library", libName, "phase", phase,
						"walked", st.Walked, "queued", st.Queued,
						"current", current, "total", st.Total,
						"failed", st.Failed, "last_path", lastPath)
					continue
				}
				if time.Since(lastStallLog) < 30*time.Second {
					continue
				}
				lastStallLog = time.Now()
				s.log.Warn("scan stalled", "event", "scan.stalled",
					"library", libName, "phase", phase,
					"walked", st.Walked, "queued", st.Queued,
					"current", current, "total", st.Total,
					"idle_s", st.IdleSeconds, "last_path", lastPath)
				if idle >= 2*time.Minute && !stackLogged {
					stackLogged = true
					buf := make([]byte, 64<<10)
					n := runtime.Stack(buf, true)
					s.log.Warn("scan goroutine dump", "event", "scan.stall_stack",
						"library", libName, "phase", phase,
						"walked", st.Walked, "queued", st.Queued,
						"stack", string(buf[:n]))
				}
			}
		}
	}()
	return func() { close(done) }
}
