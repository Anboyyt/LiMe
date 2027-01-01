package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"lime/internal/activity"
	"lime/internal/notify"
	"lime/internal/probe"
)

// webSettings 读取/更新运行时配置。响应里有入站 Webhook token 等凭据，
// 统一设置 no-store，避免被浏览器或代理缓存。
func (h *Handler) webSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, h.webSettingsView())
	case http.MethodPut:
		h.updateWebSettings(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// webSettingsView 汇总面板设置页需要的全部字段，按领域拆成几个填充函数。
func (h *Handler) webSettingsView() map[string]any {
	out := make(map[string]any, 96)
	h.fillScrapeSettingsView(out)
	h.fillPlaybackSettingsView(out)
	h.fillScheduleSettingsView(out)
	h.fillSearchSettingsView(out)
	h.fillProbeSettingsView(out)
	h.fillSegmentSettingsView(out)
	h.fillBackupSettingsView(out)
	h.fillNotifySettingsView(out)
	h.fillCollectionSettingsView(out)
	h.fillAISettingsView(out)
	out["ScheduleHints"] = scheduleHints(out)
	return out
}

// scheduleHints 给设置页的「定时任务」面板生成提示：同一时刻的任务会排队串行，
// 以及刮削后的夜间链顺序，避免用户以为同一时刻会并行跑。
func scheduleHints(out map[string]any) []string {
	type item struct{ name, at string }
	items := []item{}
	add := func(name, key string) {
		v, _ := out[key].(string)
		v = strings.TrimSpace(v)
		if v == "" || strings.EqualFold(v, "off") {
			return
		}
		items = append(items, item{name, v})
	}
	add("每日扫描", "ScanDailyAt")
	add("每日刮削", "ScrapeDailyAt")
	add("封面预生成", "CoverDailyAt")
	add("合集回填", "CollectionDailyAt")
	add("数据库备份", "BackupDailyAt")

	hints := []string{"刮削结束后会自动按「缺图回填 → 封面预生成 → 合集回填」串行执行已到点的任务（各自设定时间只作为不早于），无需把时间排在一起；备份独立执行。"}
	byTime := map[string][]string{}
	order := []string{}
	for _, it := range items {
		if _, ok := byTime[it.at]; !ok {
			order = append(order, it.at)
		}
		byTime[it.at] = append(byTime[it.at], it.name)
	}
	for _, at := range order {
		if names := byTime[at]; len(names) > 1 {
			hints = append(hints, fmt.Sprintf("%s 都设为 %s：会按队列先后串行执行，建议错开时间。", strings.Join(names, "、"), at))
		}
	}
	return hints
}

func (h *Handler) fillScrapeSettingsView(out map[string]any) {
	keys := h.tmdbKeys()
	hints := make([]string, 0, len(keys))
	for _, k := range keys {
		hints = append(hints, maskKey(k))
	}
	firstHint := ""
	if len(hints) > 0 {
		firstHint = hints[0]
	}
	proxy, _ := h.db.GetSetting(context.Background(), "tmdb_proxy")
	if proxy == "" {
		proxy = h.cfg.TMDBProxy
	}
	scrapeTimeout := 6 * 3600
	posterSize := "w780"
	backdropSize := "original"
	stillSize := "w185"
	episodeStills := false
	if h.scraper != nil {
		scrapeTimeout = int(h.scraper.Timeout().Seconds())
		posterSize = h.scraper.PosterSize()
		backdropSize = h.scraper.BackdropSize()
		stillSize = h.scraper.StillSize()
		episodeStills = h.scraper.EpisodeStills()
	}
	out["TMDBKeySet"] = len(keys) > 0
	out["TMDBKeyHint"] = firstHint
	out["TMDBKeyHints"] = hints
	out["TMDBKeyCount"] = len(keys)
	out["TMDBProxy"] = proxy
	out["ScrapeEnabled"] = h.scraper != nil && h.scraper.Enabled()
	out["ScrapeTimeoutSeconds"] = scrapeTimeout
	out["PosterSize"] = posterSize
	out["BackdropSize"] = backdropSize
	out["StillSize"] = stillSize
	out["EpisodeStills"] = episodeStills
	out["MetadataLanguage"] = h.globalMetadataLanguage()
	out["PosterLanguage"] = h.globalPosterPref()
}

func (h *Handler) fillPlaybackSettingsView(out map[string]any) {
	stallAfter, stallCooldown := h.stallSettings()
	resolveMode := playbackModeLabel(h.resolveRedirect.Load(), h.resolveAuto.Load())
	directMode := playbackModeLabel(h.playbackDirect.Load(), h.playbackDirectAt.Load())
	if !h.resolveRedirect.Load() {
		directMode = "off"
	}
	sameMode, sameEntries, sameHosts := h.sameStreamConfig()
	seenPrivate, seenPublic := h.seenHosts()
	upstreamStats := h.upstreamStats()
	out["StallAlertSeconds"] = int(stallAfter.Seconds())
	out["StallCooldownSeconds"] = int(stallCooldown.Seconds())
	out["ResolveMode"] = resolveMode
	out["PlaybackDirectMode"] = directMode
	out["StreamRequireAuth"] = h.streamAuth.Load()
	out["DoviRangeMode"] = h.doviRangeModeLabel()
	out["SameStreamMode"] = sameMode
	out["SameStreamEntry"] = h.sameStreamEntry()
	out["SameStreamEntries"] = strings.Join(sameEntries, ",")
	out["SameStreamHosts"] = strings.Join(sameHosts, ",")
	out["SameStreamProbeURL"] = h.sameStreamProbeURL()
	out["SameStreamSeenPrivate"] = seenPrivate
	out["SameStreamSeenPublic"] = seenPublic
	out["SameStreamEnvEntry"] = h.cfg.InternalURL
	out["SameStreamEnvHosts"] = h.cfg.ProxyHosts
	out["DirectURLConcurrency"] = h.directURLConcurrencyValue()
	out["BackgroundConcurrency"] = h.backgroundConcurrencyValue()
	out["PlaybackReserve"] = h.playbackReserveValue()
	out["UpstreamConcurrency"] = h.upstreamConcurrencyValue()
	out["UpstreamActive"] = upstreamStats.Active
	out["UpstreamWaiting"] = upstreamStats.Waiting
	out["PlaybackActive"] = activity.Active()
}

func (h *Handler) fillScheduleSettingsView(out map[string]any) {
	scanDaily, _ := h.db.GetSetting(context.Background(), "scan_daily_at")
	if scanDaily == "" {
		scanDaily = h.cfg.ScanDailyAt
	}
	scrapeDaily, _ := h.db.GetSetting(context.Background(), "scrape_daily_at")
	if scrapeDaily == "" {
		scrapeDaily = h.cfg.ScrapeDailyAt
	}
	colDaily, _ := h.db.GetSetting(context.Background(), "collection_daily_at")
	if strings.TrimSpace(colDaily) == "" {
		colDaily = DefaultCollectionDailyAt
	} else if strings.EqualFold(strings.TrimSpace(colDaily), "off") {
		colDaily = "off"
	}
	out["ScanDailyAt"] = scanDaily
	out["ScrapeDailyAt"] = scrapeDaily
	out["CollectionDailyAt"] = colDaily
	coverDaily := DefaultCoverDailyAt
	if v, err := h.db.GetSetting(context.Background(), "cover_daily_at"); err == nil && strings.TrimSpace(v) != "" {
		coverDaily = v
	}
	out["CoverDailyAt"] = coverDaily
	out["RealtimeMonitor"] = h.realtime != nil && h.realtime.Enabled()
}

func (h *Handler) fillSearchSettingsView(out map[string]any) {
	out["SearchPersonFallback"] = h.searchPersonFallback()
	out["SearchPersonMatch"] = h.searchPersonMatchMode()
	out["SearchMatchOrder"] = h.searchMatchOrder()
	out["SearchPersonActorOnly"] = h.searchPersonActorOnly()
	out["NextUpIncludeResumable"] = h.nextUpIncludeResumable()
	out["NextUpLookbackDays"] = h.nextUpLookbackDays()
	out["SeriesView"] = h.seriesViewValue()
}

func (h *Handler) fillProbeSettingsView(out map[string]any) {
	warm := h.warmupConfig()
	pendingTotal, pendingFav, pendingWatching, pendingWatchingRecent := h.probeCountsSnapshot()
	out["ProbeWarmup"] = warm.Enabled
	out["ProbeScope"] = warm.Scope
	out["ProbeWindow"] = warmupWindowLabel(warm)
	out["ProbeMaxRun"] = shortDuration(warm.MaxRun)
	out["ProbeIngestMax"] = h.probeIngestMaxValue()
	out["ProbeRecentDays"] = h.probeRecentDaysValue()
	out["ProbeFull"] = h.prober != nil && h.prober.FullRequested()
	out["ProbePendingTotal"] = pendingTotal
	out["ProbePendingFavorites"] = pendingFav
	out["ProbePendingWatching"] = pendingWatching
	out["ProbePendingWatchingRecent"] = pendingWatchingRecent
}

func (h *Handler) fillSegmentSettingsView(out map[string]any) {
	segmentPending := h.segmentPendingCached()
	targetCounts, _ := h.db.SegmentTargetCounts(context.Background())
	out["SegmentExtract"] = h.segmentExtractEnabled()
	out["SegmentScope"] = h.segmentScopeValue()
	out["SegmentAutoAfter"] = shortDuration(h.segmentAutoAfter())
	out["SegmentConcurrency"] = h.segmentConcurrencyValue()
	out["SegmentPreferLowBitrate"] = h.segmentPreferLowValue()
	out["SegmentExternalEnabled"] = h.segmentExternalEnabled()
	out["SegmentExternalKeySet"] = h.segmentExternalKey() != ""
	out["SegmentExternalKeyHint"] = maskKey(h.segmentExternalKey())
	out["SegmentExternalRefreshDays"] = h.segmentExternalRefreshDays()
	out["SegmentExternal"] = h.prober.ExternalStatus()
	out["SegmentPending"] = segmentPending
	out["SegmentTargetQueued"] = targetCounts["queued"]
	out["SegmentTargetRunning"] = targetCounts["running"]
	out["SegmentTargetDone"] = targetCounts["done"]
	out["SegmentTargetFailed"] = targetCounts["failed"]
}

func (h *Handler) fillBackupSettingsView(out map[string]any) {
	backupAt := h.cfg.BackupDailyAt
	if v, err := h.db.GetSetting(context.Background(), "backup_daily_at"); err == nil && v != "" {
		if strings.EqualFold(v, "off") {
			backupAt = ""
		} else {
			backupAt = v
		}
	}
	backupKeep := h.cfg.BackupKeep
	if v, err := h.db.GetSetting(context.Background(), "backup_keep"); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			backupKeep = n
		}
	}
	backupDir, _ := h.db.GetSetting(context.Background(), "backup_dir")
	backupDir = strings.TrimSpace(backupDir)
	out["BackupDailyAt"] = backupAt
	out["BackupKeep"] = backupKeep
	out["BackupDir"] = backupDir
	out["BackupDirEffective"] = h.backupDir()
	out["BackupCompress"] = h.backupCompressEnabled()
}

