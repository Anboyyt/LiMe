package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lime/internal/activity"
	"lime/internal/config"
	"lime/internal/dto"
	"lime/internal/library"
	"lime/internal/probe"
	"lime/internal/store"
	"lime/internal/strm"
	"lime/internal/upstream"
)

// playbackInfo 返回可直连的 MediaSource。我们不转码，
// 所以客户端要么 302 直连，要么自己放弃播放。
func (h *Handler) playbackInfo(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	// 播放权限在查条目前面判断：没有播放权就不该再花一次查询。
	if !user.AllowPlayback {
		writeError(w, http.StatusForbidden, "该账号已被管理员关闭播放权限")
		return
	}
	if !user.PlayWindow().Allows(time.Now()) {
		writeError(w, http.StatusForbidden, "当前不在允许的播放时段内")
		return
	}
	// PlaybackInfo 是起播的第一步，先标记播放活动：后台预热和探测
	// 在客户端还没上报进度前就应该给播放让路。
	activity.Mark()
	pbStart := time.Now()
	var probeMS, resolveMS int64

	itemID := r.PathValue("itemId")
	it, err := h.db.GetItem(r.Context(), itemID)
	if err != nil {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	if !h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	// 起播前预取外部片头片尾库，不阻塞当前响应。
	h.prefetchExternalForItem(it)
	// 并发上限：排除同一台设备，切集时旧会话还在表里。
	if user.MaxActiveSessions > 0 {
		if n := h.activeSessionCount(user.ID, h.requestDeviceID(r)); n >= user.MaxActiveSessions {
			h.log.Info("playback rejected: too many sessions",
				"user", user.Name, "active", n, "limit", user.MaxActiveSessions)
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error": "同时播放数已达上限",
				"limit": user.MaxActiveSessions,
			})
			return
		}
	}

	// 客户端切换版本时会带 MediaSourceId，把指定版本放到第一位。
	var req struct {
		MediaSourceId string `json:"MediaSourceId"`
	}
	_ = decodeOptionalJSON(r, &req)
	// 请求体里的 MediaSourceId 同样可能来自 Flow 的 UUID 形式。
	wantSource := undashID(req.MediaSourceId)
	if wantSource == "" {
		wantSource = undashID(queryAny(r, "MediaSourceId", "mediaSourceId"))
	}

	// 片源优先规则也进缓存 key：用户改了顺序后不能继续拿 30 秒内的旧排序。
	pref := h.sourcePreferenceFor(user.ID)

	// 缓存 key 必须带用户和请求入口：响应里有当前用户的续播位置、
	// 按 Host 生成的绝对地址，开启流鉴权时还会带 api_key。只有设备 + 条目
	// 会让不同用户互相串进度的同时暴露 token；局域网/公网切换时也会拿到
	// 按旧 Host 生成的不可达地址。
	// 开启流鉴权时直接不缓存，避免把 token 存进进程内存的缓存表。
	cacheable := !h.streamAuth.Load()
	cacheKey := user.ID + "|" + h.requestDeviceID(r) + "|" + itemID + "|" + wantSource + "|" +
		h.streamBase(r) + "|" + strconv.FormatBool(h.mediaPathStrm(r)) + "|" + r.UserAgent() + "|" +
		pref.Signature()
	// 缓存命中放在查库、os.Stat 和探测之前：命中说明 30 秒内刚生成过完整响应，
	// 没必要再读一次片源、刷新 STRM 或等一轮 ffprobe。
	if cacheable {
		if body, ok := h.playbackInfoCacheGet(cacheKey); ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
			return
		}
	}

	sources, err := h.db.MediaSourcesByItem(r.Context(), itemID)
	if err != nil {
		h.log.Error("load media sources", "item", itemID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(sources) == 0 {
		writeError(w, http.StatusNotFound, "no media source")
		return
	}
	for _, s := range sources {
		h.refreshSourceFromSTRM(r.Context(), s)
	}

	// 首次播放时等待 ffprobe，让客户端当次就拿到完整轨道信息：
	// 只等这次要播的首选片源（显式指定 MediaSourceId 时等指定版本），
	// 其余版本异步探测，避免多版本剧集为每个版本各等一轮 ffprobe。
	// 上限 3s：115 等云盘片源 ffprobe 通常 1~2s，800ms 经常超时返回基础轨道，
	// 而客户端（SenPlayer 等）会缓存首次响应不再重取。每个片源只会等这一次。
	if h.prober.Enabled() {
		probeStart := time.Now()
		waitSrc := sources[0]
		if wantSource != "" {
			if s := pickMediaSource(sources, wantSource); s != nil {
				waitSrc = s
			}
		}
		waitCh := h.prober.EnqueueCritical(waitSrc)
		for _, s := range sources {
			if s.ID != waitSrc.ID {
				if isDoViPlaceholder(s) {
					h.prober.EnqueueDetail(s)
				} else {
					h.prober.Enqueue(s)
				}
			}
		}
		// 片源已经探测完（或跳过探测）时 EnqueueCritical 返回 nil，没有等任何
		// 结果，此时不必在查库前再多读一次同样的片源列表。
		if waitCh != nil {
			probe.WaitAll([]<-chan struct{}{waitCh}, h.playbackProbeWait())
			probeMS = time.Since(probeStart).Milliseconds()
			// 探测结果只写回了数据库，已加载的 source 还是旧值（时长 0）。
			// 重新读一次，让本次响应就能拿到刚探测到的时长/轨道。
			if fresh, ferr := h.db.MediaSourcesByItem(r.Context(), itemID); ferr == nil && len(fresh) > 0 {
				sources = fresh
			}
		}
	}

	// 探测可能刚补上真实的 HDR/DV/分辨率，排序放在探测之后，
	// 保证文件名没写清楚的片源也能按用户规则排对。
	sources = h.orderSources(user.ID, sources, nil)

	// 播放会话 ID 要同时出现在 PlaybackInfo 响应和 stream 地址里。
	// Jellyfin 客户端和反代（PanSave）靠它区分「不同设备/不同播放」。
	// 同一用户同一设备短时间内重进同一个视频要复用，否则 PanSave 每换
	// 一个会话就分配一份新副本，快速退出再进会连续复制文件。
	sessionID := h.playbackSessionID(user.ID, h.requestDeviceID(r), itemID)
	out := make([]dto.MediaSourceDto, 0, len(sources))
	for _, s := range sources {
		if wantSource != "" && s.ID == wantSource {
			out = append([]dto.MediaSourceDto{h.playbackSourceDto(r, itemID, s, it.RunTimeTicks, sessionID)}, out...)
			continue
		}
		out = append(out, h.playbackSourceDto(r, itemID, s, it.RunTimeTicks, sessionID))
	}

	preferred := sources[0]
	if wantSource != "" {
		if s := pickMediaSource(sources, wantSource); s != nil {
			preferred = s
		}
	}

	// 可选：把第一个片源解析成 CDN 直链，客户端（VidHub）拿 DirectStreamUrl
	// 就能直接连云盘，少一次经 Cloudflare 回到 LiMe 的 302。多版本时只解析
	// 客户端实际要播的那个，避免串行等待多次 PanSave 探测。
	// MediaPathStrm 生效时（走 PanSave 反代）不能给 CDN 直链：客户端拿到
	// 直链就绕开了反代，副本分配不生效。这里必须保持反代地址。
	if h.playbackDirect.Load() && h.resolveRedirect.Load() && len(out) > 0 && !h.mediaPathStrm(r) &&
		preferred.Cloud != "local" &&
		!usesRelativeStreamURL(r) && h.directURLClientAllowed(r.UserAgent()) {
		resolveStart := time.Now()
		// 和 serveStream 用同一个改写后的地址，缓存 key 才对得上；
		// 否则开启 LIME_REWRITE_* 时会解析原始 host 并超时，直链加速永远不生效。
		final, err := h.resolveURL(r.Context(), h.streamLocation(r, preferred.URL), r.UserAgent(), autoResolveTimeout)
		if err != nil {
			if h.resolveAuto.Load() {
				h.log.Debug("resolve playback direct url fallback", "item", itemID, "err", err)
			} else {
				h.log.Warn("resolve playback direct url", "item", itemID, "err", err)
			}
		} else if final != "" {
			out[0].DirectStreamUrl = safeLocation(final)
		}
		resolveMS = time.Since(resolveStart).Milliseconds()
	}

	// 代理播放器（Yamby）起播前会反复读文件头/尾，这里提前预取到本地。
	// 本地视频不需要预取，直接读磁盘。
	if h.cfg.ProxyYamby && preferred.Cloud != "local" && usesRelativeStreamURL(r) && h.streamCacheHeadBytes() > 0 {
		h.warmStreamCache(r, preferred, h.streamLocation(r, preferred.URL))
	}

	// 续播位置：已看完的集返回 0，未看完返回上次的记录。
	// VidHub 切集时会沿用播放器当前位置，给出明确的起点能避免它
	// 把上一集的进度带到下一集（表现为进度条从几分钟处开始）。
	var startTicks int64
	if states, err := h.db.Playstates(r.Context(), user.ID, []string{itemID}); err == nil {
		if ps, ok := states[itemID]; ok && !ps.Played && ps.PositionTicks > 0 {
			startTicks = ps.PositionTicks
		}
	}

	resp := dto.PlaybackInfoResponse{
		MediaSources:       out,
		StartPositionTicks: startTicks,
		PlaySessionId:      sessionID,
	}
	// 先序列化再写：客户端起播前通常连发几次 PlaybackInfo，外网每次
	// 都要过 Cloudflare（1~2 秒），缓存 30 秒能省掉重复往返。
	// 只在探测已落定时缓存：否则会把「时长 0、没有音轨」的半成品响应
	// 锁住 30 秒，探测随后完成客户端也只能继续拿旧的。
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(resp)
	if cacheable && probeSettled(sources, h.prober.Enabled()) {
		h.playbackInfoCachePut(cacheKey, user.ID, itemID, buf.Bytes())
	}

	if elapsed := time.Since(pbStart); elapsed > 600*time.Millisecond {
		h.log.Info("playback info slow", "item", itemID,
			"total_ms", elapsed.Milliseconds(), "probe_ms", probeMS,
			"resolve_ms", resolveMS, "sources", len(sources))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// playbackProbeWait 是 PlaybackInfo 等待首选片源 ffprobe 的上限。
// 配置 0 表示不等待（测试用）；上限 3s，与默认 LIME_PROBE_SYNC_WAIT 一致。
// 等待只发生在片源首次探测时，探测完成（或失败）后 EnqueueCritical 直接返回 nil 不再等待。
const playbackProbeWaitMax = 3 * time.Second

func (h *Handler) playbackProbeWait() time.Duration {
	d := h.cfg.ProbeSyncWait
	if d <= 0 {
		return 0
	}
	if d > playbackProbeWaitMax {
		return playbackProbeWaitMax
	}
	return d
}

// probeSettled 判断片源探测是否已经有结论（成功或失败）。
// 只有落定的结果才适合进 PlaybackInfo 缓存，探测中的片源不能缓存。
func probeSettled(sources []*store.MediaSource, enabled bool) bool {
	if !enabled {
		return true
	}
	for _, s := range sources {
		if s.ProbeStatus != "done" && s.ProbeStatus != "failed" {
			return false
		}
	}
	return true
}

func (h *Handler) playbackSourceDto(r *http.Request, itemID string, s *store.MediaSource, runtimeTicks int64, sessionID string) dto.MediaSourceDto {
	d := h.mediaSourceDto(r, itemID, s, runtimeTicks)
	// Path 只用于给 PanSave 观察（MediaPathStrm 时是 /strm 原始地址）；
	// 客户端播放必须走 DirectStreamUrl 指向的本服务端点，否则请求会直接
	// 打到 PanSave 的 /strm 通道，那里没有 device_id，不会分配副本。
	d.Path = h.sourcePath(r, itemID, s.ID, s.URL, sessionID)
	d.DirectStreamUrl = h.mediaStreamURL(r, itemID, s.ID, sessionID)
	return d
}

func (h *Handler) videoStream(w http.ResponseWriter, r *http.Request) {
	h.serveStream(w, r)
}

func (h *Handler) audioStream(w http.ResponseWriter, r *http.Request) {
	h.serveStream(w, r)
}

// isStreamAction 接受 stream / stream.mp4 以及 Emby 客户端常用的 original / original.mkv。
func isStreamAction(r *http.Request) bool {
	action := r.PathValue("action")
	return action == "stream" || strings.HasPrefix(action, "stream.") ||
		action == "original" || strings.HasPrefix(action, "original.")
}

// serveStream 找到条目对应的网盘地址并 302。
// 客户端带上 Range 也没关系：会跟随 302 到 PanSave/CDN，由对方处理。
func (h *Handler) serveStream(w http.ResponseWriter, r *http.Request) {
	if !isStreamAction(r) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	streamStart := time.Now()
	activity.Mark()
	var streamUser *store.User
	if h.streamAuth.Load() {
		u, ok := h.requireUser(w, r)
		if !ok {
			return
		}
		streamUser = u
	}

	itemID := r.PathValue("itemId")
	if streamUser != nil {
		if !streamUser.AllowPlayback {
			writeError(w, http.StatusForbidden, "该账号已被管理员关闭播放权限")
			return
		}
		if !streamUser.PlayWindow().Allows(time.Now()) {
			writeError(w, http.StatusForbidden, "当前不在允许的播放时段内")
			return
		}
		if it, err := h.db.GetItem(r.Context(), itemID); err == nil &&
			(!h.canAccessLibrary(r.Context(), streamUser, it.LibraryID) || !ratingAllowed(streamUser, it)) {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
	}
	sources, err := h.db.MediaSourcesByItem(r.Context(), itemID)
	if err != nil {
		h.log.Error("load media sources", "item", itemID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if len(sources) == 0 {
		writeError(w, http.StatusNotFound, "no media source")
		return
	}

	// Emby 风格的 /Videos/{id}/{mediaSourceId}/stream 把源 ID 放在路径里。
	sourceID := undashID(queryAny(r, "MediaSourceId", "mediaSourceId", "MediaSourceID"))
	if sourceID == "" {
		sourceID = undashID(r.PathValue("mediaSourceId"))
	}
	src := pickMediaSource(sources, sourceID)
	if src == nil {
		writeError(w, http.StatusNotFound, "media source not found")
		return
	}
	// 只为实际要播的片源提优先级，其余版本异步补探测，不和起播抢并发。
	h.prober.EnqueueCritical(src)
	for _, s := range sources {
		if s.ID != src.ID {
			h.prober.Enqueue(s)
		}
	}
	h.refreshSourceFromSTRM(r.Context(), src)
	if strings.TrimSpace(src.URL) == "" {
		writeError(w, http.StatusNotFound, "empty media url")
		return
	}
	if src.Cloud == "local" {
		h.serveLocalMedia(w, r, src.URL)
		return
	}

	location := h.streamLocation(r, src.URL)
	// 开启 LIME_YAMBY_PROXY 时，由 LiMe 中转 Yamby 的视频流。
	if h.cfg.ProxyYamby && usesRelativeStreamURL(r) {
		h.proxyStream(w, r, src, location)
		return
	}

	// 直链解析如果被上游明确拒绝（4xx/5xx），说明这个片源很可能坏了：
	// 先按顺序尝试同一部片的其他版本；全部失败仍回退原始 302，
	// 交给客户端自己跟一跳。网络超时/取消/熔断同样回退 302，不阻断播放。
	if h.resolveRedirect.Load() {
		candidates := []*store.MediaSource{src}
		for _, s := range sources {
			if s.ID != src.ID && s.Cloud != "local" {
				candidates = append(candidates, s)
			}
		}
		var lastStatusErr error
		resolved := ""
		failedSource := src.ID
		for i, cand := range candidates {
			if i > 0 {
				h.refreshSourceFromSTRM(r.Context(), cand)
			}
			loc := h.streamLocation(r, cand.URL)
			if strings.TrimSpace(loc) == "" {
				continue
			}
			final, rerr := h.resolveURL(r.Context(), loc, r.UserAgent(), autoResolveTimeout)
			switch {
			case rerr == nil:
				if final != "" {
					loc = safeLocation(final)
				}
				resolved, src = loc, cand
			case isUpstreamStatusError(rerr):
				lastStatusErr = rerr
				failedSource = cand.ID
				continue
			default:
				// 超时/取消/熔断/限流：让客户端自己跟这一跳。
				resolved, src = loc, cand
			}
			break
		}
		if resolved == "" {
			// 所有版本都被上游明确拒绝：仍然回退到原始 302。
			// 解析探测只请求 1 字节 Range，个别上游会拒绝探测但放行真实
			// 播放；这里宁可让客户端自己跟一跳，也不要用 502 提前断播。
			h.log.Warn("all media sources rejected by upstream; fallback to original redirect",
				"item", itemID, "source", failedSource, "err", lastStatusErr)
		} else {
			location = resolved
		}
	}
	h.log.Debug("stream redirect",
		"item", itemID,
		"source", src.ID,
		"cloud", src.Cloud,
		"range", r.Header.Get("Range"),
		"remote", r.RemoteAddr,
	)

	if elapsed := time.Since(streamStart); elapsed > 600*time.Millisecond {
		h.log.Info("stream redirect slow", "item", itemID, "source", src.ID,
			"ms", elapsed.Milliseconds(), "ua", r.UserAgent())
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", location)
	// 不用 http.Redirect：它会为 GET 追加一段 HTML，客户端不需要。
	w.WriteHeader(http.StatusFound)
}

// upstreamStatusError 表示上游明确回了错误状态（不是网络超时）。
// 网络层失败仍可退回 PanSave 原始地址让客户端自己跟跳，这一种不行。
type upstreamStatusError struct {
	status int
}

func (e upstreamStatusError) Error() string {
	return fmt.Sprintf("upstream status %d", e.status)
}

// isUpstreamStatusError 判断解析失败是否来自上游明确的 4xx/5xx。
// 只有这种「片源本身坏了」的情况才应该换版本或报错；超时和取消都要
// 保留原始 302 让客户端自己跟跳。
func isUpstreamStatusError(err error) bool {
	var se upstreamStatusError
	return errors.As(err, &se)
}

// redirectResolver 只跟一跳，用来把 PanSave 的 302 换成最终 CDN 地址。
// 不读取响应体，Range 只要 1 字节，避免碰视频数据。
//
// 不走默认 Transport 的连接池：PanSave 偶尔会静默丢弃空闲 keep-alive 连接，
// 复用旧连接时表现成 8 秒超时，冷门剧起播就会随机失败。每次重新建连，
// 本地回环开销可以忽略，换来的是不会卡在坏连接上。
var redirectResolver = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          0,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		ResponseHeaderTimeout: 9 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// 115 直链和请求 UA 绑定，链接有效期约两周（t 参数）。按
// (原始地址, UA) 缓存一小时：同一集连续起播/切集不用重复问 PanSave，
// 冷门剧隔一段时间再看也能命中。过期或解析失败都会回退到实时解析。
const resolvedLinkTTL = time.Hour

// resolvedLinkMaxEntries 是缓存条数硬上限。单条约 1–2KB，5000 条约
// 10MB，足够覆盖一小时的活跃片源；超出时丢最早过期的，避免批量
// 预解析把内存越堆越大。
const resolvedLinkMaxEntries = 5000

// resolveFailTTL 是解析失败（上游 4xx/5xx、超时）的负缓存时间。
// 没有它，PanSave 挂掉时每个列表请求都会重新打一遍。
const resolveFailTTL = 30 * time.Second

type resolvedLinkEntry struct {
	url     string
	err     error
	expires time.Time
}

var resolvedLinks = struct {
	sync.Mutex
	m map[string]resolvedLinkEntry
}{m: make(map[string]resolvedLinkEntry)}

// resolveInflight 合并同一 (URL, UA) 的并发解析。
// 冷缓存时多人同时打开同一部剧，否则每个请求各打一次 PanSave。
type resolveCall struct {
	done chan struct{}
	url  string
	err  error
}

var resolveInflight = struct {
	sync.Mutex
	m map[string]*resolveCall
}{m: make(map[string]*resolveCall)}

// lookupResolvedLink 只读缓存，不发起解析。列表页用它决定能不能
// 直接带上直链，没命中就交给后台预热，不阻塞列表响应。
func lookupResolvedLink(raw, userAgent string) (string, bool) {
	key := raw + "\x00" + userAgent
	now := time.Now()
	resolvedLinks.Lock()
	defer resolvedLinks.Unlock()
	if e, ok := resolvedLinks.m[key]; ok && now.Before(e.expires) && e.err == nil && e.url != "" {
		return e.url, true
	}
	return "", false
}

func cachedResolveRedirect(ctx context.Context, raw, userAgent string, limiter *upstream.Limiter, priority upstream.Priority) (string, error) {
	key := raw + "\x00" + userAgent
	now := time.Now()

	resolvedLinks.Lock()
	if e, ok := resolvedLinks.m[key]; ok && now.Before(e.expires) {
		if e.err == nil || priority != upstream.Critical {
			resolvedLinks.Unlock()
			return e.url, e.err
		}
		// 播放起播（Critical）不复用后台预热/上次失败留下的负缓存：
		// 预热超时后 5 秒内用户点播放，不能因此直接回退多一跳 302。
		delete(resolvedLinks.m, key)
	}
	// 顺带清理过期项，避免 map 随片源无限增长。
	for k, e := range resolvedLinks.m {
		if now.After(e.expires) {
			delete(resolvedLinks.m, k)
		}
	}
	// 过期清理兜不住时按条数硬裁：丢最早过期的。
	if len(resolvedLinks.m) > resolvedLinkMaxEntries {
		type expEntry struct {
			key string
			exp time.Time
		}
		entries := make([]expEntry, 0, len(resolvedLinks.m))
		for k, e := range resolvedLinks.m {
			entries = append(entries, expEntry{k, e.expires})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].exp.Before(entries[j].exp) })
		for i := 0; i < len(entries)-resolvedLinkMaxEntries; i++ {
			delete(resolvedLinks.m, entries[i].key)
		}
	}
	resolvedLinks.Unlock()

	// 已有同 key 在解析：等它的结果，不重复回源。
	resolveInflight.Lock()
	if c, ok := resolveInflight.m[key]; ok {
		resolveInflight.Unlock()
		select {
		case <-c.done:
			return c.url, c.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	c := &resolveCall{done: make(chan struct{})}
	resolveInflight.m[key] = c
	resolveInflight.Unlock()

	// 只在「等结果」这件事上用调用方的 ctx；真正回源的那一跳用独立 ctx。
	// 否则首个请求被播放器取消时，leader 立刻 context.Canceled，会把错误
	// 广播给所有正在等同一链接的其他客户端。
	budget := autoResolveTimeout
	if d, ok := ctx.Deadline(); ok {
		if left := time.Until(d); left > 0 {
			budget = left
		}
	}
	leaderCtx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	var final string
	var err error
	if limiter != nil && !limiter.Acquire(leaderCtx, priority) {
		final, err = "", errUpstreamBusy
	} else {
		final, err = resolveRedirect(leaderCtx, raw, userAgent)
		if limiter != nil {
			limiter.Release()
		}
	}

	// 先写结果再 close，等待方靠 channel 建立 happens-before。
	c.url, c.err = final, err
	close(c.done)
	resolveInflight.Lock()
	delete(resolveInflight.m, key)
	resolveInflight.Unlock()

	finished := time.Now()
	resolvedLinks.Lock()
	switch {
	case err != nil:
		// 客户端取消、或上游限流器暂时没槽位（busy）都不缓存：
		// 前者不该放大成 30 秒不可用，后者槽位一空就应该立刻重试。
		if !errors.Is(err, context.Canceled) && !errors.Is(err, errUpstreamBusy) {
			ttl := resolveFailTTL
			// 超时/连接失败只负缓存 5 秒，给瞬时网络抖动留恢复空间。
			if errors.Is(err, context.DeadlineExceeded) {
				ttl = 5 * time.Second
			} else {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					ttl = 5 * time.Second
				}
			}
			resolvedLinks.m[key] = resolvedLinkEntry{err: err, expires: finished.Add(ttl)}
		}
	case final != "":
		resolvedLinks.m[key] = resolvedLinkEntry{url: final, expires: finished.Add(resolvedLinkTTL)}
	default:
		// 2xx 表示原始地址本身就是可直连地址（没有跳转可跟）。缓存一个
		// 「无需跳转」的空成功结果，避免每次 PlaybackInfo/stream 都再探测一次 CDN。
		resolvedLinks.m[key] = resolvedLinkEntry{expires: finished.Add(resolvedLinkTTL)}
	}
	resolvedLinks.Unlock()
	return final, err
}

func resolveRedirect(ctx context.Context, raw, userAgent string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	if userAgent == "" {
		userAgent = "LiMe/" + config.DefaultVersion
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Range", "bytes=0-0")

	resp, err := redirectResolver.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	// 2xx 表示上游直接回了内容（例如 STRM 里已经是 CDN 直链），没有跳转可跟。
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return "", nil
	}
	// 4xx/5xx 是上游明确拒绝（PanSave 挂了、115 限流、鉴权失败）。
	// 必须让调用方知道，否则会把一个必然失败的地址 302 给客户端，日志里还什么都没有。
	if resp.StatusCode >= 400 {
		return "", upstreamStatusError{status: resp.StatusCode}
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", errors.New("redirect without location")
	}
	u, err := resp.Request.URL.Parse(loc)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// refreshSourceFromSTRM 在播放前读一次磁盘上的 .strm。
// PanSave 重新生成 STRM 时通常只换 pickcode，文件大小不变；如果实时监控
// 漏掉这次写入，数据库里会留下旧地址。长剧（航海王这类）被批量重生成时
// 会出现几百集旧 pickcode，客户端就随机播不了。播放时顺手校验并更新，
// 保证用的是当前文件里的地址。
// serveLocalMedia 直接读本地视频文件，交给 http.ServeContent 处理 Range。
// 不转码、不缓存，路径必须落在已注册的媒体库目录内，防止越权读文件。
func (h *Handler) serveLocalMedia(w http.ResponseWriter, r *http.Request, path string) {
	if !filepath.IsAbs(path) {
		writeError(w, http.StatusNotFound, "media source not found")
		return
	}
	path = filepath.Clean(path)
	libs, err := h.db.ListLibraries(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	allowed := false
	for _, lib := range libs {
		for _, root := range libraryLocations(lib) {
			root = filepath.Clean(root)
			if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
				allowed = true
				break
			}
		}
		if allowed {
			break
		}
	}
	if !allowed {
		writeError(w, http.StatusNotFound, "media source not found")
		return
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		writeError(w, http.StatusNotFound, "media source not found")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "media source not found")
		return
	}
	defer f.Close()
	if ct := mime.TypeByExtension(filepath.Ext(path)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(path), st.ModTime(), f)
}

func (h *Handler) refreshSourceFromSTRM(ctx context.Context, src *store.MediaSource) {
	if src == nil || src.StrmPath == "" || src.Cloud == "local" {
		return
	}
	st, err := os.Stat(src.StrmPath)
	if err != nil {
		return
	}
	mtime, size := st.ModTime().Unix(), st.Size()
	ctime := library.FileCTime(st)
	// PlaybackInfo / stream 每次播放都会调用这里；文件 mtime/size/ctime 没变时
	// 不必把 .strm 再读一遍解析。
	if src.URL != "" && mtime == src.StrmMtime && size == src.StrmSize &&
		(src.StrmCTime == 0 || ctime == src.StrmCTime) {
		return
	}
	info, err := strm.ParseFile(src.StrmPath)
	if err != nil || info.RawURL == "" {
		return
	}
	oldURL := src.URL
	changed := oldURL != info.RawURL ||
		(info.Cloud != "" && info.Cloud != src.Cloud) ||
		(info.FileID != "" && info.FileID != src.CloudFileID) ||
		(info.SHA1ETag != "" && info.SHA1ETag != src.SHA1ETag) ||
		(info.Size > 0 && info.Size != src.Size) ||
		(info.FileName != "" && info.FileName != src.FileName) ||
		mtime != src.StrmMtime || size != src.StrmSize ||
		(src.StrmCTime != 0 && ctime != src.StrmCTime)
	if !changed {
		return
	}

	src.URL = info.RawURL
	if info.Cloud != "" {
		src.Cloud = info.Cloud
	}
	if info.DriveID != "" {
		src.DriveID = info.DriveID
	}
	if info.FileID != "" {
		src.CloudFileID = info.FileID
	}
	if info.SHA1ETag != "" {
		src.SHA1ETag = info.SHA1ETag
	}
	if info.Size > 0 {
		src.Size = info.Size
	}
	if info.FileName != "" {
		src.FileName = info.FileName
	}
	src.StrmMtime = mtime
	src.StrmSize = size
	src.StrmCTime = ctime

	if err := h.db.UpsertMediaSource(ctx, src); err != nil {
		h.log.Warn("refresh strm source failed", "item", src.ItemID, "source", src.ID, "err", err)
		return
	}
	if oldURL != src.URL {
		h.log.Info("strm source refreshed", "item", src.ItemID, "source", src.ID)
	}
}

func pickMediaSource(sources []*store.MediaSource, id string) *store.MediaSource {
	if id == "" {
		return sources[0]
	}
	for _, s := range sources {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// queryAny 按多个可能的键名取第一个非空值（客户端大小写并不统一）。
func queryAny(r *http.Request, keys ...string) string {
	q := r.URL.Query()
	for _, k := range keys {
		if v := q.Get(k); v != "" {
			return v
		}
	}
	return ""
}

type playbackEvent int

const (
	playbackStart playbackEvent = iota
	playbackProgress
	playbackStop
)

func (h *Handler) sessionPlaying(w http.ResponseWriter, r *http.Request) {
	h.saveProgress(w, r, playbackStart)
}

func (h *Handler) sessionProgress(w http.ResponseWriter, r *http.Request) {
	h.saveProgress(w, r, playbackProgress)
}

func (h *Handler) sessionStopped(w http.ResponseWriter, r *http.Request) {
	h.saveProgress(w, r, playbackStop)
}

// saveProgress 把上报的进度落库。M5 会基于 playstates 做续播。
func (h *Handler) saveProgress(w http.ResponseWriter, r *http.Request, event playbackEvent) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	activity.Mark()

	var body dto.PlaybackProgressInfo
	if err := decodeOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}

	// Flow（jellyfin-sdk-kotlin）会把服务端返回的 32 位 ID 当 UUID 解析，
	// 再以带横线形式放进请求体（8-4-4-16，见 undashID）。路径和 query 已经
	// 由中间件还原，body 只能在这里处理，否则进度会被当成未知条目丢掉。
	itemID := undashID(body.ItemId)
	body.MediaSourceId = undashID(body.MediaSourceId)
	if itemID == "" {
		writeError(w, http.StatusBadRequest, "missing ItemId")
		return
	}
	it, err := h.db.GetItem(r.Context(), itemID)
	if err != nil {
		// 客户端可能缓存了已删除条目的 ID（例如删库/重扫后）。
		// 这里返回 204 而不是 404，避免播放器整页报「连接失败」。
		h.log.Warn("progress item not found", "item", itemID, "ua", r.UserAgent())
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// 进度上报也要走库权限/分级校验，不能给看不到的条目写播放状态。
	if !h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	// 剧/季本身没有进度：部分客户端会把 Series 当播放项上报，写进去
	// 只会污染续播和统计。直接吞掉，仍然回 204 让客户端正常走。
	if it.Type == store.TypeSeries || it.Type == store.TypeSeason {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	a := parseAuth(r)
	deviceID := body.DeviceId
	if deviceID == "" {
		deviceID = a.DeviceID
	}
	if deviceID == "" && a.Token != "" {
		deviceID = h.db.DeviceIDByToken(r.Context(), a.Token)
	}

	sessionID := body.PlaySessionId
	if sessionID == "" {
		sessionID = body.SessionId
	}
	hadSession := sessionID != ""
	if sessionID == "" {
		// 没带 PlaySessionId/SessionId 的客户端按 (用户, 设备, 条目) 复用同一个
		// 会话：以前每次心跳都随机生成 ID，/Sessions 会越积越多，Stopped 也删不干净。
		sessionID = h.playbackSessionID(user.ID, deviceID, itemID)
	}

	// 记录暂停/恢复需要先知道上一次的状态（upsert 会覆盖）。
	pausedBefore := false
	if event == playbackProgress {
		if v, found, err := h.db.PlaybackSessionPaused(r.Context(), sessionID); err == nil && found {
			pausedBefore = v
		}
	}

	position := body.PositionTicks
	if event != playbackStart && position <= 0 {
		// 部分客户端暂停/停止上报时 PositionTicks 为 0，直接用会把已有的
		// 续播位置清零，回退到数据库里最后一次记录。
		// 开始播放时 0 是合法的（用户选择从头播放），不回退。
		if states, err := h.db.Playstates(r.Context(), user.ID, []string{itemID}); err == nil {
			if ps, ok := states[itemID]; ok && ps.PositionTicks > 0 {
				position = ps.PositionTicks
			}
		}
	}

	// 播放卡顿监控：未暂停但进度长时间不前进就告警。
	// 客户端没带 PlaySessionId 时无法稳定跟踪，跳过以免误报。
	if event == playbackStop {
		h.stopStall(sessionID)
	} else if hadSession {
		h.trackStall(user, a, sessionID, it, body.MediaSourceId, position, body.IsPaused)
	}

	// 进度心跳也参与「已播」判定：很多客户端不发 Stopped，
	// 或 Stopped 里的 PositionTicks 是 0，只靠停止事件会永远标不上。
	played := false
	if event == playbackStop || event == playbackProgress {
		// it 已经在上面查过一次，直接用它的时长，避免每次心跳再查一次 items。
		played = store.IsPlayed(position, it.RunTimeTicks)
	}
	// 观影统计：在写库覆盖旧位置之前，用新位置和上次位置的差累计观看时长。
	h.recordWatchTime(r.Context(), user.ID, itemID, sessionID, event, position, played)

	if event == playbackStop {
		h.log.Info("playback stopped", "user", user.Name, "item", itemID,
			"position_ticks", position, "paused", body.IsPaused,
			"play_session", sessionID)
	}

	if played && event == playbackStop {
		// 看完就把进度清零，否则客户端会在「已看」的条目上画一半的进度条。
		// 进度中提前判定为已播时保留位置，等真正的 Stopped 再清。
		position = 0
	}
	// 播放会话与观看进度合并在同一事务里提交，心跳只写一次 WAL。
	if event == playbackStop {
		if err := h.db.SavePlaybackProgress(r.Context(), nil, sessionID, user.ID, itemID, position, played); err != nil {
			h.log.Warn("save playback progress", "id", sessionID, "item", itemID, "err", err)
		}
	} else {
		if err := h.db.SavePlaybackProgress(r.Context(), &store.PlaybackSession{
			ID:            sessionID,
			UserID:        user.ID,
			DeviceID:      deviceID,
			ItemID:        itemID,
			PositionTicks: position,
			IsPaused:      body.IsPaused,
		}, "", user.ID, itemID, position, played); err != nil {
			h.log.Warn("save playback progress", "id", sessionID, "item", itemID, "err", err)
		}
	}
	// 续播位置/已播状态刚变化，淘汰该用户该条目的 PlaybackInfo 缓存。
	h.playbackInfoCacheInvalidate(user.ID, itemID)
	// 会话快照也变了；多个 WebSocket 订阅者共用下一次重建结果。
	h.invalidateSessionSnapshot()

	// 播放入口不一定经过 PlaybackInfo/stream（客户端可能直接用列表里的
	// 直链 CDN 地址播放），但进度上报一定会到。这里兜底探测当前条目和
	// 片源，否则播过的媒体信息只能等夜间探测补。
	h.probePlayedItem(r.Context(), itemID, body.MediaSourceId)

	// 开始播放时只预热当前剧的少量未探测集，避免一集起播就把整部剧
	// 几十集同时压给 PanSave，反而把正在播放的直链解析堵死。
	// 老剧的大量补探测等看到 10 分钟后再做。
	if event == playbackStart && it.Type == store.TypeEpisode && it.SeriesID != "" {
		h.prober.WarmSeries(it.SeriesID, 2)
	}

	// 单集看到设定时长后补整部剧：第一档（默认 10 分钟）先补没看过的集，
	// 第二档（20 分钟）再补一次，捡起第一轮没排到的集。都按剧去重。
	if it.Type == store.TypeEpisode && it.SeriesID != "" {
		if autoAfter := h.segmentAutoAfter(); autoAfter > 0 {
			ticks := int64(autoAfter.Seconds() * 10_000_000)
			if position >= ticks {
				h.prober.WarmSeriesSegments(it.SeriesID, it.ID, 1)
			}
			if position >= 2*ticks && 2*autoAfter <= 6*time.Hour {
				h.prober.WarmSeriesSegments(it.SeriesID, it.ID, 2)
			}
		}
	}

	// 播放开始/暂停/继续/停止写一条历史，保留一周。
	h.recordPlaybackHistory(r.Context(), user, a, deviceID, it, event, position, body.IsPaused, pausedBefore)

	// Telegram 播放通知（异步，不阻塞客户端上报）。
	h.notifyPlayback(user, a, sessionID, it, body.MediaSourceId, event, position, body.IsPaused, pausedBefore)

	// 播放开始/进度/暂停/停止后立刻让订阅者刷新一次，不必等下一个轮询点。
	h.sessions.broadcast()

	// Emby 风格的主动通知：客户端即使没订阅 Sessions 也能收到开始/停止。
	// 暂停没有独立事件，客户端靠 Sessions 快照里的 PlayState.IsPaused 判断。
	if event != playbackProgress {
		kind := "PlaybackStart"
		if event == playbackStop {
			kind = "PlaybackStopped"
		}
		h.sessions.broadcastMessage(wsMessage{
			MessageType: kind,
			MessageId:   store.MustRandomHex(16),
			Data: h.playbackSessionInfo(r.Context(), user, a, sessionID, deviceID, itemID,
				body.PositionTicks, body.IsPaused),
		}, user.ID)
	}

	w.WriteHeader(http.StatusNoContent)
}

// probePlayedItem 在播放进度上报时补当前条目的媒体信息探测。
// PlaybackInfo/stream 正常都会触发，但部分客户端拿列表里的 DirectStreamUrl
// 直接玩 CDN 直链，只会上报进度；不在这里补，播过的条目可能一直没有轨道信息，
// 直到夜间探测或打开详情页才保存。
//
// 进度心跳通常 10 秒一次，同一片源 5 分钟内没必要重复查库和入队。
const probePlayedThrottle = 5 * time.Minute

func (h *Handler) probePlayedItem(ctx context.Context, itemID, mediaSourceID string) {
	if h == nil || h.prober == nil || !h.prober.Enabled() {
		return
	}
	key := itemID + "|" + mediaSourceID
	now := time.Now()
	h.probePlayedMu.Lock()
	if h.probePlayedAt == nil {
		h.probePlayedAt = make(map[string]time.Time, 16)
	}
	if last, ok := h.probePlayedAt[key]; ok && now.Sub(last) < probePlayedThrottle {
		h.probePlayedMu.Unlock()
		return
	}
	if len(h.probePlayedAt) >= 512 {
		for k, v := range h.probePlayedAt {
			if now.Sub(v) >= probePlayedThrottle {
				delete(h.probePlayedAt, k)
			}
		}
	}
	h.probePlayedAt[key] = now
	h.probePlayedMu.Unlock()

	sources, err := h.db.MediaSourcesByItem(ctx, itemID)
	if err != nil || len(sources) == 0 {
		return
	}
	// 正在播的片源优先；没有指定就按默认第一片源。其余版本走普通队列，
	// 让详情页切换版本时也能看到媒体信息。
	critical := pickMediaSource(sources, mediaSourceID)
	if critical != nil {
		h.prober.EnqueueCritical(critical)
	}
	for _, s := range sources {
		if critical != nil && s.ID == critical.ID {
			continue
		}
		h.prober.Enqueue(s)
	}
}

// playbackSessionInfo 用上报内容构造单条会话信息，供 PlaybackStart/Stopped
// 主动消息使用。停止时会话记录已经删了，不能依赖 sessionSnapshot。
func (h *Handler) playbackSessionInfo(ctx context.Context, user *store.User, a authInfo, sessionID, deviceID, itemID string, ticks int64, paused bool) *dto.SessionInfoDto {
	info := &dto.SessionInfoDto{
		Id:                    sessionID,
		UserId:                user.ID,
		UserName:              user.Name,
		Client:                a.Client,
		DeviceName:            a.Device,
		DeviceId:              deviceID,
		ApplicationVersion:    a.Version,
		LastActivityDate:      nowISO(),
		PlayableMediaTypes:    []string{"Video", "Audio"},
		LastPlaybackCheckIn:   nowISO(),
		SupportsMediaControl:  true,
		HasCustomDeviceName:   false,
		SupportedCommands:     []string{},
		SupportsRemoteControl: false,
		IsActive:              true,
		PlayState: &dto.PlayerStateInfoDto{
			PositionTicks: ticks,
			CanSeek:       true,
			IsPaused:      paused,
			RepeatMode:    "RepeatNone",
		},
	}
	if it, err := h.db.GetItem(ctx, itemID); err == nil {
		info.NowPlayingItem = h.itemToDto(it, nil)
	}
	return info
}

// recordPlaybackHistory 只记状态变化的点，不记每 10 秒一次的进度心跳。
func (h *Handler) recordPlaybackHistory(ctx context.Context, user *store.User, a authInfo, deviceID string, it *store.Item, event playbackEvent, position int64, paused, pausedBefore bool) {
	var name string
	switch event {
	case playbackStart:
		name = "start"
	case playbackStop:
		name = "stop"
	case playbackProgress:
		if paused == pausedBefore {
			return
		}
		if paused {
			name = "pause"
		} else {
			name = "unpause"
		}
	}
	if name == "" {
		return
	}

	err := h.db.AddPlaybackHistory(ctx, &store.PlaybackHistory{
		UserID:        user.ID,
		UserName:      user.Name,
		DeviceID:      deviceID,
		DeviceName:    a.Device,
		ItemID:        it.ID,
		ItemName:      it.Name,
		ItemType:      it.Type,
		Event:         name,
		PositionTicks: position,
	})
	if err != nil {
		h.log.Warn("save playback history", "err", err)
	}
}

func (h *Handler) listSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	out, err := h.sessionSnapshotForUser(user)
	if err != nil {
		h.log.Error("list sessions", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// sessionSnapshotTTL 是会话快照缓存的短有效期。
// WebSocket 每个订阅者都会在进度心跳时重推快照；短缓存让并发订阅共用一次
// 查库结果，同时兜底外部清理（过期会话、后台删除）最长 1 秒内生效。
const sessionSnapshotTTL = time.Second

// invalidateSessionSnapshot 在进度/会话写入后清掉快照缓存。
func (h *Handler) invalidateSessionSnapshot() {
	h.sessionSnapMu.Lock()
	h.sessionSnap = nil
	h.sessionSnapAt = time.Time{}
	h.sessionSnapMu.Unlock()
}

func (h *Handler) cachedSessionSnapshot() ([]*dto.SessionInfoDto, error) {
	h.sessionSnapMu.Lock()
	defer h.sessionSnapMu.Unlock()
	if !h.sessionSnapAt.IsZero() && time.Since(h.sessionSnapAt) < sessionSnapshotTTL {
		return h.sessionSnap, nil
	}
	snap, err := h.sessionSnapshot(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	h.sessionSnap = snap
	h.sessionSnapAt = time.Now()
	return snap, nil
}

// sessionSnapshotForUser 取共享快照并按用户过滤；非管理员只看自己的会话。
func (h *Handler) sessionSnapshotForUser(user *store.User) ([]*dto.SessionInfoDto, error) {
	snap, err := h.cachedSessionSnapshot()
	if err != nil {
		return nil, err
	}
	if user == nil || user.IsAdmin {
		return snap, nil
	}
	out := make([]*dto.SessionInfoDto, 0, len(snap))
	for _, s := range snap {
		if s.UserId == user.ID {
			out = append(out, s)
		}
	}
	return out, nil
}

// sessionSnapshot 构造会话快照，HTTP /Sessions 和 WebSocket 推送共用。
// user 为 nil 时不做过滤；非管理员只看自己的会话。
func (h *Handler) sessionSnapshot(ctx context.Context, user *store.User) ([]*dto.SessionInfoDto, error) {
	sessions, err := h.db.ListPlaybackSessions(context.Background())
	if err != nil {
		return nil, err
	}
	if user != nil && !user.IsAdmin {
		mine := make([]*store.PlaybackSession, 0, len(sessions))
		for _, s := range sessions {
			if s.UserID == user.ID {
				mine = append(mine, s)
			}
		}
		sessions = mine
	}

	// 一次取完这些会话涉及的播放状态，避免每个会话查一次。
	itemsByUser := make(map[string][]string, len(sessions))
	itemIDs := make([]string, 0, len(sessions))
	for _, s := range sessions {
		itemsByUser[s.UserID] = append(itemsByUser[s.UserID], s.ItemID)
		itemIDs = append(itemIDs, s.ItemID)
	}
	statesByUser := make(map[string]map[string]store.Playstate, len(itemsByUser))
	for uid, ids := range itemsByUser {
		states, err := h.db.Playstates(ctx, uid, ids)
		if err != nil {
			h.log.Warn("load playstates", "user", uid, "err", err)
			continue
		}
		statesByUser[uid] = states
	}

	// 条目和剧集/季名也批量取：每个会话单独 GetItem/ItemsByIDs 会在
	// 多会话 + 多个 WebSocket 订阅者时放大成 N 倍查询。
	itemsByID, _ := h.db.ItemsByIDs(ctx, itemIDs)
	relatedIDs := make([]string, 0, len(sessions))
	for _, s := range sessions {
		it := itemsByID[s.ItemID]
		if it == nil || it.Type != store.TypeEpisode {
			continue
		}
		if it.SeriesID != "" {
			relatedIDs = append(relatedIDs, it.SeriesID)
		}
		if it.SeasonID != "" {
			relatedIDs = append(relatedIDs, it.SeasonID)
		}
	}
	var relatedByID map[string]*store.Item
	if len(relatedIDs) > 0 {
		relatedByID, _ = h.db.ItemsByIDs(ctx, relatedIDs)
	}

	out := make([]*dto.SessionInfoDto, 0, len(sessions))
	for _, s := range sessions {
		info := &dto.SessionInfoDto{
			Id:                    s.ID,
			UserId:                s.UserID,
			UserName:              s.UserName,
			Client:                s.Client,
			DeviceName:            s.DeviceName,
			DeviceId:              s.DeviceID,
			ApplicationVersion:    s.AppVersion,
			RemoteEndPoint:        s.LastIP,
			LastActivityDate:      s.UpdatedAt.UTC().Format(time.RFC3339Nano),
			PlayableMediaTypes:    []string{"Video", "Audio"},
			LastPlaybackCheckIn:   s.UpdatedAt.UTC().Format(time.RFC3339Nano),
			SupportsMediaControl:  true,
			HasCustomDeviceName:   false,
			SupportedCommands:     []string{},
			SupportsRemoteControl: false,
			IsActive:              time.Since(s.UpdatedAt) < 30*time.Minute,
			PlayState: &dto.PlayerStateInfoDto{
				PositionTicks: s.PositionTicks,
				CanSeek:       true,
				IsPaused:      s.IsPaused,
				RepeatMode:    "RepeatNone",
			},
		}
		if it := itemsByID[s.ItemID]; it != nil {
			var ps *store.Playstate
			if state, ok := statesByUser[s.UserID][s.ItemID]; ok {
				ps = &state
			}
			d := h.itemToDto(it, ps)
			// 会话里的单集也要带剧名/季名，面板和客户端才能显示
			// 「剧名 / S7:E3 单集名」，而不是只有一个「第 3 集」。
			if d.Type == store.TypeEpisode {
				if series := relatedByID[it.SeriesID]; series != nil {
					d.SeriesName = series.Name
					// 与会话列表之外的单集 DTO 同口径：Primary/Thumb 用 16:9
					// 横图（剧照或剧集背景图），竖海报只走 SeriesPrimaryImageTag。
					applyEpisodeArtwork(d, it, series, imageTag)
				}
				if season := relatedByID[it.SeasonID]; season != nil {
					d.SeasonName = season.Name
				}
			}
			info.NowPlayingItem = d
		}
		out = append(out, info)
	}
	return out, nil
}

// 客户端连接后会 POST 能力上报，我们不关心内容，返回 204 即可。
func (h *Handler) sessionCapabilities(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

// activeEncodings 对应 DELETE /Videos/ActiveEncodings（客户端停止转码会话）。
// LiMe 不转码，没有活动编码可停；按 Jellyfin 语义返回 204，
// 避免 Pavue 等客户端停机时收到 405 反复重试。
func (h *Handler) activeEncodings(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) sessionPing(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

func decodeOptionalJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
