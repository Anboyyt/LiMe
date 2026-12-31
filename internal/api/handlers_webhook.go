package api

import (
	"context"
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
	if v, err := h.db.GetSetting(context.Background(), "webhook_enabled"); err == nil && v != "" {
		c.Enabled = v == "true" || v == "1"
	}
	c.URL, _ = h.db.GetSetting(context.Background(), "webhook_url")
	c.Secret, _ = h.db.GetSetting(context.Background(), "webhook_secret")
	if v, err := h.db.GetSetting(context.Background(), "webhook_events"); err == nil && v != "" {
		c.Events = notify.ParseWebhookEvents(v)
	}
	return c
}

// ingestWebhookToken 返回入站 webhook 的共享 token；没配置时为空。
func (h *Handler) ingestWebhookToken() string {
	v, _ := h.db.GetSetting(context.Background(), ingestWebhookTokenKey)
	return strings.TrimSpace(v)
}

const (
	ingestAuthWindow    = time.Minute
	ingestAuthFailLimit = 20
)

// ingestAuthAllowed 在连续输错 token 时暂停校验，避免公网暴露后
// 被刷请求（也避免刷爆日志）。只要拿到正确 token 就立即恢复。
func (h *Handler) ingestAuthAllowed() bool {
	h.ingestAuthMu.Lock()
	defer h.ingestAuthMu.Unlock()
	if time.Since(h.ingestAuthAt) >= ingestAuthWindow {
		h.ingestAuthFails = 0
		h.ingestAuthAt = time.Now()
	}
	return h.ingestAuthFails < ingestAuthFailLimit
}

func (h *Handler) noteIngestAuthFail() {
	h.ingestAuthMu.Lock()
	h.ingestAuthFails++
	h.ingestAuthAt = time.Now()
	h.ingestAuthMu.Unlock()
}

func (h *Handler) resetIngestAuthFail() {
	h.ingestAuthMu.Lock()
	h.ingestAuthFails = 0
	h.ingestAuthAt = time.Now()
	h.ingestAuthMu.Unlock()
}