func (h *Handler) fillNotifySettingsView(out map[string]any) {
	tg := h.tgConfig()
	out["TGEnabled"] = tg.Enabled
	out["TGReady"] = tg.Token != "" && tg.ChatID != ""
	out["TGBotTokenSet"] = tg.Token != ""
	out["TGBotTokenHint"] = maskKey(tg.Token)
	out["TGChatID"] = tg.ChatID
	out["TGProxy"] = tg.Proxy
	out["TGEvents"] = notify.EventsString(tg.Events)

	hook := h.webhookConfig()
	var hookLast notify.DeliveryStat
	if h.webhook != nil {
		hookLast = h.webhook.LastDelivery()
	}
	hookLastAt := ""
	if !hookLast.At.IsZero() {
		hookLastAt = hookLast.At.Format(time.RFC3339)
	}
	out["WebhookEnabled"] = hook.Enabled
	out["WebhookURL"] = hook.URL
	out["WebhookSecretSet"] = hook.Secret != ""
	out["WebhookEvents"] = notify.WebhookEventsString(hook.Events)
	out["WebhookToken"] = h.ingestWebhookToken()
	out["WebhookLastOK"] = hookLast.OK
	out["WebhookLastAt"] = hookLastAt
	out["WebhookLastStatus"] = hookLast.Status
	out["WebhookLastError"] = hookLast.Message

	ingestTG := h.ingestTGConfig()
	ingestCfg := h.ingestNotifySettings()
	ingestMode, _ := h.db.GetSetting(context.Background(), "ingest_tg_mode")
	if ingestMode == "" {
		ingestMode = "playback"
	}
	out["IngestTGEnabled"] = h.ingestEnabled()
	out["IngestTGMode"] = ingestMode
	out["IngestTGReady"] = ingestTG.Token != "" && ingestTG.ChatID != ""
	out["IngestTGBotTokenSet"] = ingestTG.Token != ""
	out["IngestTGBotTokenHint"] = maskKey(ingestTG.Token)
	out["IngestTGChatID"] = ingestTG.ChatID
	out["IngestTGProxy"] = ingestTG.Proxy
	out["IngestTGDelay"] = h.settingDurationLabel("ingest_tg_delay", ingestCfg.Delay)
	out["IngestTGMaxWait"] = h.settingDurationLabel("ingest_tg_max_wait", ingestCfg.MaxWait)
	out["IngestTGBulkLimit"] = ingestCfg.BulkLimit
	out["IngestTGPending"] = h.ingestPendingCount()
}

