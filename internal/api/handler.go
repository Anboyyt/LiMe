package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/activity"
	"lime/internal/config"
	"lime/internal/dto"
	"lime/internal/library"
	"lime/internal/notify"
	"lime/internal/probe"
	"lime/internal/scrape"
	"lime/internal/store"
	"lime/internal/upstream"
	"lime/internal/webui"
)

// realtimeMonitor 是面板实时监控开关需要的最小接口。
type realtimeMonitor interface {
	Enabled() bool
	SetEnabled(bool) error
	WatchDirs() int
}

type Handler struct {
	cfg      config.Config
	db       *store.DB
	log      *slog.Logger
	scanner  *library.Scanner
	scraper  *scrape.Scraper
	realtime realtimeMonitor
	prober   *probe.Prober
	// ctx 是进程级上下文：等待全局门（封面、备份等）派生自它，停机时可取消。
	ctx context.Context
	// 访问 115/PanSave 的全局硬上限，和探测、片头片尾共用。
	limiter  *upstream.Limiter
	sessions *sessionHub
	notifier *notify.Telegram
	// ingestNotifier 独立于播放通知：可以复用同一个 Bot，也可以单独配置。
	ingestNotifier *notify.Telegram
	// webhook 把播放/入库/扫描事件 POST 到用户配置的地址。
	webhook *notify.Webhook

	// 播放通知去重：同一会话同一事件短时间内只推一次。
	notifyMu   sync.Mutex
	notifySeen map[string]time.Time

	// 最近活动刷库节流：用户 / token 各自 5 分钟最多写一次，
	// 避免播放进度上报把 SQLite 写锁打满。
	activityMu   sync.Mutex
	activitySeen map[string]time.Time

	// 入库刷新串行化：PanSave/Webhook 回调可能同时来，扫描本身很重，
	// 并发跑多份没有意义，还容易把 SQLite 写锁打满。回调先合并进
	// ingestPending，由单个 worker 顺序消费，避免直接回 429 丢更新。
	ingestMu      sync.Mutex
	ingestPending []string
	ingestSource  string
	ingestRunning bool

	// ingestScrapeQ / ingestProbeQ 合并入库后的精准刮削与即时探测。
	ingestScrapeQ *idBatchQueue
	ingestProbeQ  *idBatchQueue

	// 入库通知失败退避：按组记录连续失败次数和下次重试时间，
	// Telegram/Webhook 不可用时不再每 30 秒把同一批条目刷一遍。
	ingestRetryMu sync.Mutex
	ingestRetry   map[string]ingestRetryState

	// 入站 Webhook 连续输错 token 的节流状态。
	ingestAuthMu    sync.Mutex
	ingestAuthFails int
	ingestAuthAt    time.Time

	// 访问控制规则：保存后整体替换指针，中间件只读。
	accessRules atomic.Pointer[accessRules]
	// 管理员身份缓存，避免每个请求都查一次 token。
	adminMu    sync.Mutex
	adminCache map[string]adminCacheEntry

	// 片源展示名格式（系统 → 播放 → 片源名称），保存后即时生效。
	sourceNameFormat atomic.Pointer[sourceNameFormat]

	// 播放开关的运行时值：面板可改、即时生效。用 atomic 是因为 stream
	// 热路径会读，不能每次拿锁。启动时用环境变量的值兜底。
	resolveRedirect  atomic.Bool
	resolveAuto      atomic.Bool
	playbackDirect   atomic.Bool
	playbackDirectAt atomic.Bool
	streamAuth       atomic.Bool
	// 杜比视界 VideoRange 是否对所有客户端都按 Emby 口径输出 DOVI。
	// 默认 false：仅 /emby 前缀或 Emby UA 走 DOVI，其余保持 Jellyfin 的 HDR + 细分类型。
	doviRangeAll atomic.Bool

	// 同一设备同一视频短时间内重复 PlaybackInfo 时复用会话 ID。
	// PanSave 的副本分配按播放会话区分，每次都换 ID 会不停复制新文件。
	playSessionMu sync.Mutex
	playSessions  map[string]playSessionEntry

	// 进度上报兜底探测的节流：同一片源 5 分钟内只查库/入队一次。
	probePlayedMu sync.Mutex
	probePlayedAt map[string]time.Time

	// Sessions 快照短缓存：WebSocket 订阅者每个心跳都会推一次快照，
	// 多个客户端同时在线时共用一次查库结果；进度写入后主动失效。
	sessionSnapMu sync.Mutex
	sessionSnap   []*dto.SessionInfoDto
	sessionSnapAt time.Time

	// PlaybackInfo 响应短缓存。外网走 Cloudflare 时单次往返 1~2 秒，
	// 客户端起播前往往连发多次，命中缓存能省掉重复的隧道往返。
	pbCacheMu sync.Mutex
	pbCache   map[string]pbCacheEntry

	// 多人同播（PanSave 115 复制）运行时配置，面板可改，热生效。
	sameMu      sync.RWMutex
	sameMode    string   // auto / on / off
	sameEntries []string // 反代入口，如 http://192.0.2.10:1886
	sameHosts   []string // PanSave 反代的公网域名
	sameProbe   string   // 公网测试地址，可带端口，如 https://ps.example.com:50021
	// 最近见过的 Host / X-Forwarded-Host，面板里给用户勾选，避免手敲。
	hostSeenMu sync.Mutex
	hostSeen   map[string]time.Time

	// 播放卡顿监控：按 PlaySessionId 记录上次进度和告警时间。
	stallMu    sync.Mutex
	stallWatch map[string]*stallState
	// 卡顿阈值运行时可在面板调整。
	stallCfgMu    sync.RWMutex
	stallAfter    time.Duration
	stallCooldown time.Duration

	// auto 跟跳的熔断：连续失败几次后暂停解析，避免 PanSave 挂了时
	// 每个新地址都先等超时再回退。
	resolveMu           sync.Mutex
	resolveFails        int
	resolveBlockedUntil time.Time

	// 全库统计要扫几十万行；概览/媒体库/系统页来回切时复用 60 秒。
	// 过期后先返回旧值并后台单飞刷新（stale-while-revalidate），
	// 避免管理员空闲后首次打开面板同步扫全库卡 2-3 秒。
	statsMu         sync.Mutex
	statsCache      *store.Stats
	statsCacheAt    time.Time
	statsRefreshing bool
	statsGen        uint64

	// 最近一次管理员接口调用时间（UnixNano）。没人开运维面板时，
	// 后台的 45s/50s 全库统计轮询直接跳过，避免空转扫 30 万行。
	adminActiveNano atomic.Int64

	// 刮削失败汇总（按类型计数 + 存量缺图）也要扫全库，缓存 60 秒；
	// 过期同样先回旧值后台刷新。
	failureMu         sync.Mutex
	failureCache      map[string]int
	failureHealth     store.ScrapeHealth
	failureAt         time.Time
	failureRefreshing bool
	failureGen        uint64
	dupCount          int
	dupAt             time.Time

	// 筛选面板缓存（Genres / Years / Ratings），按可见库集合缓存。
	filterMu       sync.Mutex
	filterCache    map[string]filterCacheEntry
	filterInflight map[string]bool

	healthMu      sync.Mutex
	healthAlertAt map[string]time.Time
	// /health/deep 的 DB 探测单飞：同一时刻只跑一个 SELECT 1。
	// 并发健康检查共享同一个探测结果；探测卡在 SQLite 里时后续请求等满
	// 自己的超时后判 degraded，不再新建查询、也不会立刻误报。
	dbPingMu   sync.Mutex
	dbPingCall *dbPingCall

	// SegmentPendingCount 会扫 26 万条目；设置页每次打开都查会卡 1-2 秒。
	// 缓存 5 分钟，过期后后台刷新，页面先拿旧值。
	segmentPendingMu       sync.Mutex
	segmentPending         int
	segmentPendingAt       time.Time
	segmentPendingInflight bool

	// 按库片头片尾规则。保存后重载；列表/详情只读，避免逐条查库。
	segmentRules atomic.Pointer[map[string]store.LibrarySegmentRule]

	serverID  string
	startedAt time.Time

	// personDL 给演员头像下载去重：同一演员并发请求只下一次 TMDB。
	personMu   sync.Mutex
	personDL   map[string]*personDownload
	personHTTP *http.Client

	// 待探测片源计数在后台刷新，避免设置页每次请求都扫 29 万行。
	probeCountsMu sync.RWMutex
	probeCounts   [4]int // [0]=全部 [1]=收藏 [2]=收藏+在追 [3]=收藏+在追+最近入库

	backupMu     sync.Mutex
	backupQueued atomic.Bool

	loginLimiter *loginLimiter

	// 追剧日历后台刷新：同一时间只跑一轮，避免打开页面反复打 TMDB。
	calendarMu      sync.Mutex
	calendarRunning bool

	// 一起看（网页观影室）的房间中心；只存内存。
	together     *togetherHub
	togetherOnce sync.Once
}