// webhookIngest 是给 PanSave / mdc_ng 这类没有 Jellyfin 鉴权能力的外部
// 系统用的入站入口：token 走 URL 或 X-LiMe-Token 头，body 和 Emby 的
// /Library/Media/Updated 一致，也接受 {"paths":[...]}。
func (h *Handler) webhookIngest(w http.ResponseWriter, r *http.Request) {
	if !h.ingestAuthAllowed() {
		writeError(w, http.StatusTooManyRequests, "too many invalid tokens")
		return
	}
	want := h.ingestWebhookToken()
	got := strings.TrimSpace(r.URL.Query().Get("token"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-LiMe-Token"))
	}
	if got == "" {
		// 兼容 `Authorization: Bearer <token>`，避免 token 出现在 URL 和
		// 反代访问日志里。
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 &&
			strings.EqualFold(auth[:7], "Bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	if want == "" || got == "" ||
		subtle.ConstantTimeCompare([]byte(want), []byte(got)) != 1 {
		if want != "" {
			h.noteIngestAuthFail()
		}
		writeError(w, http.StatusUnauthorized, "invalid webhook token")
		return
	}
	h.resetIngestAuthFail()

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
	if len(paths) > 5000 {
		writeError(w, http.StatusBadRequest, "too many paths")
		return
	}

	if !h.startIngest(paths, "webhook") {
		writeError(w, http.StatusTooManyRequests, "ingest queue full")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// startIngest 把回调路径合并进队列，由单个 worker 顺序刷新。
// 回调系统往往在整理完一批文件后连续打多个请求，直接并发扫描只会
// 互相抢 SQLite 写锁；但直接回 429 又会让 PanSave 丢掉更新，所以
// 这里先排队，同一个 worker 处理完一批再接着处理下一批。
func (h *Handler) startIngest(paths []string, source string) bool {
	if len(paths) == 0 {
		return false
	}
	h.ingestMu.Lock()
	if len(h.ingestPending)+len(paths) > 50000 {
		h.ingestMu.Unlock()
		return false
	}
	h.ingestPending = append(h.ingestPending, paths...)
	if h.ingestSource == "" {
		h.ingestSource = source
	}
	if h.ingestRunning {
		h.ingestMu.Unlock()
		return true
	}
	h.ingestRunning = true
	h.ingestMu.Unlock()

	go h.runIngestQueue()
	return true
}

func (h *Handler) runIngestQueue() {
	defer func() {
		h.ingestMu.Lock()
		// 处理途中新排进来的路径如果还在，丢掉并告警：panic 多半来自
		// 同一条坏路径，马上重启 worker 只会反复崩。
		if r := recover(); r != nil {
			h.log.Error("ingest queue panic", "err", r, "dropped", len(h.ingestPending))
			h.ingestPending = nil
		}
		h.ingestRunning = false
		h.ingestSource = ""
		h.ingestMu.Unlock()
	}()
	for {
		h.ingestMu.Lock()
		if len(h.ingestPending) == 0 {
			h.ingestRunning = false
			h.ingestSource = ""
			h.ingestMu.Unlock()
			return
		}
		paths := h.ingestPending
		source := h.ingestSource
		h.ingestPending = nil
		h.ingestSource = ""
		h.ingestMu.Unlock()

		h.ingestNotifiedPaths(paths, source)
	}
}

// webhookRotate 生成新的入站 token，旧 token 立即失效。
func (h *Handler) webhookRotate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	token := hex.EncodeToString(buf)
	if err := h.db.SetSetting(r.Context(), ingestWebhookTokenKey, token); err != nil {
		writeError(w, http.StatusInternalServerError, "save setting failed")
		return
	}
	h.log.Info("ingest webhook token rotated")
	writeJSON(w, http.StatusOK, map[string]any{"Token": token})
}

// webhookTest 同步发送一条测试事件，并把接收方的状态码和响应体带回面板。
// 有些接收方（比如 NGi 的 actor-webhook）会返回 200 但标记 ignored，
// 只显示“成功/失败”无法判断到底发生了什么。
func (h *Handler) webhookTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if h.webhook == nil {
		writeError(w, http.StatusNotImplemented, "webhook not enabled")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	payload := h.webhookBase("test", "Test Notification")
	payload["Message"] = "LiMe webhook test"
	result, err := h.webhook.SendNowResult(r.Context(), "test", payload)
	out := map[string]any{"OK": err == nil, "Error": ""}
	if result != nil {
		out["Status"] = result.Status
		out["Body"] = result.Body
	}
	if err != nil {
		out["Error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

// ingestNotifiedPaths 把外部通知里的路径映射到本地库并增量刷新。
// 和 /Library/Media/Updated 共用同一套逻辑，source 只用于日志。
func (h *Handler) ingestNotifiedPaths(paths []string, source string) {
	libs, err := h.db.ListLibraries(context.Background())
	if err != nil {
		h.log.Error(source+": list libraries", "err", err)
		return
	}
	localPaths := localizeNotificationPaths(libs, paths)
	if len(localPaths) > 0 {
		count, ids, err := h.scanner.RefreshFilesWithIDs(context.Background(), localPaths)
		if err != nil {
			h.log.Error(source+": refresh files", "err", err)
			return
		}
		h.log.Info(source+": files refreshed",
			"notified", len(paths), "matched", len(localPaths), "changed", count)
		// 精准刷新已经拿到受影响条目 ID，只补这些条目的刮削和探测，
		// 不再每次入库通知都触发一轮整库刮削。
		h.EnqueueIngestedItems(ids)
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
		// 退化为全库扫描时不知道具体新增了哪些条目，保留整库补刮削兜底。
		h.scrapeAfterIngest(source)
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
	// 通知路径没有映射到具体条目时只能靠扫描结果，补一轮整库刮削兜底。
	h.scrapeAfterIngest(source)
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
