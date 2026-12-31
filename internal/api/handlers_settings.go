package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"lime/internal/probe"
	"lime/internal/upstream"
)

const segmentPendingCacheTTL = 5 * time.Minute

// maskedSecret 是面板为已配置的密钥回显的占位值。
// 用户原样保存时不能把它当成新密钥写库，否则真 token 会被星号覆盖。
const maskedSecret = "********"

// nextUpIncludeResumable 默认关闭：没看完的本集只留在「继续观看」，
// 「接下来观看」只显示上一集已看完、下一集还没开始的剧，避免两条栏目重复。
func (h *Handler) nextUpIncludeResumable() bool {
	v, err := h.db.GetSetting(context.Background(), "nextup_include_resumable")
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "on", "yes":
		return true
	default:
		return false
	}
}

// nextUpLookbackDays 默认 365 天；0 表示不限。
func (h *Handler) nextUpLookbackDays() int {
	v, err := h.db.GetSetting(context.Background(), "nextup_lookback_days")
	if err != nil {
		return 365
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return 365
	}
	if n > 3650 {
		n = 3650
	}
	return n
}

// segmentPendingCached 返回缓存的待分析数量；过期时后台刷新，不阻塞设置页。
func (h *Handler) segmentPendingCached() int {
	h.segmentPendingMu.Lock()
	v := h.segmentPending
	stale := h.segmentPendingAt.IsZero() || time.Since(h.segmentPendingAt) >= segmentPendingCacheTTL
	start := stale && !h.segmentPendingInflight
	if start {
		h.segmentPendingInflight = true
	}
	h.segmentPendingMu.Unlock()

	if start {
		go h.refreshSegmentPending()
	}
	return v
}

func (h *Handler) refreshSegmentPending() {
	n, err := h.db.SegmentPendingCount(context.Background())
	h.segmentPendingMu.Lock()
	h.segmentPendingInflight = false
	if err == nil {
		h.segmentPending = n
		h.segmentPendingAt = time.Now()
	}
	h.segmentPendingMu.Unlock()
}

func maskKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "****" + key[len(key)-4:]
}

// normalizeDailyTime 校验并统一成 HH:MM；空字符串表示关闭。
func normalizeDailyTime(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return "", false
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return "", false
	}
	return fmt.Sprintf("%02d:%02d", h, m), true
}

// tmdbKeys 返回当前生效的 key 列表：数据库优先，其次环境变量。
func (h *Handler) tmdbKeys() []string {
	if v, err := h.db.GetSetting(context.Background(), "tmdb_api_keys"); err == nil && v != "" {
		keys := make([]string, 0, 4)
		for _, k := range strings.Split(v, "\n") {
			if k = strings.TrimSpace(k); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			return keys
		}
	}
	if v, err := h.db.GetSetting(context.Background(), "tmdb_api_key"); err == nil && v != "" {
		return []string{v}
	}
	return h.cfg.TMDBAPIKeys
}

// warmupConfig 合并环境变量与面板设置（面板优先）。
func (h *Handler) warmupConfig() probe.WarmupConfig {
	c := probe.WarmupConfig{
		Enabled:      h.cfg.ProbeWarmup,
		Scope:        h.cfg.ProbeScope,
		Batch:        h.cfg.ProbeWarmupLimit,
		MaxRun:       h.cfg.ProbeMaxRun,
		StartMin:     -1,
		EndMin:       -1,
		Segments:     h.segmentExtractEnabled(),
		SegmentScope: h.segmentScopeValue(),
	}
	window := h.cfg.ProbeWindow
	if v, err := h.db.GetSetting(context.Background(), "probe_warmup"); err == nil && v != "" {
		c.Enabled = v == "true" || v == "1"
	}
	if v, err := h.db.GetSetting(context.Background(), "probe_scope"); err == nil && v != "" {
		c.Scope = v
	}
	if v, err := h.db.GetSetting(context.Background(), "probe_window"); err == nil && v != "" {
		window = v
	}
	// 空值和格式错误回退默认夜间窗口；只有明确写 all 才允许全天。
	if !strings.EqualFold(window, "all") {
		if window == "" {
			window = probe.DefaultNightlyWindow
		}
		s, e, ok := probe.ParseWindow(window)
		if !ok {
			s, e, _ = probe.ParseWindow(probe.DefaultNightlyWindow)
		}
		c.StartMin, c.EndMin = s, e
	}
	if v, err := h.db.GetSetting(context.Background(), "probe_max_run"); err == nil && v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.MaxRun = d
		}
	}
	return c
}

