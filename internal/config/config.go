package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultVersion 伪装成 Jellyfin 版本号，部分客户端会做最低版本校验。
//
// 必须 ≥12.0.0：Flow 等基于 jellyfin-sdk-kotlin 1.9+ 的客户端把
// minimumServerVersion 定在 12.0.0，报 10.10.x 会直接提示「版本太低」拒绝连接。
// 官方 Android TV 0.20+ 也要求 ≥10.11，12.0.0 同时满足。
// 注意格式必须是 3 段纯数字（12.0 / 12 会被 Kotlin SDK 判为无法解析）。
const DefaultVersion = "12.0.0"

type Config struct {
	ServerName string
	HTTPAddr   string
	DataDir    string
	DBPath     string
	AdminUser  string
	AdminPass  string
	Version    string

	// STRM 302 地址改写（M3 使用）
	RewriteEnabled bool
	RewriteFrom    string
	RewriteLocal   string
	RewritePublic  string

	// 播放端点是否强制校验 token。默认关闭以最大兼容各类播放器；
	// 对外网暴露时建议打开。
	StreamRequireAuth bool

	// 是否把 API 请求记录到 Info 日志（排查第三方集成用，跳过图片/静态资源）。
	HTTPLog bool

	// 直链预热和后台任务的并发预算。播放时给前台预留 PlaybackReserve 个并发。
	DirectURLConcurrency  int
	BackgroundConcurrency int
	PlaybackReserve       int
	// 访问 115/PanSave 的总并发硬上限。直链预热、探测、指纹和播放解析共用。
	UpstreamConcurrency int

	// 日志级别（debug/info/warn/error）和落盘轮转。文件日志用于面板导出诊断包，
	// 进程重启后仍然保留；stdout 继续给 docker logs。
	LogLevel  string
	LogDir    string
	LogFileMB int
	LogKeep   int

	// 单次列表查询最多返回多少条。防止客户端不带 Limit 时把 26 万条
	// 一次性塞进内存/响应（实测 179MB / 15s）。TotalRecordCount 仍是全量。
	MaxItems int

	// MediaSource.Path 使用这个上游地址（例如 http://192.0.2.133:886）。
	// PanSave 反代需要探测上游的 302；如果返回公网地址会打回反代自身形成回环。
	// 留空则沿用请求的 Host（适合客户端直连 LiMe）。
	InternalURL string

	// MediaSources[].Path 是否返回 STRM 里的原始地址（按 rewrite 规则改写 host）。
	// PanSave 的 Emby 反代靠观察 Item 详情的 media_source_path 判断片源是不是
	// 它自己生成的 /strm 地址，只有那种形状才会启用 115 复制同播；返回 LiMe
	// 的 /Videos/... 会被当成普通外部 HTTP 源，多人同播时第二条直链照旧 403。
	//
	// auto（默认）：请求带 X-Forwarded-Host 且是内网地址时启用，也就是走
	// PanSave 反代端口进来的才开；Cloudflare 隧道那种公网域名访问保持原行为。
	// true / false 强制开关。
	MediaPathStrm string

	// ProxyHosts 是 PanSave Emby 反代的公网域名（逗号分隔，如
	// ps.example.com）。内网地址靠私有网段判断，公网域名只能显式列出；
	// 命中时 MediaPathStrm 同样按代理场景处理。
	ProxyHosts []string

	// 返回 302 前先跟随一次上游跳转（PanSave → 云盘 CDN），
	// 把最终 CDN 地址交给客户端。适用于只暴露 PanSave 反代、没有公网
	// PanSave 直链域名的部署。
	ResolveRedirect bool
	// ResolveRedirect 是 auto 模式：默认开启，但有短超时和失败回退，
	// 不会因为 PanSave 慢/连不上把起播卡死。
	ResolveRedirectAuto bool

	// PlaybackInfo 里直接把解析后的 CDN 直链写进 DirectStreamUrl。
	// VidHub 这类优先读 DirectStreamUrl 的播放器会跳过 LiMe 的 302 一跳，
	// 起播少的是一次公网往返。115 直链和请求 UA 绑定、有效期约两周，
	// 因此只对当前播放器 UA 解析，失败时保留 LiMe 地址。
	PlaybackDirectURL bool
	// PlaybackDirectURLAuto 是 auto 模式：只对会用 DirectStreamUrl 的
	// 客户端预解析，其余客户端保持 LiMe 地址，不额外等解析。
	PlaybackDirectURLAuto bool
	// DirectURLClients 是会用 DirectStreamUrl 起播的客户端 UA 关键字
	// （逗号分隔、小写匹配）。留空时用内置的 vidhub/senplayer/yamby/
	// infuse/fileball。
	DirectURLClients []string

	// Yamby 对 302 跳转兼容性差时，可把它的视频流改成服务端中转。
	// 媒体轨道（尤其是内嵌封面）修正后 302 已能正常播放，默认关闭；
	// 打开后视频流量会经过 NAS，外网上行不足时不要开。
	ProxyYamby bool

	// 代理播放时预取文件头/尾到本地，减少从 115 CDN 反复读索引的等待。
	// StreamCacheMB 是每个片源的头部缓存大小，0 表示关闭；尾部固定 2MB。
	StreamCacheMB    int
	StreamCacheMaxMB int

	// 客户端下载/离线缓存：redirect 直接 302 到 CDN，proxy 由 LiMe 中转字节，
	// off 关闭下载入口。默认 redirect，不占服务端带宽。
	DownloadMode string

	// SQLite 每个连接的页缓存（MB）和 mmap 大小（MB）。默认 32/256，
	// 8 个连接合计最多 256MB；内存紧张时可调小，首页并发查询多时可适当调大。
	SQLiteCacheMB int
	SQLiteMmapMB  int

	// Libraries 为空时，启动阶段会按挂载点自动探测建库。
	Libraries []LibrarySpec
	// 面板里新建库时允许的容器内根路径。留空表示自动：已建库路径 +
	// 实际存在的 /strm、/media。
	LibraryRoots []string

	// 启动时是否全量扫描；大库（几十万 STRM）可以关掉，改用定时或手动刷新。
	ScanOnStart bool
	// 周期性重扫间隔，0 表示不启用，例如 "6h"。
	ScanInterval time.Duration
	// 每天固定时间做增量扫描，格式 "HH:MM"（容器本地时区），空表示不启用。
	ScanDailyAt string
	// 每天固定时间做 TMDB 刮削，格式 "HH:MM"，空表示不启用（面板设置优先）。
	ScrapeDailyAt string
	// 实时监控媒体库目录（类似 Emby 的实时监控）：新 .strm 出现后增量解析。
	RealtimeMonitor bool

	// ---- 媒体信息探测（ffprobe 远程探测）----
	ProbeEnabled bool
	ProbeWorkers int
	ProbeTimeout time.Duration
	// PlaybackInfo 里最多同步等探测多久（首次播放会稍慢，0 = 完全异步）
	ProbeSyncWait time.Duration
	// 夜间补探测（让第一次起播不用现等 ffprobe）。
	ProbeWarmup      bool
	ProbeWarmupLimit int
	// 夜间探测范围：favorites（收藏）/ watching（收藏+在追）/ watching_recent（收藏+在追+最近 N 天入库）/
	// recent（最近 N 天+进度）/ all（全库）
	ProbeScope string
	// 夜间探测时间窗 "HH:MM-HH:MM"；空或格式错误回退默认窗口，all 表示全天
	ProbeWindow string
	// 每次激活后最长连续运行时长，0 表示跑到窗口结束
	ProbeMaxRun time.Duration
	// 单批入库超过这个片源数时不在入库时立即探测，交给夜间探测/播放触发。
	// 0 表示不限制（兼容旧部署）。
	ProbeIngestMax int
	// recent 范围的天数，默认 30。
	ProbeRecentDays int
	// 片头片尾提取：章节随探测免费获取，回填补齐存量。
	SegmentExtract bool
	// 片段回填范围：favorites / watching / recent / all
	SegmentScope string
	// 单集累计播放多久后自动补整部剧的片段，0 表示关闭。
	SegmentAutoAfter time.Duration
	// 指纹分析并发数：每集头尾同时下载的 ffmpeg 数量（1-8）。
	SegmentConcurrency int
	// 指纹分析优先选体积最小的片源：同集多版本时相当于低码率优先。
	SegmentPreferLowBitrate bool
	// 外部片头片尾库（TheIntroDB）：免下载填充标记，未命中再回退章节/指纹。
	SegmentExternalEnabled bool
	SegmentExternalAPIKey  string
	// 外部标记刷新天数；0 表示永久缓存。
	SegmentExternalRefreshDays int
	// 播放卡顿告警：未暂停时进度超过这么久没前进就推 Telegram；0 关闭。
	StallAlertAfter time.Duration
	// 同一播放会话两次卡顿告警的最小间隔。
	StallAlertCooldown time.Duration
	// 背景图原图回填的并发数
	BackdropWorkers int

	// 每日数据库备份时间（HH:MM，空表示关闭）与保留份数
	BackupDailyAt string
	BackupKeep    int
	// 备份输出目录，空表示写在 DataDir 下。面板里的 backup_dir 设置优先。
	BackupDir string

	// ---- TMDB 刮削（M4）----
	TMDBAPIKey    string
	TMDBAPIKeys   []string
	TMDBLanguage  string
	TMDBBaseURL   string
	TMDBImageBase string
	TMDBProxy     string

	// ---- 访问控制 ----
	// GeoIPDir 存放 ip2region 的 v4/v6 xdb 文件，空表示 data/geoip。
	GeoIPDir string
	// TrustedProxies 是可信反向代理的 IP/CIDR 列表（逗号分隔）。留空时
	// 沿用旧行为：连接来自私网就信任转发头；公网直连一律不信任。
	// 走 frp/nginx 等本地转发时建议显式列出代理地址，避免外部伪造转发头。
	TrustedProxies []string

	// ---- Telegram 播放通知 ----
	// Token/ChatID 也可在面板里配置（数据库优先于环境变量）。
	TelegramToken  string
	TelegramChatID string
	TelegramProxy  string
	TelegramNotify bool
	// 需要推送的事件，逗号分隔：start,pause,resume,stop
	TelegramEvents string
}

