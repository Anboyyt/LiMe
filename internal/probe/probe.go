// Package probe 用 ffprobe 远程探测片源的完整媒体信息（视频/音频/字幕轨道）。
// 只探测 PanSave 的反代地址，结果落库缓存；每个片源只探一次。
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/activity"
	"lime/internal/config"
	"lime/internal/dovi"
	"lime/internal/nightly"
	"lime/internal/store"
	"lime/internal/upstream"
)

type Prober struct {
	enabled bool
	// ctx 在 Shutdown 时取消：worker 停止取新任务、在跑的 ffprobe/ffmpeg 立即被杀，
	// 后台调度循环随之退出，避免停机后继续访问已关闭的数据库。
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	segmentsOn atomic.Bool
	bin        string
	ffmpegBin  string
	db         *store.DB
	log        *slog.Logger
	timeout    time.Duration
	// criticalQueue 只给 PlaybackInfo 起播用：用户正在等这一次探测结果，
	// 不能被几十集章节回填或夜间批量排在前面。
	criticalQueue chan probeJob
	queue         chan probeJob // 高优先级：新入库/当前剧集
	lowQueue      chan probeJob // 低优先级：夜间批量/回填
	segQueued     atomic.Int64
	segActive     atomic.Int64
	workers       int
	ingestMax     int
	recentDays    int

	// 指纹分析的默认参数；面板设置（segment_concurrency /
	// segment_prefer_low_bitrate）运行时优先。
	segConcurrency int
	segPreferLow   bool

	// 外部片头片尾库（TheIntroDB）默认参数；面板设置写 DB，运行时优先。
	segExternalEnabled     bool
	segExternalKey         string
	segExternalRefreshDays int
	extOnce                sync.Once
	external               *externalService

	mu       sync.Mutex
	inflight map[string]chan struct{}

	lowMu     sync.Mutex
	lowActive int
	lowWake   chan struct{}
	bgLimit   atomic.Int32
	reserve   atomic.Int32

	// 独占任务（扫描/刮削等）占用共享门时，已取出的低优先级任务暂存到这里，
	// 不能让 worker 卡在等门，否则起播关键任务没人处理。
	deferredMu  sync.Mutex
	deferredLow []probeJob

	// 115/PanSave 全局并发上限，和 API 的直链解析共用。用 atomic 是因为
	// worker 启动后才注入，不能在 goroutine 里裸读。
	upstream atomic.Pointer[upstream.Limiter]

	segmentRulesMu sync.RWMutex
	segmentRules   map[string]store.LibrarySegmentRule

	warmupMu  sync.Mutex
	warmupCfg WarmupConfig
	warmupOn  bool

	// segTriggers 记录最近一次「开始看某部剧→整剧补片段」的时间，避免每集都触发。
	segTrigMu   sync.Mutex
	segTriggers map[string]time.Time

	paused        atomic.Bool
	fpRunning     atomic.Bool
	fullRequested atomic.Bool
	// fullImmediate 表示「立即全量探测」：不受夜间时间窗和夜间开关限制。
	fullImmediate atomic.Bool
	// schedWake 唤醒 runNightly，让全量探测登记、取消和设置修改立即生效。
	schedWake chan struct{}
	// segTargetWake 唤醒精准队列调度，避免没有任务时每分钟空查数据库。
	segTargetWake chan struct{}
	// fpSeasonLast 记录每季上次指纹分析时间，避免新集连续入库时反复扫同一季。
	// fpSeasonFocus 记录上次分析覆盖的集；同一季里又来了新集时放行，
	// 否则连续入库的第二集会因为 30 分钟去重被永久跳过。
	// fpRetryPending 合并「已有别的季在跑」/「播放中暂停」时的延迟重试，
	// 避免每次触发各起一个定时器。
	// fpCancel 取消当前正在跑的指纹任务（关闭片头片尾时立即中断 ffmpeg）。
	fpMu           sync.Mutex
	fpSeasonLast   map[string]time.Time
	fpSeasonFocus  map[string]map[string]bool
	fpRetryPending map[string]map[string]bool
	fpCancel       context.CancelFunc
	fpNowMu        sync.Mutex
	fpNowSeries    string
	fpNowSeason    int
	fpNowStarted   time.Time

	// fails 按类别聚合探测失败，日志限流并给面板提供失败计数。
	fails *probeFailTracker
}

// probeJob 让探测和片段回填共用同一个 worker 池。
type probeJob struct {
	key          string
	sourceID     string
	segmentsOnly bool
	// critical 表示用户在等这个结果（PlaybackInfo 同步等待），
	// 占用上游槽位时走 Critical，并优先被 worker 取走。
	critical bool
	// low 表示夜间/回填队列，执行期间持有后台共享门：扫描/刮削等独占任务
	// 到来后不再放行新的低优先级任务，避免和它们并发抢盘抢库。
	low bool
	// force 表示即使片源已经是 done 也重新探测（杜比视界元数据回填用）。
	force bool
}

func New(cfg config.Config, db *store.DB, log *slog.Logger) *Prober {
	ctx, cancel := context.WithCancel(context.Background())
	p := &Prober{
		ctx:                    ctx,
		cancel:                 cancel,
		db:                     db,
		log:                    log.With("component", "probe"),
		timeout:                cfg.ProbeTimeout,
		criticalQueue:          make(chan probeJob, 256),
		queue:                  make(chan probeJob, 4096),
		lowQueue:               make(chan probeJob, 4096),
		lowWake:                make(chan struct{}, 1),
		schedWake:              make(chan struct{}, 1),
		segTargetWake:          make(chan struct{}, 1),
		ingestMax:              cfg.ProbeIngestMax,
		recentDays:             cfg.ProbeRecentDays,
		inflight:               make(map[string]chan struct{}),
		segmentRules:           make(map[string]store.LibrarySegmentRule),
		segTriggers:            make(map[string]time.Time),
		fpSeasonLast:           make(map[string]time.Time),
		fpSeasonFocus:          make(map[string]map[string]bool),
		fpRetryPending:         make(map[string]map[string]bool),
		segConcurrency:         cfg.SegmentConcurrency,
		segPreferLow:           cfg.SegmentPreferLowBitrate,
		segExternalEnabled:     cfg.SegmentExternalEnabled,
		segExternalKey:         cfg.SegmentExternalAPIKey,
		segExternalRefreshDays: cfg.SegmentExternalRefreshDays,
		fails:                  newProbeFailTracker(),
	}
	p.segmentsOn.Store(cfg.SegmentExtract)
	p.SetConcurrency(cfg.BackgroundConcurrency, cfg.PlaybackReserve)
	p.ReloadSegmentRules()
	if !cfg.ProbeEnabled {
		return p
	}
	if !ffprobeAvailable() {
		p.log.Warn("ffprobe not found; media probing disabled")
		return p
	}
	bin, err := exec.LookPath("ffprobe")
	if err != nil {
		return p
	}
	p.enabled = true
	p.bin = bin
	if fb, err := exec.LookPath("ffmpeg"); err == nil {
		p.ffmpegBin = fb
	} else {
		p.log.Warn("ffmpeg not found; audio fingerprint disabled")
	}

	workers := cfg.ProbeWorkers
	if workers <= 0 {
		workers = 4
	}
	if workers > 32 {
		workers = 32
	}
	p.workers = workers
	for i := 0; i < workers; i++ {
		p.wg.Add(1)
		go p.worker()
	}
	p.log.Info("media probe enabled", "event", "probe.start",
		"ffprobe", bin, "workers", workers, "timeout", cfg.ProbeTimeout.String())
	return p
}

func ffprobeAvailable() bool {
	_, err := exec.LookPath("ffprobe")
	return err == nil
}

// baseCtx 返回根 context；测试里直接构造的 Prober 没有 ctx 时退化为 Background。
func (p *Prober) baseCtx() context.Context {
	if p != nil && p.ctx != nil {
		return p.ctx
	}
	return context.Background()
}

func (p *Prober) stopped() bool {
	return p != nil && p.ctx != nil && p.ctx.Err() != nil
}

// sleep 等待 d，停机时立即返回 false。
func (p *Prober) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-p.baseCtx().Done():
		return false
	}
}