func (h *Handler) directURLConcurrencyValue() int {
	n := h.cfg.DirectURLConcurrency
	if v, err := h.db.GetSetting(context.Background(), "direct_url_concurrency"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	if n < 1 {
		n = 1
	}
	if n > 6 {
		n = 6
	}
	return n
}

func (h *Handler) backgroundConcurrencyValue() int {
	n := h.cfg.BackgroundConcurrency
	if v, err := h.db.GetSetting(context.Background(), "background_concurrency"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	if n < 1 {
		n = 1
	}
	if n > 6 {
		n = 6
	}
	return n
}

func (h *Handler) playbackReserveValue() int {
	n := h.cfg.PlaybackReserve
	if v, err := h.db.GetSetting(context.Background(), "playback_reserve"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	if n < 0 {
		n = 0
	}
	if n > 8 {
		n = 8
	}
	return n
}

func (h *Handler) upstreamConcurrencyValue() int {
	n := h.cfg.UpstreamConcurrency
	if v, err := h.db.GetSetting(context.Background(), "upstream_concurrency"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	return n
}

func (h *Handler) upstreamStats() upstream.Stats {
	if h == nil || h.limiter == nil {
		return upstream.Stats{}
	}
	return h.limiter.Stats()
}

// segmentExtractEnabled 合并环境变量与面板设置（面板优先）。
func (h *Handler) segmentExtractEnabled() bool {
	if v, err := h.db.GetSetting(context.Background(), "segment_extract"); err == nil && v != "" {
		return v == "true" || v == "1"
	}
	return h.cfg.SegmentExtract
}

func (h *Handler) segmentScopeValue() string {
	if v, err := h.db.GetSetting(context.Background(), "segment_scope"); err == nil && v != "" {
		switch strings.ToLower(v) {
		case "active", "favorites", "watching", "recent", "all":
			return strings.ToLower(v)
		}
	}
	return h.cfg.SegmentScope
}

// segmentConcurrencyValue 返回指纹分析并发数（面板优先，1-8）。
func (h *Handler) segmentConcurrencyValue() int {
	n := h.cfg.SegmentConcurrency
	if v, err := h.db.GetSetting(context.Background(), "segment_concurrency"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	return n
}

// segmentPreferLowValue 返回是否优先用低码率片源做指纹。
func (h *Handler) segmentPreferLowValue() bool {
	if v, err := h.db.GetSetting(context.Background(), "segment_prefer_low_bitrate"); err == nil && v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return h.cfg.SegmentPreferLowBitrate
}

func (h *Handler) segmentAutoAfter() time.Duration {
	if v, err := h.db.GetSetting(context.Background(), "segment_auto_after"); err == nil && v != "" {
		if strings.EqualFold(v, "off") || v == "0" {
			return 0
		}
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			return d
		}
	}
	return h.cfg.SegmentAutoAfter
}

// segmentExternalEnabled 返回是否启用 TheIntroDB 外部片头片尾库。
func (h *Handler) segmentExternalEnabled() bool {
	if v, err := h.db.GetSetting(context.Background(), "segment_external_enabled"); err == nil && v != "" {
		return v == "true" || v == "1"
	}
	return h.cfg.SegmentExternalEnabled
}

func (h *Handler) segmentExternalKey() string {
	if v, err := h.db.GetSetting(context.Background(), "segment_external_key"); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(h.cfg.SegmentExternalAPIKey)
}

func (h *Handler) segmentExternalRefreshDays() int {
	n := h.cfg.SegmentExternalRefreshDays
	if v, err := h.db.GetSetting(context.Background(), "segment_external_refresh_days"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil {
			n = x
		}
	}
	if n < 0 {
		n = 0
	}
	if n > 365 {
		n = 365
	}
	return n
}

func shortDuration(d time.Duration) string {
	if d <= 0 {
		return "0"
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return d.String()
}

func (h *Handler) probeIngestMaxValue() int {
	if v, err := h.db.GetSetting(context.Background(), "probe_ingest_max"); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return h.cfg.ProbeIngestMax
}

func (h *Handler) probeRecentDaysValue() int {
	if v, err := h.db.GetSetting(context.Background(), "probe_recent_days"); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	if h.cfg.ProbeRecentDays > 0 {
		return h.cfg.ProbeRecentDays
	}
	return 30
}

func warmupWindowLabel(c probe.WarmupConfig) string {
	if c.StartMin < 0 || c.EndMin < 0 || c.StartMin == c.EndMin {
		return "all"
	}
	return fmt.Sprintf("%02d:%02d-%02d:%02d", c.StartMin/60, c.StartMin%60, c.EndMin/60, c.EndMin%60)
}
