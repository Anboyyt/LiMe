package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lime/internal/activity"
	"lime/internal/notify"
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
	v, err := h.db.GetSetting("nextup_include_resumable")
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
	v, err := h.db.GetSetting("nextup_lookback_days")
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
	n, err := h.db.SegmentPendingCount()
	h.segmentPendingMu.Lock()
	h.segmentPendingInflight = false
	if err == nil {
		h.segmentPending = n
		h.segmentPendingAt = time.Now()
	}
	h.segmentPendingMu.Unlock()
}

// webSettings 读取/更新运行时配置（目前是 TMDB Key 和代理）。
func (h *Handler) webSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	// 响应里有入站 Webhook token 等凭据，不能进浏览器/代理缓存。
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet:
		keys := h.tmdbKeys()
		hints := make([]string, 0, len(keys))
		for _, k := range keys {
			hints = append(hints, maskKey(k))
		}
		firstHint := ""
		if len(hints) > 0 {
			firstHint = hints[0]
		}
		proxy, _ := h.db.GetSetting("tmdb_proxy")
		if proxy == "" {
			proxy = h.cfg.TMDBProxy
		}
		scanDaily, _ := h.db.GetSetting("scan_daily_at")
		if scanDaily == "" {
			scanDaily = h.cfg.ScanDailyAt
		}
		scrapeDaily, _ := h.db.GetSetting("scrape_daily_at")
		if scrapeDaily == "" {
			scrapeDaily = h.cfg.ScrapeDailyAt
		}
		warm := h.warmupConfig()
		backupAt := h.cfg.BackupDailyAt
		if v, err := h.db.GetSetting("backup_daily_at"); err == nil && v != "" {
			if strings.EqualFold(v, "off") {
				backupAt = ""
			} else {
				backupAt = v
			}
		}
		backupKeep := h.cfg.BackupKeep
		if v, err := h.db.GetSetting("backup_keep"); err == nil && v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				backupKeep = n
			}
		}
		backupDir, _ := h.db.GetSetting("backup_dir")
		backupDir = strings.TrimSpace(backupDir)
		pendingTotal, pendingFav, pendingWatching, pendingWatchingRecent := h.probeCountsSnapshot()
		segmentPending := h.segmentPendingCached()
		targetCounts, _ := h.db.SegmentTargetCounts()
		tg := h.tgConfig()
		hook := h.webhookConfig()
		var hookLast notify.DeliveryStat
		if h.webhook != nil {
			hookLast = h.webhook.LastDelivery()
		}
		hookLastAt := ""
		if !hookLast.At.IsZero() {
			hookLastAt = hookLast.At.Format(time.RFC3339)
		}
		ingestTG := h.ingestTGConfig()
		ingestCfg := h.ingestNotifySettings()
		ingestMode, _ := h.db.GetSetting("ingest_tg_mode")
		if ingestMode == "" {
			ingestMode = "playback"
		}
		ingestDelay, _ := h.db.GetSetting("ingest_tg_delay")
		if d, err := time.ParseDuration(ingestDelay); ingestDelay == "" || err != nil {
			ingestDelay = shortDuration(ingestCfg.Delay)
		} else {
			ingestDelay = shortDuration(d)
		}
		ingestMaxWait, _ := h.db.GetSetting("ingest_tg_max_wait")
		if d, err := time.ParseDuration(ingestMaxWait); ingestMaxWait == "" || err != nil {
			ingestMaxWait = shortDuration(ingestCfg.MaxWait)
		} else {
			ingestMaxWait = shortDuration(d)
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
		stallAfter, stallCooldown := h.stallSettings()
		resolveMode := playbackModeLabel(h.resolveRedirect.Load(), h.resolveAuto.Load())
		directMode := playbackModeLabel(h.playbackDirect.Load(), h.playbackDirectAt.Load())
		if !h.resolveRedirect.Load() {
			directMode = "off"
		}
		sameMode, sameEntries, sameHosts := h.sameStreamConfig()
		sameEntry := h.sameStreamEntry()
		seenPrivate, seenPublic := h.seenHosts()
		upstreamStats := h.upstreamStats()
		writeJSON(w, http.StatusOK, map[string]any{
			"TMDBKeySet":                 len(keys) > 0,
			"TMDBKeyHint":                firstHint,
			"TMDBKeyHints":               hints,
			"TMDBKeyCount":               len(keys),
			"TMDBProxy":                  proxy,
			"ScrapeEnabled":              h.scraper != nil && h.scraper.Enabled(),
			"ScrapeTimeoutSeconds":       scrapeTimeout,
			"PosterSize":                 posterSize,
			"BackdropSize":               backdropSize,
			"StillSize":                  stillSize,
			"EpisodeStills":              episodeStills,
			"StallAlertSeconds":          int(stallAfter.Seconds()),
			"StallCooldownSeconds":       int(stallCooldown.Seconds()),
			"ResolveMode":                resolveMode,
			"PlaybackDirectMode":         directMode,
			"StreamRequireAuth":          h.streamAuth.Load(),
			"SameStreamMode":             sameMode,
			"SameStreamEntry":            sameEntry,
			"SameStreamEntries":          strings.Join(sameEntries, ","),
			"SameStreamHosts":            strings.Join(sameHosts, ","),
			"SameStreamProbeURL":         h.sameStreamProbeURL(),
			"SameStreamSeenPrivate":      seenPrivate,
			"SameStreamSeenPublic":       seenPublic,
			"SameStreamEnvEntry":         h.cfg.InternalURL,
			"SameStreamEnvHosts":         h.cfg.ProxyHosts,
			"SearchPersonFallback":       h.searchPersonFallback(),
			"SearchPersonMatch":          h.searchPersonMatchMode(),
			"SearchMatchOrder":           h.searchMatchOrder(),
			"SearchPersonActorOnly":      h.searchPersonActorOnly(),
			"NextUpIncludeResumable":     h.nextUpIncludeResumable(),
			"NextUpLookbackDays":         h.nextUpLookbackDays(),
			"SeriesView":                 h.seriesViewValue(),
			"ScanDailyAt":                scanDaily,
			"ScrapeDailyAt":              scrapeDaily,
			"RealtimeMonitor":            h.realtime != nil && h.realtime.Enabled(),
			"ProbeWarmup":                warm.Enabled,
			"ProbeScope":                 warm.Scope,
			"ProbeWindow":                warmupWindowLabel(warm),
			"ProbeMaxRun":                shortDuration(warm.MaxRun),
			"ProbeIngestMax":             h.probeIngestMaxValue(),
			"ProbeRecentDays":            h.probeRecentDaysValue(),
			"ProbeFull":                  h.prober != nil && h.prober.FullRequested(),
			"ProbePendingTotal":          pendingTotal,
			"ProbePendingFavorites":      pendingFav,
			"ProbePendingWatching":       pendingWatching,
			"ProbePendingWatchingRecent": pendingWatchingRecent,
			"DirectURLConcurrency":       h.directURLConcurrencyValue(),
			"BackgroundConcurrency":      h.backgroundConcurrencyValue(),
			"PlaybackReserve":            h.playbackReserveValue(),
			"UpstreamConcurrency":        h.upstreamConcurrencyValue(),
			"UpstreamActive":             upstreamStats.Active,
			"UpstreamWaiting":            upstreamStats.Waiting,
			"PlaybackActive":             activity.Active(),
			"SegmentExtract":             h.segmentExtractEnabled(),
			"SegmentScope":               h.segmentScopeValue(),
			"SegmentAutoAfter":           shortDuration(h.segmentAutoAfter()),
			"SegmentConcurrency":         h.segmentConcurrencyValue(),
			"SegmentPreferLowBitrate":    h.segmentPreferLowValue(),
			"SegmentExternalEnabled":     h.segmentExternalEnabled(),
			"SegmentExternalKeySet":      h.segmentExternalKey() != "",
			"SegmentExternalKeyHint":     maskKey(h.segmentExternalKey()),
			"SegmentExternalRefreshDays": h.segmentExternalRefreshDays(),
			"SegmentExternal":            h.prober.ExternalStatus(),
			"SegmentPending":             segmentPending,
			"SegmentTargetQueued":        targetCounts["queued"],
			"SegmentTargetRunning":       targetCounts["running"],
			"SegmentTargetDone":          targetCounts["done"],
			"SegmentTargetFailed":        targetCounts["failed"],
			"BackupDailyAt":              backupAt,
			"BackupKeep":                 backupKeep,
			"BackupDir":                  backupDir,
			"BackupDirEffective":         h.backupDir(),
			"TGEnabled":                  tg.Enabled,
			"TGReady":                    tg.Token != "" && tg.ChatID != "",
			"TGBotTokenSet":              tg.Token != "",
			"TGBotTokenHint":             maskKey(tg.Token),
			"TGChatID":                   tg.ChatID,
			"TGProxy":                    tg.Proxy,
			"TGEvents":                   notify.EventsString(tg.Events),

			"WebhookEnabled":   hook.Enabled,
			"WebhookURL":       hook.URL,
			"WebhookSecretSet": hook.Secret != "",
			"WebhookEvents":    notify.WebhookEventsString(hook.Events),
			"WebhookToken":     h.ingestWebhookToken(),

			"WebhookLastOK":     hookLast.OK,
			"WebhookLastAt":     hookLastAt,
			"WebhookLastStatus": hookLast.Status,
			"WebhookLastError":  hookLast.Message,

			"IngestTGEnabled":      h.ingestEnabled(),
			"IngestTGMode":         ingestMode,
			"IngestTGReady":        ingestTG.Token != "" && ingestTG.ChatID != "",
			"IngestTGBotTokenSet":  ingestTG.Token != "",
			"IngestTGBotTokenHint": maskKey(ingestTG.Token),
			"IngestTGChatID":       ingestTG.ChatID,
			"IngestTGProxy":        ingestTG.Proxy,
			"IngestTGDelay":        ingestDelay,
			"IngestTGMaxWait":      ingestMaxWait,
			"IngestTGBulkLimit":    ingestCfg.BulkLimit,
			"IngestTGPending":      h.ingestPendingCount(),
		})

	case http.MethodPut:
		var p struct {
			ApiKey        *string `json:"ApiKey"`
			ClearKeys     *bool   `json:"ClearKeys"`
			Proxy         *string `json:"Proxy"`
			ScanDailyAt   *string `json:"ScanDailyAt"`
			ScrapeDailyAt *string `json:"ScrapeDailyAt"`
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
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}

		keys := h.tmdbKeys()
		proxy, _ := h.db.GetSetting("tmdb_proxy")
		if proxy == "" {
			proxy = h.cfg.TMDBProxy
		}
		if p.ClearKeys != nil && *p.ClearKeys {
			keys = nil
		}
		if p.ApiKey != nil {
			k := strings.TrimSpace(*p.ApiKey)
			if k != "" {
				exists := false
				for _, x := range keys {
					if x == k {
						exists = true
						break
					}
				}
				if !exists {
					keys = append(keys, k)
				}
			}
		}
		if p.ApiKey != nil || p.ClearKeys != nil {
			if err := h.db.SetSetting("tmdb_api_keys", strings.Join(keys, "\n")); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			// 清掉旧版单 key 设置，避免下次启动又覆盖回来。
			_ = h.db.SetSetting("tmdb_api_key", "")
		}
		if p.Proxy != nil {
			proxy = strings.TrimSpace(*p.Proxy)
			if err := h.db.SetSetting("tmdb_proxy", proxy); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.ScanDailyAt != nil {
			at, ok := normalizeDailyTime(*p.ScanDailyAt)
			if !ok {
				writeError(w, http.StatusBadRequest, "每日扫描时间格式应为 HH:MM")
				return
			}
			if err := h.db.SetSetting("scan_daily_at", at); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.ScrapeDailyAt != nil {
			at, ok := normalizeDailyTime(*p.ScrapeDailyAt)
			if !ok {
				writeError(w, http.StatusBadRequest, "每日刮削时间格式应为 HH:MM")
				return
			}
			if err := h.db.SetSetting("scrape_daily_at", at); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.ScrapeTimeoutSeconds != nil {
			n := *p.ScrapeTimeoutSeconds
			if n < 0 || n > 30*24*3600 {
				writeError(w, http.StatusBadRequest, "单次刮削时长应在 0（不限）到 30 天之间")
				return
			}
			if h.scraper != nil {
				if err := h.scraper.SetTimeoutSeconds(n); err != nil {
					writeError(w, http.StatusInternalServerError, "save setting failed")
					return
				}
			}
		}
		if p.PosterSize != nil {
			if h.scraper == nil {
				writeError(w, http.StatusBadRequest, "刮削未初始化")
				return
			}
			if err := h.scraper.SetPosterSize(*p.PosterSize); err != nil {
				writeError(w, http.StatusBadRequest, "海报尺寸只支持 w342 / w500 / w780 / original")
				return
			}
		}
		if p.BackdropSize != nil {
			if h.scraper == nil {
				writeError(w, http.StatusBadRequest, "刮削未初始化")
				return
			}
			if err := h.scraper.SetBackdropSize(*p.BackdropSize); err != nil {
				writeError(w, http.StatusBadRequest, "背景图尺寸只支持 w780 / w1280 / original")
				return
			}
		}
		if p.StillSize != nil {
			if h.scraper == nil {
				writeError(w, http.StatusBadRequest, "刮削未初始化")
				return
			}
			if err := h.scraper.SetStillSize(*p.StillSize); err != nil {
				writeError(w, http.StatusBadRequest, "剧照尺寸只支持 w92 / w185 / w300 / original")
				return
			}
		}
		if p.EpisodeStills != nil {
			if h.scraper == nil {
				writeError(w, http.StatusBadRequest, "刮削未初始化")
				return
			}
			if err := h.scraper.SetEpisodeStills(*p.EpisodeStills); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.StallAlertSeconds != nil || p.StallCooldownSeconds != nil {
			after, cooldown := h.stallSettings()
			if p.StallAlertSeconds != nil {
				after = time.Duration(*p.StallAlertSeconds) * time.Second
			}
			if p.StallCooldownSeconds != nil {
				cooldown = time.Duration(*p.StallCooldownSeconds) * time.Second
			}
			if err := h.SetStallSettings(after, cooldown); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}

		probeChanged := false
		if p.ProbeScope != nil {
			scope := strings.ToLower(strings.TrimSpace(*p.ProbeScope))
			switch scope {
			case "favorites", "watching", "watching_recent", "recent", "all":
			default:
				writeError(w, http.StatusBadRequest, "夜间探测范围只能是 favorites/watching/watching_recent/recent/all")
				return
			}
			if err := h.db.SetSetting("probe_scope", scope); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			probeChanged = true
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
					writeError(w, http.StatusBadRequest, "时间窗格式应为 HH:MM-HH:MM，或 all 表示全天")
					return
				}
			}
			if err := h.db.SetSetting("probe_window", window); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			probeChanged = true
		}
		if p.ProbeMaxRun != nil {
			v := strings.TrimSpace(*p.ProbeMaxRun)
			if v == "" {
				v = "0"
			}
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 {
				writeError(w, http.StatusBadRequest, "单次最长运行时长格式应为 2h、90m 或 0")
				return
			}
			if err := h.db.SetSetting("probe_max_run", d.String()); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			probeChanged = true
		}
		if p.ProbeWarmup != nil {
			if err := h.db.SetSetting("probe_warmup", strconv.FormatBool(*p.ProbeWarmup)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			probeChanged = true
		}
		if p.ProbeIngestMax != nil {
			if *p.ProbeIngestMax < 0 {
				writeError(w, http.StatusBadRequest, "即时探测上限必须 >= 0")
				return
			}
			if err := h.db.SetSetting("probe_ingest_max", strconv.Itoa(*p.ProbeIngestMax)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.ProbeRecentDays != nil {
			if *p.ProbeRecentDays <= 0 {
				writeError(w, http.StatusBadRequest, "recent 范围天数必须 > 0")
				return
			}
			if err := h.db.SetSetting("probe_recent_days", strconv.Itoa(*p.ProbeRecentDays)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.DirectURLConcurrency != nil {
			v := *p.DirectURLConcurrency
			if v < 1 {
				v = 1
			}
			if v > 6 {
				v = 6
			}
			if err := h.db.SetSetting("direct_url_concurrency", strconv.Itoa(v)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		concurrencyChanged := false
		if p.BackgroundConcurrency != nil {
			v := *p.BackgroundConcurrency
			if v < 1 {
				v = 1
			}
			if v > 6 {
				v = 6
			}
			if err := h.db.SetSetting("background_concurrency", strconv.Itoa(v)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			concurrencyChanged = true
		}
		if p.PlaybackReserve != nil {
			v := *p.PlaybackReserve
			if v < 0 {
				v = 0
			}
			if v > 8 {
				v = 8
			}
			if err := h.db.SetSetting("playback_reserve", strconv.Itoa(v)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			concurrencyChanged = true
		}
		if p.UpstreamConcurrency != nil {
			v := *p.UpstreamConcurrency
			if v < 1 {
				v = 1
			}
			if v > 8 {
				v = 8
			}
			if err := h.db.SetSetting("upstream_concurrency", strconv.Itoa(v)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			concurrencyChanged = true
		}
		if concurrencyChanged {
			if h.prober != nil {
				h.prober.SetConcurrency(h.backgroundConcurrencyValue(), h.playbackReserveValue())
			}
			if h.limiter != nil {
				h.limiter.SetLimits(h.upstreamConcurrencyValue(), h.playbackReserveValue())
			}
		}

		segmentChanged := false
		if p.SegmentExtract != nil {
			if err := h.db.SetSetting("segment_extract", strconv.FormatBool(*p.SegmentExtract)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.SegmentScope != nil {
			scope := strings.ToLower(strings.TrimSpace(*p.SegmentScope))
			switch scope {
			case "active", "favorites", "watching", "recent", "all":
			default:
				writeError(w, http.StatusBadRequest, "片段范围只能是 active/favorites/watching/recent/all")
				return
			}
			if err := h.db.SetSetting("segment_scope", scope); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.SegmentAutoAfter != nil {
			v := strings.TrimSpace(*p.SegmentAutoAfter)
			if v == "" || strings.EqualFold(v, "off") || v == "0" {
				v = "0"
			} else {
				d, err := time.ParseDuration(v)
				if err != nil || d < 0 || d > 6*time.Hour {
					writeError(w, http.StatusBadRequest, "自动触发时长格式应为 5m、1h，或 0 表示关闭")
					return
				}
				v = d.String()
			}
			if err := h.db.SetSetting("segment_auto_after", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.SegmentConcurrency != nil {
			v := *p.SegmentConcurrency
			if v < 1 {
				v = 1
			}
			if v > 8 {
				v = 8
			}
			if err := h.db.SetSetting("segment_concurrency", strconv.Itoa(v)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.SegmentPreferLowBitrate != nil {
			if err := h.db.SetSetting("segment_prefer_low_bitrate", strconv.FormatBool(*p.SegmentPreferLowBitrate)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.SegmentExternalEnabled != nil {
			if err := h.db.SetSetting("segment_external_enabled", strconv.FormatBool(*p.SegmentExternalEnabled)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.SegmentExternalRefreshDays != nil {
			days := *p.SegmentExternalRefreshDays
			if days < 0 || days > 365 {
				writeError(w, http.StatusBadRequest, "外部缓存刷新天数应在 0（永久）到 365 之间")
				return
			}
			if err := h.db.SetSetting("segment_external_refresh_days", strconv.Itoa(days)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			segmentChanged = true
		}
		if p.ClearSegmentExternalKey != nil && *p.ClearSegmentExternalKey {
			if err := h.db.SetSetting("segment_external_key", ""); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		} else if p.SegmentExternalKey != nil {
			k := strings.TrimSpace(*p.SegmentExternalKey)
			if k != "" && k != maskedSecret {
				if len(k) > 512 {
					writeError(w, http.StatusBadRequest, "TheIntroDB API Key 过长")
					return
				}
				if err := h.db.SetSetting("segment_external_key", k); err != nil {
					writeError(w, http.StatusInternalServerError, "save setting failed")
					return
				}
			}
		}
		if probeChanged || segmentChanged {
			h.prober.SetWarmupConfig(h.warmupConfig())
		}
		if segmentChanged {
			h.prober.SetSegmentsEnabled(h.segmentExtractEnabled())
		}

		if p.BackupDailyAt != nil {
			v := strings.TrimSpace(*p.BackupDailyAt)
			if strings.EqualFold(v, "off") || v == "" {
				v = "off"
			} else if at, ok := normalizeDailyTime(v); ok {
				v = at
			} else {
				writeError(w, http.StatusBadRequest, "备份时间格式应为 HH:MM，或 off 表示关闭")
				return
			}
			if err := h.db.SetSetting("backup_daily_at", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.BackupKeep != nil {
			if *p.BackupKeep < 1 || *p.BackupKeep > 30 {
				writeError(w, http.StatusBadRequest, "备份保留份数应在 1-30 之间")
				return
			}
			if err := h.db.SetSetting("backup_keep", strconv.Itoa(*p.BackupKeep)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}
		if p.BackupDir != nil {
			v := strings.TrimSpace(*p.BackupDir)
			if v != "" {
				if !filepath.IsAbs(v) {
					writeError(w, http.StatusBadRequest, "备份目录必须是容器内的绝对路径")
					return
				}
				if err := os.MkdirAll(v, 0o755); err != nil {
					writeError(w, http.StatusBadRequest, "无法创建备份目录: "+err.Error())
					return
				}
				f, err := os.CreateTemp(v, ".lime-write-test-*")
				if err != nil {
					writeError(w, http.StatusBadRequest, "备份目录不可写: "+err.Error())
					return
				}
				name := f.Name()
				f.Close()
				os.Remove(name)
			}
			if err := h.db.SetSetting("backup_dir", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.RealtimeMonitor != nil && h.realtime != nil {
			if err := h.realtime.SetEnabled(*p.RealtimeMonitor); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		tgChanged := false
		if p.TGBotToken != nil {
			// 留空或回显的星号占位表示不修改，避免把真 token 覆盖掉。
			if v := strings.TrimSpace(*p.TGBotToken); v != "" && v != maskedSecret {
				if err := h.db.SetSetting("tg_bot_token", v); err != nil {
					writeError(w, http.StatusInternalServerError, "save setting failed")
					return
				}
				tgChanged = true
			}
		}
		if p.TGChatID != nil {
			if err := h.db.SetSetting("tg_chat_id", strings.TrimSpace(*p.TGChatID)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			tgChanged = true
		}
		if p.TGProxy != nil {
			if err := h.db.SetSetting("tg_proxy", strings.TrimSpace(*p.TGProxy)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			tgChanged = true
		}
		if p.TGEnabled != nil {
			if err := h.db.SetSetting("tg_enabled", strconv.FormatBool(*p.TGEnabled)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			tgChanged = true
		}
		if p.TGEvents != nil {
			raw := strings.ToLower(strings.TrimSpace(*p.TGEvents))
			if raw == "" {
				raw = "all"
			}
			normalized := notify.EventsString(notify.ParseEvents(raw))
			if raw != "all" && raw != "none" && normalized == "none" {
				writeError(w, http.StatusBadRequest, "通知事件只能是 start/pause/resume/stop，或 all / none")
				return
			}
			if normalized == "" {
				normalized = "all"
			}
			if err := h.db.SetSetting("tg_events", normalized); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			tgChanged = true
		}
		if tgChanged && h.notifier != nil {
			h.notifier.SetConfig(h.tgConfig())
		}

		webhookChanged := false
		if p.WebhookEnabled != nil {
			if err := h.db.SetSetting("webhook_enabled", strconv.FormatBool(*p.WebhookEnabled)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			webhookChanged = true
		}
		if p.WebhookURL != nil {
			v := strings.TrimSpace(*p.WebhookURL)
			if v != "" && !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
				writeError(w, http.StatusBadRequest, "Webhook 地址必须以 http:// 或 https:// 开头")
				return
			}
			if err := h.db.SetSetting("webhook_url", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			webhookChanged = true
		}
		if p.WebhookSecret != nil {
			// 空值表示清空；回显的星号占位表示不修改。
			if v := strings.TrimSpace(*p.WebhookSecret); v != maskedSecret {
				if err := h.db.SetSetting("webhook_secret", v); err != nil {
					writeError(w, http.StatusInternalServerError, "save setting failed")
					return
				}
				webhookChanged = true
			}
		}
		if p.WebhookEvents != nil {
			raw := strings.ToLower(strings.TrimSpace(*p.WebhookEvents))
			if raw == "" {
				raw = "all"
			}
			normalized := notify.WebhookEventsString(notify.ParseWebhookEvents(raw))
			if err := h.db.SetSetting("webhook_events", normalized); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			webhookChanged = true
		}
		if p.WebhookToken != nil {
			if v := strings.TrimSpace(*p.WebhookToken); v != "" {
				if err := h.db.SetSetting(ingestWebhookTokenKey, v); err != nil {
					writeError(w, http.StatusInternalServerError, "save setting failed")
					return
				}
			}
		}
		if webhookChanged && h.webhook != nil {
			h.webhook.SetConfig(h.webhookConfig())
		}

		ingestTGChanged := false
		if p.IngestTGEnabled != nil {
			if err := h.db.SetSetting("ingest_tg_enabled", strconv.FormatBool(*p.IngestTGEnabled)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if p.IngestTGMode != nil {
			mode := strings.ToLower(strings.TrimSpace(*p.IngestTGMode))
			if mode != "playback" && mode != "custom" {
				writeError(w, http.StatusBadRequest, "入库通知模式只能是 playback 或 custom")
				return
			}
			if err := h.db.SetSetting("ingest_tg_mode", mode); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if p.IngestTGBotToken != nil {
			if v := strings.TrimSpace(*p.IngestTGBotToken); v != "" && v != maskedSecret {
				if err := h.db.SetSetting("ingest_tg_bot_token", v); err != nil {
					writeError(w, http.StatusInternalServerError, "save setting failed")
					return
				}
				ingestTGChanged = true
			}
		}
		if p.IngestTGChatID != nil {
			if err := h.db.SetSetting("ingest_tg_chat_id", strings.TrimSpace(*p.IngestTGChatID)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if p.IngestTGProxy != nil {
			if err := h.db.SetSetting("ingest_tg_proxy", strings.TrimSpace(*p.IngestTGProxy)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if p.IngestTGDelay != nil {
			v := strings.TrimSpace(*p.IngestTGDelay)
			d, err := time.ParseDuration(v)
			if err != nil || d < 10*time.Second || d > time.Hour {
				writeError(w, http.StatusBadRequest, "入库通知延迟应在 10s 到 1h 之间，例如 3m")
				return
			}
			if err := h.db.SetSetting("ingest_tg_delay", shortDuration(d)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if p.IngestTGMaxWait != nil {
			v := strings.TrimSpace(*p.IngestTGMaxWait)
			d, err := time.ParseDuration(v)
			if err != nil || d < 10*time.Second || d > 24*time.Hour {
				writeError(w, http.StatusBadRequest, "入库通知最长等待应在 10s 到 24h 之间，例如 30m")
				return
			}
			if err := h.db.SetSetting("ingest_tg_max_wait", shortDuration(d)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if p.IngestTGBulkLimit != nil {
			if *p.IngestTGBulkLimit < 1 || *p.IngestTGBulkLimit > 5000 {
				writeError(w, http.StatusBadRequest, "入库通知批量阈值应在 1-5000 之间")
				return
			}
			if err := h.db.SetSetting("ingest_tg_bulk_limit", strconv.Itoa(*p.IngestTGBulkLimit)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			ingestTGChanged = true
		}
		if ingestTGChanged && h.ingestNotifier != nil {
			h.ingestNotifier.SetConfig(h.ingestTGConfig())
		}

		if p.SameStreamMode != nil || p.SameStreamEntries != nil || p.SameStreamHosts != nil || p.SameStreamProbeURL != nil {
			mode, entries, hosts := h.sameStreamConfig()
			probe := h.sameStreamProbeURL()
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
				probe = *p.SameStreamProbeURL
			}
			if err := h.saveSameStreamSettings(mode, strings.Join(entries, ","), strings.Join(hosts, ","), probe); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.ResolveMode != nil || p.DirectMode != nil || p.StreamRequireAuth != nil {
			rm := h.resolveModeLabel()
			dm := h.directModeLabel()
			sa := "0"
			if h.streamAuth.Load() {
				sa = "1"
			}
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
			if err := h.savePlaybackSettings(rm, dm, sa); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.SearchPersonFallback != nil {
			v := "false"
			if *p.SearchPersonFallback {
				v = "true"
			}
			if err := h.db.SetSetting("search_person_fallback", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.SearchPersonMatch != nil {
			mode := strings.ToLower(strings.TrimSpace(*p.SearchPersonMatch))
			switch mode {
			case "off", "exact", "prefix", "contains":
			default:
				writeError(w, http.StatusBadRequest, "invalid SearchPersonMatch")
				return
			}
			if err := h.db.SetSetting("search_person_match", mode); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
			// 兼容老版本面板/脚本：布尔键跟着模式一起更新。
			fallback := "false"
			if mode != "off" {
				fallback = "true"
			}
			if err := h.db.SetSetting("search_person_fallback", fallback); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.SearchMatchOrder != nil {
			order := strings.ToLower(strings.TrimSpace(*p.SearchMatchOrder))
			if order != "title" && order != "person" {
				writeError(w, http.StatusBadRequest, "invalid SearchMatchOrder")
				return
			}
			if err := h.db.SetSetting("search_match_order", order); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.SearchPersonActorOnly != nil {
			v := "false"
			if *p.SearchPersonActorOnly {
				v = "true"
			}
			if err := h.db.SetSetting("search_person_actor_only", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.NextUpIncludeResumable != nil {
			v := "false"
			if *p.NextUpIncludeResumable {
				v = "true"
			}
			if err := h.db.SetSetting("nextup_include_resumable", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.NextUpLookbackDays != nil {
			days := *p.NextUpLookbackDays
			if days < 0 {
				days = 0
			}
			if days > 3650 {
				days = 3650
			}
			if err := h.db.SetSetting("nextup_lookback_days", strconv.Itoa(days)); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if p.SeriesView != nil {
			v := normalizeSeriesView(*p.SeriesView)
			if err := h.db.SetSetting("series_view", v); err != nil {
				writeError(w, http.StatusInternalServerError, "save setting failed")
				return
			}
		}

		if h.scraper != nil {
			if err := h.scraper.SetCredentials(keys, proxy); err != nil {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
		}
		h.log.Info("settings updated", "event", "settings.update")
		w.WriteHeader(http.StatusNoContent)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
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
	if v, err := h.db.GetSetting("tmdb_api_keys"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("tmdb_api_key"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("probe_warmup"); err == nil && v != "" {
		c.Enabled = v == "true" || v == "1"
	}
	if v, err := h.db.GetSetting("probe_scope"); err == nil && v != "" {
		c.Scope = v
	}
	if v, err := h.db.GetSetting("probe_window"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("probe_max_run"); err == nil && v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			c.MaxRun = d
		}
	}
	return c
}

func (h *Handler) directURLConcurrencyValue() int {
	n := h.cfg.DirectURLConcurrency
	if v, err := h.db.GetSetting("direct_url_concurrency"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("background_concurrency"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("playback_reserve"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("upstream_concurrency"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("segment_extract"); err == nil && v != "" {
		return v == "true" || v == "1"
	}
	return h.cfg.SegmentExtract
}

func (h *Handler) segmentScopeValue() string {
	if v, err := h.db.GetSetting("segment_scope"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("segment_concurrency"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("segment_prefer_low_bitrate"); err == nil && v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return h.cfg.SegmentPreferLowBitrate
}

func (h *Handler) segmentAutoAfter() time.Duration {
	if v, err := h.db.GetSetting("segment_auto_after"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("segment_external_enabled"); err == nil && v != "" {
		return v == "true" || v == "1"
	}
	return h.cfg.SegmentExternalEnabled
}

func (h *Handler) segmentExternalKey() string {
	if v, err := h.db.GetSetting("segment_external_key"); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(h.cfg.SegmentExternalAPIKey)
}

func (h *Handler) segmentExternalRefreshDays() int {
	n := h.cfg.SegmentExternalRefreshDays
	if v, err := h.db.GetSetting("segment_external_refresh_days"); err == nil && v != "" {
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
	if v, err := h.db.GetSetting("probe_ingest_max"); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return h.cfg.ProbeIngestMax
}

func (h *Handler) probeRecentDaysValue() int {
	if v, err := h.db.GetSetting("probe_recent_days"); err == nil && v != "" {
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
