package library

import (
	"context"
	"log/slog"
	"strconv"
	"sync"

	"lime/internal/store"
)

// Monitor 管理实时监控的启停，运行状态落库，面板开关即时生效。
type Monitor struct {
	db       *store.DB
	scanner  *Scanner
	log      *slog.Logger
	onIngest func([]string)
	defOn    bool

	mu      sync.Mutex
	baseCtx context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	watcher *Watcher

	// initialDone 在首次 watch 注册完成、监控未启用或停止后关闭，
	// 启动期的重 IO 任务靠它错峰。
	initialDone chan struct{}
	initialOnce sync.Once
}

// WatchDirs 返回当前实时监控注册的目录数；未启用时返回 0。
func (m *Monitor) WatchDirs() int {
	m.mu.Lock()
	w := m.watcher
	m.mu.Unlock()
	if w == nil {
		return 0
	}
	return w.WatchDirs()
}

// WatchStatus 返回实时监控的降级状态，供 /health/deep 使用。
func (m *Monitor) WatchStatus() WatchStatus {
	m.mu.Lock()
	w := m.watcher
	m.mu.Unlock()
	if w == nil {
		return WatchStatus{}
	}
	return w.WatchStatus()
}

// NewMonitor 创建实时监控控制器；defOn 是没有运行时设置时的默认值。
func NewMonitor(db *store.DB, scanner *Scanner, log *slog.Logger, defOn bool, onIngest func([]string)) *Monitor {
	return &Monitor{
		db: db, scanner: scanner, log: log, defOn: defOn, onIngest: onIngest,
		initialDone: make(chan struct{}),
	}
}

// WaitInitialWatch 阻塞到首次 watch 注册完成；监控未启用、被停止或 ctx
// 取消时也会返回。启动期的维护/补数据任务用它在后面排队，避免同时抢磁盘。
func (m *Monitor) WaitInitialWatch(ctx context.Context) {
	select {
	case <-m.initialDone:
	case <-ctx.Done():
	}
}

func (m *Monitor) markInitialDone() {
	m.initialOnce.Do(func() { close(m.initialDone) })
}

// Enabled 返回当前生效的开关：数据库设置优先，其次用默认值。
func (m *Monitor) Enabled() bool {
	if v, err := m.db.GetSetting(context.Background(), "realtime_monitor"); err == nil && v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return m.defOn
}

// SetEnabled 保存开关并立即启停监控。
func (m *Monitor) SetEnabled(on bool) error {
	if err := m.db.SetSetting(context.Background(), "realtime_monitor", strconv.FormatBool(on)); err != nil {
		return err
	}
	if on {
		m.start()
	} else {
		m.stop()
	}
	return nil
}

// Run 阻塞到 ctx 取消；启动时按当前开关决定是否开始监控。
func (m *Monitor) Run(ctx context.Context) {
	m.mu.Lock()
	m.baseCtx = ctx
	m.mu.Unlock()

	if m.Enabled() {
		m.start()
	} else {
		m.markInitialDone()
		m.log.Info("realtime monitor disabled")
	}
	<-ctx.Done()
	m.stop()
}

func (m *Monitor) start() {
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return
	}
	base := m.baseCtx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	done := make(chan struct{})
	m.cancel = cancel
	m.done = done
	w := NewWatcher(m.db, m.scanner, m.log, 0, m.onIngest)
	w.onInitialDone = m.markInitialDone
	m.watcher = w
	m.mu.Unlock()

	m.log.Info("realtime monitor enabled")
	go func() {
		defer close(done)
		defer m.markInitialDone()
		w.Run(ctx)
	}()
}

// Reload 按最新的按库监控开关重建监听；监控没在跑时什么都不做。
func (m *Monitor) Reload() {
	m.mu.Lock()
	running := m.cancel != nil
	m.mu.Unlock()
	if !running {
		return
	}
	m.stop()
	m.start()
}

func (m *Monitor) stop() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel, m.done, m.watcher = nil, nil, nil
	m.mu.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	<-done
	m.log.Info("realtime monitor disabled")
}