type personDownload struct {
	done chan struct{}
	err  error
}

// refreshProbeCountsOnce 刷新一次待探测数量（modernc 扫描较慢，不能放在请求里）。
func (h *Handler) refreshProbeCountsOnce() {
	days := h.probeRecentDaysValue()
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	total, fav, watching, recent := h.db.ProbePendingCounts(context.Background(), since)
	h.probeCountsMu.Lock()
	h.probeCounts = [4]int{total, fav, watching, recent}
	h.probeCountsMu.Unlock()
}

// runOpsSnapshot 统一刷新运维面板用到的全库统计快照。
// 原来 stats / 待处理 / 探测计数 / 待分析计数各自起循环，管理员打开页面时
// 会在不同时间反复扫大表；现在合并成一个心跳，无人看面板时全部跳过。
func (h *Handler) runOpsSnapshot() {
	// 启动后错开预热，避免多个全表查询同时把 SQLite 页缓存填满。
	time.Sleep(5 * time.Second)
	h.refreshStats()
	time.Sleep(3 * time.Second)
	h.refreshAttentionCache()
	time.Sleep(12 * time.Second)
	h.refreshProbeCountsOnce()
	h.segmentPendingCached()
	lastProbe := time.Now()
	ticker := time.NewTicker(45 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if !h.adminRecentlyActive(time.Now()) {
			continue
		}
		h.refreshStats()
		h.refreshAttentionCache()
		if time.Since(lastProbe) >= 10*time.Minute {
			h.refreshProbeCountsOnce()
			lastProbe = time.Now()
		}
		h.segmentPendingCached()
	}
}

