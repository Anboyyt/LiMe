package probe

// 外部片头片尾库（TheIntroDB）：按 TMDB ID + 季/集拿时间轴，不下载视频。
// 结果落 media_segments（source=theintrodb），查询结果与过期时间存
// segment_external_checks；外部库没数据的集仍回退本地章节/指纹。
//
// 资源约束：
//   - 后台预取队列有界，条目去重，最多 2 个并发 HTTP 请求；
//   - 全局限速（匿名 25 次/10 秒、4500 次/天；带 Key 90 次/10 秒、9 万次/天）；
//   - 单次请求超时 + 响应体上限，失败退避，不阻塞播放主链路。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/store"
)

const (
	externalProvider       = store.SegmentSourceTheIntroDB
	externalQueueSize      = 2048
	externalWorkers        = 2
	externalRequestTimeout = 12 * time.Second
	externalSyncWait       = 800 * time.Millisecond
	externalWindow         = 10 * time.Second
	externalNoneTTL        = 7 * 24 * 3600
	externalErrorTTL       = 3600
	externalMaxBody        = 1 << 20
	externalMaxSegsPerType = 8
)

var theIntroDBBaseURL = "https://api.theintrodb.org/v4/media"

var (
	errExternalDisabled  = errors.New("external segments disabled")
	errExternalDailyCap  = errors.New("external daily limit reached")
	errExternalRateLimit = errors.New("external rate limited")
)

func externalLimits(keyed bool) (perWindow int, daily int) {
	if keyed {
		return 90, 90000
	}
	return 25, 4500
}

type externalService struct {
	p     *Prober
	queue chan string
	sem   chan struct{}

	mu       sync.Mutex
	queued   map[string]bool
	inflight map[string]*externalCall
	started  bool

	rate *externalRateLimiter

	client *http.Client

	hits    atomic.Int64
	misses  atomic.Int64
	errors  atomic.Int64
	dropped atomic.Int64
}

type externalCall struct {
	done chan struct{}
	err  error
}

type externalRateLimiter struct {
	mu           sync.Mutex
	recent       []time.Time
	day          string
	dayCount     int
	backoffUntil time.Time
	fails        int
}

func newExternalService(p *Prober) *externalService {
	return &externalService{
		p:        p,
		queue:    make(chan string, externalQueueSize),
		sem:      make(chan struct{}, externalWorkers),
		queued:   make(map[string]bool, 64),
		inflight: make(map[string]*externalCall, 4),
		rate:     &externalRateLimiter{},
		client: &http.Client{
			Timeout: externalRequestTimeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          4,
				MaxIdleConnsPerHost:   externalWorkers,
				MaxConnsPerHost:       externalWorkers,
				IdleConnTimeout:       60 * time.Second,
				ResponseHeaderTimeout: 10 * time.Second,
			},
		},
	}
}

func (p *Prober) extService() *externalService {
	if p == nil || p.db == nil {
		return nil
	}
	p.extOnce.Do(func() {
		if p.external == nil {
			p.external = newExternalService(p)
		}
	})
	return p.external
}

func (p *Prober) externalEnabled() bool {
	if p == nil || p.db == nil {
		return false
	}
	if v, err := p.db.GetSetting(p.baseCtx(), "segment_external_enabled"); err == nil && v != "" {
		return v == "true" || v == "1"
	}
	return p.segExternalEnabled
}

func (p *Prober) externalKey() string {
	if p == nil || p.db == nil {
		return ""
	}
	if v, err := p.db.GetSetting(p.baseCtx(), "segment_external_key"); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(p.segExternalKey)
}

