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
	"lime/internal/version"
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
	payload := h.webhookBase("test", "Test Notification")
	payload["Message"] = "LiMe webhook test"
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
	p := h.webhookBase("scan_done", "Library Scan Complete")
	p["Library"] = map[string]any{"Name": library}
	p["Changed"] = count
	h.webhook.Notify("scan_done", p)
}

// ingestWebhookPayload 把一条入库通知组转成 Emby 兼容的 Webhook payload。
// 顶层沿用 Emby 的 Event / Item / User / Server 结构，接收方按 Emby 格式
// 就能解析；额外字段（Episodes / Sources）放在顶层，忽略也不影响。
func (h *Handler) ingestWebhookPayload(g *ingestGroup) map[string]any {
	it := g.metaItem()
	episodes := make([]int, 0, len(g.episodes))
	for n := range g.episodes {
		episodes = append(episodes, n)
	}
	sort.Ints(episodes)
	libName := ""
	if g.library != nil {
		libName = g.library.Name
	}

	p := h.webhookBase("ingest", "New Media Added")
	p["Library"] = map[string]any{"Name": libName}
	p["IsEpisode"] = g.isEpisode()
	p["Season"] = g.season
	p["Episodes"] = episodes
	p["Sources"] = len(g.sources)
	if it != nil {
		p["Item"] = map[string]any{
			"Name":           it.Name,
			"Id":             it.ID,
			"Type":           it.Type,
			"ProductionYear": it.ProductionYear,
			"RunTimeTicks":   it.RunTimeTicks,
			"SeriesId":       it.SeriesID,
			"LibraryId":      it.LibraryID,
			"MediaType":      "Video",
		}
	}
	return p
}

// webhookBase 生成 Emby/Jellyfin 风格的基础字段。
func (h *Handler) webhookBase(event, title string) map[string]any {
	name := h.cfg.ServerName
	if name == "" {
		name = "LiMe"
	}
	return map[string]any{
		"Title":            title,
		"Date":             time.Now().Format(time.RFC3339),
		"Event":            webhookEventName(event),
		"NotificationType": webhookNotificationType(event),
		"Server": map[string]any{
			"Name":    name,
			"Id":      h.serverID,
			"Version": version.Version,
		},
	}
}

// webhookEventName 把内部事件名映射成 Emby 的小写点号事件名。
func webhookEventName(event string) string {
	switch event {
	case "start":
		return "playback.start"
	case "pause":
		return "playback.pause"
	case "resume":
		return "playback.unpause"
	case "stop":
		return "playback.stop"
	case "stall":
		return "playback.stall"
	case "ingest":
		return "library.new"
	case "scan_done":
		return "library.scan"
	case "health":
		return "system.health"
	case "test":
		return "system.webhooktest"
	}
	return event
}

// webhookNotificationType 给按 Jellyfin Webhook 插件字段解析的接收方用。
func webhookNotificationType(event string) string {
	switch event {
	case "start":
		return "PlaybackStart"
	case "pause", "resume":
		return "PlaybackProgress"
	case "stop":
		return "PlaybackStop"
	case "ingest":
		return "ItemAdded"
	}
	return ""
}

// notifyWebhookPlayback 推送播放事件，和 Telegram 互相独立。
func (h *Handler) notifyWebhookPlayback(event string, user *store.User, a authInfo, it *store.Item, position int64) {
	if h.webhook == nil || !h.webhook.EventEnabled(event) || it == nil {
		return
	}
	title := map[string]string{
		"start":  "Playback Start",
		"pause":  "Playback Pause",
		"resume": "Playback Unpause",
		"stop":   "Playback Stop",
	}[event]
	if title == "" {
		title = "Playback"
	}
	p := h.webhookBase(event, title)
	p["User"] = map[string]any{"Name": user.Name, "Id": user.ID}
	p["Session"] = map[string]any{
		"DeviceName": a.Device,
		"Client":     a.Client,
		"DeviceId":   a.DeviceID,
		"PlayState": map[string]any{
			"PositionTicks": position,
			"IsPaused":      event == "pause",
		},
	}
	p["PlaybackInfo"] = map[string]any{"PositionTicks": position}
	p["Item"] = map[string]any{
		"Name":           it.Name,
		"Id":             it.ID,
		"Type":           it.Type,
		"ProductionYear": it.ProductionYear,
		"RunTimeTicks":   it.RunTimeTicks,
		"SeriesId":       it.SeriesID,
		"LibraryId":      it.LibraryID,
		"MediaType":      "Video",
	}
	h.webhook.Notify(event, p)
}