// settingDurationLabel 读取库里存的时长并格式化成短标签；空值或非法值回退默认值。
func (h *Handler) settingDurationLabel(key string, def time.Duration) string {
	v, _ := h.db.GetSetting(context.Background(), key)
	if v == "" {
		return shortDuration(def)
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return shortDuration(def)
	}
	return shortDuration(d)
}

// webSettingsPayload 是 PUT /web/api/settings 的请求体，指针字段为 nil 表示不改。
type webSettingsPayload struct {
	ApiKey            *string `json:"ApiKey"`
	ClearKeys         *bool   `json:"ClearKeys"`
	Proxy             *string `json:"Proxy"`
	ScanDailyAt       *string `json:"ScanDailyAt"`
	ScrapeDailyAt     *string `json:"ScrapeDailyAt"`
	CollectionDailyAt *string `json:"CollectionDailyAt"`
	// 单次刮削时长上限（秒），0 表示不限。
	ScrapeTimeoutSeconds *int `json:"ScrapeTimeoutSeconds"`
	// 海报下载尺寸：w342 / w500 / w780 / original。
	PosterSize *string `json:"PosterSize"`
	// 背景图下载尺寸：w780 / w1280 / original。
	BackdropSize *string `json:"BackdropSize"`
	// 单集剧照尺寸：w92 / w185 / w300 / original。
	StillSize *string `json:"StillSize"`
	// 单集是否单独刮削 TMDB 剧照；false 时封面继承剧集海报。
	EpisodeStills *bool `json:"EpisodeStills"`
	// 全局元数据语言（标题/简介/演员名/类型名）与默认海报语言偏好。
	MetadataLanguage *string `json:"MetadataLanguage"`
	PosterLanguage   *string `json:"PosterLanguage"`
	// 播放卡顿告警阈值 / 冷却时间（秒）。
	StallAlertSeconds          *int    `json:"StallAlertSeconds"`
	StallCooldownSeconds       *int    `json:"StallCooldownSeconds"`
	RealtimeMonitor            *bool   `json:"RealtimeMonitor"`
	ProbeWarmup                *bool   `json:"ProbeWarmup"`
	ProbeScope                 *string `json:"ProbeScope"`
	ProbeWindow                *string `json:"ProbeWindow"`
	ProbeMaxRun                *string `json:"ProbeMaxRun"`
	ProbeIngestMax             *int    `json:"ProbeIngestMax"`
	ProbeRecentDays            *int    `json:"ProbeRecentDays"`
	DirectURLConcurrency       *int    `json:"DirectURLConcurrency"`
	BackgroundConcurrency      *int    `json:"BackgroundConcurrency"`
	PlaybackReserve            *int    `json:"PlaybackReserve"`
	UpstreamConcurrency        *int    `json:"UpstreamConcurrency"`
	SegmentExtract             *bool   `json:"SegmentExtract"`
	SegmentScope               *string `json:"SegmentScope"`
	SegmentAutoAfter           *string `json:"SegmentAutoAfter"`
	SegmentConcurrency         *int    `json:"SegmentConcurrency"`
	SegmentPreferLowBitrate    *bool   `json:"SegmentPreferLowBitrate"`
	SegmentExternalEnabled     *bool   `json:"SegmentExternalEnabled"`
	SegmentExternalKey         *string `json:"SegmentExternalKey"`
	ClearSegmentExternalKey    *bool   `json:"ClearSegmentExternalKey"`
	SegmentExternalRefreshDays *int    `json:"SegmentExternalRefreshDays"`
	BackupDailyAt              *string `json:"BackupDailyAt"`
	BackupKeep                 *int    `json:"BackupKeep"`
	BackupDir                  *string `json:"BackupDir"`
	BackupCompress             *bool   `json:"BackupCompress"`
	TGBotToken                 *string `json:"TGBotToken"`
	TGChatID                   *string `json:"TGChatID"`
	TGProxy                    *string `json:"TGProxy"`
	TGEnabled                  *bool   `json:"TGEnabled"`
	TGEvents                   *string `json:"TGEvents"`

	WebhookEnabled *bool   `json:"WebhookEnabled"`
	WebhookURL     *string `json:"WebhookURL"`
	WebhookSecret  *string `json:"WebhookSecret"`
	WebhookEvents  *string `json:"WebhookEvents"`
	WebhookToken   *string `json:"WebhookToken"`

	IngestTGEnabled   *bool   `json:"IngestTGEnabled"`
	IngestTGMode      *string `json:"IngestTGMode"`
	IngestTGBotToken  *string `json:"IngestTGBotToken"`
	IngestTGChatID    *string `json:"IngestTGChatID"`
	IngestTGProxy     *string `json:"IngestTGProxy"`
	IngestTGDelay     *string `json:"IngestTGDelay"`
	IngestTGMaxWait   *string `json:"IngestTGMaxWait"`
	IngestTGBulkLimit *int    `json:"IngestTGBulkLimit"`

	// 多人同播（PanSave 115 复制）：开关、反代入口、反代域名、公网测试地址。
	SameStreamMode     *string `json:"SameStreamMode"`
	SameStreamEntries  *string `json:"SameStreamEntries"`
	SameStreamHosts    *string `json:"SameStreamHosts"`
	SameStreamProbeURL *string `json:"SameStreamProbeURL"`

	// 播放开关，面板可配，不需要写 compose。
	ResolveMode       *string `json:"ResolveMode"`
	DirectMode        *string `json:"DirectMode"`
	StreamRequireAuth *bool   `json:"StreamRequireAuth"`
	// 杜比视界 VideoRange 口径：auto（仅 /emby 输出 DOVI）/ always（所有客户端输出 DOVI）。
	DoviRangeMode *string `json:"DoviRangeMode"`

	// 搜索兜底：搜索词命中演员名时一并返回其作品。
	SearchPersonFallback *bool `json:"SearchPersonFallback"`
	// 演员兜底匹配强度：off / exact / prefix / contains。
	SearchPersonMatch *string `json:"SearchPersonMatch"`
	// 搜索结果先后：title（片名优先）/ person（演员优先）。
	SearchMatchOrder *string `json:"SearchMatchOrder"`
	// 兜底是否只认演员署名（不把导演/编剧作品带出来）。
	SearchPersonActorOnly *bool `json:"SearchPersonActorOnly"`

	// 接下来观看：没看完的本集是否也进 Next Up；回看时间窗（天）。
	NextUpIncludeResumable *bool `json:"NextUpIncludeResumable"`
	NextUpLookbackDays     *int  `json:"NextUpLookbackDays"`

	// 剧集详情默认视图：seasons（按季）/ episodes（全部集数）。
	SeriesView *string `json:"SeriesView"`

	// 合集开关：总开关（collections_enabled）、TMDB 自动合集开关（collections_auto_enabled）
	// 与电影库内分组显示合集（collections_group_in_library）。
	CollectionsEnabled        *bool `json:"CollectionsEnabled"`
	CollectionsAutoEnabled    *bool `json:"CollectionsAutoEnabled"`
	CollectionsGroupInLibrary *bool `json:"CollectionsGroupInLibrary"`

	// AI 找片：OpenAI 兼容接口配置，默认关闭；API Key 留空表示不修改。
	AISearchEnabled     *bool   `json:"AISearchEnabled"`
	AISearchBaseURL     *string `json:"AISearchBaseURL"`
	AISearchModel       *string `json:"AISearchModel"`
	AISearchAPIKey      *string `json:"AISearchAPIKey"`
	ClearAISearchAPIKey *bool   `json:"ClearAISearchAPIKey"`
}