// Shutdown 停止探测 worker 和后台调度循环，等待在跑的任务退出。
// 必须在关闭数据库之前调用，否则 worker 会刷出 database is closed 告警。
func (p *Prober) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.fpMu.Lock()
	cancelFP := p.fpCancel
	p.fpMu.Unlock()
	if cancelFP != nil {
		cancelFP()
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReloadSegmentRules 刷新库级片头片尾规则缓存。面板保存后调用。
func (p *Prober) ReloadSegmentRules() {
	if p == nil {
		return
	}
	rules, err := p.db.ListLibrarySegmentRules(context.Background())
	if err != nil {
		p.log.Warn("load library segment rules failed", "err", err)
		return
	}
	p.segmentRulesMu.Lock()
	p.segmentRules = rules
	p.segmentRulesMu.Unlock()
}

func (p *Prober) segmentRule(libraryID string) store.LibrarySegmentRule {
	if p == nil || libraryID == "" {
		return store.DefaultLibrarySegmentRule(libraryID)
	}
	p.segmentRulesMu.RLock()
	r, ok := p.segmentRules[libraryID]
	p.segmentRulesMu.RUnlock()
	if !ok {
		return store.DefaultLibrarySegmentRule(libraryID)
	}
	return r
}

// Enabled 表示 ffprobe 可用且配置打开了探测。
func (p *Prober) Enabled() bool { return p != nil && p.enabled }

// SetPaused 暂停/恢复片源探测：暂停后不再接受新探测，已排队的探测任务
// 由 worker 直接跳过（片源仍是待探测，恢复后会重排）。片头片尾分析由
// segment_extract 独立开关控制，不受这里影响。正在跑的 ffprobe 会等它结束。
func (p *Prober) SetPaused(on bool) {
	if p == nil {
		return
	}
	p.paused.Store(on)
	if on {
		p.log.Info("media probe paused", "event", "probe.pause")
	} else {
		p.log.Info("media probe resumed", "event", "probe.resume")
		p.wakeScheduler()
	}
}

// Paused 表示探测是否被面板手动暂停。
func (p *Prober) Paused() bool { return p != nil && p.paused.Load() }

// QueueStats 给运维面板展示探测队列的积压与在跑数量。
type QueueStats struct {
	Enabled  bool `json:"Enabled"`
	Paused   bool `json:"Paused"`
	Pending  int  `json:"Pending"`
	High     int  `json:"High"`
	Critical int  `json:"Critical,omitempty"`
	Low      int  `json:"Low"`
	Inflight int  `json:"Inflight"`
	Workers  int  `json:"Workers"`
	LowLimit int  `json:"LowLimit"`
	Playback bool `json:"Playback"`
	// Failed/FailedKinds 是进程启动以来的探测失败累计，按类别聚合。
	Failed      int64  `json:"Failed,omitempty"`
	FailedKinds string `json:"FailedKinds,omitempty"`
}

// QueueStats 返回队列快照。Pending 是还没被 worker 取走的任务，
// Inflight 是已经取出、正在探测或分析的片源。
func (p *Prober) QueueStats() QueueStats {
	if p == nil {
		return QueueStats{}
	}
	st := QueueStats{
		Enabled: p.enabled, Paused: p.paused.Load(),
		High: len(p.queue), Critical: len(p.criticalQueue), Low: len(p.lowQueue),
		Workers: p.workers, LowLimit: p.lowLimit(), Playback: activity.Active(),
	}
	st.Pending = st.High + st.Critical + st.Low
	p.mu.Lock()
	st.Inflight = len(p.inflight)
	p.mu.Unlock()
	if p.fails != nil {
		st.Failed = p.fails.total()
		st.FailedKinds = p.fails.summary(3)
	}
	return st
}

// FullRequested 表示用户登记了全量探测，实际处理会强制 scope=all。
func (p *Prober) FullRequested() bool {
	return p != nil && p.fullRequested.Load()
}

// FullImmediate 表示全量探测要求立即执行（不受夜间时间窗与夜间开关限制）。
func (p *Prober) FullImmediate() bool {
	return p != nil && p.fullImmediate.Load()
}

func (p *Prober) wakeScheduler() {
	if p == nil || p.schedWake == nil {
		return
	}
	select {
	case p.schedWake <- struct{}{}:
	default:
	}
}

func (p *Prober) schedWakeCh() <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.schedWake
}

// waitScheduler 最多等 d，期间被唤醒会立即返回；nil 通道时退化为纯计时。
// 返回 false 表示探测已停机。
func (p *Prober) waitScheduler(d time.Duration) bool {
	if p.stopped() {
		return false
	}
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-p.schedWakeCh():
		return true
	case <-p.baseCtx().Done():
		return false
	}
}

// FullProgress 返回全量探测的已处理/总数，用于面板进度条。
func (p *Prober) FullProgress() (int, int) {
	if p == nil || !p.fullRequested.Load() {
		return 0, 0
	}
	var total int
	if v, err := p.db.GetSetting(p.baseCtx(), "probe_full_total"); err == nil && v != "" {
		total, _ = strconv.Atoi(v)
	}
	if total <= 0 {
		return 0, 0
	}
	pending := p.db.ProbePendingTotal(context.Background())
	done := total - pending
	if done < 0 {
		done = 0
	}
	if done > total {
		done = total
	}
	return done, total
}

// RequestFullProbe 登记全量探测；实际执行仍受夜间时间窗限制。
func (p *Prober) RequestFullProbe() error {
	return p.requestFullProbe(false)
}

// RequestFullProbeNow 登记全量探测并立即执行，不受夜间时间窗和夜间开关限制；
// 仍受手动暂停与共享并发上限约束，可由 CancelFullProbe 取消。
func (p *Prober) RequestFullProbeNow() error {
	return p.requestFullProbe(true)
}

func (p *Prober) requestFullProbe(immediate bool) error {
	if p == nil || !p.enabled {
		return fmt.Errorf("probe disabled")
	}
	if err := p.db.SetSetting(p.baseCtx(), "probe_full_requested", "true"); err != nil {
		return err
	}
	if err := p.db.SetSetting(p.baseCtx(), "probe_full_immediate", strconv.FormatBool(immediate)); err != nil {
		return err
	}
	p.fullRequested.Store(true)
	p.fullImmediate.Store(immediate)
	total := p.db.ProbePendingTotal(context.Background())
	_ = p.db.SetSetting(p.baseCtx(), "probe_full_total", strconv.Itoa(total))
	if immediate {
		p.log.Info("instant probe full requested", "pending", total)
	} else {
		p.log.Info("nightly probe full requested", "pending", total)
	}
	p.wakeScheduler()
	return nil
}

// CancelFullProbe 取消已登记的全量探测。
func (p *Prober) CancelFullProbe() error {
	if p == nil {
		return nil
	}
	p.fullRequested.Store(false)
	p.fullImmediate.Store(false)
	err := p.db.SetSetting(p.baseCtx(), "probe_full_requested", "false")
	_ = p.db.SetSetting(p.baseCtx(), "probe_full_immediate", "false")
	_ = p.db.SetSetting(p.baseCtx(), "probe_full_total", "0")
	p.log.Info("probe full cancelled")
	p.wakeScheduler()
	return err
}

// NightlyOpen 表示当前是否在夜间探测时间窗内。
func (p *Prober) NightlyOpen() bool {
	return p != nil && p.warmupConfig().open(time.Now())
}

func (p *Prober) finishFullProbeIfDone() {
	if p == nil || !p.fullRequested.Load() {
		return
	}
	total := p.db.ProbePendingTotal(context.Background())
	if total > 0 {
		return
	}
	p.fullRequested.Store(false)
	p.fullImmediate.Store(false)
	_ = p.db.SetSetting(p.baseCtx(), "probe_full_requested", "false")
	_ = p.db.SetSetting(p.baseCtx(), "probe_full_immediate", "false")
	_ = p.db.SetSetting(p.baseCtx(), "probe_full_total", "0")
	p.log.Info("probe full done")
}

func (p *Prober) ingestLimit() int {
	n := p.ingestMax
	if v, err := p.db.GetSetting(p.baseCtx(), "probe_ingest_max"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil && x >= 0 {
			n = x
		}
	}
	if n < 0 {
		n = 0
	}
	return n
}

func (p *Prober) recentDaysValue() int {
	n := p.recentDays
	if v, err := p.db.GetSetting(p.baseCtx(), "probe_recent_days"); err == nil && v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 {
			n = x
		}
	}
	if n <= 0 {
		n = 30
	}
	return n
}

// Enqueue 把片源加入探测队列，返回一个完成信号（已在探测中则返回现有的）。
// 默认是高优先级；夜间批量请用 EnqueueLow。
func (p *Prober) Enqueue(src *store.MediaSource) <-chan struct{} {
	return p.enqueueProbe(src, p.queue, false)
}

// EnqueueCritical 给 PlaybackInfo 用：用户在等这次探测，必须优先。
func (p *Prober) EnqueueCritical(src *store.MediaSource) <-chan struct{} {
	return p.enqueueProbe(src, p.criticalQueue, true)
}

// EnqueueDetail 给详情页预热用：critical 队列积压超过一半时改走普通高优先级
// 队列，避免快速连开多个详情把真正起播（PlaybackInfo）要等的探测挤到后面。
func (p *Prober) EnqueueDetail(src *store.MediaSource) <-chan struct{} {
	if p == nil {
		return nil
	}
	if len(p.criticalQueue) >= cap(p.criticalQueue)/2 {
		return p.Enqueue(src)
	}
	return p.enqueueProbe(src, p.criticalQueue, true)
}

// EnqueueLow 把片源放进夜间/回填队列。播放活动时这类任务让出预留并发。
func (p *Prober) EnqueueLow(src *store.MediaSource) <-chan struct{} {
	return p.enqueueProbe(src, p.lowQueue, false)
}

// EnqueueReprobeLow 重新探测一个已探测过的片源（忽略 done 缓存），走低优先级队列。
// 只给后台元数据回填用。
func (p *Prober) EnqueueReprobeLow(src *store.MediaSource) <-chan struct{} {
	return p.enqueueProbeForce(src, p.lowQueue, false, true)
}

func (p *Prober) enqueueProbe(src *store.MediaSource, q chan probeJob, critical bool) <-chan struct{} {
	return p.enqueueProbeForce(src, q, critical, false)
}

// 文件名明确是杜比视界的片源探测失败后，起播/详情允许多快重试一次。
const doviFailedRetryAfter = 10 * time.Minute

func (p *Prober) enqueueProbeForce(src *store.MediaSource, q chan probeJob, critical, force bool) <-chan struct{} {
	if p == nil || !p.enabled || p.paused.Load() || p.stopped() || src == nil {
		return nil
	}
	// done 缓存永久有效，除非探测成功却没拿到时长（HLS/TS 等）：
	// 这种 7 天后重探一次，不能因为 status=done 就永远缺时长。
	if !force && src.ProbeStatus == "done" && !needsRuntimeRetry(src) {
		return nil
	}
	if src.ProbeStatus == "failed" && time.Since(src.UpdatedAt) < 24*time.Hour {
		// 文件名明确是杜比视界的片源：失败冷却太久会让详情页一直拿占位轨
		// （客户端可能把「4K DoVi」缓存成 HDR）。起播/详情等待过 10 分钟后
		// 允许再试一次；后台队列不享受这个例外，避免反复撞坏链。
		if !critical || time.Since(src.UpdatedAt) < doviFailedRetryAfter ||
			!dovi.ParseNameHint(src.FileName, src.VersionName).DoVi {
			return nil
		}
	}

	p.mu.Lock()
	if ch, ok := p.inflight[src.ID]; ok {
		p.mu.Unlock()
		return ch
	}
	ch := make(chan struct{})
	p.inflight[src.ID] = ch
	p.mu.Unlock()

	if q == nil {
		q = p.queue
	}
	job := probeJob{key: src.ID, sourceID: src.ID, critical: critical, low: q == p.lowQueue, force: force}
	select {
	case q <- job:
		if q == p.lowQueue {
			p.signalLow()
		}
		return ch
	default:
		// critical 队列满时降级到普通高优先级队列，绝不直接丢弃起播请求。
		if critical && p.queue != nil {
			select {
			case p.queue <- job:
				return ch
			default:
			}
		}
		p.mu.Lock()
		delete(p.inflight, src.ID)
		p.mu.Unlock()
		close(ch)
		p.log.Warn("probe queue full, skipped", "source", src.ID)
		return nil
	}
}

