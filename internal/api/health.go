package api

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"runtime"
	"sync"
	"time"

	"lime/internal/library"
	"lime/internal/version"
)

type healthMetrics struct {
	DiskFreeBytes  uint64
	DiskTotalBytes uint64
	DBLatencyMs    int64
	Goroutines     int
}

func (h *Handler) healthMetrics() healthMetrics {
	m := healthMetrics{Goroutines: runtime.NumGoroutine()}
	if free, total, err := diskUsage(h.cfg.DataDir); err == nil {
		m.DiskFreeBytes, m.DiskTotalBytes = free, total
	}
	start := time.Now()
	var one int
	if err := h.db.QueryRow(`SELECT 1`).Scan(&one); err == nil {
		m.DBLatencyMs = time.Since(start).Milliseconds()
	}
	return m
}

// memCache 缓存 5 秒内的内存快照。ReadMemStats 会短暂 STW，
// healthcheck 每 30 秒一次没必要每次都读。
var memCache struct {
	sync.Mutex
	at         time.Time
	alloc, sys uint64
}

func cachedMem() (alloc, sys uint64) {
	memCache.Lock()
	defer memCache.Unlock()
	if time.Since(memCache.at) < 5*time.Second {
		return memCache.alloc, memCache.sys
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	memCache.alloc, memCache.sys, memCache.at = m.Alloc, m.Sys, time.Now()
	return memCache.alloc, memCache.sys
}

// deepHealthDBTimeout 是 /health/deep 等待数据库应答的上限。
const deepHealthDBTimeout = 2 * time.Second

// dbPingCall 是一次共享的 SELECT 1 探测；done 在查询真正返回后关闭。
// ok/latency 只在关闭 done 之前写，等待方从 done 读到结果。
type dbPingCall struct {
	done    chan struct{}
	ok      bool
	latency time.Duration
}

// dbPing 探测数据库能否在超时内应答。同一时刻只跑一个 SELECT 1：并发
// 健康检查（容器 healthcheck、面板轮询、监控）等同一个结果，避免之前
// 「第二个并发请求直接判超时」误报 503。探测卡在 SQLite 里时新请求
// 等满 ctx 后返回 timedOut，且不会再新建查询堆积 goroutine。
//
// ctx 只约束调用方自己的等待时长；真正的查询用独立超时，不跟随某个
// 调用方的连接断开而取消（否则第一个客户端断开会让所有等待方判失败）。
func (h *Handler) dbPing(ctx context.Context, timeout time.Duration) (ok bool, latency time.Duration, timedOut bool) {
	if _, has := ctx.Deadline(); !has && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	h.dbPingMu.Lock()
	call := h.dbPingCall
	if call == nil {
		call = &dbPingCall{done: make(chan struct{})}
		h.dbPingCall = call
		go h.runDBPing(timeout, call)
	}
	h.dbPingMu.Unlock()

	select {
	case <-call.done:
		return call.ok, call.latency, false
	case <-ctx.Done():
		return false, 0, true
	}
}

func (h *Handler) runDBPing(timeout time.Duration, call *dbPingCall) {
	pctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	var one int
	err := h.db.QueryRowContext(pctx, `SELECT 1`).Scan(&one)
	call.latency = time.Since(start)
	call.ok = err == nil

	h.dbPingMu.Lock()
	if h.dbPingCall == call {
		h.dbPingCall = nil
	}
	h.dbPingMu.Unlock()
	close(call.done)
}

// deepHealth 给容器 healthcheck 和排查用：确认数据库能应答，同时带一份
// 运行时快照。整体 2 秒上限，数据库卡死时直接判 degraded，不会把容器挂着。
func (h *Handler) deepHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), deepHealthDBTimeout)
	defer cancel()

	dbOK, latency, timedOut := h.dbPing(ctx, deepHealthDBTimeout)
	alloc, sys := cachedMem()
	status := "ok"
	code := http.StatusOK
	if !dbOK || latency > deepHealthDBTimeout {
		status = "degraded"
		code = http.StatusServiceUnavailable
	}
	dbInfo := map[string]any{"ok": dbOK, "latency_ms": latency.Milliseconds()}
	if timedOut {
		dbInfo["timeout"] = true
	}
	payload := map[string]any{
		"status":         status,
		"name":           "LiMe",
		"version":        version.Version,
		"uptime_seconds": int(time.Since(h.startedAt).Seconds()),
		"db":             dbInfo,
		"goroutines":     runtime.NumGoroutine(),
		"memory":         map[string]any{"alloc_mb": alloc >> 20, "sys_mb": sys >> 20},
	}
	// 实时监控降级信息：部分目录加不上 inotify watch 时，面板/告警能看见。
	if p, ok := h.realtime.(interface{ WatchStatus() library.WatchStatus }); ok {
		ws := p.WatchStatus()
		if ws.Dirs > 0 || ws.Missed > 0 {
			payload["watch"] = map[string]any{
				"dirs":             ws.Dirs,
				"missed":           ws.Missed,
				"limit":            ws.Limit,
				"overflow_count":   ws.OverflowCount,
				"last_overflow_at": ws.LastOverflowAt,
			}
		}
	}
	writeJSON(w, code, payload)
}

// runHealthMonitor 每 5 分钟检查磁盘和数据库延迟，异常时推 Telegram。
// 磁盘阈值：剩余 <10% 或 <5GB；数据库：单次 SELECT 1 超过 1 秒。
func (h *Handler) runHealthMonitor() {
	time.Sleep(time.Minute) // 避开启动迁移/索引重建
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		m := h.healthMetrics()
		if m.DiskTotalBytes > 0 {
			pct := float64(m.DiskFreeBytes) * 100 / float64(m.DiskTotalBytes)
			if pct < 10 || m.DiskFreeBytes < 5<<30 {
				h.healthAlert("disk", fmt.Sprintf(
					"💾 数据盘剩余 %.1f%%（%s / %s）",
					pct, humanBytes(m.DiskFreeBytes), humanBytes(m.DiskTotalBytes)))
			}
		}
		if m.DBLatencyMs > 1000 {
			h.healthAlert("db", fmt.Sprintf("🗄 数据库响应 %dms", m.DBLatencyMs))
		}
		<-ticker.C
	}
}

func (h *Handler) healthAlert(kind, detail string) {
	tgOn := h.notifier != nil && h.notifier.EventEnabled("health")
	hookOn := h.webhook != nil && h.webhook.EventEnabled("health")
	if !tgOn && !hookOn {
		return
	}
	h.healthMu.Lock()
	if h.healthAlertAt == nil {
		h.healthAlertAt = make(map[string]time.Time, 4)
	}
	last := h.healthAlertAt[kind]
	if time.Since(last) < 30*time.Minute {
		h.healthMu.Unlock()
		return
	}
	h.healthAlertAt[kind] = time.Now()
	h.healthMu.Unlock()

	h.log.Warn("health alert", "kind", kind, "detail", detail)
	if hookOn {
		p := h.webhookBase("health", "System Health Alert")
		p["Kind"] = kind
		p["Detail"] = detail
		h.webhook.Notify("health", p)
	}
	if !tgOn {
		return
	}
	msg := "<b>⚠️ LiMe 健康告警</b>\n" + html.EscapeString(detail) +
		"\n🕐 " + time.Now().Format("01-02 15:04")
	h.notifier.Notify("health", msg)
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