type LibrarySpec struct {
	Name string
	// Path 是单路径写法；多路径时等于 Paths[0]，保留给旧代码和日志使用。
	Path string
	// Paths 是一个库包含的多个互不包含的目录。多块盘分别挂到
	// /media/<名字> 后，用 "媒体库|/strm,/media/*|mixed" 就能并成一个库。
	Paths []string
	Kind  string // movies | tvshows | mixed | auto
}

func Load() Config {
	resolveRedirect, resolveAuto := getboolAuto("LIME_RESOLVE_REDIRECT")
	playbackDirect, playbackDirectAuto := getboolAuto("LIME_PLAYBACK_DIRECT_URL")
	cfg := Config{
		ServerName:                 getenv("LIME_SERVER_NAME", "LiMe"),
		HTTPAddr:                   getenv("LIME_HTTP_ADDR", ":886"),
		DataDir:                    getenv("LIME_DATA_DIR", "./data"),
		DBPath:                     os.Getenv("LIME_DB_PATH"),
		AdminUser:                  getenv("LIME_ADMIN_USER", "Lime"),
		AdminPass:                  getenv("LIME_ADMIN_PASSWORD", "change-me"),
		Version:                    getenv("LIME_VERSION", DefaultVersion),
		RewriteEnabled:             getbool("LIME_REWRITE_ENABLED", false),
		RewriteFrom:                os.Getenv("LIME_REWRITE_FROM"),
		RewriteLocal:               os.Getenv("LIME_REWRITE_LOCAL"),
		RewritePublic:              os.Getenv("LIME_REWRITE_PUBLIC"),
		StreamRequireAuth:          getbool("LIME_STREAM_REQUIRE_AUTH", false),
		HTTPLog:                    getbool("LIME_HTTP_LOG", false),
		DirectURLConcurrency:       getint("LIME_DIRECT_URL_CONCURRENCY", 4),
		BackgroundConcurrency:      getint("LIME_BACKGROUND_CONCURRENCY", 4),
		PlaybackReserve:            getint("LIME_PLAYBACK_RESERVE", 2),
		UpstreamConcurrency:        getint("LIME_UPSTREAM_CONCURRENCY", 6),
		LogLevel:                   getenv("LIME_LOG_LEVEL", "info"),
		LogDir:                     strings.TrimSpace(os.Getenv("LIME_LOG_DIR")),
		LogFileMB:                  getint("LIME_LOG_FILE_MB", 16),
		LogKeep:                    getint("LIME_LOG_KEEP", 5),
		MaxItems:                   getint("LIME_MAX_ITEMS", 20000),
		InternalURL:                strings.TrimRight(os.Getenv("LIME_INTERNAL_URL"), "/"),
		MediaPathStrm:              strings.ToLower(strings.TrimSpace(getenv("LIME_MEDIA_PATH_STRM", "auto"))),
		ProxyHosts:                 splitClients(os.Getenv("LIME_PROXY_HOSTS")),
		ResolveRedirect:            resolveRedirect,
		ResolveRedirectAuto:        resolveAuto,
		PlaybackDirectURL:          playbackDirect,
		PlaybackDirectURLAuto:      playbackDirectAuto,
		DirectURLClients:           splitClients(os.Getenv("LIME_DIRECT_URL_CLIENTS")),
		ProxyYamby:                 getbool("LIME_YAMBY_PROXY", false),
		StreamCacheMB:              getint("LIME_STREAM_CACHE_MB", 0),
		StreamCacheMaxMB:           getint("LIME_STREAM_CACHE_MAX_MB", 4096),
		DownloadMode:               normalizeDownloadMode(os.Getenv("LIME_DOWNLOAD_MODE")),
		SQLiteCacheMB:              getint("LIME_SQLITE_CACHE_MB", 32),
		SQLiteMmapMB:               getint("LIME_SQLITE_MMAP_MB", 256),
		Libraries:                  parseLibraries(os.Getenv("LIME_LIBRARIES")),
		LibraryRoots:               parseRoots(os.Getenv("LIME_LIBRARY_ROOTS")),
		ScanOnStart:                getbool("LIME_SCAN_ON_START", true),
		ScanInterval:               getduration("LIME_SCAN_INTERVAL", 0),
		ScanDailyAt:                strings.TrimSpace(os.Getenv("LIME_SCAN_DAILY_AT")),
		ScrapeDailyAt:              strings.TrimSpace(os.Getenv("LIME_SCRAPE_DAILY_AT")),
		RealtimeMonitor:            getbool("LIME_REALTIME_MONITOR", true),
		ProbeEnabled:               getbool("LIME_PROBE_ENABLED", true),
		ProbeWorkers:               getint("LIME_PROBE_WORKERS", 2),
		ProbeTimeout:               getduration("LIME_PROBE_TIMEOUT", 30*time.Second),
		ProbeSyncWait:              getduration("LIME_PROBE_SYNC_WAIT", 3*time.Second),
		ProbeWarmup:                getboolAny(true, "LIME_PROBE_NIGHTLY_ENABLED", "LIME_PROBE_WARMUP"),
		ProbeWarmupLimit:           getintAny(200, "LIME_PROBE_NIGHTLY_BATCH", "LIME_PROBE_WARMUP_LIMIT"),
		ProbeScope:                 getenvAny("recent", "LIME_PROBE_NIGHTLY_SCOPE", "LIME_PROBE_SCOPE"),
		ProbeWindow:                getenvAny("03:00-09:00", "LIME_PROBE_NIGHTLY_WINDOW", "LIME_PROBE_WINDOW"),
		ProbeMaxRun:                getdurationAny(0, "LIME_PROBE_NIGHTLY_MAX_RUN", "LIME_PROBE_MAX_RUN"),
		ProbeIngestMax:             getNonNegIntAny(0, "LIME_PROBE_INGEST_MAX"),
		ProbeRecentDays:            getNonNegIntAny(30, "LIME_PROBE_RECENT_DAYS"),
		SegmentExtract:             getbool("LIME_SEGMENT_EXTRACT", true),
		SegmentScope:               getenv("LIME_SEGMENT_SCOPE", "active"),
		SegmentAutoAfter:           getduration("LIME_SEGMENT_AUTO_AFTER", 10*time.Minute),
		SegmentConcurrency:         getint("LIME_SEGMENT_CONCURRENCY", 2),
		SegmentPreferLowBitrate:    getbool("LIME_SEGMENT_PREFER_LOW_BITRATE", true),
		SegmentExternalEnabled:     getbool("LIME_SEGMENT_EXTERNAL_ENABLED", true),
		SegmentExternalAPIKey:      strings.TrimSpace(os.Getenv("LIME_SEGMENT_EXTERNAL_API_KEY")),
		SegmentExternalRefreshDays: getNonNegIntAny(30, "LIME_SEGMENT_EXTERNAL_REFRESH_DAYS"),
		StallAlertAfter:            getduration("LIME_STALL_ALERT_AFTER", 2*time.Minute),
		StallAlertCooldown:         getduration("LIME_STALL_ALERT_COOLDOWN", 10*time.Minute),
		BackdropWorkers:            getint("LIME_BACKDROP_WORKERS", 5),
		BackupDailyAt:              getenv("LIME_BACKUP_DAILY_AT", "01:30"),
		BackupKeep:                 getint("LIME_BACKUP_KEEP", 3),
		BackupDir:                  strings.TrimSpace(os.Getenv("LIME_BACKUP_DIR")),
		TMDBAPIKey:                 strings.TrimSpace(os.Getenv("LIME_TMDB_API_KEY")),
		TMDBAPIKeys:                parseKeys(os.Getenv("LIME_TMDB_API_KEYS")),
		TMDBLanguage:               getenv("LIME_TMDB_LANGUAGE", "zh-CN"),
		TMDBBaseURL:                getenv("LIME_TMDB_BASE_URL", "https://api.themoviedb.org/3"),
		TMDBImageBase:              getenv("LIME_TMDB_IMAGE_BASE", "https://image.tmdb.org/t/p"),
		TMDBProxy:                  strings.TrimSpace(os.Getenv("LIME_TMDB_PROXY")),
		GeoIPDir:                   strings.TrimSpace(os.Getenv("LIME_GEOIP_DIR")),
		TrustedProxies:             splitClients(os.Getenv("LIME_TRUSTED_PROXIES")),
		TelegramToken:              strings.TrimSpace(os.Getenv("LIME_TG_BOT_TOKEN")),
		TelegramChatID:             strings.TrimSpace(os.Getenv("LIME_TG_CHAT_ID")),
		TelegramProxy:              strings.TrimSpace(os.Getenv("LIME_TG_PROXY")),
		TelegramEvents:             getenv("LIME_TG_EVENTS", "start,pause,resume,stop"),
	}
	if len(cfg.TMDBAPIKeys) == 0 && cfg.TMDBAPIKey != "" {
		cfg.TMDBAPIKeys = []string{cfg.TMDBAPIKey}
	}
	if cfg.LogDir == "" {
		cfg.LogDir = filepath.Join(cfg.DataDir, "logs")
	}
	// 显式设置了 LIME_TG_NOTIFY 就听它的；否则 token 和 chat 都齐了就默认开启。
	cfg.TelegramNotify = getbool("LIME_TG_NOTIFY", false)
	if os.Getenv("LIME_TG_NOTIFY") == "" && cfg.TelegramToken != "" && cfg.TelegramChatID != "" {
		cfg.TelegramNotify = true
	}
	return cfg
}

