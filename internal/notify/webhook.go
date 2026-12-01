package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"lime/internal/version"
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

// SendResult 是一次投递的原始结果。测试按钮需要把接收方的
// 状态码和响应体带回来，否则 403/参数错误只能看到一句“发送失败”。
type SendResult struct {
	Status int
	Body   string
}

// DeliveryError 区分“可以重试”和“重试也没用”的失败。
// 4xx（408/425/429 除外）通常是地址、密钥或 payload 写错，
// 继续重试只会堵住后面的队列。
type DeliveryError struct {
	Status    int
	Body      string
	Retryable bool
	Err       error
}

func (e *DeliveryError) Error() string {
	if e == nil {
		return ""
	}
	if e.Status > 0 {
		if e.Body != "" {
			return fmt.Sprintf("webhook returned HTTP %d: %s", e.Status, e.Body)
		}
		return fmt.Sprintf("webhook returned HTTP %d", e.Status)
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "webhook delivery failed"
}

func (e *DeliveryError) Unwrap() error { return e.Err }

// Webhook 把事件异步 POST 到用户配置的地址，失败重试 3 次。
// 队列满时丢弃并记日志，绝不阻塞播放请求；入库事件使用 NotifySync
// 等待投递结果，避免“没发出去却把入库记录标记为已通知”。
type Webhook struct {
	mu     sync.RWMutex
	cfg    WebhookConfig
	client *http.Client
	log    *slog.Logger
	ch     chan webhookJob

	// 最近一次投递结果，面板直接展示，排障不用翻日志。
	statMu   sync.Mutex
	statAt   time.Time
	statOK   bool
	statCode int
	statMsg  string
}

// DeliveryStat 是最近一次投递的快照。
type DeliveryStat struct {
	At      time.Time
	OK      bool
	Status  int
	Message string
}

func (w *Webhook) recordStat(ok bool, status int, msg string) {
	if r := []rune(msg); len(r) > 400 {
		msg = string(r[:400])
	}
	w.statMu.Lock()
	w.statAt, w.statOK, w.statCode, w.statMsg = time.Now(), ok, status, msg
	w.statMu.Unlock()
}

// LastDelivery 返回最近一次投递结果；从未投递时 At 为零值。
func (w *Webhook) LastDelivery() DeliveryStat {
	w.statMu.Lock()
	defer w.statMu.Unlock()
	return DeliveryStat{At: w.statAt, OK: w.statOK, Status: w.statCode, Message: w.statMsg}
}

type webhookJob struct {
	event   string
	payload any
	done    chan error
}

const (
	webhookQueueSize = 1024
	webhookWorkers   = 4
	webhookAttempts  = 3
)

// NewWebhook 创建发送器并启动常驻 worker。
func NewWebhook(cfg WebhookConfig, log *slog.Logger) *Webhook {
	w := &Webhook{
		cfg: cfg,
		client: &http.Client{
			Timeout: 8 * time.Second,
			// Webhook 不应跳转。Go 默认会把 301/302 改成 GET 并丢掉
			// body，跨域跳转还可能把 payload 发到别的地址。
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		log: log,
		ch:  make(chan webhookJob, webhookQueueSize),
	}
	for i := 0; i < webhookWorkers; i++ {
		go w.worker()
	}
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

// Notify 把事件放进异步队列。返回 false 表示队列满或事件未订阅，
// 调用方需要据此决定是否把源记录标记为已通知。
func (w *Webhook) Notify(event string, payload any) bool {
	if !w.EventEnabled(event) {
		return false
	}
	select {
	case w.ch <- webhookJob{event: event, payload: payload}:
		return true
	default:
		w.log.Warn("webhook queue full, event dropped", "event", event)
		return false
	}
}

// NotifySync 入队并等待发送结果。入库通知用它来保证“发送成功才标记已通知”；
// 同一批里如果接收方不可用，调用方应停止后续条目，下一轮再重试。
func (w *Webhook) NotifySync(ctx context.Context, event string, payload any) error {
	if !w.EventEnabled(event) {
		return errors.New("webhook event disabled")
	}
	done := make(chan error, 1)
	select {
	case w.ch <- webhookJob{event: event, payload: payload, done: done}:
	case <-ctx.Done():
		return ctx.Err()
	default:
		return errors.New("webhook queue full")
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SendNow 同步发送，供面板测试按钮使用。
func (w *Webhook) SendNow(ctx context.Context, event string, payload any) error {
	_, err := w.SendNowResult(ctx, event, payload)
	return err
}

// SendNowResult 和 SendNow 一样同步发送，但保留接收方的状态码和响应体。
func (w *Webhook) SendNowResult(ctx context.Context, event string, payload any) (*SendResult, error) {
	w.mu.RLock()
	cfg := w.cfg
	w.mu.RUnlock()
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, fmt.Errorf("webhook url is empty")
	}
	result, err := w.sendWithRetry(ctx, cfg, event, payload)
	w.recordResult(result, err)
	return result, err
}

func (w *Webhook) recordResult(result *SendResult, err error) {
	if result == nil {
		if err != nil {
			w.recordStat(false, 0, err.Error())
		}
		return
	}
	if err != nil {
		w.recordStat(false, result.Status, err.Error())
		return
	}
	w.recordStat(true, result.Status, result.Body)
}

func (w *Webhook) worker() {
	for job := range w.ch {
		w.mu.RLock()
		cfg := w.cfg
		w.mu.RUnlock()
		var err error
		if cfg.Enabled && strings.TrimSpace(cfg.URL) != "" {
			// 单次最多 8 秒 × 3 次 + 3 秒退避 = 27 秒，留 3 秒余量。
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			var result *SendResult
			result, err = w.sendWithRetry(ctx, cfg, job.event, job.payload)
			cancel()
			w.recordResult(result, err)
			if err != nil {
				w.log.Warn("webhook send failed", "event", job.event, "err", err)
			}
		} else {
			err = errors.New("webhook disabled")
		}
		if job.done != nil {
			// done 带缓冲，调用方超时离开也不会阻塞 worker。
			select {
			case job.done <- err:
			default:
			}
		}
	}
}

func (w *Webhook) sendWithRetry(ctx context.Context, cfg WebhookConfig, event string, payload any) (*SendResult, error) {
	var lastResult *SendResult
	var lastErr error
	// 同一次投递的所有重试共用一个 ID，接收方可以据此去重。
	// 注意：调用方超时后下一轮重新入队会生成新 ID。
	deliveryID := newDeliveryID()
	for attempt := 0; attempt < webhookAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return lastResult, err
		}
		result, err := w.sendOnce(ctx, cfg, event, payload, deliveryID)
		if result != nil {
			lastResult = result
		}
		if err == nil {
			return result, nil
		}
		lastErr = err
		var de *DeliveryError
		if errors.As(err, &de) && !de.Retryable {
			return lastResult, err
		}
		if attempt < webhookAttempts-1 {
			delay := time.Duration(1<<uint(attempt)) * time.Second // 1s, 2s
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return lastResult, ctx.Err()
			}
		}
	}
	return lastResult, lastErr
}

func (w *Webhook) sendOnce(ctx context.Context, cfg WebhookConfig, event string, payload any, deliveryID string) (*SendResult, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, &DeliveryError{Err: err, Retryable: false}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, &DeliveryError{Err: err, Retryable: false}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "LiMe/"+version.Version)
	req.Header.Set("X-LiMe-Event", event)
	if deliveryID != "" {
		req.Header.Set("X-LiMe-Delivery", deliveryID)
	}
	if secret := strings.TrimSpace(cfg.Secret); secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		req.Header.Set("X-LiMe-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))

		// V2 把时间戳和随机 nonce 一起签名：接收方可以拒绝过期请求，
		// 并用 nonce 在时间窗内做重放去重。旧签名保留，避免已有接收方失效。
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := newDeliveryID()
		req.Header.Set("X-LiMe-Timestamp", ts)
		if nonce != "" {
			req.Header.Set("X-LiMe-Nonce", nonce)
		}
		macV2 := hmac.New(sha256.New, []byte(secret))
		macV2.Write([]byte(ts + "." + nonce + "."))
		macV2.Write(body)
		req.Header.Set("X-LiMe-Signature-V2", "sha256="+hex.EncodeToString(macV2.Sum(nil)))
	}
	resp, err := w.client.Do(req)
	if err != nil {
		// url.Error 的字符串里带完整 URL；接收方地址可能在 query 里放
		// token/key（例如 NGi 的 actor-webhook），不能原样写进日志。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, &DeliveryError{Err: err, Retryable: true}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	result := &SendResult{Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return result, nil
	}
	retryable := resp.StatusCode >= 500 ||
		resp.StatusCode == http.StatusRequestTimeout ||
		resp.StatusCode == http.StatusTooEarly ||
		resp.StatusCode == http.StatusTooManyRequests
	return result, &DeliveryError{
		Status:    resp.StatusCode,
		Body:      result.Body,
		Retryable: retryable,
	}
}

func newDeliveryID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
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
