package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/activity"
	"lime/internal/store"
	"lime/internal/upstream"
)

// VidHub 等客户端会缓存 /Shows/{id}/Episodes 响应，之后直接拿
// MediaSources[].DirectStreamUrl 起播，不一定再调 PlaybackInfo。
// 列表里的直链优先从缓存带出；没命中就后台预热，不阻塞列表响应。
type directURLsKey struct{}

// preloadedSourcesKey 让同一请求里的 resolveDirectURLs 和 itemsToDto 共用
// 一次 MediaSourcesByItems 查询结果，避免剧集列表把上千个片源查两遍。
type preloadedSourcesKey struct{}

type preloadedSourcesBox struct {
	byItem map[string][]*store.MediaSource
}

func withPreloadedSources(ctx context.Context, byItem map[string][]*store.MediaSource) context.Context {
	return context.WithValue(ctx, preloadedSourcesKey{}, &preloadedSourcesBox{byItem: byItem})
}

func preloadedSources(ctx context.Context) map[string][]*store.MediaSource {
	if b, ok := ctx.Value(preloadedSourcesKey{}).(*preloadedSourcesBox); ok && b != nil {
		return b.byItem
	}
	return nil
}

func withDirectURLs(ctx context.Context, m map[string]string) context.Context {
	return context.WithValue(ctx, directURLsKey{}, m)
}

func directURLFor(ctx context.Context, sourceID string) string {
	m, _ := ctx.Value(directURLsKey{}).(map[string]string)
	return m[sourceID]
}

// 单次列表请求最多预热多少个未命中缓存的片源。剧集列表一次可能返回上千集，
// 全部入队会让后台持续打 PanSave 并和真正起播抢资源；前几个预热，其余起播时按需解析。
const maxListDirectWarm = 20

// 预热队列每批最多处理多少个，避免大 batch 期间新来的详情页预热（urgent）等太久。
const maxWarmBatch = 16

// 后台预热单次的解析预算。比起播 auto 模式的 500ms 宽一些：
// 预热在后台跑，超时太紧反而容易留下负缓存，起播加入 inflight 时也会跟着失败。
const warmResolveBudget = 1500 * time.Millisecond

// 预热批次按 (解析地址, UA) 合并。正在跑时新请求只入队，不再丢弃。
// warmPausedPoll 是播放期间列表批量预热的让路轮询间隔：PanSave 对 115 STRM
// 直链解析是串行队列（每个约 200ms），播放中继续塞几十个列表预热，会把切集
// 时真正起播的解析堵在后面好几秒。详情页单条预热（urgent）不受影响。
const warmPausedPoll = 300 * time.Millisecond

type warmItem struct {
	src *store.MediaSource
	ua  string
	// loc 非空时用已按请求计算好的解析地址（详情页兼容地址改写），
	// 否则直接用 src.URL。
	loc string
	// urgent 标记详情页单条预热：优先处理并使用 Critical 优先级，
	// 避免排在列表批量预热后面、或在背景槽位占满时被起播请求卡住。
	urgent bool
}

func (it warmItem) raw() string {
	if it.loc != "" {
		return it.loc
	}
	return it.src.URL
}

var warmState = struct {
	sync.Mutex
	pending map[string]warmItem
	urgent  map[string]warmItem
	running bool
}{pending: make(map[string]warmItem), urgent: make(map[string]warmItem)}

// resolveDirectURLs 只把缓存命中的直链带进列表响应，未命中的片源
// 丢给后台预热。以前这里同步等 600ms，剧集页会固定被拖慢。
func (h *Handler) resolveDirectURLs(r *http.Request, items []*store.Item) map[string]string {
	if !h.playbackDirect.Load() || !h.resolveRedirect.Load() || len(items) == 0 ||
		usesRelativeStreamURL(r) || !h.isDirectURLClient(r.UserAgent()) {
		return nil
	}
	// 开启地址改写时，serveStream 解析的是改写后的地址，和这里的原始
	// STRM 地址不是同一个缓存 key；预热只会白打 PanSave，直接跳过。
	if h.cfg.RewriteEnabled {
		return nil
	}
	// MediaPathStrm 生效时（走 PanSave 反代同播），列表里的 Path/DirectStreamUrl
	// 都是反代地址，listMediaSources 也会忽略这里解析出的 CDN 直链；再预热就是
	// 纯浪费：每次打开列表都会往 PanSave 塞最多 20 个 STRM 解析请求，而 PanSave
	// 对 115 普通 STRM 直链是串行处理（每个 ~200ms），几十个排下来会把真正起播
	// 的链接请求堵在后面好几秒，表现为「片源已探测过但起播很慢」。
	if h.mediaPathStrm(r) {
		return nil
	}
	ua := r.UserAgent()

	sourcesByItem := preloadedSources(r.Context())
	if sourcesByItem == nil {
		ids := make([]string, 0, len(items))
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		var err error
		sourcesByItem, err = h.db.MediaSourcesByItems(r.Context(), ids)
		if err != nil {
			return nil
		}
	}

	out := make(map[string]string, len(items))
	missing := make([]*store.MediaSource, 0, maxListDirectWarm)
	for _, it := range items {
		srcs := sourcesByItem[it.ID]
		if len(srcs) == 0 {
			continue
		}
		// 只解析第一个片源：客户端默认播的就是它，其余版本走 LiMe 302。
		src := srcs[0]
		if u, ok := lookupResolvedLink(src.URL, ua); ok {
			out[src.ID] = u
			continue
		}
		if len(missing) < maxListDirectWarm {
			missing = append(missing, src)
		}
	}
	if len(missing) > 0 {
		h.warmDirectURLs(missing, ua)
	}
	return out
}