// settingsError 携带 HTTP 状态码的设置校验/保存错误，由 writeSettingsError 统一输出。
type settingsError struct {
	status int
	msg    string
}

func (e *settingsError) Error() string { return e.msg }

func badSetting(msg string) error {
	return &settingsError{status: http.StatusBadRequest, msg: msg}
}

var errSaveSetting = &settingsError{status: http.StatusInternalServerError, msg: "save setting failed"}

func writeSettingsError(w http.ResponseWriter, err error) {
	var se *settingsError
	if errors.As(err, &se) {
		writeError(w, se.status, se.msg)
		return
	}
	writeError(w, http.StatusInternalServerError, "save setting failed")
}

// saveSetting 写库并把底层错误统一成 500「save setting failed」。
func (h *Handler) saveSetting(key, value string) error {
	if err := h.db.SetSetting(context.Background(), key, value); err != nil {
		return errSaveSetting
	}
	return nil
}

// updateWebSettings 处理 PUT：按领域顺序应用，任一字段校验失败即中止并返回原状态码。
func (h *Handler) updateWebSettings(w http.ResponseWriter, r *http.Request) {
	var p webSettingsPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	keys, proxy, err := h.applyTMDBAndScrapeSettings(&p)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.applyRuntimeSettings(&p); err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.applyNotifySettings(&p); err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.applyClientSettings(&p); err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.applyCollectionSettings(&p); err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.applyAISettings(&p); err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.applyLanguageSettings(&p); err != nil {
		writeSettingsError(w, err)
		return
	}

	if h.scraper != nil {
		if err := h.scraper.SetCredentials(keys, proxy); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
	}
	h.log.Info("settings updated", "event", "settings.update")
	w.WriteHeader(http.StatusNoContent)
}