// parseKeys 解析逗号或换行分隔的多个 API Key。
func parseKeys(raw string) []string {
	raw = strings.ReplaceAll(raw, "\n", ",")
	out := make([]string, 0, 4)
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func getduration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

// parseLibraries 解析 "名称|路径|类型;名称|路径|类型"。
// 路径可以写多个，用逗号分隔，例如 "媒体库|/strm,/media/a,/media/b|mixed"；
// 单个路径也可以带通配符（如 /media/*），启动时展开成实际存在的目录。
// 类型可省略，默认 auto；留空返回 nil，由启动阶段按挂载点自动探测建库。
func parseLibraries(raw string) []LibrarySpec {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	var out []LibrarySpec
	for _, chunk := range strings.Split(raw, ";") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		fields := strings.Split(chunk, "|")
		spec := LibrarySpec{Kind: "auto"}
		if len(fields) > 0 {
			spec.Name = strings.TrimSpace(fields[0])
		}
		var rawPaths string
		if len(fields) > 1 {
			rawPaths = fields[1]
		}
		if len(fields) > 2 {
			spec.Kind = normalizeKind(fields[2])
		}
		paths := expandLibraryPaths(rawPaths)
		if len(paths) == 0 {
			continue
		}
		spec.Paths = paths
		spec.Path = paths[0]
		if spec.Name == "" {
			spec.Name = filepath.Base(paths[0])
		}
		out = append(out, spec)
	}
	return out
}

