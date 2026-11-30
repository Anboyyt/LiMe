package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"lime/internal/notify"
	"lime/internal/store"
)

const ingestWebhookTokenKey = "ingest_webhook_token"

// webhookConfig 合并面板里的出站 Webhook 设置。
func (h *Handler) webhookConfig() notify.WebhookConfig {
	c := notify.WebhookConfig{}
	if v, err := h.db.GetSetting("webhook_enabled"); err == nil && v != "" {
		c.Enabled = v == "true" || v == "1"
	}
	c.URL, _ = h.db.GetSetting("webhook_url")
	c.Secret, _ = h.db.GetSetting("webhook_secret")
	if v, err := h.db.GetSetting("webhook_events"); err == nil && v != "" {
		c.Events = notify.ParseWebhookEvents(v)
	}
	return c
}

// ingestWebhookToken 返回入站 webhook 的共享 token；没配置时为空。
func (h *Handler) ingestWebhookToken() string {
	v, _ := h.db.GetSetting(ingestWebhookTokenKey)
	return strings.TrimSpace(v)
}

// webhookIngest 是给 PanSave / mdc_ng 这类没有 Jellyfin 鉴权能力的外部
// 系统用的入站入口：token 走 URL 或 X-LiMe-Token 头，body 和 Emby 的
// /Library/Media/Updated 一致，也接受 {"paths":[...]}。
func (h *Handler) webhookIngest(w http.ResponseWriter, r *http.Request) {
	want := h.ingestWebhookToken()
	got := strings.TrimSpace(r.URL.Query().Get("token"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-LiMe-Token"))
	}
	if want == "" || got == "" ||
		subtle.ConstantTimeCompare([]byte(want), []byte(got)) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid webhook token")
		return
	}

	var body struct {
		Path    string   `json:"Path"`
		Paths   []string `json:"paths"`
		Updates []struct {
			Path string `json:"Path"`
		} `json:"Updates"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)

	paths := make([]string, 0, len(body.Updates)+len(body.Paths)+1)
	if body.Path != "" {
		paths = append(paths, body.Path)
	}
	paths = append(paths, body.Paths...)
	for _, u := range body.Updates {
		if u.Path != "" {
			paths = append(paths, u.Path)
		}
	}
	if len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "no paths")
		return
	}

	go h.ingestNotifiedPaths(paths, "webhook")
	w.WriteHeader(http.StatusAccepted)
}

// webhookRotate 生成新的入站 token，旧 token 立即失效。
func (h *Handler) webhookRotate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	token := hex.EncodeToString(buf)
	if err := h.db.SetSetting(ingestWebhookTokenKey, token); err != nil {
		writeError(w, http.StatusInternalServerError, "save setting failed")
		return
	}
	h.log.Info("ingest webhook token rotated")
	writeJSON(w, http.StatusOK, map[string]any{"Token": token})
}

// webhookTest 同步发送一条测试事件。
func (h *Handler) webhookTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if h.webhook == nil {
		writeError(w, http.StatusNotImplemented, "webhook not enabled")
		return
	}
	payload := map[string]any{
		"event":     "test",
		"timestamp": time.Now().Format(time.RFC3339),
		"message":   "LiMe webhook test",
		"server":    "LiMe",
	}
	if err := h.webhook.SendNow(r.Context(), "test", payload); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ingestNotifiedPaths 把外部通知里的路径映射到本地库并增量刷新。
// 和 /Library/Media/Updated 共用同一套逻辑，source 只用于日志。
func (h *Handler) ingestNotifiedPaths(paths []string, source string) {
	libs, err := h.db.ListLibraries()
	if err != nil {
		h.log.Error(source+": list libraries", "err", err)
		return
	}
	// 入库即刮削：解析完顺手补一次元数据。
	defer h.scrapeAfterIngest(source)

	localPaths := localizeNotificationPaths(libs, paths)
	if len(localPaths) > 0 {
		count, ids, err := h.scanner.RefreshFilesWithIDs(localPaths)
		if err != nil {
			h.log.Error(source+": refresh files", "err", err)
			return
		}
		h.log.Info(source+": files refreshed",
			"notified", len(paths), "matched", len(localPaths), "changed", count)
		h.scrapeItems(ids)
		return
	}

	matched := map[string]*store.Library{}
	for _, p := range paths {
		for _, lib := range matchLibraries(libs, p) {
			matched[lib.ID] = lib
		}
	}
	if len(matched) == 0 {
		count, err := h.scanner.ScanAllFast()
		if err != nil {
			h.log.Error(source+": full fast scan", "err", err)
			return
		}
		h.log.Info(source+": full fast scan done", "paths", len(paths), "changed", count)
		h.notifyScanDone("", count)
		return
	}
	for _, lib := range matched {
		count, err := h.scanner.ScanLibraryFast(lib.ID)
		if err != nil {
			h.log.Error(source+": fast scan", "library", lib.Name, "err", err)
			continue
		}
		h.log.Info(source+": fast scan done", "library", lib.Name, "changed", count)
		h.notifyScanDone(lib.Name, count)
	}
}

// notifyScanDone 推送 scan_done 事件；没配 webhook 时是空操作。
func (h *Handler) notifyScanDone(library string, count int) {
	if h.webhook == nil || !h.webhook.EventEnabled("scan_done") {
		return
	}
	h.webhook.Notify("scan_done", map[string]any{
		"event":     "scan_done",
		"timestamp": time.Now().Format(time.RFC3339),
		"library":   library,
		"changed":   count,
	})
}

// ingestWebhookPayload 把一条入库通知组转成 Webhook payload。
func (h *Handler) ingestWebhookPayload(g *ingestGroup) map[string]any {
	it := g.metaItem()
	item := map[string]any{}
	if it != nil {
		item = map[string]any{
			"id":        it.ID,
			"name":      it.Name,
			"type":      it.Type,
			"year":      it.ProductionYear,
			"series_id": it.SeriesID,
		}
	}
	episodes := make([]int, 0, len(g.episodes))
	for n := range g.episodes {
		episodes = append(episodes, n)
	}
	sort.Ints(episodes)
	libName := ""
	if g.library != nil {
		libName = g.library.Name
	}
	return map[string]any{
		"event":      "ingest",
		"timestamp":  time.Now().Format(time.RFC3339),
		"library":    libName,
		"item":       item,
		"is_episode": g.isEpisode(),
		"season":     g.season,
		"episodes":   episodes,
		"sources":    len(g.sources),
	}
}

// notifyWebhookPlayback 推送播放事件，和 Telegram 互相独立。
func (h *Handler) notifyWebhookPlayback(event string, user *store.User, a authInfo, it *store.Item, position int64) {
	if h.webhook == nil || !h.webhook.EventEnabled(event) || it == nil {
		return
	}
	payload := map[string]any{
		"event":     event,
		"timestamp": time.Now().Format(time.RFC3339),
		"user": map[string]any{
			"id":   user.ID,
			"name": user.Name,
		},
		"device": map[string]any{
			"id":     a.DeviceID,
			"name":   a.Device,
			"client": a.Client,
		},
		"item": map[string]any{
			"id":         it.ID,
			"name":       it.Name,
			"type":       it.Type,
			"year":       it.ProductionYear,
			"series_id":  it.SeriesID,
			"library_id": it.LibraryID,
		},
		"progress": map[string]any{
			"position_ticks": position,
			"duration_ticks": it.RunTimeTicks,
		},
	}
	h.webhook.Notify(event, payload)
}