// applyTMDBAndScrapeSettings 处理 TMDB key/代理、每日任务时间与刮削参数，
// 返回最终生效的 key 列表与代理，供最后统一同步给 scraper。
func (h *Handler) applyTMDBAndScrapeSettings(p *webSettingsPayload) (keys []string, proxy string, err error) {
	keys = h.tmdbKeys()
	proxy, _ = h.db.GetSetting(context.Background(), "tmdb_proxy")
	if proxy == "" {
		proxy = h.cfg.TMDBProxy
	}
	if p.ClearKeys != nil && *p.ClearKeys {
		keys = nil
	}
	if p.ApiKey != nil {
		if k := strings.TrimSpace(*p.ApiKey); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	if p.ApiKey != nil || p.ClearKeys != nil {
		if err := h.saveSetting("tmdb_api_keys", strings.Join(keys, "\n")); err != nil {
			return nil, "", err
		}
		// 清掉旧版单 key 设置，避免下次启动又覆盖回来。
		_ = h.db.SetSetting(context.Background(), "tmdb_api_key", "")
	}
	if p.Proxy != nil {
		proxy = strings.TrimSpace(*p.Proxy)
		if err := h.saveSetting("tmdb_proxy", proxy); err != nil {
			return nil, "", err
		}
	}
	if err := h.applyDailyTimes(p); err != nil {
		return nil, "", err
	}
	if err := h.applyScrapeParams(p); err != nil {
		return nil, "", err
	}
	return keys, proxy, nil
}

func (h *Handler) applyDailyTimes(p *webSettingsPayload) error {
	if p.ScanDailyAt != nil {
		at, ok := normalizeDailyTime(*p.ScanDailyAt)
		if !ok {
			return badSetting("每日扫描时间格式应为 HH:MM")
		}
		if err := h.saveSetting("scan_daily_at", at); err != nil {
			return err
		}
	}
	if p.ScrapeDailyAt != nil {
		at, ok := normalizeDailyTime(*p.ScrapeDailyAt)
		if !ok {
			return badSetting("每日刮削时间格式应为 HH:MM")
		}
		if err := h.saveSetting("scrape_daily_at", at); err != nil {
			return err
		}
	}
	if p.CollectionDailyAt != nil {
		v := strings.TrimSpace(*p.CollectionDailyAt)
		if v == "" || strings.EqualFold(v, "off") {
			v = "off"
		} else if at, ok := normalizeDailyTime(v); ok {
			v = at
		} else {
			return badSetting("合集回填时间格式应为 HH:MM，或 off 表示关闭")
		}
		if err := h.saveSetting("collection_daily_at", v); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) applyScrapeParams(p *webSettingsPayload) error {
	if p.ScrapeTimeoutSeconds != nil {
		n := *p.ScrapeTimeoutSeconds
		if n < 0 || n > 30*24*3600 {
			return badSetting("单次刮削时长应在 0（不限）到 30 天之间")
		}
		if h.scraper != nil {
			if err := h.scraper.SetTimeoutSeconds(n); err != nil {
				return errSaveSetting
			}
		}
	}
	if err := h.applyScrapeOption(p.PosterSize, "海报尺寸只支持 w342 / w500 / w780 / original", h.scraper.SetPosterSize); err != nil {
		return err
	}
	if err := h.applyScrapeOption(p.BackdropSize, "背景图尺寸只支持 w780 / w1280 / original", h.scraper.SetBackdropSize); err != nil {
		return err
	}
	if err := h.applyScrapeOption(p.StillSize, "剧照尺寸只支持 w92 / w185 / w300 / original", h.scraper.SetStillSize); err != nil {
		return err
	}
	if p.EpisodeStills != nil {
		if h.scraper == nil {
			return badSetting("刮削未初始化")
		}
		if err := h.scraper.SetEpisodeStills(*p.EpisodeStills); err != nil {
			return errSaveSetting
		}
	}
	return nil
}

// applyScrapeOption 校验并保存一个图片尺寸选项；val 为 nil 表示未修改。
func (h *Handler) applyScrapeOption(val *string, invalidMsg string, set func(string) error) error {
	if val == nil {
		return nil
	}
	if h.scraper == nil {
		return badSetting("刮削未初始化")
	}
	if err := set(*val); err != nil {
		return badSetting(invalidMsg)
	}
	return nil
}

// applyRuntimeSettings 处理播放/探测/并发/片段/备份/实时监控等运行时开关。
func (h *Handler) applyRuntimeSettings(p *webSettingsPayload) error {
	if err := h.applyStallSettings(p); err != nil {
		return err
	}
	probeChanged, err := h.applyProbeSettings(p)
	if err != nil {
		return err
	}
	if err := h.applyConcurrencySettings(p); err != nil {
		return err
	}
	segmentChanged, err := h.applySegmentSettings(p)
	if err != nil {
		return err
	}
	if probeChanged || segmentChanged {
		h.prober.SetWarmupConfig(h.warmupConfig())
	}
	if segmentChanged {
		h.prober.SetSegmentsEnabled(h.segmentExtractEnabled())
	}
	if err := h.applyBackupSettings(p); err != nil {
		return err
	}
	return h.applyRealtimeSettings(p)
}

func (h *Handler) applyStallSettings(p *webSettingsPayload) error {
	if p.StallAlertSeconds == nil && p.StallCooldownSeconds == nil {
		return nil
	}
	after, cooldown := h.stallSettings()
	if p.StallAlertSeconds != nil {
		after = time.Duration(*p.StallAlertSeconds) * time.Second
	}
	if p.StallCooldownSeconds != nil {
		cooldown = time.Duration(*p.StallCooldownSeconds) * time.Second
	}
	if err := h.SetStallSettings(after, cooldown); err != nil {
		return badSetting(err.Error())
	}
	return nil
}

func (h *Handler) applyProbeSettings(p *webSettingsPayload) (bool, error) {
	changed := false
	if p.ProbeScope != nil {
		scope := strings.ToLower(strings.TrimSpace(*p.ProbeScope))
		switch scope {
		case "favorites", "watching", "watching_recent", "recent", "all":
		default:
			return false, badSetting("夜间探测范围只能是 favorites/watching/watching_recent/recent/all")
		}
		if err := h.saveSetting("probe_scope", scope); err != nil {
			return false, err
		}
		changed = true
	}
	if p.ProbeWindow != nil {
		window := strings.TrimSpace(*p.ProbeWindow)
		if strings.EqualFold(window, "all") {
			window = "all"
		} else {
			if window == "" {
				window = probe.DefaultNightlyWindow
			}
			if _, _, ok := probe.ParseWindow(window); !ok {
				return false, badSetting("时间窗格式应为 HH:MM-HH:MM，或 all 表示全天")
			}
		}
		if err := h.saveSetting("probe_window", window); err != nil {
			return false, err
		}
		changed = true
	}
	if p.ProbeMaxRun != nil {
		v := strings.TrimSpace(*p.ProbeMaxRun)
		if v == "" {
			v = "0"
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return false, badSetting("单次最长运行时长格式应为 2h、90m 或 0")
		}
		if err := h.saveSetting("probe_max_run", d.String()); err != nil {
			return false, err
		}
		changed = true
	}
	if p.ProbeWarmup != nil {
		if err := h.saveSetting("probe_warmup", strconv.FormatBool(*p.ProbeWarmup)); err != nil {
			return false, err
		}
		changed = true
	}
	if p.ProbeIngestMax != nil {
		if *p.ProbeIngestMax < 0 {
			return false, badSetting("即时探测上限必须 >= 0")
		}
		if err := h.saveSetting("probe_ingest_max", strconv.Itoa(*p.ProbeIngestMax)); err != nil {
			return false, err
		}
	}
	if p.ProbeRecentDays != nil {
		if *p.ProbeRecentDays <= 0 {
			return false, badSetting("recent 范围天数必须 > 0")
		}
		if err := h.saveSetting("probe_recent_days", strconv.Itoa(*p.ProbeRecentDays)); err != nil {
			return false, err
		}
	}
	return changed, nil
}

func (h *Handler) applyConcurrencySettings(p *webSettingsPayload) error {
	changed := false
	if p.DirectURLConcurrency != nil {
		if err := h.saveSetting("direct_url_concurrency", strconv.Itoa(clampInt(*p.DirectURLConcurrency, 1, 6))); err != nil {
			return err
		}
	}
	if p.BackgroundConcurrency != nil {
		if err := h.saveSetting("background_concurrency", strconv.Itoa(clampInt(*p.BackgroundConcurrency, 1, 6))); err != nil {
			return err
		}
		changed = true
	}
	if p.PlaybackReserve != nil {
		if err := h.saveSetting("playback_reserve", strconv.Itoa(clampInt(*p.PlaybackReserve, 0, 8))); err != nil {
			return err
		}
		changed = true
	}
	if p.UpstreamConcurrency != nil {
		if err := h.saveSetting("upstream_concurrency", strconv.Itoa(clampInt(*p.UpstreamConcurrency, 1, 8))); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		if h.prober != nil {
			h.prober.SetConcurrency(h.backgroundConcurrencyValue(), h.playbackReserveValue())
		}
		if h.limiter != nil {
			h.limiter.SetLimits(h.upstreamConcurrencyValue(), h.playbackReserveValue())
		}
	}
	return nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (h *Handler) applySegmentSettings(p *webSettingsPayload) (bool, error) {
	changed := false
	if p.SegmentExtract != nil {
		if err := h.saveSetting("segment_extract", strconv.FormatBool(*p.SegmentExtract)); err != nil {
			return false, err
		}
		changed = true
	}
	if p.SegmentScope != nil {
		scope := strings.ToLower(strings.TrimSpace(*p.SegmentScope))
		switch scope {
		case "active", "favorites", "watching", "recent", "all":
		default:
			return false, badSetting("片段范围只能是 active/favorites/watching/recent/all")
		}
		if err := h.saveSetting("segment_scope", scope); err != nil {
			return false, err
		}
		changed = true
	}
	if p.SegmentAutoAfter != nil {
		v := strings.TrimSpace(*p.SegmentAutoAfter)
		if v == "" || strings.EqualFold(v, "off") || v == "0" {
			v = "0"
		} else {
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 || d > 6*time.Hour {
				return false, badSetting("自动触发时长格式应为 5m、1h，或 0 表示关闭")
			}
			v = d.String()
		}
		if err := h.saveSetting("segment_auto_after", v); err != nil {
			return false, err
		}
		changed = true
	}
	if p.SegmentConcurrency != nil {
		if err := h.saveSetting("segment_concurrency", strconv.Itoa(clampInt(*p.SegmentConcurrency, 1, 8))); err != nil {
			return false, err
		}
		changed = true
	}
	if p.SegmentPreferLowBitrate != nil {
		if err := h.saveSetting("segment_prefer_low_bitrate", strconv.FormatBool(*p.SegmentPreferLowBitrate)); err != nil {
			return false, err
		}
		changed = true
	}
	if p.SegmentExternalEnabled != nil {
		if err := h.saveSetting("segment_external_enabled", strconv.FormatBool(*p.SegmentExternalEnabled)); err != nil {
			return false, err
		}
		changed = true
	}
	if p.SegmentExternalRefreshDays != nil {
		days := *p.SegmentExternalRefreshDays
		if days < 0 || days > 365 {
			return false, badSetting("外部缓存刷新天数应在 0（永久）到 365 之间")
		}
		if err := h.saveSetting("segment_external_refresh_days", strconv.Itoa(days)); err != nil {
			return false, err
		}
		changed = true
	}
	if err := h.applySegmentExternalKey(p); err != nil {
		return false, err
	}
	return changed, nil
}

func (h *Handler) applySegmentExternalKey(p *webSettingsPayload) error {
	if p.ClearSegmentExternalKey != nil && *p.ClearSegmentExternalKey {
		return h.saveSetting("segment_external_key", "")
	}
	if p.SegmentExternalKey == nil {
		return nil
	}
	k := strings.TrimSpace(*p.SegmentExternalKey)
	if k == "" || k == maskedSecret {
		return nil
	}
	if len(k) > 512 {
		return badSetting("TheIntroDB API Key 过长")
	}
	return h.saveSetting("segment_external_key", k)
}

func (h *Handler) applyBackupSettings(p *webSettingsPayload) error {
	if p.BackupDailyAt != nil {
		v := strings.TrimSpace(*p.BackupDailyAt)
		if strings.EqualFold(v, "off") || v == "" {
			v = "off"
		} else if at, ok := normalizeDailyTime(v); ok {
			v = at
		} else {
			return badSetting("备份时间格式应为 HH:MM，或 off 表示关闭")
		}
		if err := h.saveSetting("backup_daily_at", v); err != nil {
			return err
		}
	}
	if p.BackupKeep != nil {
		if *p.BackupKeep < 1 || *p.BackupKeep > 30 {
			return badSetting("备份保留份数应在 1-30 之间")
		}
		if err := h.saveSetting("backup_keep", strconv.Itoa(*p.BackupKeep)); err != nil {
			return err
		}
	}
	if p.BackupCompress != nil {
		v := "0"
		if *p.BackupCompress {
			v = "1"
		}
		if err := h.saveSetting("backup_compress", v); err != nil {
			return err
		}
	}
	if p.BackupDir != nil {
		v := strings.TrimSpace(*p.BackupDir)
		if v != "" {
			if err := validateBackupDir(v); err != nil {
				return err
			}
		}
		if err := h.saveSetting("backup_dir", v); err != nil {
			return err
		}
	}
	return nil
}

// validateBackupDir 确认备份目录是容器内绝对路径且可写。
func validateBackupDir(v string) error {
	if !filepath.IsAbs(v) {
		return badSetting("备份目录必须是容器内的绝对路径")
	}
	if err := os.MkdirAll(v, 0o755); err != nil {
		return badSetting("无法创建备份目录: " + err.Error())
	}
	f, err := os.CreateTemp(v, ".lime-write-test-*")
	if err != nil {
		return badSetting("备份目录不可写: " + err.Error())
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return nil
}

func (h *Handler) applyRealtimeSettings(p *webSettingsPayload) error {
	if p.RealtimeMonitor == nil || h.realtime == nil {
		return nil
	}
	if err := h.realtime.SetEnabled(*p.RealtimeMonitor); err != nil {
		return errSaveSetting
	}
	return nil
}

// applyNotifySettings 处理播放通知（Telegram / Webhook / 入库通知）。
func (h *Handler) applyNotifySettings(p *webSettingsPayload) error {
	if err := h.applyTGSettings(p); err != nil {
		return err
	}
	if err := h.applyWebhookSettings(p); err != nil {
		return err
	}
	return h.applyIngestTGSettings(p)
}

func (h *Handler) applyTGSettings(p *webSettingsPayload) error {
	changed := false
	if p.TGBotToken != nil {
		// 留空或回显的星号占位表示不修改，避免把真 token 覆盖掉。
		if v := strings.TrimSpace(*p.TGBotToken); v != "" && v != maskedSecret {
			if err := h.saveSetting("tg_bot_token", v); err != nil {
				return err
			}
			changed = true
		}
	}
	if p.TGChatID != nil {
		if err := h.saveSetting("tg_chat_id", strings.TrimSpace(*p.TGChatID)); err != nil {
			return err
		}
		changed = true
	}
	if p.TGProxy != nil {
		if err := h.saveSetting("tg_proxy", strings.TrimSpace(*p.TGProxy)); err != nil {
			return err
		}
		changed = true
	}
	if p.TGEnabled != nil {
		if err := h.saveSetting("tg_enabled", strconv.FormatBool(*p.TGEnabled)); err != nil {
			return err
		}
		changed = true
	}
	if p.TGEvents != nil {
		normalized, err := normalizeTGEvents(*p.TGEvents)
		if err != nil {
			return err
		}
		if err := h.saveSetting("tg_events", normalized); err != nil {
			return err
		}
		changed = true
	}
	if changed && h.notifier != nil {
		h.notifier.SetConfig(h.tgConfig())
	}
	return nil
}

// normalizeTGEvents 校验并规范化播放通知事件串。
func normalizeTGEvents(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		raw = "all"
	}
	normalized := notify.EventsString(notify.ParseEvents(raw))
	if raw != "all" && raw != "none" && normalized == "none" {
		return "", badSetting("通知事件只能是 start/pause/resume/stop，或 all / none")
	}
	if normalized == "" {
		normalized = "all"
	}
	return normalized, nil
}

func (h *Handler) applyWebhookSettings(p *webSettingsPayload) error {
	changed := false
	if p.WebhookEnabled != nil {
		if err := h.saveSetting("webhook_enabled", strconv.FormatBool(*p.WebhookEnabled)); err != nil {
			return err
		}
		changed = true
	}
	if p.WebhookURL != nil {
		v := strings.TrimSpace(*p.WebhookURL)
		if v != "" && !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
			return badSetting("Webhook 地址必须以 http:// 或 https:// 开头")
		}
		if err := h.saveSetting("webhook_url", v); err != nil {
			return err
		}
		changed = true
	}
	if p.WebhookSecret != nil {
		// 空值表示清空；回显的星号占位表示不修改。
		if v := strings.TrimSpace(*p.WebhookSecret); v != maskedSecret {
			if err := h.saveSetting("webhook_secret", v); err != nil {
				return err
			}
			changed = true
		}
	}
	if p.WebhookEvents != nil {
		raw := strings.ToLower(strings.TrimSpace(*p.WebhookEvents))
		if raw == "" {
			raw = "all"
		}
		normalized := notify.WebhookEventsString(notify.ParseWebhookEvents(raw))
		if err := h.saveSetting("webhook_events", normalized); err != nil {
			return err
		}
		changed = true
	}
	if p.WebhookToken != nil {
		if v := strings.TrimSpace(*p.WebhookToken); v != "" {
			if err := h.saveSetting(ingestWebhookTokenKey, v); err != nil {
				return err
			}
		}
	}
	if changed && h.webhook != nil {
		h.webhook.SetConfig(h.webhookConfig())
	}
	return nil
}

func (h *Handler) applyIngestTGSettings(p *webSettingsPayload) error {
	changed := false
	if p.IngestTGEnabled != nil {
		if err := h.saveSetting("ingest_tg_enabled", strconv.FormatBool(*p.IngestTGEnabled)); err != nil {
			return err
		}
		changed = true
	}
	if p.IngestTGMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*p.IngestTGMode))
		if mode != "playback" && mode != "custom" {
			return badSetting("入库通知模式只能是 playback 或 custom")
		}
		if err := h.saveSetting("ingest_tg_mode", mode); err != nil {
			return err
		}
		changed = true
	}
	if p.IngestTGBotToken != nil {
		if v := strings.TrimSpace(*p.IngestTGBotToken); v != "" && v != maskedSecret {
			if err := h.saveSetting("ingest_tg_bot_token", v); err != nil {
				return err
			}
			changed = true
		}
	}
	if p.IngestTGChatID != nil {
		if err := h.saveSetting("ingest_tg_chat_id", strings.TrimSpace(*p.IngestTGChatID)); err != nil {
			return err
		}
		changed = true
	}
	if p.IngestTGProxy != nil {
		if err := h.saveSetting("ingest_tg_proxy", strings.TrimSpace(*p.IngestTGProxy)); err != nil {
			return err
		}
		changed = true
	}
	if p.IngestTGDelay != nil {
		d, err := parseIngestDuration(*p.IngestTGDelay, 10*time.Second, time.Hour)
		if err != nil {
			return badSetting("入库通知延迟应在 10s 到 1h 之间，例如 3m")
		}
		if err := h.saveSetting("ingest_tg_delay", shortDuration(d)); err != nil {
			return err
		}
		changed = true
	}
	if p.IngestTGMaxWait != nil {
		d, err := parseIngestDuration(*p.IngestTGMaxWait, 10*time.Second, 24*time.Hour)
		if err != nil {
			return badSetting("入库通知最长等待应在 10s 到 24h 之间，例如 30m")
		}
		if err := h.saveSetting("ingest_tg_max_wait", shortDuration(d)); err != nil {
			return err
		}
		changed = true
	}
	if p.IngestTGBulkLimit != nil {
		if *p.IngestTGBulkLimit < 1 || *p.IngestTGBulkLimit > 5000 {
			return badSetting("入库通知批量阈值应在 1-5000 之间")
		}
		if err := h.saveSetting("ingest_tg_bulk_limit", strconv.Itoa(*p.IngestTGBulkLimit)); err != nil {
			return err
		}
		changed = true
	}
	if changed && h.ingestNotifier != nil {
		h.ingestNotifier.SetConfig(h.ingestTGConfig())
	}
	return nil
}