// expandLibraryPaths 解析一个库的路径字段：
//   - 逗号分隔多个互不包含的目录："媒体库|/strm,/media/a,/media/b|mixed"
//   - 支持通配符，启动时展开成实际存在的目录："/media/*"
//
// 通配符没有匹配时直接丢弃（还没挂盘时不产生无效路径）；显式写死的路径
// 即使不存在也保留，交给启动自检告警。路径本身含逗号的场景不支持。
func expandLibraryPaths(raw string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.ContainsAny(p, "*?[") {
			add(p)
			continue
		}
		matches, err := filepath.Glob(p)
		if err != nil {
			continue
		}
		for _, m := range matches {
			st, err := os.Stat(m)
			if err != nil || !st.IsDir() {
				continue
			}
			name := filepath.Base(m)
			if strings.HasPrefix(name, ".") || name == "__MACOSX" {
				continue
			}
			add(m)
		}
	}
	return out
}

// parseRoots 解析 LIME_LIBRARY_ROOTS。留空返回 nil，调用方会回退到
// 已建库路径和实际存在的 /strm、/media，不再硬编码 /strm。
func parseRoots(raw string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

func normalizeKind(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "movies", "movie":
		return "movies"
	case "tvshows", "tv", "series":
		return "tvshows"
	case "mixed":
		return "mixed"
	}
	return "auto"
}

