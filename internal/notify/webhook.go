package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// WebhookEvents 是出站 Webhook 支持的事件。
// 播放事件和 Telegram 共用；ingest / scan_done 只有 Webhook 会推。
var WebhookEvents = []string{
	"start", "pause", "resume", "stop", "stall", "health",
	"ingest", "scan_done",
}

// WebhookConfig 是 Webhook 推送的运行时配置。
type WebhookConfig struct {
	URL     string
	Secret  string
	Enabled bool
	// Events 为 nil 表示全部事件。
	Events map[string]bool
}

// Webhook 把事件异步 POST 到用户配置的地址，失败重试 3 次。
// 队列满时丢弃并记日志，绝不阻塞播放请求。
type Webhook struct {
	mu     sync.RWMutex
	cfg    WebhookConfig
	client *http.Client
	log    *slog.Logger
	ch     chan webhookJob
}

type webhookJob struct {
	event   string
	payload any
}

// NewWebhook 创建发送器并启动常驻 worker。
func NewWebhook(cfg WebhookConfig, log *slog.Logger) *Webhook {
	w := &Webhook{
		cfg:    cfg,
		client: &http.Client{Timeout: 8 * time.Second},
		log:    log,
		ch:     make(chan webhookJob, 256),
	}
	go w.worker()
	return w
}

func (w *Webhook) SetConfig(cfg WebhookConfig) {
	w.mu.Lock()
	w.cfg = cfg
	w.mu.Unlock()
}

// Configured 表示开关打开且填了 URL。
func (w *Webhook) Configured() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.cfg.Enabled && strings.TrimSpace(w.cfg.URL) != ""
}

// EventEnabled 判断某事件是否订阅。
func (w *Webhook) EventEnabled(event string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if !w.cfg.Enabled || strings.TrimSpace(w.cfg.URL) == "" {
		return false
	}
	if w.cfg.Events == nil {
		return true
	}
	return w.cfg.Events[event]
}

// Notify 把事件放进异步队列。
func (w *Webhook) Notify(event string, payload any) {
	if !w.EventEnabled(event) {
		return
	}
	select {
	case w.ch <- webhookJob{event: event, payload: payload}:
	default:
		w.log.Warn("webhook queue full, event dropped", "event", event)
	}
}

// SendNow 同步发送，供面板测试按钮使用。
func (w *Webhook) SendNow(ctx context.Context, event string, payload any) error {
	w.mu.RLock()
	cfg := w.cfg
	w.mu.RUnlock()
	if strings.TrimSpace(cfg.URL) == "" {
		return fmt.Errorf("webhook url is empty")
	}
	return w.send(ctx, cfg, event, payload)
}

func (w *Webhook) worker() {
	for job := range w.ch {
		w.mu.RLock()
		cfg := w.cfg
		w.mu.RUnlock()
		if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
			continue
		}
		var err error
		for attempt, delay := 0, time.Second; attempt < 3; attempt, delay = attempt+1, delay*3 {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = w.send(ctx, cfg, job.event, job.payload)
			cancel()
			if err == nil {
				break
			}
			w.log.Warn("webhook send failed", "event", job.event, "attempt", attempt+1, "err", err)
			if attempt < 2 {
				time.Sleep(delay)
			}
		}
	}
}

func (w *Webhook) send(ctx context.Context, cfg WebhookConfig, event string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LiMe-Event", event)
	if secret := strings.TrimSpace(cfg.Secret); secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		req.Header.Set("X-LiMe-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// ParseWebhookEvents 解析 "start,ingest,scan_done"，空或 all 表示全开。
func ParseWebhookEvents(raw string) map[string]bool {
	raw = strings.TrimSpace(strings.ToLower(raw))
	out := make(map[string]bool, len(WebhookEvents))
	if raw == "" || raw == "all" {
		for _, e := range WebhookEvents {
			out[e] = true
		}
		return out
	}
	if raw == "none" {
		return out
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		for _, e := range WebhookEvents {
			if part == e {
				out[e] = true
				break
			}
		}
	}
	return out
}

// WebhookEventsString 把事件集合还原成逗号串，nil 视为全开。
func WebhookEventsString(events map[string]bool) string {
	if events == nil {
		return "all"
	}
	on := make([]string, 0, len(WebhookEvents))
	for _, e := range WebhookEvents {
		if events[e] {
			on = append(on, e)
		}
	}
	if len(on) == 0 {
		return "none"
	}
	return strings.Join(on, ",")
}