// parseIngestDuration 解析入库通知的时长参数，并限制在 [min, max] 区间内。
func parseIngestDuration(raw string, min, max time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d < min || d > max {
		return 0, errSaveSetting
	}
	return d, nil
}

// applyClientSettings 处理多人同播、播放模式、搜索与继续观看等面向客户端的开关。
func (h *Handler) applyClientSettings(p *webSettingsPayload) error {
	if err := h.applySameStreamSettings(p); err != nil {
		return err
	}
	if err := h.applyPlaybackModeSettings(p); err != nil {
		return err
	}
	if err := h.applySearchSettings(p); err != nil {
		return err
	}
	return h.applyNextUpAndViewSettings(p)
}

func (h *Handler) applySameStreamSettings(p *webSettingsPayload) error {
	if p.SameStreamMode == nil && p.SameStreamEntries == nil && p.SameStreamHosts == nil && p.SameStreamProbeURL == nil {
		return nil
	}
	mode, entries, hosts := h.sameStreamConfig()
	probeURL := h.sameStreamProbeURL()
	if p.SameStreamMode != nil {
		mode = *p.SameStreamMode
	}
	if p.SameStreamEntries != nil {
		entries = splitProxyEntries(*p.SameStreamEntries)
	}
	if p.SameStreamHosts != nil {
		hosts = splitProxyHosts(*p.SameStreamHosts)
	}
	if p.SameStreamProbeURL != nil {
		probeURL = *p.SameStreamProbeURL
	}
	if err := h.saveSameStreamSettings(mode, strings.Join(entries, ","), strings.Join(hosts, ","), probeURL); err != nil {
		return errSaveSetting
	}
	return nil
}

