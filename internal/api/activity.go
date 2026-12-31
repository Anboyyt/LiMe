package api

import (
	"context"
	"time"
)

// activityTouchInterval 是最近活动刷库的最小间隔。
// 客户端播放进度 10 秒上报一次，浏览列表也会连续发请求；每次都写库会
// 一直抢 SQLite 的唯一写连接，5 分钟的粒度对面板展示已经够用。
const activityTouchInterval = 5 * time.Minute

// markActivity 在鉴权通过后记录用户和设备的最近活动。
// 只在 requireUser 里调用，覆盖播放、进度上报、浏览等所有带 token 的请求。
func (h *Handler) markActivity(ctx context.Context, userID, deviceID, token string) {
	if h == nil || userID == "" {
		return
	}
	now := time.Now()
	if h.activityDue("user:"+userID, now) {
		if err := h.db.TouchActive(ctx, userID); err != nil {
			h.log.Warn("touch user activity", "user", userID, "err", err)
		}
	}
	// 以 token 为节流键：同一个 token 只对应一台设备，缺设备头时也能补上。
	if token == "" || !h.activityDue("token:"+token, now) {
		return
	}
	if deviceID == "" {
		deviceID = h.db.DeviceIDByToken(ctx, token)
	}
	if deviceID == "" {
		return
	}
	if err := h.db.TouchDeviceSeen(ctx, userID, deviceID); err != nil {
		h.log.Warn("touch device activity", "user", userID, "device", deviceID, "err", err)
	}
}

// activityDue 用内存节流，避免每个请求都写库。
// 进程重启后第一次请求会刷一次，之后按间隔放行。
func (h *Handler) activityDue(key string, now time.Time) bool {
	h.activityMu.Lock()
	defer h.activityMu.Unlock()
	if h.activitySeen == nil {
		h.activitySeen = make(map[string]time.Time, 8)
	}
	if last, ok := h.activitySeen[key]; ok && now.Sub(last) < activityTouchInterval {
		return false
	}
	// 设备被反复登录换 token 时键会增长，顺手清掉过期条目。
	if len(h.activitySeen) > 512 {
		for k, v := range h.activitySeen {
			if now.Sub(v) > activityTouchInterval {
				delete(h.activitySeen, k)
			}
		}
	}
	h.activitySeen[key] = now
	return true
}