func (p *Prober) externalRefreshDays() int {
	if p == nil || p.db == nil {
		return 0
	}
	n := p.segExternalRefreshDays
	if v, err := p.db.GetSetting(p.baseCtx(), "segment_external_refresh_days"); err == nil && v != "" {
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

// externalActive 表示外部库是否应该工作：片头片尾提取和外部库开关都打开。
func (p *Prober) externalActive() bool {
	return p != nil && p.db != nil && p.segmentsOn.Load() && p.externalEnabled()
}

// ExternalStatus 给面板显示今日查询次数、命中/无数据/失败与退避。
type ExternalStatus struct {
	Enabled        bool  `json:"Enabled"`
	Keyed          bool  `json:"Keyed"`
	RequestsToday  int   `json:"RequestsToday"`
	DailyLimit     int   `json:"DailyLimit"`
	WindowLimit    int   `json:"WindowLimit"`
	WindowSeconds  int   `json:"WindowSeconds"`
	Hits           int64 `json:"Hits"`
	Misses         int64 `json:"Misses"`
	Errors         int64 `json:"Errors"`
	Dropped        int64 `json:"Dropped"`
	Queue          int   `json:"Queue"`
	BackoffSeconds int64 `json:"BackoffSeconds"`
}

func (p *Prober) ExternalStatus() ExternalStatus {
	if p == nil || p.db == nil {
		return ExternalStatus{}
	}
	st := ExternalStatus{Enabled: p.externalEnabled()}
	keyed := p.externalKey() != ""
	st.Keyed = keyed
	st.WindowLimit, st.DailyLimit = externalLimits(keyed)
	st.WindowSeconds = int(externalWindow / time.Second)
	ext := p.extService()
	if ext == nil {
		return st
	}
	st.Hits = ext.hits.Load()
	st.Misses = ext.misses.Load()
	st.Errors = ext.errors.Load()
	st.Dropped = ext.dropped.Load()
	st.Queue = len(ext.queue)
	ext.rate.mu.Lock()
	now := time.Now()
	day := now.Format("2006-01-02")
	if ext.rate.day != day {
		ext.rate.day = day
		ext.rate.dayCount = 0
	}
	st.RequestsToday = ext.rate.dayCount
	if ext.rate.backoffUntil.After(now) {
		st.BackoffSeconds = int64(ext.rate.backoffUntil.Sub(now).Seconds()) + 1
	}
	ext.rate.mu.Unlock()
	return st
}

// backoffRemaining 返回全局失败退避的剩余时间；<=0 表示当前可请求外部库。
func (r *externalRateLimiter) backoffRemaining() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := time.Until(r.backoffUntil); d > 0 {
		return d
	}
	return 0
}

func (r *externalRateLimiter) noteSuccess() {
	r.mu.Lock()
	r.fails = 0
	r.mu.Unlock()
}

func (r *externalRateLimiter) noteFailure(retryAfter time.Duration) {
	r.mu.Lock()
	r.fails++
	now := time.Now()
	wait := 15 * time.Second
	if retryAfter > 0 {
		wait = retryAfter
	}
	if r.fails >= 3 && wait < 2*time.Minute {
		wait = 2 * time.Minute
	}
	if r.fails >= 6 && wait < 5*time.Minute {
		wait = 5 * time.Minute
	}
	if until := now.Add(wait); until.After(r.backoffUntil) {
		r.backoffUntil = until
	}
	r.mu.Unlock()
}

// wait 按滑动窗口和每日额度等待一个请求槽位；ctx 取消立即返回。
func (r *externalRateLimiter) wait(ctx context.Context, keyed bool) error {
	perWindow, daily := externalLimits(keyed)
	for {
		r.mu.Lock()
		now := time.Now()
		day := now.Format("2006-01-02")
		if r.day != day {
			r.day = day
			r.dayCount = 0
		}
		if r.dayCount >= daily {
			r.mu.Unlock()
			return errExternalDailyCap
		}
		cut := 0
		for cut < len(r.recent) && now.Sub(r.recent[cut]) >= externalWindow {
			cut++
		}
		if cut > 0 {
			r.recent = append(r.recent[:0], r.recent[cut:]...)
		}
		var wait time.Duration
		if now.Before(r.backoffUntil) {
			wait = r.backoffUntil.Sub(now)
		}
		if len(r.recent) >= perWindow {
			w := r.recent[len(r.recent)-perWindow].Add(externalWindow).Sub(now)
			if w > wait {
				wait = w
			}
		}
		if wait <= 0 {
			r.recent = append(r.recent, now)
			if len(r.recent) > perWindow {
				r.recent = r.recent[len(r.recent)-perWindow:]
			}
			r.dayCount++
			r.mu.Unlock()
			return nil
		}
		r.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// needsExternalLookup 快速判断条目是否需要查外部库（缓存/已有片段都跳过）。
func (p *Prober) needsExternalLookup(itemID string) bool {
	if p == nil || p.db == nil || itemID == "" {
		return false
	}
	it, err := p.db.GetItem(p.baseCtx(), itemID)
	if err != nil || it == nil {
		return false
	}
	if it.Type != store.TypeEpisode && it.Type != store.TypeMovie {
		return false
	}
	segs, err := p.db.MediaSegmentsForItem(p.baseCtx(), itemID, nil)
	if err != nil {
		return false
	}
	for _, s := range segs {
		if s.Source != externalProvider {
			return false
		}
	}
	check, err := p.db.GetExternalCheck(p.baseCtx(), itemID, externalProvider)
	if err != nil {
		return false
	}
	if check != nil && (check.ExpiresAt == 0 || check.ExpiresAt > time.Now().Unix()) {
		return false
	}
	return true
}

// PrefetchExternalItem 异步查一个条目的外部标记。
func (p *Prober) PrefetchExternalItem(itemID string) {
	if p == nil || !p.externalActive() || itemID == "" {
		return
	}
	ext := p.extService()
	if ext == nil || !p.needsExternalLookup(itemID) {
		return
	}
	ext.enqueue(itemID)
}

// PrefetchExternalSeason 异步补某一季的外部标记。limit 控制最多提交多少集，
// center 附近的集优先；大季不会一次拉几千集，避免队列和内存压力。
func (p *Prober) PrefetchExternalSeason(seriesID string, season, center, limit int) {
	if p == nil || !p.externalActive() || seriesID == "" || season < 0 {
		return
	}
	ext := p.extService()
	if ext == nil {
		return
	}
	if limit <= 0 {
		limit = 40
	}
	if limit > 60 {
		limit = 60
	}
	ids, err := p.db.SeasonEpisodesNeedingExternal(p.baseCtx(), seriesID, season, externalProvider,
		time.Now().Unix(), center, limit)
	if err != nil || len(ids) == 0 {
		return
	}
	ext.enqueueMany(ids)
}

// PrefetchExternalSeasonSync 同步等待一季外部查询完成（限时），
// 供指纹分析开始前使用：命中足够多时直接跳过指纹，省掉网盘流量。
// parent 取消（播放开始/关闭片头片尾）时立刻停止等待。
func (p *Prober) prefetchExternalSeasonSync(parent context.Context, seriesID string, season int) {
	if p == nil || !p.externalActive() || seriesID == "" || season < 0 {
		return
	}
	ids, err := p.db.SeasonEpisodesNeedingExternal(p.baseCtx(), seriesID, season, externalProvider,
		time.Now().Unix(), 0, 60)
	if err != nil || len(ids) == 0 {
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	// 最多 60 条，2 个并发，配合全局限速和去重；不会无限起 goroutine。
	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(itemID string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			_ = p.ensureExternal(ctx, itemID)
		}(id)
	}
	wg.Wait()
}

// EnsureExternalSegments 供 /MediaSegments 请求兜底：缓存未命中时短暂等待
// 一次外部查询，让第一集起播也能拿到标记；超时由后台继续完成并落库。
func (p *Prober) EnsureExternalSegments(ctx context.Context, itemID string) {
	if p == nil || ctx == nil || !p.externalActive() || itemID == "" {
		return
	}
	if ext := p.extService(); ext == nil || ext.rate.backoffRemaining() > 0 {
		return
	}
	if !p.needsExternalLookup(itemID) {
		return
	}
	_ = p.ensureExternal(ctx, itemID)
}

func (s *externalService) enqueue(itemID string) {
	if itemID == "" {
		return
	}
	s.startWorkers()
	s.mu.Lock()
	if s.queued[itemID] {
		s.mu.Unlock()
		return
	}
	if len(s.queued) >= externalQueueSize {
		s.mu.Unlock()
		s.dropped.Add(1)
		return
	}
	s.queued[itemID] = true
	s.mu.Unlock()
	select {
	case s.queue <- itemID:
	default:
		s.mu.Lock()
		delete(s.queued, itemID)
		s.mu.Unlock()
		s.dropped.Add(1)
	}
}

func (s *externalService) enqueueMany(itemIDs []string) {
	if len(itemIDs) == 0 {
		return
	}
	s.startWorkers()
	for _, id := range itemIDs {
		s.enqueue(id)
	}
}

func (s *externalService) startWorkers() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	for i := 0; i < externalWorkers; i++ {
		go s.worker()
	}
}

func (s *externalService) worker() {
	for id := range s.queue {
		s.mu.Lock()
		delete(s.queued, id)
		s.mu.Unlock()
		if !s.p.externalActive() {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_ = s.p.ensureExternal(ctx, id)
		cancel()
	}
}

// ensureExternal 对一个条目做外部查询；同一 item 并发请求只发起一次 HTTP，
// 并发 goroutine 受 s.sem 限制（2 个）。调用方超时不会中断已开始的后台查询。
func (p *Prober) ensureExternal(ctx context.Context, itemID string) error {
	ext := p.extService()
	if ext == nil || !p.externalActive() {
		return errExternalDisabled
	}
	// 外部库连续失败进入全局退避时直接返回，不再让每个新条目各等一轮
	// 超时/限速；退避结束后再恢复查询。
	if ext.rate.backoffRemaining() > 0 {
		return errExternalRateLimit
	}
	if !p.needsExternalLookup(itemID) {
		return nil
	}
	ext.mu.Lock()
	if c, ok := ext.inflight[itemID]; ok {
		ext.mu.Unlock()
		select {
		case <-c.done:
			return c.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ext.mu.Unlock()

	select {
	case ext.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	ext.mu.Lock()
	if c, ok := ext.inflight[itemID]; ok {
		ext.mu.Unlock()
		<-ext.sem
		select {
		case <-c.done:
			return c.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &externalCall{done: make(chan struct{})}
	ext.inflight[itemID] = call
	ext.mu.Unlock()

	go func() {
		fctx, cancel := context.WithTimeout(p.baseCtx(), externalRequestTimeout+8*time.Second)
		defer cancel()
		err := ext.fetchAndStore(fctx, itemID)
		call.err = err
		<-ext.sem
		ext.mu.Lock()
		delete(ext.inflight, itemID)
		ext.mu.Unlock()
		close(call.done)
	}()

	select {
	case <-call.done:
		return call.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *externalService) fetchAndStore(ctx context.Context, itemID string) error {
	p := s.p
	if !p.externalActive() {
		return errExternalDisabled
	}
	it, err := p.db.GetItem(ctx, itemID)
	if err != nil || it == nil {
		return nil
	}
	if it.Type != store.TypeEpisode && it.Type != store.TypeMovie {
		return nil
	}
	rule := p.segmentRule(it.LibraryID)
	if !rule.NeedsAutoExtraction() {
		return nil
	}
	// 再次检查：并发期间可能已写入结果或被手动标记。
	segs, err := p.db.MediaSegmentsForItem(ctx, itemID, nil)
	if err != nil {
		return err
	}
	for _, seg := range segs {
		if seg.Source != externalProvider {
			return nil
		}
	}
	now := time.Now().Unix()
	if check, err := p.db.GetExternalCheck(ctx, itemID, externalProvider); err == nil && check != nil &&
		(check.ExpiresAt == 0 || check.ExpiresAt > now) {
		return nil
	}

	tmdbID := strings.TrimSpace(it.TmdbID)
	season, episode := 0, 0
	if it.Type == store.TypeEpisode {
		if it.SeriesID == "" || it.ParentIndexNumber < 0 || it.IndexNumber <= 0 {
			return nil
		}
		series, err := p.db.GetItem(ctx, it.SeriesID)
		if err != nil || series == nil || strings.TrimSpace(series.TmdbID) == "" {
			return nil
		}
		tmdbID = strings.TrimSpace(series.TmdbID)
		season, episode = it.ParentIndexNumber, it.IndexNumber
	}
	if tmdbID == "" {
		return nil
	}
	if it.Type == store.TypeMovie {
		season, episode = 0, 0
	}
	runtimeTicks := it.RunTimeTicks
	if runtimeTicks <= 0 {
		if srcs, err := p.db.MediaSourcesByItem(ctx, itemID); err == nil {
			for _, src := range srcs {
				if src != nil && src.DurationTicks > runtimeTicks {
					runtimeTicks = src.DurationTicks
				}
			}
		}
	}

	key := p.externalKey()
	keyed := key != ""
	if err := s.rate.wait(ctx, keyed); err != nil {
		if errors.Is(err, errExternalDailyCap) {
			s.errors.Add(1)
			_ = p.db.SetExternalCheck(ctx, store.ExternalCheck{
				ItemID: itemID, Provider: externalProvider,
				Status:    store.ExternalStatusError,
				ExpiresAt: time.Now().Unix() + 6*3600,
			})
		}
		return err
	}
	res, err := fetchTheIntroDB(ctx, s.client, key, tmdbID, season, episode, runtimeTicks)
	if err != nil {
		s.errors.Add(1)
		s.rate.noteFailure(retryAfterOf(err))
		expires := time.Now().Unix() + externalErrorTTL
		if errors.Is(err, errExternalDailyCap) {
			expires = time.Now().Unix() + 6*3600
		}
		_ = p.db.SetExternalCheck(ctx, store.ExternalCheck{
			ItemID: itemID, Provider: externalProvider,
			Status: store.ExternalStatusError, ExpiresAt: expires,
		})
		if p.log != nil && s.errors.Load() <= 3 {
			p.log.Warn("theintrodb lookup failed", "item", itemID, "err", firstLine(err.Error()))
		}
		return err
	}
	s.rate.noteSuccess()
	if len(res) == 0 {
		s.misses.Add(1)
		_ = p.db.SetExternalCheck(ctx, store.ExternalCheck{
			ItemID: itemID, Provider: externalProvider,
			Status:    store.ExternalStatusNone,
			ExpiresAt: time.Now().Unix() + externalNoneTTL,
		})
		return nil
	}
	res = filterSegmentsForRule(res, rule)
	if len(res) == 0 {
		s.misses.Add(1)
		_ = p.db.SetExternalCheck(ctx, store.ExternalCheck{
			ItemID: itemID, Provider: externalProvider,
			Status:    store.ExternalStatusNone,
			ExpiresAt: time.Now().Unix() + externalNoneTTL,
		})
		return nil
	}
	note := fmt.Sprintf("theintrodb:%d", len(res))
	applied, err := p.db.ApplyExternalSegments(ctx, itemID, res, externalProvider, note)
	if err != nil {
		s.errors.Add(1)
		return err
	}
	if !applied {
		return nil
	}
	expires := int64(0)
	if days := p.externalRefreshDays(); days > 0 {
		expires = time.Now().Unix() + int64(days)*24*3600
	}
	_ = p.db.SetExternalCheck(ctx, store.ExternalCheck{
		ItemID: itemID, Provider: externalProvider,
		Status: store.ExternalStatusFound, ExpiresAt: expires,
	})
	s.hits.Add(1)
	if p.log != nil {
		p.log.Debug("external segments applied", "event", "segment.external",
			"item", itemID, "segments", len(res), "provider", externalProvider)
	}
	return nil
}

type theIntroDBSegment struct {
	StartMS *int64 `json:"start_ms"`
	EndMS   *int64 `json:"end_ms"`
}

type theIntroDBResponse struct {
	Type    string              `json:"type"`
	Intro   []theIntroDBSegment `json:"intro"`
	Recap   []theIntroDBSegment `json:"recap"`
	Credits []theIntroDBSegment `json:"credits"`
	Preview []theIntroDBSegment `json:"preview"`
}

type introDBHTTPError struct {
	status     int
	retryAfter time.Duration
	body       string
}

func (e *introDBHTTPError) Error() string {
	if e.body != "" {
		return fmt.Sprintf("theintrodb HTTP %d: %s", e.status, e.body)
	}
	return fmt.Sprintf("theintrodb HTTP %d", e.status)
}

func retryAfterOf(err error) time.Duration {
	var he *introDBHTTPError
	if errors.As(err, &he) {
		return he.retryAfter
	}
	return 0
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		if n > 600 {
			n = 600
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			if d > 10*time.Minute {
				d = 10 * time.Minute
			}
			return d
		}
	}
	return 0
}

// fetchTheIntroDB 请求单个条目并转换成 store.MediaSegment；404/无数据返回空。
// 曾经出现过带 duration_ms 返回 HTTP 500、不带时 200 的情况，所以带时长
// 请求遇到 5xx 时去掉 duration_ms 再试一次。
func fetchTheIntroDB(ctx context.Context, client *http.Client, apiKey, tmdbID string, season, episode int, runtimeTicks int64) ([]store.MediaSegment, error) {
	segs, err := fetchTheIntroDBOnce(ctx, client, apiKey, tmdbID, season, episode, runtimeTicks, runtimeTicks > 0)
	if err == nil || runtimeTicks <= 0 {
		return segs, err
	}
	var he *introDBHTTPError
	if errors.As(err, &he) && he.status >= 500 {
		return fetchTheIntroDBOnce(ctx, client, apiKey, tmdbID, season, episode, runtimeTicks, false)
	}
	return segs, err
}

func fetchTheIntroDBOnce(ctx context.Context, client *http.Client, apiKey, tmdbID string, season, episode int, runtimeTicks int64, withDuration bool) ([]store.MediaSegment, error) {
	if client == nil {
		client = http.DefaultClient
	}
	q := url.Values{}
	q.Set("tmdb_id", tmdbID)
	if season >= 0 && episode > 0 {
		q.Set("season", strconv.Itoa(season))
		q.Set("episode", strconv.Itoa(episode))
	}
	if withDuration && runtimeTicks > 0 {
		q.Set("duration_ms", strconv.FormatInt(runtimeTicks/10000, 10))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, theIntroDBBaseURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "LiMe")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, externalMaxBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 160 {
			msg = msg[:160]
		}
		return nil, &introDBHTTPError{
			status:     resp.StatusCode,
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			body:       msg,
		}
	}
	var raw theIntroDBResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode theintrodb response: %w", err)
	}
	return convertIntroDBSegments(&raw, runtimeTicks), nil
}

func convertIntroDBSegments(raw *theIntroDBResponse, runtimeTicks int64) []store.MediaSegment {
	if raw == nil {
		return nil
	}
	out := make([]store.MediaSegment, 0, 4)
	add := func(list []theIntroDBSegment, typ string) {
		n := 0
		for _, s := range list {
			if n >= externalMaxSegsPerType {
				break
			}
			var startMS int64
			if s.StartMS != nil {
				startMS = *s.StartMS
			}
			if startMS < 0 {
				continue
			}
			startTicks := startMS * 10000 // 1ms = 10,000 ticks (100ns)
			var endTicks int64
			if s.EndMS == nil {
				if runtimeTicks <= 0 {
					continue
				}
				endTicks = runtimeTicks
			} else {
				endTicks = *s.EndMS * 10000
			}
			if endTicks <= startTicks {
				continue
			}
			if runtimeTicks > 0 {
				if startTicks >= runtimeTicks {
					continue
				}
				// 超出时长太多说明片源版本/集号不匹配，丢弃这条。
				if endTicks > runtimeTicks+120*10_000_000 {
					continue
				}
				if endTicks > runtimeTicks {
					endTicks = runtimeTicks
				}
			}
			dur := endTicks - startTicks
			if dur < 3*10_000_000 || dur > 6*3600*10_000_000 {
				continue
			}
			out = append(out, store.MediaSegment{
				Type: typ, StartTicks: startTicks, EndTicks: endTicks, Source: externalProvider, Confidence: 0.9,
			})
			n++
		}
	}
	add(raw.Intro, store.SegmentIntro)
	add(raw.Recap, store.SegmentRecap)
	add(raw.Credits, store.SegmentOutro)
	add(raw.Preview, store.SegmentPreview)
	return out
}