// SetUpstreamLimiter 注入共享的 115 上游限流器；nil 表示不限流。
func (p *Prober) SetUpstreamLimiter(l *upstream.Limiter) {
	if p == nil {
		return
	}
	p.upstream.Store(l)
}

func (p *Prober) acquireUpstream(critical bool) func() {
	if p == nil {
		return func() {}
	}
	l := p.upstream.Load()
	if l == nil {
		return func() {}
	}
	priority := upstream.Background
	// 起播探测走 Critical，播放中也能拿到预留槽位；等待最多 5 秒，
	// 避免限流器被后台任务占满时 worker 永久卡在 Acquire 上。
	ctx := p.baseCtx()
	if critical {
		priority = upstream.Critical
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	if !l.Acquire(ctx, priority) {
		return func() {}
	}
	return l.Release
}

// acquireUpstreamContext 和 acquireUpstream 类似，但调用方可以取消等待
// （指纹分析在播放开始或功能关闭时通过 ctx 立即退出，不占着后台槽位）。
func (p *Prober) acquireUpstreamContext(ctx context.Context, priority upstream.Priority) (func(), bool) {
	if p == nil {
		return func() {}, true
	}
	l := p.upstream.Load()
	if l == nil {
		return func() {}, true
	}
	if !l.Acquire(ctx, priority) {
		return func() {}, false
	}
	return l.Release, true
}

// SetConcurrency 更新后台并发预算；面板保存后立即生效。
func (p *Prober) SetConcurrency(background, reserve int) {
	if p == nil {
		return
	}
	if background < 1 {
		background = 1
	}
	if background > 32 {
		background = 32
	}
	if reserve < 0 {
		reserve = 0
	}
	if reserve > 8 {
		reserve = 8
	}
	p.bgLimit.Store(int32(background))
	p.reserve.Store(int32(reserve))
	p.signalLow()
}

func (p *Prober) lowLimit() int {
	n := int(p.bgLimit.Load())
	if n <= 0 {
		n = 8
	}
	if activity.Active() {
		n -= int(p.reserve.Load())
	}
	if n < 1 {
		n = 1
	}
	if p.workers > 0 && n > p.workers {
		n = p.workers
	}
	return n
}

func (p *Prober) tryLow() bool {
	p.lowMu.Lock()
	defer p.lowMu.Unlock()
	if p.lowActive >= p.lowLimit() {
		return false
	}
	p.lowActive++
	return true
}

// releaseLow 只归还名额，不主动唤醒。worker 在「拿到名额但队列为空」时
// 调用它；如果这里再 signalLow，worker 会立刻被自己唤醒，形成空转。
func (p *Prober) releaseLow() {
	p.lowMu.Lock()
	if p.lowActive > 0 {
		p.lowActive--
	}
	p.lowMu.Unlock()
}

// releaseLowWake 归还名额并唤醒等待者，用于已经处理完一个任务、
// 或把名额让给高优先级任务时。
func (p *Prober) releaseLowWake() {
	p.releaseLow()
	p.signalLow()
}

func (p *Prober) signalLow() {
	select {
	case p.lowWake <- struct{}{}:
	default:
	}
}

// WaitAll 最多等 d，等所有探测完成或超时。d<=0 立即返回。
func WaitAll(chans []<-chan struct{}, d time.Duration) {
	if len(chans) == 0 || d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	for _, ch := range chans {
		if ch == nil {
			continue
		}
		select {
		case <-ch:
		case <-timer.C:
			return
		}
	}
}

// DefaultNightlyWindow 是夜间探测默认时间窗。
const DefaultNightlyWindow = "03:00-09:00"

// WarmupConfig 控制后台夜间探测的时机和范围。
type WarmupConfig struct {
	Enabled bool
	// Scope: favorites（收藏）/ watching（收藏+在追）/ watching_recent（收藏+在追+最近入库）/
	// recent（最近 N 天+进度）/ all（全库）
	Scope string
	// StartMin/EndMin 是每天允许运行的时间窗（本地时区，-1 表示不限）。
	StartMin int
	EndMin   int
	// MaxRun 是一次激活后最多连续跑多久，0 表示到窗口结束。
	MaxRun time.Duration
	// Batch 是每批送入队列的片源数量。
	Batch int
	// Segments 打开 / 关闭片头片尾回填。
	Segments bool
	// SegmentScope 是片段回填范围：favorites / watching / recent / all。
	SegmentScope string
}

// ParseWindow 解析 "03:00-06:00" 形式的时间窗，返回当天的分钟数。
// 空字符串或格式不对返回 ok=false（表示不限时间）。
func ParseWindow(v string) (start, end int, ok bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, 0, false
	}
	parts := strings.SplitN(v, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	parse := func(s string) (int, bool) {
		s = strings.TrimSpace(s)
		hm := strings.SplitN(s, ":", 2)
		if len(hm) != 2 {
			return 0, false
		}
		h, err1 := strconv.Atoi(hm[0])
		m, err2 := strconv.Atoi(hm[1])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return 0, false
		}
		return h*60 + m, true
	}
	a, ok1 := parse(parts[0])
	b, ok2 := parse(parts[1])
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return a, b, true
}

func (c WarmupConfig) open(t time.Time) bool {
	if c.StartMin < 0 || c.EndMin < 0 || c.StartMin == c.EndMin {
		return true
	}
	m := t.Hour()*60 + t.Minute()
	if c.StartMin < c.EndMin {
		return m >= c.StartMin && m < c.EndMin
	}
	return m >= c.StartMin || m < c.EndMin // 跨午夜
}

// StartWarmup 设置夜间探测参数并启动后台调度（调度协程只启动一次）。
// 之后可以通过 SetWarmupConfig 在运行中修改范围/时间窗，无需重启。
func (p *Prober) StartWarmup(cfg WarmupConfig) {
	if p == nil || !p.enabled {
		return
	}
	if err := p.db.ResetStaleFingerprintRuns(context.Background()); err != nil {
		p.log.Warn("reset stale fingerprint runs failed", "err", err)
	}
	if err := p.db.ResetStaleSegmentTargets(context.Background()); err != nil {
		p.log.Warn("reset stale segment targets failed", "err", err)
	}
	p.SetWarmupConfig(cfg)
	if v, err := p.db.GetSetting(p.baseCtx(), "probe_full_requested"); err == nil && (v == "true" || v == "1") {
		p.fullRequested.Store(true)
		if iv, err := p.db.GetSetting(p.baseCtx(), "probe_full_immediate"); err == nil && (iv == "true" || iv == "1") {
			p.fullImmediate.Store(true)
		}
	}

	p.warmupMu.Lock()
	already := p.warmupOn
	p.warmupOn = true
	p.warmupMu.Unlock()
	if already {
		return
	}
	for _, fn := range []func(){
		p.runNightly, p.runFingerprintBackfill, p.runSegmentTargets,
		p.runRuntimeBackfill, p.runIngestSweep, p.runDoViBackfill,
	} {
		p.wg.Add(1)
		go func(f func()) {
			defer p.wg.Done()
			f()
		}(fn)
	}
}

// runIngestSweep 是「刚入库就探测」的兜底：实时监控和入库回调已经会即时排队，
// 但启动扫描 / 每日增量 / 手动刷新发现的条目没有走回调。这里不依赖夜间时间窗，
// 定时把最近入库且仍待探测的片源放进低优先级队列。
func (p *Prober) runIngestSweep() {
	if !p.sleep(time.Minute) {
		return
	}
	for {
		if !p.enabled || p.paused.Load() {
			if !p.sleep(time.Minute) {
				return
			}
			continue
		}
		since := time.Now().Add(-7 * 24 * time.Hour).Unix()
		srcs, err := p.db.SourcesRecentIngest(p.baseCtx(), since, 200)
		if err != nil {
			p.log.Warn("ingest probe sweep query failed", "err", err)
			if !p.sleep(5 * time.Minute) {
				return
			}
			continue
		}
		queued, busy := 0, 0
		for _, s := range srcs {
			p.mu.Lock()
			_, inflight := p.inflight[s.ID]
			p.mu.Unlock()
			if inflight {
				busy++
				continue
			}
			if p.EnqueueLow(s) != nil {
				queued++
			}
		}
		if queued == 0 {
			if busy > 0 {
				if !p.sleep(30 * time.Second) {
					return
				}
			} else {
				if !p.sleep(5 * time.Minute) {
					return
				}
			}
			continue
		}
		p.log.Info("ingest probe sweep queued", "sources", len(srcs), "queued", queued)
		if !p.sleep(10 * time.Second) {
			return
		}
	}
}

// runDoViBackfill 给旧探测记录（dv_profile = 0）的杜比视界片源低速重探一次，
// 补上 DOVI 配置记录里的 profile/level/flag。只走低优先级队列，播放活动时让路；
// 全部补完后每 6 小时才再查一次库。
func (p *Prober) runDoViBackfill() {
	if !p.sleep(30 * time.Second) {
		return
	}
	for {
		if !p.enabled || p.paused.Load() {
			if !p.sleep(2 * time.Minute) {
				return
			}
			continue
		}
		srcs, err := p.db.SourcesDoViReprobe(p.baseCtx(), 100)
		if err != nil {
			p.log.Warn("dovi backfill query failed", "err", err)
			if !p.sleep(10 * time.Minute) {
				return
			}
			continue
		}
		if len(srcs) == 0 {
			if !p.sleep(6 * time.Hour) {
				return
			}
			continue
		}
		queued := 0
		for _, s := range srcs {
			p.mu.Lock()
			_, inflight := p.inflight[s.ID]
			p.mu.Unlock()
			if inflight {
				continue
			}
			if p.EnqueueReprobeLow(s) != nil {
				queued++
			}
		}
		p.log.Info("dovi backfill queued", "sources", len(srcs), "queued", queued)
		if !p.sleep(30 * time.Second) {
			return
		}
	}
}

