// Package nightly 提供后台任务共享门控。
//
// 扫描、备份、刮削、图片回填、封面和启动维护属于「独占」任务：同一时间只能
// 跑一个，且会阻塞后台探测/指纹分析这类可暂停任务。探测低优先级批次和音频
// 指纹分析属于「共享」任务：彼此可以并行，但独占任务到来后不再放行新任务，
// 等在跑的一小步结束后独占任务即可进入。
//
// 独占任务按 FIFO 顺序排队，锁释放时直接交给队首等待者，避免多个等待者
// 互相抢锁造成后面的任务饿死；等待者取消时从队列里摘除并把机会顺延给下一个。
// 共享任务用写者优先的唤醒广播实现：只要队列里还有独占等待者就不再放行。
package nightly

import (
	"context"
	"sync"
)

// waiter 是一个排队等待独占锁的任务。granted 由持锁者在交接触发时置位，
// 只有持锁者会关闭 ready。
type waiter struct {
	owner   string
	ready   chan struct{}
	granted bool
}

// Gate 是写者优先、独占等待 FIFO 的独占/共享门。
type Gate struct {
	mu        sync.Mutex
	exclusive string
	waiters   []*waiter
	shared    int
	wake      chan struct{}
}

// NewGate 创建一个空门。
func NewGate() *Gate {
	return &Gate{wake: make(chan struct{})}
}

func (g *Gate) broadcastLocked() {
	close(g.wake)
	g.wake = make(chan struct{})
}

// grantLocked 在门空闲时把独占权交给队首等待者；没有等待者时唤醒共享等待者。
// 调用方必须持有 g.mu。
func (g *Gate) grantLocked() {
	if g.exclusive == "" && g.shared == 0 {
		for len(g.waiters) > 0 {
			w := g.waiters[0]
			g.waiters = g.waiters[1:]
			if w.granted {
				continue
			}
			w.granted = true
			g.exclusive = w.owner
			close(w.ready)
			return
		}
	}
	g.broadcastLocked()
}

func (g *Gate) removeWaiterLocked(target *waiter) {
	for i, w := range g.waiters {
		if w == target {
			g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
			return
		}
	}
}

// AttemptLock 尝试立即获取独占权，不等待。成功时返回 true。
// 队列里有等待者时不插队，保持 FIFO。
func (g *Gate) AttemptLock(owner string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exclusive != "" || g.shared > 0 || len(g.waiters) > 0 {
		return false
	}
	g.exclusive = owner
	return true
}

// Lock 等待获取独占权；ctx 取消时返回 false。nil ctx 视为 Background。
// 多个任务同时等待时按调用先后顺序依次进入。
func (g *Gate) Lock(ctx context.Context, owner string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	if g.exclusive == "" && g.shared == 0 && len(g.waiters) == 0 {
		g.exclusive = owner
		g.mu.Unlock()
		return true
	}
	w := &waiter{owner: owner, ready: make(chan struct{})}
	g.waiters = append(g.waiters, w)
	g.mu.Unlock()

	select {
	case <-w.ready:
		return true
	case <-ctx.Done():
	}
	g.mu.Lock()
	if w.granted {
		// 取消和交接撞在一起：锁已经交到本任务手上，按 owner 释放并顺延给下一个。
		g.mu.Unlock()
		g.Unlock(owner)
		return false
	}
	g.removeWaiterLocked(w)
	g.grantLocked()
	g.mu.Unlock()
	return false
}

// Unlock 释放独占权。owner 不匹配时保持原状，避免释放别的任务持有的锁。
func (g *Gate) Unlock(owner string) {
	g.mu.Lock()
	if g.exclusive == owner {
		g.exclusive = ""
		g.grantLocked()
	}
	g.mu.Unlock()
}

// RLock 获取共享权：等待独占任务结束且没有排队的写者；ctx 取消返回 false。
func (g *Gate) RLock(ctx context.Context, owner string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	for {
		if g.exclusive == "" && len(g.waiters) == 0 {
			g.shared++
			g.mu.Unlock()
			return true
		}
		wake := g.wake
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		}
		g.mu.Lock()
	}
}

// TryRLock 尝试立即获取共享权，不等待；有独占任务或排队写者时返回 false。
func (g *Gate) TryRLock(owner string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exclusive != "" || len(g.waiters) > 0 {
		return false
	}
	g.shared++
	return true
}

// RUnlock 释放一次共享权。最后一个共享者退出时把机会交给排队中的独占任务。
func (g *Gate) RUnlock() {
	g.mu.Lock()
	if g.shared > 0 {
		g.shared--
		if g.shared == 0 {
			g.grantLocked()
		}
	}
	g.mu.Unlock()
}

// ExclusiveBusy 表示当前是否有独占任务在持有或排队等待门。
func (g *Gate) ExclusiveBusy() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exclusive != "" || len(g.waiters) > 0
}

// Owner 返回当前独占任务名；没有时返回空串。
func (g *Gate) Owner() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exclusive
}

// Queue 返回排队等待独占权的任务名，按排队先后顺序。
func (g *Gate) Queue() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.waiters) == 0 {
		return nil
	}
	out := make([]string, 0, len(g.waiters))
	for _, w := range g.waiters {
		out = append(out, w.owner)
	}
	return out
}

// Stats 返回 (独占任务名, 等待独占的任务数, 共享任务数)。
func (g *Gate) Stats() (string, int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exclusive, len(g.waiters), g.shared
}

var defaultGate = NewGate()

// Lock 等待全局门的独占权。
func Lock(ctx context.Context, owner string) bool { return defaultGate.Lock(ctx, owner) }

// TryLock 尝试立即获取全局门独占权。
func TryLock(owner string) bool { return defaultGate.AttemptLock(owner) }

// Unlock 释放全局门独占权。
func Unlock(owner string) { defaultGate.Unlock(owner) }

// RLock 获取全局门共享权。
func RLock(ctx context.Context, owner string) bool { return defaultGate.RLock(ctx, owner) }

// TryRLock 尝试立即获取全局门共享权。
func TryRLock(owner string) bool { return defaultGate.TryRLock(owner) }

// RUnlock 释放全局门共享权。
func RUnlock() { defaultGate.RUnlock() }

// ExclusiveBusy 表示全局门是否有独占任务在持有或等待。
func ExclusiveBusy() bool { return defaultGate.ExclusiveBusy() }

// Owner 返回全局门当前独占任务名。
func Owner() string { return defaultGate.Owner() }

// Queue 返回全局门排队等待独占权的任务名（按先后顺序）。
func Queue() []string { return defaultGate.Queue() }

// Stats 返回全局门状态。
func Stats() (string, int, int) { return defaultGate.Stats() }