// getenvAny 返回第一个非空环境变量，用于新名字优先、旧名字兜底。
func getenvAny(def string, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	return def
}

func getboolAny(def bool, names ...string) bool {
	v := getenvAny("", names...)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func getintAny(def int, names ...string) int {
	v := getenvAny("", names...)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// getNonNegIntAny 允许 0，用于“0 = 不限制”的配置。
func getNonNegIntAny(def int, names ...string) int {
	v := getenvAny("", names...)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}

func getdurationAny(def time.Duration, names ...string) time.Duration {
	v := getenvAny("", names...)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getint(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func getbool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

// getboolAuto 解析三态开关：未设置 / auto → (true, true)，
// true / false → 对应布尔值且非 auto。无效值按 auto 处理，保证
// 老部署不会因为写错一个值就失去播放能力。
// splitClients 解析逗号分隔的客户端 UA 关键字，统一小写。
func splitClients(raw string) []string {
	out := make([]string, 0, 4)
	for _, p := range strings.Split(raw, ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// normalizeDownloadMode 把 LIME_DOWNLOAD_MODE 归一到 redirect/proxy/off。
// 未配置或未知值按 redirect 处理，保持下载能力可用。
func normalizeDownloadMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "false", "0", "no", "disabled":
		return "off"
	case "proxy", "relay":
		return "proxy"
	default:
		return "redirect"
	}
}

func getboolAuto(key string) (enabled, auto bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "", "auto":
		return true, true
	case "false", "0", "no", "off":
		return false, false
	case "true", "1", "yes", "on":
		return true, false
	default:
		return true, true
	}
}