func (h *Handler) probeCountsSnapshot() (total, favorites, watching, watchingRecent int) {
	h.probeCountsMu.RLock()
	c := h.probeCounts
	h.probeCountsMu.RUnlock()
	return c[0], c[1], c[2], c[3]
}

func New(cfg config.Config, db *store.DB, log *slog.Logger, scanner *library.Scanner, scraper *scrape.Scraper, realtime realtimeMonitor) (http.Handler, *Handler, error) {
	serverID, err := db.ServerID(context.Background())
	if err != nil {
		return nil, nil, err
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 8
	if cfg.TMDBProxy != "" {
		if u, err := url.Parse(cfg.TMDBProxy); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}

	limiter := upstream.New(cfg.UpstreamConcurrency, cfg.PlaybackReserve, activity.Active)
	h := &Handler{
		cfg:        cfg,
		personHTTP: &http.Client{Timeout: 20 * time.Second, Transport: tr},
		db:         db,
		log:        log.With("component", "api"),
		scanner:    scanner,
		scraper:    scraper,
		realtime:   realtime,
		prober:     probe.New(cfg, db, log),
		limiter:    limiter,
		sessions:   newSessionHub(),
		together:   newTogetherHub(),
		serverID:   serverID,
		startedAt:  time.Now(),

		adminCache:   make(map[string]adminCacheEntry, 8),
		activitySeen: make(map[string]time.Time, 8),
		loginLimiter: newLoginLimiter(),
	}
	// 面板里保存的 Telegram 设置优先于环境变量；worker 常驻，改配置即时生效。
	h.loadStallSettings()
	h.loadSameStreamSettings()
	// 播放开关先取环境变量的值，面板里存过的再覆盖。
	h.resolveRedirect.Store(cfg.ResolveRedirect)
	h.resolveAuto.Store(cfg.ResolveRedirectAuto)
	h.playbackDirect.Store(cfg.PlaybackDirectURL)
	h.playbackDirectAt.Store(cfg.PlaybackDirectURLAuto)
	h.streamAuth.Store(cfg.StreamRequireAuth)
	h.loadPlaybackSettings()
	h.loadSourceNameFormat()
	h.loadSegmentRules()
	h.prober.SetUpstreamLimiter(limiter)
	h.limiter.SetLimits(h.upstreamConcurrencyValue(), h.playbackReserveValue())
	h.prober.SetConcurrency(h.backgroundConcurrencyValue(), h.playbackReserveValue())
	h.reloadGeo()
	h.loadAccessControl()
	SetTrustedProxies(cfg.TrustedProxies)
	h.log.Info("playback acceleration", "event", "startup.playback",
		"resolve", h.resolveModeLabel(),
		"direct_stream_url", h.directModeLabel(),
		"stream_auth", h.streamAuth.Load())
	// 全库统计/待处理/探测/待分析计数的后台刷新统一在一个循环里。
	go h.runOpsSnapshot()
	// 筛选选项首次聚合要扫全库（约 0.8s）；错开启动统计后后台预热。
	go func() {
		time.Sleep(8 * time.Second)
		h.prewarmFilterOptions()
	}()
	if h.scraper != nil {
		go func() {
			time.Sleep(5 * time.Second)
			_, _ = h.scraper.StorageStats()
		}()
	}
	// 入库合并队列：刮削等 3 秒合并连续批次，探测等 1 秒尽快开始。
	h.ingestScrapeQ = newIDBatchQueue(3*time.Second, func(ids []string) {
		if h.scraper == nil || !h.scraper.Enabled() {
			return
		}
		n, err := h.scraper.ScrapeItemsAuto(ids)
		if err != nil {
			h.log.Debug("ingest scrape skipped", "items", len(ids), "err", err)
			return
		}
		h.log.Info("ingest scrape done", "items", len(ids), "scraped", n)
	})
	h.ingestProbeQ = newIDBatchQueue(time.Second, func(ids []string) {
		if h.prober == nil {
			return
		}
		for i, id := range ids {
			if i >= 40 {
				break
			}
			h.prober.PrefetchExternalItem(id)
		}
		h.prober.WarmIngestedItems(ids)
	})
	h.notifier = notify.New(h.tgConfig(), log)
	h.ingestNotifier = notify.New(h.ingestTGConfig(), log)
	h.webhook = notify.NewWebhook(h.webhookConfig(), log)
	go h.runIngestNotifier()
	// 面板里保存的夜间探测设置优先于环境变量。
	// 探测暂停是持久状态：容器重启后保持暂停，直到面板点「继续」。
	if v, err := h.db.GetSetting(context.Background(), "probe_paused"); err == nil && (v == "true" || v == "1") {
		h.prober.SetPaused(true)
	}
	h.prober.StartWarmup(h.warmupConfig())
	go h.runHealthMonitor()
	h.prober.SetSegmentsEnabled(h.segmentExtractEnabled())
	go h.runLoginLogPrune()

	appFS, err := webui.AppFS()
	if err != nil {
		return nil, nil, err
	}
	return h.routes(appFS), h, nil
}

// Shutdown 停止 API 层的后台任务，确保在数据库关闭之前退出。
// SetContext 设置进程级上下文（停机时取消等待全局门的任务）。nil 视为 Background。
func (h *Handler) SetContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	h.ctx = ctx
}