// runFingerprintBackfill 在夜间探测时间窗内慢速补齐「整季都没有片头片尾」的收藏/在追剧。
// 一次只跑一季，避免和播放、刮削抢带宽；没有候选时每 5 分钟再看一次。
func (p *Prober) runFingerprintBackfill() {
	if !p.sleep(5 * time.Minute) {
		return
	}
	for {
		cfg := p.warmupConfig()
		if !cfg.Enabled || !cfg.Segments || !cfg.open(time.Now()) || p.FingerprintRunning() {
			if !p.sleep(time.Minute) {
				return
			}
			continue
		}
		if p.WarmMissingFingerprints(1) > 0 {
			if !p.sleep(10 * time.Second) {
				return
			}
			continue
		}
		if !p.sleep(5 * time.Minute) {
			return
		}
	}
}

// runRuntimeBackfill 低速补齐「条目没有时长」的冷门片源。这些条目
// 从来没人点开，夜间探测的 favorites/watching scope 覆盖不到，时长会
// 一直是 0，影响已看判定和进度条。只在夜间探测时间窗内跑，每轮最多 5 条，
// 间隔 30 秒，避免和播放抢 PanSave / CDN。
func (p *Prober) runRuntimeBackfill() {
	if !p.sleep(10 * time.Minute) {
		return
	}
	lastLog := time.Time{}
	for {
		cfg := p.warmupConfig()
		if !cfg.Enabled || p.paused.Load() || !cfg.open(time.Now()) {
			if !p.sleep(5 * time.Minute) {
				return
			}
			continue
		}
		srcs, err := p.db.SourcesMissingRuntime(p.baseCtx(), 5)
		if err != nil {
			p.log.Warn("runtime backfill query failed", "err", err)
			if !p.sleep(5 * time.Minute) {
				return
			}
			continue
		}
		if len(srcs) == 0 {
			if !p.sleep(time.Hour) {
				return
			}
			continue
		}
		queued := 0
		busyCount := 0
		for _, s := range srcs {
			// Enqueue 对已在探测中的片源会返回现有 channel。这里先跳过，
			// 否则每 30 秒都会把同一批 inflight 当成新任务，日志刷屏。
			p.mu.Lock()
			_, busy := p.inflight[s.ID]
			p.mu.Unlock()
			if busy {
				busyCount++
				continue
			}
			if p.EnqueueLow(s) != nil {
				queued++
			}
		}
		if queued == 0 {
			// 有在跑的探测就等它结束再补；全都是失败冷却才歇久一点。
			if busyCount > 0 {
				if !p.sleep(30 * time.Second) {
					return
				}
			} else {
				if !p.sleep(5 * time.Minute) {
					return
				}
			}
			continue
		}
		// 低优先级补时长本来就会跑很久，30 秒一条会把日志刷满。
		// 改成最多 5 分钟记一次，保留进度但不干扰排障。
		if time.Since(lastLog) >= 5*time.Minute {
			p.log.Info("runtime backfill queued", "event", "probe.runtime_backfill",
				"sources", len(srcs), "queued", queued)
			lastLog = time.Now()
		}
		if !p.sleep(30 * time.Second) {
			return
		}
	}
}

// runSegmentTargets 消费面板「精准提取」排进来的季。队列落库，
// 重启后继续跑；同一时间只跑一季，和夜间回填共用全局锁。
func (p *Prober) runSegmentTargets() {
	if !p.sleep(30 * time.Second) {
		return
	}
	for {
		if !p.enabled || !p.segmentsOn.Load() || p.FingerprintRunning() {
			if !p.sleep(20 * time.Second) {
				return
			}
			continue
		}
		t, err := p.db.NextQueuedSegmentTarget(context.Background())
		if err != nil {
			p.log.Warn("segment target query failed", "err", err)
			if !p.waitSegmentTarget(time.Minute) {
				return
			}
			continue
		}
		if t == nil {
			// 没有排队目标时睡久一点，入队/面板操作会通过 segTargetWake 立即唤醒。
			if !p.waitSegmentTarget(5 * time.Minute) {
				return
			}
			continue
		}
		if !p.startSeasonFingerprint(t.SeriesID, t.Season, nil) {
			// 可能撞上 30 分钟去重或已有别的季在跑，保持 queued 下轮再试。
			if !p.sleep(20 * time.Second) {
				return
			}
			continue
		}
		_ = p.db.SetSegmentTargetStatus(p.baseCtx(), t.SeriesID, t.Season, "running", "")
		p.log.Info("segment target started", "series", t.SeriesID, "season", t.Season)
		if !p.sleep(10 * time.Second) {
			return
		}
	}
}

// WakeSegmentTargets 通知精准队列调度器有新目标入队。
func (p *Prober) WakeSegmentTargets() {
	if p == nil || p.segTargetWake == nil {
		return
	}
	select {
	case p.segTargetWake <- struct{}{}:
	default:
	}
}

func (p *Prober) waitSegmentTarget(d time.Duration) bool {
	if p.stopped() {
		return false
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-p.segTargetWake:
		return true
	case <-p.baseCtx().Done():
		return false
	}
}

// SetSegmentsEnabled 运行中开关片头片尾提取。
// 关闭时不仅要拦住新任务，还要立即取消正在跑的指纹分析并清掉待重试队列，
// 否则已经开始的整季 ffmpeg 仍会继续跑直到自然结束。
func (p *Prober) SetSegmentsEnabled(on bool) {
	if p == nil {
		return
	}
	p.segmentsOn.Store(on)
	if on {
		return
	}
	p.fpMu.Lock()
	cancel := p.fpCancel
	p.fpRetryPending = make(map[string]map[string]bool)
	p.fpMu.Unlock()
	if cancel != nil {
		cancel()
		if p.log != nil {
			p.log.Info("fingerprint cancel requested: segment extract disabled")
		}
	}
}