// warmDirectURLs 在后台把列表片源解析进缓存。用 resolveBounded 而不是
// resolveURL：批量任务的预算超时是设计内行为，不该计入熔断，否则一次
// 翻页就能把加速关掉五分钟。
func (h *Handler) warmDirectURLs(srcs []*store.MediaSource, ua string) {
	if len(srcs) == 0 {
		return
	}
	if len(srcs) > maxListDirectWarm {
		srcs = srcs[:maxListDirectWarm]
	}
	items := make([]warmItem, 0, len(srcs))
	for _, src := range srcs {
		items = append(items, warmItem{src: src, ua: ua})
	}
	h.enqueueDirectWarm(items)
}

// warmDirectLocation 预热单个已经按请求算好的解析地址（详情页用）。
// 只入队这一个片源，不触发任何整剧/整季任务。
func (h *Handler) warmDirectLocation(src *store.MediaSource, loc, ua string) {
	if src == nil || strings.TrimSpace(loc) == "" {
		return
	}
	h.enqueueDirectWarm([]warmItem{{src: src, ua: ua, loc: loc, urgent: true}})
}

func (h *Handler) enqueueDirectWarm(items []warmItem) {
	if len(items) == 0 {
		return
	}
	start := false
	warmState.Lock()
	if warmState.pending == nil {
		warmState.pending = make(map[string]warmItem)
	}
	if warmState.urgent == nil {
		warmState.urgent = make(map[string]warmItem)
	}
	for _, it := range items {
		key := it.raw() + "\x00" + it.ua
		if it.urgent {
			warmState.urgent[key] = it
			delete(warmState.pending, key)
		} else if _, exists := warmState.urgent[key]; !exists {
			warmState.pending[key] = it
		}
	}
	if !warmState.running {
		warmState.running = true
		start = true
	}
	warmState.Unlock()
	if start {
		go h.runDirectURLWarm()
	}
}

func (h *Handler) runDirectURLWarm() {
	for {
		warmState.Lock()
		batch := make([]warmItem, 0, maxWarmBatch)
		// 详情页预热优先，避免被列表批量预热的大 batch 卡住。
		if len(warmState.urgent) > 0 {
			for key, it := range warmState.urgent {
				batch = append(batch, it)
				delete(warmState.urgent, key)
				if len(batch) >= maxWarmBatch {
					break
				}
			}
			warmState.Unlock()
		} else if len(warmState.pending) > 0 && activity.Active() {
			// 正在播放：列表批量预热先让路，等播放空闲（或来了 urgent）再跑。
			warmState.Unlock()
			time.Sleep(warmPausedPoll)
			continue
		} else {
			for key, it := range warmState.pending {
				batch = append(batch, it)
				delete(warmState.pending, key)
				if len(batch) >= maxWarmBatch {
					break
				}
			}
			warmState.Unlock()
		}
		if len(batch) == 0 {
			warmState.Lock()
			if len(warmState.pending) == 0 && len(warmState.urgent) == 0 {
				warmState.running = false
				warmState.Unlock()
				return
			}
			warmState.Unlock()
			continue
		}
		h.processDirectURLWarm(batch)
	}
}

func (h *Handler) processDirectURLWarm(batch []warmItem) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	concurrency := h.directURLConcurrencyValue()
	if activity.Active() {
		concurrency -= h.playbackReserveValue()
	}
	if concurrency < 1 {
		concurrency = 1
	}
	sem := make(chan struct{}, concurrency)
	var (
		wg     sync.WaitGroup
		failed atomic.Int32
	)
	for _, it := range batch {
		wg.Add(1)
		sem <- struct{}{}
		go func(it warmItem) {
			defer wg.Done()
			defer func() { <-sem }()
			priority := upstream.Background
			if it.urgent {
				priority = upstream.Critical
			}
			if _, err := h.resolveBoundedPriority(ctx, it.raw(), it.ua, warmResolveBudget, priority); err != nil {
				failed.Add(1)
			}
		}(it)
	}
	wg.Wait()
	if n := failed.Load(); n > 0 {
		h.log.Debug("direct url warm done", "total", len(batch), "failed", n,
			"concurrency", concurrency)
	}
}