// baseCtx 返回进程级上下文；未设置时为 Background。
func (h *Handler) baseCtx() context.Context {
	if h.ctx == nil {
		return context.Background()
	}
	return h.ctx
}

// Shutdown 停止后台探测并等待在跑任务退出。
func (h *Handler) Shutdown(ctx context.Context) error {
	if h == nil || h.prober == nil {
		return nil
	}
	return h.prober.Shutdown(ctx)
}

// QueueIngestProbe 实时监控发现新条目后立即排队探测/片段分析，
// 不再等夜间探测窗口。保留给旧调用方，内部走合并队列。
func (h *Handler) QueueIngestProbe(ids []string) {
	if h == nil || h.prober == nil {
		return
	}
	if h.ingestProbeQ != nil {
		h.ingestProbeQ.Enqueue(ids)
		return
	}
	n := 0
	for _, id := range ids {
		if n >= 40 {
			break
		}
		h.prober.PrefetchExternalItem(id)
		n++
	}
	h.prober.WarmIngestedItems(ids)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	// 不要转义 & < >，保持 URL 原样，避免个别客户端解析异常。
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(message))
}

func (h *Handler) userDto(u *store.User) *dto.UserDto {
	policy := dto.DefaultPolicy(u.IsAdmin)
	policy.IsDisabled = u.IsDisabled
	policy.EnableContentDownloading = u.AllowDownload && h.downloadEnabled()
	policy.EnableMediaPlayback = u.AllowPlayback
	if u.Passwordless {
		// 无密码账号只允许 IPv4 局域网，语义上等同于关闭远程访问。
		policy.EnableRemoteAccess = false
	}
	if u.MaxParentalRating > 0 {
		v := u.MaxParentalRating
		policy.MaxParentalRating = &v
	}

	cfg := dto.DefaultUserConfiguration()
	// Jellyfin 客户端按它决定是否显示「合集」入口；与总开关保持一致。
	cfg.DisplayCollectionsView = h.collectionsEnabled()
	d := &dto.UserDto{
		Name:                      u.Name,
		ServerId:                  h.serverID,
		Id:                        u.ID,
		HasPassword:               u.PasswordHash != "",
		HasConfiguredPassword:     u.PasswordHash != "",
		HasConfiguredEasyPassword: false,
		EnableAutoLogin:           false,
		Configuration:             cfg,
		Policy:                    policy,
	}
	if u.LastLoginAt != nil {
		d.LastLoginDate = u.LastLoginAt.UTC().Format(time.RFC3339Nano)
	}
	return d
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// adminIdleRefreshWindow：管理员面板超过这么久没请求就不再后台刷新统计。
const adminIdleRefreshWindow = 2 * time.Minute

// markAdminActive 记录运维面板正在使用（在 requireAdmin 通过后调用）。
func (h *Handler) markAdminActive() {
	h.adminActiveNano.Store(time.Now().UnixNano())
}

// adminRecentlyActive 判断最近是否有管理员面板请求，用于跳过无人时的全库统计。
func (h *Handler) adminRecentlyActive(now time.Time) bool {
	ns := h.adminActiveNano.Load()
	if ns == 0 {
		return false
	}
	return now.Sub(time.Unix(0, ns)) < adminIdleRefreshWindow
}