// segmentConcurrency 返回指纹分析并发数：面板设置优先，其次环境变量，范围 1-8。
func (p *Prober) segmentConcurrency() int {
	n := p.segConcurrency
	if v, err := p.db.GetSetting(p.baseCtx(), "segment_concurrency"); err == nil && v != "" {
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

// segmentPreferLowBitrate 表示同一集有多版本时是否优先选体积最小的片源。
func (p *Prober) segmentPreferLowBitrate() bool {
	if v, err := p.db.GetSetting(p.baseCtx(), "segment_prefer_low_bitrate"); err == nil && v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return p.segPreferLow
}

// SetWarmupConfig 运行中更新夜间探测参数，下一轮调度生效。
func (p *Prober) SetWarmupConfig(cfg WarmupConfig) {
	if p == nil || !p.enabled {
		return
	}
	if cfg.Batch <= 0 {
		cfg.Batch = 200
	}
	if cfg.MaxRun < 0 {
		cfg.MaxRun = 0
	}
	p.warmupMu.Lock()
	p.warmupCfg = cfg
	p.warmupMu.Unlock()

	window := "all-day"
	if cfg.StartMin >= 0 && cfg.EndMin >= 0 && cfg.StartMin != cfg.EndMin {
		window = fmt.Sprintf("%02d:%02d-%02d:%02d",
			cfg.StartMin/60, cfg.StartMin%60, cfg.EndMin/60, cfg.EndMin%60)
	}
	p.log.Info("nightly probe scheduled",
		"enabled", cfg.Enabled, "scope", cfg.Scope, "window", window,
		"max_run", cfg.MaxRun.String(), "batch", cfg.Batch)
	p.wakeScheduler()
}

func (p *Prober) warmupConfig() WarmupConfig {
	p.warmupMu.Lock()
	defer p.warmupMu.Unlock()
	return p.warmupCfg
}

// schedAllowed 表示调度器当前是否应该跑一批：
// 立即全量忽略夜间开关和时间窗；夜间全量只受时间窗限制；普通夜间探测两者都要满足。
func (p *Prober) schedAllowed(cfg WarmupConfig, now time.Time) bool {
	if p == nil || p.paused.Load() {
		return false
	}
	if p.FullRequested() {
		if p.FullImmediate() {
			return true
		}
		return cfg.open(now)
	}
	return cfg.Enabled && cfg.open(now)
}

// runNightly 是常驻调度：只在时间窗内跑，每次激活最多跑 MaxRun。
func (p *Prober) runNightly() {
	// 启动后先让扫描/刮削忙完，再开始夜间探测；登记了立即全量则直接开跑。
	startupUntil := time.Now().Add(2 * time.Minute)
	for !p.FullRequested() || !p.FullImmediate() {
		left := time.Until(startupUntil)
		if left <= 0 {
			break
		}
		if !p.waitScheduler(left) {
			return
		}
	}
	for {
		cfg := p.warmupConfig()
		if !p.schedAllowed(cfg, time.Now()) {
			if !p.waitScheduler(time.Minute) {
				return
			}
			continue
		}

		// spent 只累计真正派发/等待批次的时间；等独占任务释放全局门的时间不计入，
		// 否则夜间扫描/刮削/回填一长，整晚的探测预算会被等待耗尽。
		var activeMax time.Duration
		var spent time.Duration
		for {
			cfg = p.warmupConfig() // 面板改了参数立即生效
			if !p.schedAllowed(cfg, time.Now()) {
				break
			}
			full := p.FullRequested()
			immediate := full && p.FullImmediate()
			// 全量探测不受单次 MaxRun 限制，只在夜间窗口结束时停。
			if !full && cfg.MaxRun != activeMax {
				// 面板改了 MaxRun（或全量探测取消后恢复普通探测）：按新预算重新计时。
				activeMax = cfg.MaxRun
				spent = 0
			}
			if !full && activeMax > 0 && spent >= activeMax {
				p.log.Info("nightly probe run limit reached", "max_run", activeMax.String())
				break
			}
			// 扫描/备份/刮削/封面等独占任务在跑或排队时先等；探测低优先级任务本身
			// 在 worker 里持有共享门，调度器不再拿着锁等整批完成。
			if nightly.ExclusiveBusy() {
				if !p.waitScheduler(5 * time.Second) {
					return
				}
				continue
			}
			// 低优先级队列已有积压（播放触发的回填、上一批超时未跑完）时不再追加，
			// 避免调度器每轮都塞进新批次。
			if len(p.lowQueue) >= cfg.Batch {
				if !p.waitScheduler(2 * time.Second) {
					return
				}
				continue
			}
			scope := cfg.Scope
			if full {
				scope = "all"
			}
			workStart := time.Now()
			n := p.warmupOnce(cfg.Batch, scope)
			m := 0
			// 立即全量只跑片源探测，不顺带压章节回填；章节随探测本身已顺带取回。
			if cfg.Segments && !immediate {
				m = p.warmupSegmentsOnce(cfg.Batch, cfg.SegmentScope)
			}
			if !full && activeMax > 0 {
				spent += time.Since(workStart)
			}
			if n == 0 && m == 0 {
				p.finishFullProbeIfDone()
				break
			}
			// 正常批间只等 200ms；没取到活时等 1 秒再试。
			delay := 200 * time.Millisecond
			if n == 0 {
				delay = time.Second
			}
			if !p.waitScheduler(delay) {
				return
			}
		}
		if !p.waitScheduler(time.Minute) {
			return
		}
	}
}

// WarmSeries 立即把某部剧里未探测的单集加入队列（即时探测）。
// 播放开始时只传很小的 limit（当前是 2），避免一集起播就压几十集给 PanSave；
// 整剧补探测交给看到 10 分钟后的 WarmSeriesSegments / 夜间回填。
func (p *Prober) WarmSeries(seriesID string, limit int) {
	if p == nil || !p.enabled || p.paused.Load() || seriesID == "" {
		return
	}
	go func() {
		srcs, err := p.db.SourcesForSeriesWarm(p.baseCtx(), seriesID, limit)
		if err != nil {
			p.log.Warn("series warm query failed", "series", seriesID, "err", err)
			return
		}
		if len(srcs) == 0 {
			return
		}
		n := 0
		for _, s := range srcs {
			if p.Enqueue(s) != nil {
				n++
			}
		}
		p.log.Info("instant probe queued (series)", "series", seriesID, "sources", len(srcs), "queued", n)
	}()
}

// EnqueueSegments 把片源加入片段回填队列。和探测不同，这里允许 probe_status=done
// 的片源，因为它们已经有完整轨道、只缺章节分析。
func (p *Prober) EnqueueSegments(src *store.MediaSource) <-chan struct{} {
	return p.enqueueSegments(src, true)
}

func (p *Prober) EnqueueSegmentsLow(src *store.MediaSource) <-chan struct{} {
	return p.enqueueSegments(src, false)
}

func (p *Prober) enqueueSegments(src *store.MediaSource, high bool) <-chan struct{} {
	if p == nil || !p.enabled || !p.segmentsOn.Load() || src == nil || strings.TrimSpace(src.URL) == "" {
		return nil
	}
	key := "seg:" + src.ID
	p.mu.Lock()
	if ch, ok := p.inflight[key]; ok {
		p.mu.Unlock()
		return ch
	}
	ch := make(chan struct{})
	p.inflight[key] = ch
	p.mu.Unlock()

	q := p.queue
	if !high {
		q = p.lowQueue
	}
	if q == nil {
		q = p.queue
	}
	p.segQueued.Add(1)
	select {
	case q <- probeJob{key: key, sourceID: src.ID, segmentsOnly: true, low: !high}:
		if !high {
			p.signalLow()
		}
		return ch
	default:
		p.segQueued.Add(-1)
		p.mu.Lock()
		delete(p.inflight, key)
		p.mu.Unlock()
		close(ch)
		return nil
	}
}

// WarmSeriesSegments 立即把某部剧里还没分析过片头片尾的集排进队列。
// 同一部剧 12 小时内只触发一次，避免每集进度上报都重复查询。
// level 区分「看到 10 分钟」和「看到 20 分钟」两次触发，让后一次能补前一次
// 没排到的集；同一集的同一档位 12 小时内只触发一次。
func (p *Prober) WarmSeriesSegments(seriesID, itemID string, level int) {
	if p == nil || !p.enabled || !p.segmentsOn.Load() || seriesID == "" {
		return
	}
	key := seriesID + "|" + itemID + "|" + strconv.Itoa(level)
	now := time.Now()
	p.segTrigMu.Lock()
	if len(p.segTriggers) >= 2048 {
		for k, t := range p.segTriggers {
			if now.Sub(t) > 24*time.Hour {
				delete(p.segTriggers, k)
			}
		}
	}
	if last, ok := p.segTriggers[key]; ok && now.Sub(last) < 12*time.Hour {
		p.segTrigMu.Unlock()
		return
	}
	p.segTriggers[key] = now
	p.segTrigMu.Unlock()

	go func() {
		if it, err := p.db.GetItem(p.baseCtx(), itemID); err == nil && it != nil && it.ParentIndexNumber >= 0 {
			p.PrefetchExternalSeason(seriesID, it.ParentIndexNumber, it.IndexNumber, 40)
		}
		// 一次最多排 50 集，避免长剧看到 10 分钟后瞬间压几百个章节请求；
		// 第二档触发和夜间 active 回填会继续补齐。
		srcs, err := p.db.SourcesForSeriesSegmentBackfill(p.baseCtx(), seriesID, 50)
		if err != nil {
			p.log.Warn("series segment query failed", "series", seriesID, "err", err)
			return
		}
		n := 0
		chans := make([]<-chan struct{}, 0, len(srcs))
		// 整剧章节回填放低优先级：不能把用户下一集的起播探测排到 50 个
		// 章节任务后面（每集都是一次远程 ffprobe）。
		for _, s := range srcs {
			if ch := p.EnqueueSegmentsLow(s); ch != nil {
				chans = append(chans, ch)
				n++
			}
		}
		if n > 0 {
			p.log.Info("series segment queued", "series", seriesID, "sources", len(srcs), "queued", n)
		}
		// 章节跑完还没有任何片段，说明这季没有可用的章节名，
		// 再用音频指纹补。已经能从章节拿到片段的季不重复烧带宽。
		WaitAll(chans, 3*time.Minute)
		it, err := p.db.GetItem(p.baseCtx(), itemID)
		if err != nil || it == nil || it.ParentIndexNumber <= 0 {
			return
		}
		if total, covered, cerr := p.db.SeasonSegmentCoverage(p.baseCtx(), seriesID, it.ParentIndexNumber); cerr == nil &&
			total > 0 && covered*2 >= total {
			return
		}
		if p.StartSeasonFingerprint(seriesID, it.ParentIndexNumber) {
			p.log.Info("fingerprint season started", "series", seriesID, "season", it.ParentIndexNumber)
		}
	}()
}

// WarmIngestedItems 实时监控发现新增/变更条目后立即排队（即时探测）。
// 未探测过的片源走完整探测（章节在同一次 ffprobe 里顺带取），
// 已探测过的只补片段分析。
func (p *Prober) WarmIngestedItems(itemIDs []string) int {
	if p == nil || !p.enabled || p.paused.Load() || p.stopped() || len(itemIDs) == 0 {
		return 0
	}
	srcs, err := p.db.PrimarySourcesForItems(p.baseCtx(), itemIDs)
	if err != nil {
		p.log.Warn("ingest source query failed", "items", len(itemIDs), "err", err)
		return 0
	}
	limit := p.ingestLimit()
	if limit <= 0 || len(srcs) <= limit {
		queued, chans := p.queueIngestedSources(srcs)
		if queued > 0 {
			p.log.Info("instant probe queued", "items", len(itemIDs), "sources", len(srcs), "queued", queued)
		}
		// 章节扫描完成后如果一条片段都没有，再用音频指纹补这一季。
		if len(chans) > 0 && p.segmentsOn.Load() {
			go p.fingerprintIngested(itemIDs, chans)
		}
		return queued
	}

	// 大批量入库不能一次性把队列打满，也不能整批丢掉：先排 limit 条，
	// 剩下的每 10 秒补一批，既保留即时探测，又不会和播放抢带宽。
	first := srcs[:limit]
	rest := srcs[limit:]
	queued, chans := p.queueIngestedSources(first)
	p.log.Info("instant probe chunked",
		"items", len(itemIDs), "sources", len(srcs), "first", len(first), "remaining", len(rest))
	go func() {
		all := chans
		for len(rest) > 0 {
			if !p.sleep(10 * time.Second) {
				return
			}
			if !p.enabled {
				break
			}
			if p.paused.Load() {
				// 暂停期间保留剩余片源，恢复后继续分批排队，不再直接丢掉。
				continue
			}
			n := limit
			if n > len(rest) {
				n = len(rest)
			}
			q, cs := p.queueIngestedSources(rest[:n])
			all = append(all, cs...)
			if q > 0 {
				p.log.Debug("instant probe chunk queued", "queued", q, "remaining", len(rest)-n)
			}
			rest = rest[n:]
		}
		if len(all) > 0 && p.segmentsOn.Load() && !p.paused.Load() {
			p.fingerprintIngested(itemIDs, all)
		}
	}()
	return queued
}

// queueIngestedSources 把片源排进即时探测队列，返回成功入队数和完成信号。
func (p *Prober) queueIngestedSources(srcs []*store.MediaSource) (int, []<-chan struct{}) {
	queued := 0
	chans := make([]<-chan struct{}, 0, len(srcs))
	for _, s := range srcs {
		var ch <-chan struct{}
		if s.ProbeStatus != "done" {
			ch = p.EnqueueLow(s)
		} else if p.segmentsOn.Load() {
			ch = p.EnqueueSegmentsLow(s)
		}
		if ch != nil {
			queued++
			chans = append(chans, ch)
		}
	}
	return queued, chans
}

// fingerprintIngested 等探测跑完后，只对「章节扫描成功但没有片段」的
// 新单集启动指纹分析。按季合并，避免一次入库触发多次整季扫描。
func (p *Prober) fingerprintIngested(itemIDs []string, chans []<-chan struct{}) {
	WaitAll(chans, 3*time.Minute)
	if p.stopped() {
		return
	}

	type seasonKey struct {
		series string
		season int
	}
	groups := make(map[seasonKey][]string)
	for _, id := range itemIDs {
		it, err := p.db.GetItem(p.baseCtx(), id)
		if err != nil || it == nil || it.Type != store.TypeEpisode || it.SeriesID == "" || it.ParentIndexNumber < 0 {
			continue
		}
		if done, _ := p.db.SegmentAnalysisDone(p.baseCtx(), id); !done {
			continue
		}
		segs, err := p.db.MediaSegmentsForItem(p.baseCtx(), id, nil)
		if err != nil || len(segs) > 0 {
			continue
		}
		k := seasonKey{it.SeriesID, it.ParentIndexNumber}
		groups[k] = append(groups[k], id)
	}
	for k, ids := range groups {
		if p.startSeasonFingerprint(k.series, k.season, ids) {
			p.log.Info("fingerprint season started", "series", k.series, "season", k.season, "focus", len(ids))
		}
	}
}

func (p *Prober) warmupOnce(limit int, scope string) int {
	if p.paused.Load() {
		return 0
	}
	since := int64(0)
	mode := strings.ToLower(scope)
	switch mode {
	case "all":
	case "recent", "watching_recent":
		days := p.recentDaysValue()
		since = time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	case "watching":
	default:
		mode = "favorites"
	}

	srcs, err := p.db.SourcesForProbeWarmup(p.baseCtx(), since, limit, mode)
	if err != nil {
		p.log.Warn("nightly probe query failed", "err", err)
		return 0
	}
	if len(srcs) == 0 {
		p.finishFullProbeIfDone()
		return 0
	}

	chans := make([]<-chan struct{}, 0, len(srcs))
	for _, s := range srcs {
		if ch := p.EnqueueLow(s); ch != nil {
			chans = append(chans, ch)
		}
	}
	// 单批最多等 10 分钟，超时的继续在 worker 里跑。
	WaitAll(chans, 10*time.Minute)
	p.log.Info("nightly probe batch", "scope", scope, "queued", len(chans))
	// 只有最后一批不满时才查一次剩余量，避免每批都做全表 COUNT。
	if len(srcs) < limit {
		p.finishFullProbeIfDone()
	}
	return len(chans)
}

// warmupSegmentsOnce 在夜间探测窗口内补一批片头片尾。
// QueueSegmentBackfill 手动把一批待分析条目排进队列（面板按钮/测试用）。
func (p *Prober) QueueSegmentBackfill(limit int) int {
	if p == nil || !p.enabled || !p.segmentsOn.Load() {
		return 0
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	scope := p.warmupConfig().SegmentScope
	if scope == "" {
		scope = "active"
	}
	since := int64(0)
	if strings.EqualFold(scope, "recent") {
		since = time.Now().Add(-7 * 24 * time.Hour).Unix()
	}
	srcs, err := p.db.SourcesForSegmentWarmup(p.baseCtx(), since, limit, scope)
	if err != nil {
		p.log.Warn("segment backfill query failed", "err", err)
		return 0
	}
	n := 0
	for _, s := range srcs {
		if p.EnqueueSegmentsLow(s) != nil {
			n++
		}
	}
	p.log.Info("segment backfill queued", "scope", scope, "queued", n)
	return n
}

// QueueSeriesSegments 手动补齐某部剧（不受 12 小时自动触发去重影响）。
func (p *Prober) QueueSeriesSegments(seriesID string, limit int) int {
	if p == nil || !p.enabled || !p.segmentsOn.Load() || seriesID == "" {
		return 0
	}
	srcs, err := p.db.SourcesForSeriesSegmentBackfill(p.baseCtx(), seriesID, limit)
	if err != nil {
		p.log.Warn("series segment query failed", "series", seriesID, "err", err)
		return 0
	}
	n := 0
	for _, s := range srcs {
		if p.EnqueueSegments(s) != nil {
			n++
		}
	}
	p.log.Info("series segment queued", "series", seriesID, "queued", n)
	return n
}

func (p *Prober) warmupSegmentsOnce(limit int, scope string) int {
	since := int64(0)
	mode := strings.ToLower(scope)
	switch mode {
	case "all":
	case "recent":
		days := p.recentDaysValue()
		since = time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	case "active", "watching", "favorites":
	default:
		mode = "active"
	}

	srcs, err := p.db.SourcesForSegmentWarmup(p.baseCtx(), since, limit, mode)
	if err != nil {
		p.log.Warn("nightly segment query failed", "err", err)
		return 0
	}
	if len(srcs) == 0 {
		return 0
	}
	chans := make([]<-chan struct{}, 0, len(srcs))
	for _, s := range srcs {
		if ch := p.EnqueueSegmentsLow(s); ch != nil {
			chans = append(chans, ch)
		}
	}
	WaitAll(chans, 10*time.Minute)
	p.log.Info("nightly segment batch", "scope", mode, "queued", len(chans))
	return len(chans)
}

func (p *Prober) deferLowJob(job probeJob) {
	p.deferredMu.Lock()
	p.deferredLow = append(p.deferredLow, job)
	p.deferredMu.Unlock()
	p.signalLow()
}

// restoreDeferredLow 在共享门空闲时把暂存的低优先级任务放回队列。
// 先取出再尝试入队，队列满就放回待办避免丢任务。
func (p *Prober) restoreDeferredLow() {
	p.deferredMu.Lock()
	n := len(p.deferredLow)
	p.deferredMu.Unlock()
	if n == 0 || nightly.ExclusiveBusy() {
		return
	}
	for i := 0; i < n; i++ {
		p.deferredMu.Lock()
		if len(p.deferredLow) == 0 {
			p.deferredMu.Unlock()
			return
		}
		job := p.deferredLow[0]
		p.deferredLow = p.deferredLow[1:]
		p.deferredMu.Unlock()
		select {
		case p.lowQueue <- job:
			p.signalLow()
		default:
			p.deferredMu.Lock()
			p.deferredLow = append([]probeJob{job}, p.deferredLow...)
			p.deferredMu.Unlock()
			return
		}
		if nightly.ExclusiveBusy() {
			return
		}
	}
}

func (p *Prober) hasDeferredLow() bool {
	p.deferredMu.Lock()
	n := len(p.deferredLow)
	p.deferredMu.Unlock()
	return n > 0
}

func (p *Prober) worker() {
	defer p.wg.Done()
	for {
		if p.stopped() {
			return
		}
		p.restoreDeferredLow()
		// 起播探测 > 新入库/当前剧集 > 夜间/回填。
		select {
		case job := <-p.criticalQueue:
			p.runJob(job)
			continue
		default:
		}
		select {
		case job := <-p.queue:
			p.runJob(job)
			continue
		default:
		}

		if p.tryLow() {
			processed := false
			select {
			case job := <-p.criticalQueue:
				p.releaseLowWake()
				p.runJob(job)
				processed = true
			case job := <-p.queue:
				p.releaseLowWake()
				p.runJob(job)
				processed = true
			case job := <-p.lowQueue:
				p.runJob(job)
				p.releaseLowWake()
				processed = true
			default:
				p.releaseLow()
			}
			if processed {
				continue
			}
		}

		// 暂存的低优先级任务在独占任务结束后会被 restoreDeferredLow 放回队列；
		// 这里定时醒来检查一次，避免没有新事件时一直没人重试。
		var retry <-chan time.Time
		var retryTimer *time.Timer
		if p.hasDeferredLow() {
			retryTimer = time.NewTimer(time.Second)
			retry = retryTimer.C
		}
		select {
		case job := <-p.criticalQueue:
			p.runJob(job)
		case job := <-p.queue:
			p.runJob(job)
		case <-p.lowWake:
		case <-retry:
		case <-p.baseCtx().Done():
			return
		}
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}
}

func (p *Prober) runJob(job probeJob) {
	if p.stopped() {
		if job.segmentsOnly {
			p.segQueued.Add(-1)
		}
		p.finishJob(job.key)
		return
	}
	if job.low {
		// 后台共享门：独占任务在排队/执行时，把任务暂存回低优先级待办，
		// 不占住 worker，起播 Critical/高优先级任务仍能立刻被处理。
		if !nightly.TryRLock("probe") {
			p.deferLowJob(job)
			return
		}
		defer nightly.RUnlock()
	}
	if job.segmentsOnly {
		p.segQueued.Add(-1)
		p.segActive.Add(1)
		defer p.segActive.Add(-1)
		if p.segmentsOn.Load() {
			p.segmentOne(job.sourceID)
		}
		p.finishJob(job.key)
		return
	}
	// 暂停后把已排队的探测任务直接跳过：片源仍是待探测，
	// 恢复后夜间探测/播放触发会重新排队，不会丢数据。
	if p.paused.Load() {
		p.finishJob(job.key)
		return
	}
	p.probeOne(job.sourceID, job.critical, job.force)
	p.finishJob(job.key)
}

// SegmentQueueStats 返回片头片尾章节回填队列的排队与处理中数量。
func (p *Prober) SegmentQueueStats() (queued, active int) {
	if p == nil {
		return 0, 0
	}
	return int(p.segQueued.Load()), int(p.segActive.Load())
}

func (p *Prober) finishJob(key string) {
	p.mu.Lock()
	if ch, ok := p.inflight[key]; ok {
		close(ch)
		delete(p.inflight, key)
	}
	p.mu.Unlock()
}

// runtimeRetryAfter 是「探测成功但没有时长」的重试间隔。
const runtimeRetryAfter = 7 * 24 * time.Hour

func needsRuntimeRetry(src *store.MediaSource) bool {
	return src != nil && src.DurationTicks == 0 && time.Since(src.UpdatedAt) >= runtimeRetryAfter
}

func (p *Prober) probeOne(id string, critical, force bool) {
	if p.paused.Load() || p.stopped() {
		return
	}
	src, err := p.db.GetMediaSource(p.baseCtx(), id)
	if err != nil {
		// 批量入库后实时监控删除文件时，队列里的片源可能已经被删掉；
		// 这是正常竞态，不应当成探测失败刷 WARN（一次删除几百个会刷屏）。
		if errors.Is(err, store.ErrNotFound) {
			p.log.Debug("probe source missing", "source", id)
		} else {
			p.log.Warn("probe load source failed", "source", id, "err", err)
		}
		return
	}
	if (!force && src.ProbeStatus == "done" && !needsRuntimeRetry(src)) || strings.TrimSpace(src.URL) == "" {
		return
	}

	res, err := p.run(src.URL, critical)
	if err != nil {
		// 停机中断不算探测失败：保持原状态，下次启动后重试探。
		if p.stopped() {
			return
		}
		_ = p.db.SetProbeResult(p.baseCtx(), id, "failed", 0)
		p.noteProbeFailure(classifyProbeFailure(err), src.ItemID, err.Error())
		return
	}

	streams := convert(res, src.FileName, src.VersionName)
	if len(streams) == 0 {
		if p.stopped() {
			return
		}
		_ = p.db.SetProbeResult(p.baseCtx(), id, "failed", 0)
		p.noteProbeFailure(failNoStreams, src.ItemID, "ffprobe returned no streams")
		return
	}
	ticks := secondsToTicks(parseFloat(res.Format.Duration))
	// 轨道、探测状态和条目时长一次事务写入，减少并发探测时的写锁竞争。
	if err := p.db.SaveProbeSuccess(p.baseCtx(), id, src.ItemID, streams, ticks); err != nil {
		if p.stopped() {
			return
		}
		_ = p.db.SetProbeResult(p.baseCtx(), id, "failed", 0)
		p.noteProbeFailure(classifyProbeFailure(err), src.ItemID, err.Error())
		return
	}
	// 章节和轨道是同一次 ffprobe 拿回来的：顺手把片头片尾落库，零额外流量。
	if p.segmentsOn.Load() {
		p.saveChapters(src, res.Chapters)
	}

	// 日志里不要出现 URL（可能带鉴权参数）。
	p.log.Debug("media probed", "event", "probe.item_done", "item", src.ItemID, "streams", len(streams),
		"duration_sec", int(ticks/10_000_000))
}

// segmentOne 只对已有轨道信息的片源补章节，不重复探测轨道。
func (p *Prober) segmentOne(sourceID string) {
	if !p.segmentsOn.Load() || p.stopped() {
		return
	}
	src, err := p.db.GetMediaSource(p.baseCtx(), sourceID)
	if err != nil || src == nil || strings.TrimSpace(src.URL) == "" {
		return
	}
	item, err := p.db.GetItem(p.baseCtx(), src.ItemID)
	if err != nil || item == nil {
		return
	}
	if item.Type != store.TypeEpisode && item.Type != store.TypeMovie {
		return
	}
	if done, err := p.db.SegmentAnalysisDone(p.baseCtx(), item.ID); err == nil && done {
		return
	}

	res, err := p.runChapters(src.URL)
	if err != nil {
		if p.stopped() {
			return
		}
		_ = p.db.SetSegmentAnalysisFailure(p.baseCtx(), item.ID, "chapter", firstLine(err.Error()))
		p.log.Warn("segment chapter probe failed", "item", item.ID, "err", err)
		return
	}
	if err := p.saveChaptersForItem(item, res.Chapters); err != nil {
		p.log.Warn("save chapter segments failed", "item", item.ID, "err", err)
	}
}

func (p *Prober) runChapters(rawURL string) (*ffprobeResult, error) {
	release := p.acquireUpstream(false)
	defer release()
	ctx, cancel := context.WithTimeout(p.baseCtx(), p.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_chapters",
		"-probesize", "5000000",
		"-analyzeduration", "5000000",
		rawURL,
	)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffprobe timeout after %s", p.timeout)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("ffprobe: %s", ffprobeErrText(string(exitErr.Stderr)))
		}
		return nil, err
	}
	var res ffprobeResult
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("decode ffprobe output: %w", err)
	}
	return &res, nil
}

