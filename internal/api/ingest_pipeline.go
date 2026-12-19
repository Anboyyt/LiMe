package api

import (
	"sort"
	"sync"
	"time"
)

// idBatchQueue 合并短时间内的入库条目 ID，由一个 worker 顺序处理。
// 实时监控、Webhook 和 Media/Updated 都可能连续投递同一批条目：
// 合并去重后只跑一次刮削/探测，避免每批各起 goroutine 并发刮同一季。
type idBatchQueue struct {
	mu      sync.Mutex
	pending map[string]struct{}
	running bool
	delay   time.Duration
	process func([]string)
}

func newIDBatchQueue(delay time.Duration, process func([]string)) *idBatchQueue {
	return &idBatchQueue{
		pending: make(map[string]struct{}, 32),
		delay:   delay,
		process: process,
	}
}

// Enqueue 把条目 ID 放进待处理集合，并在空闲时启动唯一的 worker。
func (q *idBatchQueue) Enqueue(ids []string) {
	if q == nil || q.process == nil {
		return
	}
	q.mu.Lock()
	added := false
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := q.pending[id]; !ok {
			q.pending[id] = struct{}{}
			added = true
		}
	}
	if !added && !q.running {
		q.mu.Unlock()
		return
	}
	start := false
	if !q.running && len(q.pending) > 0 {
		q.running = true
		start = true
	}
	q.mu.Unlock()
	if start {
		go q.run()
	}
}

func (q *idBatchQueue) run() {
	for {
		if q.delay > 0 {
			time.Sleep(q.delay)
		}
		q.mu.Lock()
		if len(q.pending) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		batch := make([]string, 0, len(q.pending))
		for id := range q.pending {
			batch = append(batch, id)
		}
		q.pending = make(map[string]struct{}, 32)
		q.mu.Unlock()

		sort.Strings(batch)
		q.process(batch)
	}
}

// EnqueueIngestedItems 是实时监控/入库通知的统一入口：精准刮削和即时探测
// 各自进入合并队列，不再为每个批次直接起 goroutine。
func (h *Handler) EnqueueIngestedItems(ids []string) {
	if h == nil {
		return
	}
	if h.ingestScrapeQ != nil {
		h.ingestScrapeQ.Enqueue(ids)
	}
	if h.ingestProbeQ != nil {
		h.ingestProbeQ.Enqueue(ids)
	}
}
