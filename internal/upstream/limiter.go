// Package upstream 提供访问 115/PanSave 的全局并发限制。
//
// 直链预热、探测、片头片尾指纹和播放解析都可能同时请求 PanSave，
// 各模块自己的并发数相加很容易超过 115 的 8 并发上限。这里用一个
// 共享信号量做硬上限；播放中的解析走 Critical，后台任务让出预留槽位。
package upstream

import (
	"context"
	"sync"
)

// Priority 是请求优先级。Critical 给播放起播用，后台批量任务用 Background。
type Priority int

const (
	Background Priority = iota
	Critical
)

// Stats 是限流器快照，面板用来显示当前占用和排队。
type Stats struct {
	Active          int `json:"Active"`
	Waiting         int `json:"Waiting"`
	Total           int `json:"Total"`
	Reserve         int `json:"Reserve"`
	BackgroundLimit int `json:"BackgroundLimit"`
}

// Limiter 是带播放预留的共享信号量。nil Limiter 表示不限流，测试里可以
// 直接不注入。
type Limiter struct {
	mu      sync.Mutex
	total   int
	reserve int
	active  int
	waiting int
	playing func() bool
	// wake 在每次释放/调整后关闭并替换，广播给所有等待者重新判断。
	wake chan struct{}
}

// New 创建限流器。playing 用来判断当前是否有人在播放；传 nil 视为空闲。
func New(total, reserve int, playing func() bool) *Limiter {
	l := &Limiter{playing: playing, wake: make(chan struct{})}
	l.SetLimits(total, reserve)
	return l
}

// SetLimits 更新总并发和播放预留，立即生效并唤醒等待者。
func (l *Limiter) SetLimits(total, reserve int) {
	if l == nil {
		return
	}
	if total < 1 {
		total = 1
	}
	if total > 8 {
		total = 8
	}
	if reserve < 0 {
		reserve = 0
	}
	// 至少给后台留一个槽位，避免播放预留把后台完全锁死。
	if reserve >= total {
		reserve = total - 1
	}
	l.mu.Lock()
	l.total = total
	l.reserve = reserve
	l.broadcastLocked()
	l.mu.Unlock()
}

// Acquire 尝试获取一个槽位；ctx 取消时返回 false。
func (l *Limiter) Acquire(ctx context.Context, priority Priority) bool {
	if l == nil {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	for !l.canAdmitLocked(priority) {
		if ctx.Err() != nil {
			l.mu.Unlock()
			return false
		}
		l.waiting++
		wake := l.wake
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			l.mu.Lock()
			l.waiting--
			l.mu.Unlock()
			return false
		case <-wake:
		}
		l.mu.Lock()
	}
	l.active++
	l.mu.Unlock()
	return true
}

// TryAcquire 不等待，拿不到立即返回 false。
func (l *Limiter) TryAcquire(priority Priority) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.canAdmitLocked(priority) {
		return false
	}
	l.active++
	return true
}

// Release 归还槽位并唤醒等待者。多归还不会把计数减成负数。
func (l *Limiter) Release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.active > 0 {
		l.active--
	}
	l.broadcastLocked()
	l.mu.Unlock()
}

// Stats 返回当前并发快照。
func (l *Limiter) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return Stats{
		Active:          l.active,
		Waiting:         l.waiting,
		Total:           l.total,
		Reserve:         l.reserve,
		BackgroundLimit: l.backgroundLimitLocked(),
	}
}

func (l *Limiter) canAdmitLocked(priority Priority) bool {
	if l.active >= l.total {
		return false
	}
	if priority == Critical {
		return true
	}
	return l.active < l.backgroundLimitLocked()
}

// backgroundLimitLocked 始终给 Critical 留出 reserve 个槽位。
// 不只在 playing() 为真时预留：后台探测/直链预热在用户点播放前就可能占满
// 总并发，等 activity 标记生效时在途请求不会立刻释放，起播解析只能等槽位超时。
func (l *Limiter) backgroundLimitLocked() int {
	limit := l.total - l.reserve
	if limit < 1 {
		limit = 1
	}
	return limit
}

func (l *Limiter) broadcastLocked() {
	close(l.wake)
	l.wake = make(chan struct{})
}