// saveChapters 是探测完成后的顺手调用，条目类型/状态检查后落库。
func (p *Prober) saveChapters(src *store.MediaSource, chapters []ffChapter) {
	item, err := p.db.GetItem(p.baseCtx(), src.ItemID)
	if err != nil || item == nil {
		return
	}
	if item.Type != store.TypeEpisode && item.Type != store.TypeMovie {
		return
	}
	if done, err := p.db.SegmentAnalysisDone(p.baseCtx(), item.ID); err == nil && done {
		return
	}
	if err := p.saveChaptersForItem(item, chapters); err != nil {
		p.log.Warn("save chapter segments failed", "item", item.ID, "err", err)
	}
}

func (p *Prober) saveChaptersForItem(item *store.Item, chapters []ffChapter) error {
	rule := p.segmentRule(item.LibraryID)
	if !rule.NeedsAutoExtraction() {
		return nil
	}
	segs := filterSegmentsForRule(chaptersToSegments(item.ID, chapters), rule)
	note := ""
	if len(segs) == 0 {
		note = "no named intro/outro chapters (or disabled by library rule)"
	}
	if err := p.db.ReplaceMediaSegments(p.baseCtx(), item.ID, segs, "chapter", note); err != nil {
		return err
	}
	if len(segs) > 0 {
		p.log.Debug("media segments extracted", "event", "probe.segments", "item", item.ID, "segments", len(segs), "method", "chapter")
	}
	return nil
}

