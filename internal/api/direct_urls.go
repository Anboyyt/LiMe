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
)

// VidHub 等客户端会缓存 /Shows/{id}/Episodes 响应，之后直接拿
// MediaSources[].DirectStreamUrl 起播，不一定再调 PlaybackInfo。
// 列表里的直链优先从缓存带出；没命中就后台预热，不阻塞列表响应。
type directURLsKey struct{}

func withDirectURLs(ctx context.Context, m map[string]string) context.Context {
	return context.WithValue(ctx, directURLsKey{}, m)
}

func directURLFor(ctx context.Context, sourceID string) string {
	m, _ := ctx.Value(directURLsKey{}).(map[string]string)
	return m[sourceID]
}

// 预热批次按 (解析地址, UA) 合并。正在跑时新请求只入队，不再丢弃。
type warmItem struct {
	src *store.MediaSource
	ua  string
	// loc 非空时用已按请求计算好的解析地址（详情页兼容地址改写），
	// 否则直接用 src.URL。
	loc string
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
	running bool
}{pending: make(map[string]warmItem)}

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
	ua := r.UserAgent()

	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	sourcesByItem, err := h.db.MediaSourcesByItems(ids)
	if err != nil {
		return nil
	}

	out := make(map[string]string, len(items))
	missing := make([]*store.MediaSource, 0, len(items))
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
		missing = append(missing, src)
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
	h.enqueueDirectWarm([]warmItem{{src: src, ua: ua, loc: loc}})
}

func (h *Handler) enqueueDirectWarm(items []warmItem) {
	if len(items) == 0 {
		return
	}
	start := false
	warmState.Lock()
	for _, it := range items {
		warmState.pending[it.raw()+"\x00"+it.ua] = it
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
		batch := make([]warmItem, 0, len(warmState.pending))
		for key, it := range warmState.pending {
			batch = append(batch, it)
			delete(warmState.pending, key)
		}
		warmState.Unlock()
		if len(batch) == 0 {
			warmState.Lock()
			if len(warmState.pending) == 0 {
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
			if _, err := h.resolveBounded(ctx, it.raw(), it.ua, autoResolveTimeout); err != nil {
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