func (h *Handler) applyPlaybackModeSettings(p *webSettingsPayload) error {
	if p.ResolveMode == nil && p.DirectMode == nil && p.StreamRequireAuth == nil && p.DoviRangeMode == nil {
		return nil
	}
	rm := h.resolveModeLabel()
	dm := h.directModeLabel()
	sa := "0"
	if h.streamAuth.Load() {
		sa = "1"
	}
	doviMode := h.doviRangeModeLabel()
	if p.ResolveMode != nil {
		rm = *p.ResolveMode
	}
	if p.DirectMode != nil {
		dm = *p.DirectMode
	}
	if p.StreamRequireAuth != nil {
		if *p.StreamRequireAuth {
			sa = "1"
		} else {
			sa = "0"
		}
	}
	if p.DoviRangeMode != nil {
		doviMode = *p.DoviRangeMode
	}
	if err := h.savePlaybackSettings(rm, dm, sa, doviMode); err != nil {
		return errSaveSetting
	}
	return nil
}

func (h *Handler) applySearchSettings(p *webSettingsPayload) error {
	if p.SearchPersonFallback != nil {
		if err := h.saveSetting("search_person_fallback", strconv.FormatBool(*p.SearchPersonFallback)); err != nil {
			return err
		}
	}
	if p.SearchPersonMatch != nil {
		mode := strings.ToLower(strings.TrimSpace(*p.SearchPersonMatch))
		switch mode {
		case "off", "exact", "prefix", "contains":
		default:
			return badSetting("invalid SearchPersonMatch")
		}
		if err := h.saveSetting("search_person_match", mode); err != nil {
			return err
		}
		// 兼容老版本面板/脚本：布尔键跟着模式一起更新。
		if err := h.saveSetting("search_person_fallback", strconv.FormatBool(mode != "off")); err != nil {
			return err
		}
	}
	if p.SearchMatchOrder != nil {
		order := strings.ToLower(strings.TrimSpace(*p.SearchMatchOrder))
		if order != "title" && order != "person" {
			return badSetting("invalid SearchMatchOrder")
		}
		if err := h.saveSetting("search_match_order", order); err != nil {
			return err
		}
	}
	if p.SearchPersonActorOnly != nil {
		if err := h.saveSetting("search_person_actor_only", strconv.FormatBool(*p.SearchPersonActorOnly)); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) applyNextUpAndViewSettings(p *webSettingsPayload) error {
	if p.NextUpIncludeResumable != nil {
		if err := h.saveSetting("nextup_include_resumable", strconv.FormatBool(*p.NextUpIncludeResumable)); err != nil {
			return err
		}
	}
	if p.NextUpLookbackDays != nil {
		if err := h.saveSetting("nextup_lookback_days", strconv.Itoa(clampInt(*p.NextUpLookbackDays, 0, 3650))); err != nil {
			return err
		}
	}
	if p.SeriesView != nil {
		if err := h.saveSetting("series_view", normalizeSeriesView(*p.SeriesView)); err != nil {
			return err
		}
	}
	return nil
}