// chaptersToSegments 只认有意义的章节名。普通 Chapter 01 / Scene 1 不做猜测，
// 留给后续音频指纹分析。
func filterSegmentsForRule(segs []store.MediaSegment, rule store.LibrarySegmentRule) []store.MediaSegment {
	if rule.AutoIntro() && rule.AutoOutro() {
		return segs
	}
	out := make([]store.MediaSegment, 0, len(segs))
	for _, s := range segs {
		switch s.Type {
		case store.SegmentIntro:
			if rule.AutoIntro() {
				out = append(out, s)
			}
		case store.SegmentOutro:
			if rule.AutoOutro() {
				out = append(out, s)
			}
		default:
			out = append(out, s)
		}
	}
	return out
}

func chaptersToSegments(itemID string, chapters []ffChapter) []store.MediaSegment {
	out := make([]store.MediaSegment, 0, len(chapters))
	for _, c := range chapters {
		title := strings.TrimSpace(c.Tags.Title)
		if title == "" {
			continue
		}
		typ, ok := classifyChapter(title)
		if !ok {
			continue
		}
		start := parseFloat(c.StartTime)
		end := parseFloat(c.EndTime)
		dur := end - start
		if !segmentDurationOK(typ, dur) {
			continue
		}
		out = append(out, store.MediaSegment{
			ItemID:     itemID,
			Type:       typ,
			StartTicks: secondsToTicks(start),
			EndTicks:   secondsToTicks(end),
			Source:     "chapter",
			Confidence: 1,
		})
	}
	return out
}

var (
	chapterRecap   = regexp.MustCompile(`(?i)\b(recap|previously\s+on)\b|前情|回顾`)
	chapterPreview = regexp.MustCompile(`(?i)\b(preview|next\s+(episode|on))\b|下集|预告`)
	// OP2 / ED2、NCOP / NCED、オープニング / エンディング 都是季中换片头片尾时
	// 常见的章节名，只认 OP 本体会漏掉第 2 首之后的部分。
	chapterIntro = regexp.MustCompile(`(?i)\b(ncop|intro|introduction|opening(\s+credits)?|op\s*\d*|title\s+sequence)\b|片头|主题曲|片头曲|オープニング`)
	chapterOutro = regexp.MustCompile(`(?i)\b(nced|end\s*credits|credits|ending\s*\d*|ed\s*\d*|outro)\b|片尾|片尾曲|エンディング`)
)

func classifyChapter(title string) (string, bool) {
	switch {
	case chapterRecap.MatchString(title):
		return store.SegmentRecap, true
	case chapterPreview.MatchString(title):
		return store.SegmentPreview, true
	case chapterIntro.MatchString(title):
		return store.SegmentIntro, true
	case chapterOutro.MatchString(title):
		return store.SegmentOutro, true
	}
	return "", false
}

// 片头可以短到 5 秒（Netflix 的 title card 常只有 10 来秒），也可以长到
// 冷开场后的 5 分钟以上；片尾在纪录片里能到 10 分钟以上。
func segmentDurationOK(typ string, seconds float64) bool {
	if seconds <= 0 {
		return false
	}
	switch typ {
	case store.SegmentIntro:
		return seconds >= 5 && seconds <= 15*60
	case store.SegmentOutro:
		return seconds >= 5 && seconds <= 20*60
	case store.SegmentRecap, store.SegmentPreview:
		return seconds >= 5 && seconds <= 10*60
	}
	return false
}

type ffprobeResult struct {
	Streams  []ffStream  `json:"streams"`
	Chapters []ffChapter `json:"chapters"`
	Format   struct {
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
}

type ffChapter struct {
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	Tags      struct {
		Title string `json:"title"`
	} `json:"tags"`
}

type ffStream struct {
	Index              int               `json:"index"`
	CodecName          string            `json:"codec_name"`
	CodecType          string            `json:"codec_type"`
	Width              int               `json:"width"`
	Height             int               `json:"height"`
	BitRate            string            `json:"bit_rate"`
	Profile            string            `json:"profile"`
	Level              int               `json:"level"`
	PixFmt             string            `json:"pix_fmt"`
	BitsPerRawSample   string            `json:"bits_per_raw_sample"`
	AvgFrameRate       string            `json:"avg_frame_rate"`
	RFrameRate         string            `json:"r_frame_rate"`
	ColorPrimaries     string            `json:"color_primaries"`
	ColorTransfer      string            `json:"color_transfer"`
	ColorSpace         string            `json:"color_space"`
	FieldOrder         string            `json:"field_order"`
	DisplayAspectRatio string            `json:"display_aspect_ratio"`
	SampleRate         string            `json:"sample_rate"`
	Channels           int               `json:"channels"`
	ChannelLayout      string            `json:"channel_layout"`
	CodecTag           string            `json:"codec_tag_string"`
	Tags               map[string]string `json:"tags"`
	Disposition        struct {
		Default         int `json:"default"`
		Forced          int `json:"forced"`
		HearingImpaired int `json:"hearing_impaired"`
		AttachedPic     int `json:"attached_pic"`
	} `json:"disposition"`
	SideDataList []ffSideData `json:"side_data_list"`
}

// ffSideData 是 ffprobe 的附流元数据：DOVI configuration record / HDR10+ 等。
// 非杜比视界轨道这些字段为 0。
type ffSideData struct {
	SideDataType              string `json:"side_data_type"`
	DvVersionMajor            int    `json:"dv_version_major"`
	DvVersionMinor            int    `json:"dv_version_minor"`
	DvProfile                 int    `json:"dv_profile"`
	DvLevel                   int    `json:"dv_level"`
	RpuPresentFlag            int    `json:"rpu_present_flag"`
	ElPresentFlag             int    `json:"el_present_flag"`
	BlPresentFlag             int    `json:"bl_present_flag"`
	DvBlSignalCompatibilityID int    `json:"dv_bl_signal_compatibility_id"`
}

func (p *Prober) run(rawURL string, critical bool) (*ffprobeResult, error) {
	release := p.acquireUpstream(critical)
	defer release()
	ctx, cancel := context.WithTimeout(p.baseCtx(), p.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, p.bin,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-show_chapters",
		"-probesize", "5000000",
		"-analyzeduration", "5000000",
		rawURL,
	)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffprobe timeout after %s", p.timeout)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("ffprobe: %s", ffprobeErrText(string(exitErr.Stderr)))
		}
		return nil, err
	}

	var res ffprobeResult
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("decode ffprobe output: %w", err)
	}
	return &res, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// convert 把 ffprobe 输出转成库里的媒体轨道。
// names 是片源文件名/版本名等：ffprobe 没给出 DOVI 配置记录时，
// 用文件名里明确的 DoVi/P5/P8.1 线索兜底，避免把杜比视界误判成普通 HDR10。
func convert(res *ffprobeResult, names ...string) []store.MediaStream {
	hint := dovi.ParseNameHint(names...)
	hintApplied := false
	out := make([]store.MediaStream, 0, len(res.Streams))
	for _, s := range res.Streams {
		st := store.MediaStream{
			Index:         s.Index,
			Codec:         s.CodecName,
			Profile:       s.Profile,
			Language:      s.Tags["language"],
			Title:         s.Tags["title"],
			IsDefault:     s.Disposition.Default != 0,
			IsForced:      s.Disposition.Forced != 0,
			SampleRate:    parseInt(s.SampleRate),
			Channels:      s.Channels,
			ChannelLayout: s.ChannelLayout,
			BitRate:       parseInt64(s.BitRate),
		}
		if st.ChannelLayout == "" && st.Channels > 0 {
			st.ChannelLayout = channelLayout(st.Channels)
		}

		switch s.CodecType {
		case "video":
			st.Type = "Video"
			st.Width = s.Width
			st.Height = s.Height
			st.BitDepth = videoBitDepth(s)
			st.FrameRate = parseRate(s.AvgFrameRate)
			if st.FrameRate == 0 {
				st.FrameRate = parseRate(s.RFrameRate)
			}
			// MKV 的封面图会以 mjpeg/png 轨道出现，并带 attached_pic 标记。
			// 当成 Video 发给客户端会让它们以为「有视频轨道但都放不了」。
			// ffprobe 对封面常报 avg_frame_rate=90000/1，所以不能只看 0。
			if s.Disposition.AttachedPic != 0 ||
				(isPictureCodec(st.Codec) && (st.FrameRate <= 0 || st.FrameRate >= 1000)) {
				st.Type = "EmbeddedImage"
			}
			st.VideoRange = videoRange(s)
			if dv, ok := parseDoVi(s); ok {
				st.DvVersionMajor = dv.DvVersionMajor
				st.DvVersionMinor = dv.DvVersionMinor
				st.DvProfile = dv.DvProfile
				st.DvLevel = dv.DvLevel
				st.RpuPresentFlag = dv.RpuPresentFlag
				st.ElPresentFlag = dv.ElPresentFlag
				st.BlPresentFlag = dv.BlPresentFlag
				st.DvBlSignalCompatibilityID = dv.DvBlSignalCompatibilityID
			} else if st.Type == "Video" && (st.VideoRange == "DoVi" || (hint.DoVi && !hintApplied)) {
				// 没有 DOVI 配置记录，但编码 tag 或文件名明确是杜比视界：
				// 保留 DoVi 标记，不能因为 ffprobe 只报了 PQ 就降级成 HDR10。
				// 文件名写了 profile 才填 profile（flags 保持 0，表示来自文件名），
				// 否则记 -1：已经探测过、不再进旧数据回填队列。
				hintApplied = true
				st.VideoRange = "DoVi"
				if hint.Profile > 0 {
					st.DvProfile = hint.Profile
					st.DvBlSignalCompatibilityID = hint.Compat
				} else {
					st.DvProfile = -1
				}
			}
			st.Hdr10PlusPresent = hasHDR10PlusSideData(s)
			st.AspectRatio = aspectRatio(s)
			st.IsInterlaced = isInterlaced(s.FieldOrder)
			st.ColorPrimaries = s.ColorPrimaries
			st.ColorTransfer = s.ColorTransfer
			st.ColorSpace = s.ColorSpace
			st.PixelFormat = s.PixFmt
			if s.Level > 0 {
				st.Level = float64(s.Level)
			}
		case "audio":
			st.Type = "Audio"
		case "subtitle":
			st.Type = "Subtitle"
		default:
			continue
		}
		out = append(out, st)
	}
	return out
}

// isPictureCodec 判断视频轨道是否其实是内嵌封面/图片。
func isPictureCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "mjpeg", "png", "bmp", "gif", "webp":
		return true
	}
	return false
}

func videoBitDepth(s ffStream) int {
	if n := parseInt(s.BitsPerRawSample); n > 0 {
		return n
	}
	// yuv420p10le / p010le / yuv420p12le
	if m := regexp.MustCompile(`p0?(10|12|16)`).FindStringSubmatch(s.PixFmt); len(m) == 2 {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if s.PixFmt != "" {
		return 8
	}
	return 0
}

func videoRange(s ffStream) string {
	if _, ok := parseDoVi(s); ok || isDoViCodecTag(s.CodecTag) {
		return "DoVi"
	}
	switch strings.ToLower(s.ColorTransfer) {
	case "smpte2084":
		if hasHDR10PlusSideData(s) {
			return "HDR10+"
		}
		return "HDR10"
	case "arib-std-b67":
		return "HLG"
	}
	return "SDR"
}

// parseDoVi 从 ffprobe 的 DOVI configuration record 取杜比视界 profile/level/flag。
func parseDoVi(s ffStream) (ffSideData, bool) {
	for _, sd := range s.SideDataList {
		name := strings.ToUpper(sd.SideDataType)
		if strings.Contains(name, "DOVI") || strings.Contains(name, "DOLBY VISION") {
			return sd, true
		}
	}
	return ffSideData{}, false
}

// isDoViCodecTag 对齐 Jellyfin：MP4 里杜比视界流的 codec tag 是 dvh1/dvhe/dav1，
// MKV 里是 dovi。没有 side data 时靠它兜底识别。
func isDoViCodecTag(tag string) bool {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "dovi", "dvh1", "dvhe", "dav1":
		return true
	}
	return false
}

// hasHDR10PlusSideData 判断 ffprobe 是否报出 HDR10+ 动态元数据。
func hasHDR10PlusSideData(s ffStream) bool {
	for _, sd := range s.SideDataList {
		name := strings.ToUpper(sd.SideDataType)
		if strings.Contains(name, "HDR10+") || strings.Contains(name, "SMPTE2094-40") || strings.Contains(name, "HDR10PLUS") {
			return true
		}
	}
	return false
}

func isInterlaced(fieldOrder string) bool {
	switch strings.ToLower(fieldOrder) {
	case "", "progressive", "unknown":
		return false
	}
	return true
}

func aspectRatio(s ffStream) string {
	if s.DisplayAspectRatio != "" && s.DisplayAspectRatio != "0:1" {
		return s.DisplayAspectRatio
	}
	if s.Width <= 0 || s.Height <= 0 {
		return ""
	}
	g := gcd(s.Width, s.Height)
	return fmt.Sprintf("%d:%d", s.Width/g, s.Height/g)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		return -a
	}
	return a
}

func channelLayout(channels int) string {
	switch channels {
	case 1:
		return "mono"
	case 2:
		return "stereo"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	}
	return ""
}

func parseRate(v string) float64 {
	if v == "" || v == "0/0" {
		return 0
	}
	if i := strings.IndexByte(v, '/'); i >= 0 {
		num, err1 := strconv.ParseFloat(v[:i], 64)
		den, err2 := strconv.ParseFloat(v[i+1:], 64)
		if err1 == nil && err2 == nil && den != 0 {
			return math.Round(num/den*1000) / 1000
		}
		return 0
	}
	f, _ := strconv.ParseFloat(v, 64)
	return math.Round(f*1000) / 1000
}

func parseFloat(v string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(v), 64)
	return f
}

func parseInt(v string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return n
}

func parseInt64(v string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return n
}

func secondsToTicks(sec float64) int64 {
	if sec <= 0 {
		return 0
	}
	return int64(sec * 10_000_000)
}
