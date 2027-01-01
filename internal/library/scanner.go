package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"lime/internal/activity"
	"lime/internal/dovi"
	"lime/internal/nfo"
	"lime/internal/nightly"
	"lime/internal/pinyin"
	"lime/internal/store"
	"lime/internal/strm"
)

// batchSize 是一批写入的条目数。46 万个 STRM 必须合并事务，否则会慢到不可用。
const batchSize = 500

// batchMaxAge 限制一个写事务最多占用 SQLite 写锁多久。
// 慢库（网络盘/NFO 多）上 500 条可能要几十秒，期间播放进度、入库通知、
// 探测结果全部等锁超时（SQLITE_BUSY）。按时间兜底提交，把写锁窗口压到秒级。
const batchMaxAge = 2 * time.Second

// shouldCommitBatch 同时按条数和时间判断：慢库上 500 条可能占锁几十秒，
// 必须在写锁窗口超时前提交，给播放进度/入库通知/探测写库让路。
func shouldCommitBatch(pending int, started time.Time) bool {
	if pending >= batchSize {
		return true
	}
	return !started.IsZero() && time.Since(started) >= batchMaxAge
}

// localVideoExts 是本地视频文件扩展名。LiMe 的主体是 STRM，但 AV 库这类
// 本地视频（mdc 整理的 mp4）也需要入库：扫描时和 .strm 同等对待，
// 播放由 /Videos/{id}/stream 直接读文件（不转码）。
// extraDirNames 是 Kodi/Jellyfin 约定的「附加内容」目录。里面的视频
// 是预告片、花絮，不是正片；AV 整理工具会在每部片下面放 trailers/trailer.mp4，
// 不跳过的话会全部归成一个叫 trailer 的条目，看起来像大量文件丢失。
var extraDirNames = map[string]bool{
	"trailers": true, "trailer": true, "extras": true, "extrafanart": true,
	"featurettes": true, "behind the scenes": true, "deleted scenes": true,
	"interviews": true, "shorts": true, "samples": true, "sample": true,
}

var localVideoExts = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true,
	".flv": true, ".ts": true, ".m2ts": true, ".mts": true, ".mpg": true,
	".mpeg": true, ".m4v": true, ".webm": true, ".rmvb": true, ".rm": true,
	".asf": true, ".f4v": true, ".3gp": true, ".ogv": true, ".vob": true,
}

func isLocalVideo(path string) bool {
	return localVideoExts[strings.ToLower(filepath.Ext(path))]
}

type Scanner struct {
	db      *store.DB
	log     *slog.Logger
	workers int

	mu           sync.Mutex
	running      bool
	cancel       context.CancelFunc // 当前扫描的取消函数；没在跑时为 nil
	canceled     bool
	lastStarted  int64
	lastFinished int64
	lastCount    int
	lastSkipped  int
	lastDuration time.Duration
	lastError    string

	curLibrary   string
	curLibraryID string
	libScans     map[string]LibScanStatus
	scanCurrent  int // 已处理的结果数（成功写入；失败另计）
	scanTotal    int // 本轮候选文件数，遍历完成后才有值
	scanPhase    string
	scanPhaseCur int
	scanPhaseTot int
	scanLastPath string
	scanMode     string
	walkDone     bool

	// 遍历是单 goroutine，写库是另一个循环，用原子计数避免每文件抢 mu。
	walked     atomic.Int64 // 遍历到的候选文件数
	queued     atomic.Int64 // 实际投递给解析 worker 的文件数
	failed     atomic.Int64 // 解析/写库失败数（供 Status 实时读取）
	nfoApplied atomic.Int64 // 命中本地 NFO（含 tvshow.nfo）的条目数

	// fails 按类别聚合本轮扫描的失败原因。默认 INFO 级别也能看到，
	// 不依赖临时开 DEBUG 后才能复现。
	fails *failureTracker

	// 最后一次有进展的时间（UnixNano）。遍历和写库都会刷新，
	// 面板的「无进度」和心跳告警都以它为准。
	lastActivity atomic.Int64

	// onScanDone 在顶层扫描成功结束后调用（例如校验丢失的图片缓存引用）。
	onScanDone func()

	// 判断目录是否「一部片一个目录」，决定电影能否按目录归并。
	// 扁平仓库（按年份平铺）必须按标题归并，否则整个目录塌缩成一个条目。
	dirMu       sync.Mutex
	dirTitleDir map[string]bool

	// 同目录本地元数据/图片签名缓存：一次扫描里每个目录只 ReadDir 一次。
	// 缓存错误，目录不可读时不会每个文件都重复统计。
	sigMu    sync.Mutex
	sigCache map[string]sigCacheEntry

	// 一次扫描内的剧集元数据缓存。一季几百集时，tvshow.nfo 和剧集海报
	// 会被每集重复 stat/解析；缓存后每个剧集根目录只做一次。
	// 只按剧集根目录缓存（几千条），不按文件缓存，避免 29 万条路径常驻。
	metaMu    sync.Mutex
	seriesNFO map[string]seriesNFOEntry
	seriesArt map[string]seriesArtCache

	// 上一轮扫描的失败汇总，供重启/日志轮转后仍能在面板查看。
	lastReasons    []FailureReason
	lastNFOApplied int
}

type seriesArtCache struct {
	poster   string
	backdrop string
}

// Status 是给运维面板看的扫描状态快照。
//
// Current/Total 只表示「写库阶段」：Total 要等目录遍历完成才知道本轮到底
// 有多少文件，遍历期间为 0，前端据此显示不确定进度条。Walked 则是遍历
// 过程中实时增长的文件数，用来证明任务还在动，不要拿它冒充百分比。
type Status struct {
	Running      bool  `json:"Running"`
	Canceled     bool  `json:"Canceled"`
	LastStarted  int64 `json:"LastStarted"`
	LastFinished int64 `json:"LastFinished"`
	LastCount    int   `json:"LastCount"`
	// LastSkipped/LastDurationMs 是上一轮的汇总：跳过（未变化）的文件数和
	// 总耗时。配合 LastCount、Failed 让面板能显示「处理/跳过/失败/耗时」。
	LastSkipped    int    `json:"LastSkipped,omitempty"`
	LastDurationMs int64  `json:"LastDurationMs,omitempty"`
	LastError      string `json:"LastError"`
	Library        string `json:"Library"`
	LibraryID      string `json:"LibraryID,omitempty"`
	Mode           string `json:"Mode,omitempty"`
	Current        int    `json:"Current"`
	Total          int    `json:"Total"`
	Failed         int    `json:"Failed"`
	Walked         int    `json:"Walked"`
	Queued         int    `json:"Queued"`
	WalkDone       bool   `json:"WalkDone"`
	Phase          string `json:"Phase,omitempty"`
	PhaseCurrent   int    `json:"PhaseCurrent,omitempty"`
	PhaseTotal     int    `json:"PhaseTotal,omitempty"`
	IdleSeconds    int    `json:"IdleSeconds,omitempty"`

	// NFOApplied 是命中本地 NFO（含剧集 tvshow.nfo）的条目数；
	// FailedReasons 是本轮失败按类别聚合的结果（含样例路径和错误原文）。
	// 两者都会写进 settings，重启后仍能查看，不依赖日志是否被轮转掉。
	NFOApplied    int             `json:"NFOApplied,omitempty"`
	FailedReasons []FailureReason `json:"FailedReasons,omitempty"`
}

// LibScanStatus 是某个媒体库最近一次扫描的结果，持久化在 settings 里供面板列表展示。
type LibScanStatus struct {
	Started  int64  `json:"Started"`
	Finished int64  `json:"Finished"`
	Count    int    `json:"Count"`
	Error    string `json:"Error,omitempty"`
	Canceled bool   `json:"Canceled,omitempty"`
	Fast     bool   `json:"Fast,omitempty"`
}

const libScanStatusKey = "scan_lib_status"

func (s *Scanner) loadLibScans() {
	raw, err := s.db.GetSetting(context.Background(), libScanStatusKey)
	if err != nil || raw == "" {
		return
	}
	m := map[string]LibScanStatus{}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return
	}
	s.mu.Lock()
	s.libScans = m
	s.mu.Unlock()
}

func (s *Scanner) recordLibScan(libID string, st LibScanStatus) {
	if libID == "" {
		return
	}
	s.mu.Lock()
	if s.libScans == nil {
		s.libScans = map[string]LibScanStatus{}
	}
	s.libScans[libID] = st
	raw, err := json.Marshal(s.libScans)
	s.mu.Unlock()
	if err == nil {
		_ = s.db.SetSetting(context.Background(), libScanStatusKey, string(raw))
	}
}

// ForgetLibrary 删除已删除媒体库的扫描记录。
func (s *Scanner) ForgetLibrary(libID string) {
	s.mu.Lock()
	if _, ok := s.libScans[libID]; !ok {
		s.mu.Unlock()
		return
	}
	delete(s.libScans, libID)
	raw, err := json.Marshal(s.libScans)
	s.mu.Unlock()
	if err == nil {
		_ = s.db.SetSetting(context.Background(), libScanStatusKey, string(raw))
	}
}

// LibScanStatus 返回指定媒体库最近一次扫描结果。
func (s *Scanner) LibScanStatus(libID string) (LibScanStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.libScans[libID]
	return st, ok
}

// libScanErrText 把扫描错误转成面板展示文本；用户主动取消不算错误。
func libScanErrText(err error) string {
	if err == nil || errors.Is(err, context.Canceled) {
		return ""
	}
	return err.Error()
}

func (s *Scanner) setLastError(msg string) {
	s.mu.Lock()
	s.lastError = msg
	s.mu.Unlock()
}

// durationMs 把耗时换成毫秒；不足 1ms 的短扫描记为 1ms，
// 避免面板把刚结束的扫描显示成 0ms。
func durationMs(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	if ms := int64(d / time.Millisecond); ms > 0 {
		return ms
	}
	return 1
}

func (s *Scanner) Status() Status {
	s.mu.Lock()
	running := s.running
	failed := int(s.failed.Load())
	st := Status{
		Running:        s.running,
		Canceled:       s.canceled,
		LastStarted:    s.lastStarted,
		LastFinished:   s.lastFinished,
		LastCount:      s.lastCount,
		LastSkipped:    s.lastSkipped,
		LastDurationMs: durationMs(s.lastDuration),
		LastError:      s.lastError,
		Library:        s.curLibrary,
		LibraryID:      s.curLibraryID,
		Mode:           s.scanMode,
		Current:        s.scanCurrent + failed,
		Total:          s.scanTotal,
		Failed:         failed,
		Walked:         int(s.walked.Load()),
		Queued:         int(s.queued.Load()),
		WalkDone:       s.walkDone,
		Phase:          s.scanPhase,
		PhaseCurrent:   s.scanPhaseCur,
		PhaseTotal:     s.scanPhaseTot,
	}
	lastReasons := s.lastReasons
	lastNFOApplied := s.lastNFOApplied
	s.mu.Unlock()

	if running {
		if s.fails != nil {
			st.FailedReasons = s.fails.snapshot(10)
		}
		st.NFOApplied = int(s.nfoApplied.Load())
	} else {
		st.FailedReasons = lastReasons
		st.NFOApplied = lastNFOApplied
	}

	// 遍历阶段每秒都会刷新 lastActivity，不能只看写库循环。
	if running {
		if last := s.lastActivity.Load(); last > 0 {
			st.IdleSeconds = int(time.Since(time.Unix(0, last)).Seconds())
		}
	}
	return st
}

// touch 记录一次实际进展。热路径只做一次原子写，不抢 mu。
func (s *Scanner) touch() {
	s.lastActivity.Store(time.Now().UnixNano())
}

// resetProgress 在每轮扫描开始时清空计数，避免上一轮的数字串进来。
func (s *Scanner) resetProgress(libName, mode string) {
	s.walked.Store(0)
	s.queued.Store(0)
	s.failed.Store(0)
	s.nfoApplied.Store(0)
	if s.fails != nil {
		s.fails.reset()
	}
	s.mu.Lock()
	s.curLibrary = libName
	s.scanCurrent = 0
	s.scanTotal = 0
	s.scanPhase = "walk"
	s.scanPhaseCur = 0
	s.scanPhaseTot = 0
	s.scanLastPath = ""
	s.scanMode = mode
	s.walkDone = false
	s.mu.Unlock()
	s.touch()
}

// Cancel 请求停止当前扫描。没有扫描在跑时返回 false。
func (s *Scanner) Cancel() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.cancel == nil {
		return false
	}
	s.cancel()
	return true
}

func New(db *store.DB, log *slog.Logger) *Scanner {
	s := &Scanner{
		db:      db,
		log:     log.With("component", "scan"),
		workers: 12,
		fails:   newFailureTracker(),
	}
	s.loadScanStatus()
	s.loadLibScans()
	return s
}

const scanStatusKey = "scan_status"

// loadScanStatus 恢复上次扫描结果；Running 在进程重启后一律视为 false。
// SetOnScanDone 设置顶层扫描成功结束后的回调；应在启动扫描前设置。
func (s *Scanner) SetOnScanDone(fn func()) {
	s.mu.Lock()
	s.onScanDone = fn
	s.mu.Unlock()
}

func (s *Scanner) notifyScanDone() {
	s.mu.Lock()
	fn := s.onScanDone
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *Scanner) loadScanStatus() {
	raw, err := s.db.GetSetting(context.Background(), scanStatusKey)
	if err != nil || raw == "" {
		return
	}
	var st Status
	if json.Unmarshal([]byte(raw), &st) != nil {
		return
	}
	s.mu.Lock()
	s.lastStarted = st.LastStarted
	s.lastFinished = st.LastFinished
	s.lastCount = st.LastCount
	s.lastSkipped = st.LastSkipped
	s.lastDuration = time.Duration(st.LastDurationMs) * time.Millisecond
	s.lastError = st.LastError
	s.canceled = st.Canceled
	s.lastReasons = st.FailedReasons
	s.lastNFOApplied = st.NFOApplied
	s.mu.Unlock()
}

// saveScanStatus 把最近一次扫描结果写到 settings，重启后面板还能看到。
func (s *Scanner) saveScanStatus() {
	s.mu.Lock()
	st := Status{
		Canceled:       s.canceled,
		LastStarted:    s.lastStarted,
		LastFinished:   s.lastFinished,
		LastCount:      s.lastCount,
		LastSkipped:    s.lastSkipped,
		LastDurationMs: durationMs(s.lastDuration),
		LastError:      s.lastError,
		Failed:         int(s.failed.Load()),
		NFOApplied:     s.lastNFOApplied,
		FailedReasons:  s.lastReasons,
	}
	s.mu.Unlock()

	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = s.db.SetSetting(context.Background(), scanStatusKey, string(raw))
}

type fileRef struct {
	Path    string
	RelPath string
	Mtime   int64
	Size    int64
	// CTime 是 inode change time（UnixNano）。mtime 可能被同步工具保留，
	// ctime 不能；同路径同大小替换靠它触发重解析。
	CTime int64
	// MetaSig 是同目录（剧集还含剧集根目录）NFO/海报的签名。
	MetaSig string
}

type entry struct {
	Path    string
	RelPath string
	Mtime   int64
	Size    int64
	CTime   int64
	Info    *strm.Info
	Meta    strm.Metadata

	// 本地元数据（同目录 .nfo）与本地图片绝对路径
	Local    *nfo.Metadata
	Poster   string
	Backdrop string
	Show     *nfo.Metadata // 剧集根目录的 tvshow.nfo
	// SeriesMeta 是剧集条目（而非单集）的归并信息：TMDB ID / 剧名 / 首播年份。
	// 单集的 .nfo 与文件名年份只代表那一集，不能拿来拆剧。
	SeriesMeta strm.Metadata
	// 剧集根目录的本地海报/背景图；单集目录里通常没有剧集图。
	SeriesPoster   string
	SeriesBackdrop string
	MetaSig        string
}

// applier 既可以是 *store.DB，也可以是 *store.Batch。
// applyCache 在一次扫描内缓存已经写过的剧集/季。
// 每个单集文件都 upsert 一次 Series + Season 会在 100 万条目时多出约 200 万次写，
// 而且 item_persons 触发器会被重复触发。
type applyCache struct {
	series  map[string]bool
	seasons map[string]bool
	local   map[string]bool
}

func newApplyCache() *applyCache {
	return &applyCache{
		series:  make(map[string]bool),
		seasons: make(map[string]bool),
		local:   make(map[string]bool),
	}
}

// applier 由 *store.Batch（批量事务）与 *store.DB（单条写入）共同实现。
type applier interface {
	UpsertItem(ctx context.Context, it *store.Item) error
	UpsertMediaSource(ctx context.Context, src *store.MediaSource) error
	ReplaceMediaStreams(ctx context.Context, sourceID string, streams []store.MediaStream) error
	ItemIDByCloudFile(ctx context.Context, libraryID, driveID, fileID, itemType string) (string, error)
}

// ScanAll 全量扫描全部媒体库，返回处理的 STRM 数量。
func (s *Scanner) ScanAll() (int, error) { return s.scanAll(false) }

// ScanAllFast 增量扫描全部媒体库：跳过 mtime/size 未变化的 .strm。
func (s *Scanner) ScanAllFast() (int, error) { return s.scanAll(true) }

func (s *Scanner) scanAll(fast bool) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return 0, fmt.Errorf("scan already running")
	}
	s.running = true
	s.cancel = cancel
	s.canceled = false
	startedAt := time.Now().Unix()
	s.lastStarted = startedAt
	s.lastError = ""
	s.mu.Unlock()
	// 和刮削/备份/封面/启动维护等独占任务串行，避免同时抢 SQLite 写锁和磁盘。
	// 等待期间可被面板「停止」取消。
	if !nightly.Lock(ctx, "scan") {
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.canceled = true
		s.lastFinished = time.Now().Unix()
		s.lastError = ""
		s.mu.Unlock()
		s.saveScanStatus()
		return 0, ctx.Err()
	}
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			nightly.Unlock("scan")
		}
	}
	defer unlock()
	s.saveScanStatus()
	runStart := time.Now()

	total := 0
	failedTotal := 0
	var reasonsAll []FailureReason
	defer func() {
		stopped := ctx.Err() != nil
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.canceled = stopped
		s.curLibraryID = ""
		s.lastFinished = time.Now().Unix()
		s.lastCount = total
		errMsg := s.lastError
		s.mu.Unlock()
		s.clearScanPhase()
		s.saveScanStatus()
		status := "ok"
		scanKind := "全量扫描"
		if fast {
			scanKind = "增量扫描"
		}
		detail := fmt.Sprintf("%s %d 条", scanKind, total)
		if failedTotal > 0 {
			detail += fmt.Sprintf("，失败 %d", failedTotal)
			if kinds := formatReasons(reasonsAll, 3); kinds != "" {
				detail += "（" + kinds + "）"
			}
		}
		switch {
		case stopped:
			status = "partial"
			detail = fmt.Sprintf("已手动停止，本次处理 %d 条", total)
		case errMsg != "":
			status = "error"
			detail += "：" + errMsg
		}
		_ = s.db.RecordTaskRun(context.Background(), "scan", startedAt, time.Now().Unix(), status, detail)
		s.log.Info("scan all finished", "event", "scan.all_finish",
			"fast", fast, "total", total, "status", status,
			"failed", failedTotal, "failed_kinds", formatReasons(reasonsAll, 6),
			"dur", time.Since(runStart).Round(time.Millisecond).String(),
			"canceled", stopped)
	}()

	libs, err := s.db.ListLibraries(context.Background())
	if err != nil {
		s.setLastError(err.Error())
		s.log.Error("scan list libraries failed", "event", "scan.error", "err", err)
		return 0, err
	}
	s.log.Info("scan all started", "event", "scan.all_start",
		"fast", fast, "libraries", len(libs))

	for _, lib := range libs {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		n, err := s.scanLibrary(ctx, lib, fast)
		s.recordLibScan(lib.ID, LibScanStatus{
			Started:  start.Unix(),
			Finished: time.Now().Unix(),
			Count:    n,
			Fast:     fast,
			Canceled: errors.Is(err, context.Canceled) || ctx.Err() != nil,
			Error:    libScanErrText(err),
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				break
			}
			s.log.Error("scan library failed", "event", "scan.error",
				"library", lib.Name, "path", lib.Path, "err", err)
			s.setLastError(lib.Name + ": " + err.Error())
			continue
		}
		s.log.Info("library scanned", "event", "scan.library_done",
			"library", lib.Name, "strm", n, "fast", fast, "dur", time.Since(start).String())
		total += n
		// scanLibrary 会按库重置计数，先在这里累计，全库扫描的任务记录才有总数。
		failedTotal += int(s.failed.Load())
		reasonsAll = mergeFailureReasons(reasonsAll, s.fails.snapshot(10))
	}
	if ctx.Err() == nil {
		s.setScanPhase("optimize")
		_ = s.db.Optimize()
		s.clearScanPhase()
		// 图片引用核对可能扫大量文件和全表引用，放到释放独占门之后，
		// 不阻塞其他后台任务；回调仍在返回前同步执行。
		unlock()
		s.notifyScanDone()
	}
	return total, ctx.Err()
}

// ScanLibrary 全量扫描一个库，供面板新增/手动刷新使用。
func (s *Scanner) ScanLibrary(id string) (int, error) {
	return s.scanLibraryID(id, false)
}

// ScanLibraryFast 增量扫描一个库：跳过未变化的 .strm。
func (s *Scanner) ScanLibraryFast(id string) (int, error) {
	return s.scanLibraryID(id, true)
}

// scanLibraryID 自己创建扫描 ctx（可被 StopScan 取消）；不接收调用方 ctx，
// 避免面板请求结束后扫描被一起取消。
func (s *Scanner) scanLibraryID(id string, fast bool) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return 0, fmt.Errorf("scan already running")
	}
	s.running = true
	s.cancel = cancel
	s.canceled = false
	startedAt := time.Now().Unix()
	s.lastStarted = startedAt
	s.lastError = ""
	s.mu.Unlock()
	if !nightly.Lock(ctx, "scan") {
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.canceled = true
		s.lastFinished = time.Now().Unix()
		s.lastError = ""
		s.mu.Unlock()
		s.saveScanStatus()
		return 0, ctx.Err()
	}
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			nightly.Unlock("scan")
		}
	}
	defer unlock()
	s.saveScanStatus()
	// 单库扫描不经过 resetProgress 之外的重置路径，先清空失败统计，
	// 避免 GetLibrary 失败时把上一轮的数字记到这次任务里。
	s.failed.Store(0)
	s.nfoApplied.Store(0)
	s.fails.reset()

	total := 0
	label := "扫描"
	defer func() {
		stopped := ctx.Err() != nil
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.canceled = stopped
		s.curLibraryID = ""
		s.lastFinished = time.Now().Unix()
		s.lastCount = total
		errMsg := s.lastError
		s.mu.Unlock()
		s.clearScanPhase()
		s.saveScanStatus()
		status := "ok"
		detail := fmt.Sprintf("%s %d 条", label, total)
		if failed := int(s.failed.Load()); failed > 0 {
			detail += fmt.Sprintf("，失败 %d", failed)
			if kinds := formatReasons(s.fails.snapshot(3), 3); kinds != "" {
				detail += "（" + kinds + "）"
			}
		}
		switch {
		case stopped:
			status = "partial"
			detail = fmt.Sprintf("已手动停止，%s处理 %d 条", label, total)
		case errMsg != "":
			status = "error"
			detail += "：" + errMsg
		}
		_ = s.db.RecordTaskRun(ctx, "scan", startedAt, time.Now().Unix(), status, detail)
	}()

	lib, err := s.db.GetLibrary(ctx, id)
	if err != nil {
		s.setLastError(err.Error())
		return 0, err
	}
	label = "扫描《" + lib.Name + "》"
	if fast {
		label = "增量扫描《" + lib.Name + "》"
	}
	n, err := s.scanLibrary(ctx, lib, fast)
	s.recordLibScan(lib.ID, LibScanStatus{
		Started:  startedAt,
		Finished: time.Now().Unix(),
		Count:    n,
		Fast:     fast,
		Canceled: errors.Is(err, context.Canceled) || ctx.Err() != nil,
		Error:    libScanErrText(err),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			total = n
			return n, err
		}
		s.setLastError(lib.Name + ": " + err.Error())
		return 0, err
	}
	total = n
	s.setScanPhase("optimize")
	_ = s.db.Optimize()
	s.clearScanPhase()
	unlock()
	s.notifyScanDone()
	s.log.Info("library scanned", "event", "scan.library_done", "library", lib.Name, "strm", n, "fast", fast)
	return n, nil
}

// walkLibraryTree 遍历目录，和 filepath.WalkDir 的区别：
//  1. 每个 entry 都先拿 FileInfo 再判断是不是目录。部分 NAS 的
//     FUSE / 云盘挂载在 readdir 里返回 DT_UNKNOWN，DirEntry.IsDir()
//     会把它当成普通文件，WalkDir 于是整个子目录都不进去。
//  2. 跟随指向目录的符号链接，并用真实路径做环路保护。AV 库常用
//     软链接整理，WalkDir 默认不跟，会漏掉大量文件。
//
// 回调返回 fs.SkipDir 时跳过该目录；单个目录不可读不影响整体，但会通过
// onSkip 报告。调用方必须把 onSkip 当成「本次遍历不完整」的信号：目录
// 读失败时它下面的文件不会被看到，如果照常按「没看见 = 已删除」清理，
// 网络盘/子挂载抖动一次就会误删整批条目。
func walkLibraryTree(root string, fn func(path string, isDir bool, info fs.FileInfo) error, onSkip func(path string, err error)) error {
	visited := make(map[string]bool, 64)
	if real, err := filepath.EvalSymlinks(root); err == nil && real != "" {
		visited[real] = true
	}
	report := func(path string, err error) {
		if onSkip != nil {
			onSkip(path, err)
		}
	}

	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			report(dir, err)
			return nil // 单个目录不可读不影响整体
		}
		for _, de := range entries {
			p := filepath.Join(dir, de.Name())
			info, ierr := de.Info()
			if ierr != nil {
				report(p, ierr)
				continue
			}
			isDir := info.IsDir()
			viaLink := info.Mode()&fs.ModeSymlink != 0
			if viaLink {
				// 软链接：指向文件时用目标的大小/时间，指向目录时递归。
				if st, serr := os.Stat(p); serr == nil {
					info = st
					isDir = st.IsDir()
				}
			}
			if !isDir {
				if err := fn(p, false, info); err != nil {
					if errors.Is(err, fs.SkipDir) {
						continue
					}
					return err
				}
				continue
			}
			if err := fn(p, true, info); err != nil {
				if errors.Is(err, fs.SkipDir) {
					continue
				}
				return err
			}
			if viaLink {
				real, rerr := filepath.EvalSymlinks(p)
				if rerr != nil || real == "" {
					// 链接目标不可达（网络盘掉线/挂载点消失）同样意味着
					// 这个目录这次没遍历到，不能按删除处理。
					report(p, rerr)
					continue
				}
				if visited[real] {
					continue
				}
				// 防止库里的软链接指向系统目录，把整个容器扫一遍。
				if real == string(filepath.Separator) ||
					strings.HasPrefix(real, "/proc/") ||
					strings.HasPrefix(real, "/sys/") ||
					strings.HasPrefix(real, "/dev/") {
					continue
				}
				visited[real] = true
			}
			if err := walk(p); err != nil {
				return err
			}
		}
		return nil
	}

	st, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return nil
	}
	if err := fn(root, true, st); err != nil {
		if errors.Is(err, fs.SkipDir) {
			return nil
		}
		return err
	}
	return walk(root)
}

// scanState 是一次库扫描在遍历、写库、收尾三个阶段之间共享的状态。
type scanState struct {
	lib       *store.Library
	fast      bool
	mode      string
	roots     []string
	dbSources int
	known     map[uint64]store.SourceStub

	jobs    chan fileRef
	results chan entry

	walkMu     sync.Mutex
	rootErrors int
	rootFound  map[string]int

	ctimeMu    sync.Mutex
	ctimeFixes []store.SourceCTime

	skipped int64
}

func scanModeName(fast bool) string {
	if fast {
		return "fast"
	}
	return "full"
}

func newScanState(lib *store.Library, fast bool, known map[uint64]store.SourceStub) *scanState {
	roots := lib.Paths
	if len(roots) == 0 {
		roots = []string{lib.Path}
	}
	return &scanState{
		lib:       lib,
		fast:      fast,
		mode:      scanModeName(fast),
		roots:     roots,
		dbSources: len(known),
		known:     known,
		jobs:      make(chan fileRef),
		results:   make(chan entry, 256),
		rootFound: make(map[string]int, len(roots)),
	}
}

func (st *scanState) addRootError() {
	st.walkMu.Lock()
	st.rootErrors++
	st.walkMu.Unlock()
}

// addCTimeFix 收集老库 strm_ctime 为 0 的片源，写库结束后分块回填。
func (st *scanState) addCTimeFix(path string, ctime int64) {
	if ctime == 0 {
		return
	}
	st.ctimeMu.Lock()
	st.ctimeFixes = append(st.ctimeFixes, store.SourceCTime{Path: path, CTime: ctime})
	st.ctimeMu.Unlock()
}

func (st *scanState) takeCTimeFixes() []store.SourceCTime {
	st.ctimeMu.Lock()
	defer st.ctimeMu.Unlock()
	fixes := st.ctimeFixes
	st.ctimeFixes = nil
	return fixes
}

// consumeKnown 在快速模式下取走路径对应的旧快照。走完剩下的就是
// 「库里有记录、但这次没看到」的路径，用来兜底清理停机期间的删除。
func (st *scanState) consumeKnown(path string) (store.SourceStub, bool) {
	if !st.fast {
		return store.SourceStub{}, false
	}
	h := store.PathHash(path)
	stub, ok := st.known[h]
	if ok {
		delete(st.known, h)
	}
	return stub, ok
}

// skipUnchanged 判断快速模式下文件是否未变化、可以跳过解析。
func (st *scanState) skipUnchanged(ref fileRef, stub store.SourceStub, hasStub bool) bool {
	if !st.fast || !hasStub || stub.MTime != ref.Mtime || stub.Size != ref.Size ||
		stub.MetaSig != ref.MetaSig {
		return false
	}
	switch stub.CTime {
	case 0:
		// 老库还没回填 ctime；先按未变化跳过，等写库结束后补一列。
		st.addCTimeFix(ref.Path, ref.CTime)
		atomic.AddInt64(&st.skipped, 1)
		return true
	case ref.CTime:
		atomic.AddInt64(&st.skipped, 1)
		return true
	}
	// ctime 变了：文件被覆盖/原子替换但 mtime 和大小没动，
	// 不能跳过，按变更重新解析。
	return false
}

func (s *Scanner) scanLibrary(ctx context.Context, lib *store.Library, fast bool) (int, error) {
	// 每次扫描重新算目录签名和 NFO 缓存，避免目录内容已变、缓存还停在旧值。
	s.sigMu.Lock()
	s.sigCache = make(map[string]sigCacheEntry)
	s.sigMu.Unlock()
	s.resetMetaCaches()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	started := time.Now().Unix()

	// 每轮全量扫描重新判断目录类型，避免实时新增/删除后使用旧缓存。
	s.dirMu.Lock()
	s.dirTitleDir = nil
	s.dirMu.Unlock()

	// 先清空上一轮的数字，再去做快照；大库的 SourceSnapshotHashed
	// 也可能跑几秒，期间面板不应该还显示上一轮的进度。
	s.resetProgress(lib.Name, scanModeName(fast))
	s.mu.Lock()
	s.curLibraryID = lib.ID
	s.mu.Unlock()

	// 快速模式先取已有片源的 mtime/size，遍历时据此跳过未变化文件。
	var known map[uint64]store.SourceStub
	if fast {
		var err error
		known, err = s.db.SourceSnapshotHashed(ctx, lib.ID)
		if err != nil {
			return 0, err
		}
	}
	state := newScanState(lib, fast, known)
	// 这个数字只用于 pruneSafe 判断「库里原有片源 vs 这次看到的文件」，
	// 不再拿来当进度分母：快速扫描只处理变更文件，拿全库片源当分母
	// 会让 500/263006 永远显示 0%。
	if !fast {
		if n, err := s.db.CountSources(ctx, lib.ID); err == nil {
			state.dbSources = n
		}
	}

	// 解析 worker。解析失败的文件不会进入 results，单独计数，
	// 进度条才能走到 100%，不会停在 99%。
	var wg sync.WaitGroup
	for i := 0; i < s.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.parseScanJobs(state)
		}()
	}
	// 边遍历边投递，避免先把几十万条路径全部读进内存。
	// 两种模式都调用 DirEntry.Info()：快速模式用它跳过未变化文件，
	// 全量模式用它把 created_at 记为 STRM 文件的真实修改时间。
	// 实测 6.1 万个 .strm 的额外 lstat 约 0.27s，29 万约 1.3s，可以接受。
	go func() {
		defer close(state.jobs)
		s.walkScanRoots(ctx, state)
	}()
	go func() {
		wg.Wait()
		close(state.results)
	}()

	s.log.Info("scan started", "event", "scan.start",
		"library", lib.Name, "mode", state.mode, "roots", strings.Join(state.roots, ","),
		"db_sources", state.dbSources, "workers", s.workers)
	stopHeartbeat := s.startScanHeartbeat(ctx, lib.Name)
	defer stopHeartbeat()
	scanStart := time.Now()
	count := 0
	defer func() { s.logScanFinished(ctx, state, count, scanStart) }()

	count, sawEpisode, sawMovie, changedIDs := s.applyScanResults(ctx, state)
	if err := ctx.Err(); err != nil {
		return count, err
	}
	return s.finishScan(ctx, state, started, count, sawEpisode, sawMovie, changedIDs)
}

// parseScanJobs 是解析 worker：解析失败的文件不进入 results，单独计数，
// 进度条才能走到 100%，不会停在 99%。
func (s *Scanner) parseScanJobs(state *scanState) {
	for f := range state.jobs {
		e, err := s.parseEntry(f)
		if err != nil {
			s.failed.Add(1)
			s.touch()
			s.noteFailure(classifyStrmErr(err), f.Path, err)
			continue
		}
		state.results <- e
	}
}

// logScanFinished 记录本轮扫描汇总；在 scanLibrary 的 defer 里调用，
// 保证「上次扫描」展示的是刚结束的结果。
func (s *Scanner) logScanFinished(ctx context.Context, state *scanState, count int, scanStart time.Time) {
	reasons := s.fails.snapshot(10)
	nfoFailed := s.fails.countPrefix("nfo_")
	nfoApplied := int(s.nfoApplied.Load())
	s.mu.Lock()
	s.lastSkipped = int(atomic.LoadInt64(&state.skipped))
	s.lastDuration = time.Since(scanStart)
	s.lastReasons = reasons
	s.lastNFOApplied = nfoApplied
	s.mu.Unlock()
	st := s.Status()
	s.log.Info("scan finished", "event", "scan.finish",
		"library", state.lib.Name, "mode", state.mode, "current", count,
		"walked", st.Walked, "queued", st.Queued, "failed", st.Failed,
		"nfo_applied", nfoApplied, "nfo_failed", nfoFailed,
		"failed_kinds", s.fails.summary(6),
		"dur", time.Since(scanStart).Round(time.Millisecond).String(),
		"canceled", ctx.Err() != nil)
	s.logFailureSummary(reasons)
	// 空闲任务不要再显示上一轮的「阶段 清理」。
	s.clearScanPhase()
}

// walkScanRoots 遍历库的所有根目录，把候选文件投递给解析 worker。
// 遍历结果只用于判断「这次扫描能不能安全清理」：
//
//	rootErrors  > 0：有根目录或子目录读取失败（未挂载、权限、IO 错误）
//	rootEmpty   > 0：某个根目录存在但一个文件都没扫到，而库里原本有片源
//
// 任一成立时禁止 prune，否则一次挂载抖动就会把整库片源和播放记录删光。
// 子目录失败也计入 rootErrors：只保护根目录不够，网络盘/PanSave 子挂载
// 掉线时根目录还在、下面整片目录读不到，同样会把条目当已删除清理掉。
func (s *Scanner) walkScanRoots(ctx context.Context, state *scanState) {
	lib := state.lib
	visited := int64(0)
	dirErrLogs := 0
	for _, root := range state.roots {
		if fi, statErr := os.Stat(root); statErr != nil || !fi.IsDir() {
			state.addRootError()
			s.log.Error("scan root unavailable; prune disabled",
				"event", "scan.root_missing", "library", lib.Name, "root", root, "err", statErr)
			continue
		}
		found := 0
		err := walkLibraryTree(root, func(path string, isDir bool, info fs.FileInfo) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			// 目录里可能有很多图片/NFO，不是候选文件也要刷新活动时间，
			// 否则遍历阶段会被误判为「无进度」。
			visited++
			if visited%512 == 0 {
				s.touch()
			}
			if isDir {
				return skipScanDir(root, path)
			}
			if !isScanCandidate(path) {
				return nil
			}
			found++
			if n := s.walked.Add(1); n%128 == 0 {
				s.touch()
			}
			return s.queueScanFile(ctx, state, root, path, info)
		}, func(p string, walkErr error) {
			// 子目录读失败：本轮遍历不完整，下面「没看见 = 已删除」
			// 的清理必须全部跳过，否则挂载抖动会误删条目。
			state.addRootError()
			dirErrLogs++
			if dirErrLogs <= 5 || dirErrLogs%100 == 0 {
				s.log.Warn("walk unreadable dir; prune disabled this round",
					"library", lib.Name, "dir", p, "err", walkErr, "count", dirErrLogs)
			}
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				break
			}
			state.addRootError()
			s.log.Warn("walk library", "library", lib.Name, "root", root, "err", err)
		}
		state.walkMu.Lock()
		state.rootFound[root] = found
		state.walkMu.Unlock()
	}
	// 遍历结束，本轮要处理的文件数才确定。之后不再有新的 job，
	// 写库阶段的百分比可以放心用它当分母。
	if ctx.Err() == nil {
		s.mu.Lock()
		s.scanTotal = int(s.queued.Load())
		s.walkDone = true
		s.mu.Unlock()
		s.touch()
		s.log.Info("scan walk done", "event", "scan.walk_done",
			"library", lib.Name, "walked", s.walked.Load(),
			"queued", s.queued.Load(), "skipped", atomic.LoadInt64(&state.skipped))
	}
}

// skipScanDir 跳过隐藏目录、macOS 资源目录和 trailers/extras 等附加内容目录。
func skipScanDir(root, path string) error {
	if path == root {
		return nil
	}
	name := filepath.Base(path)
	if strings.HasPrefix(name, ".") || name == "@eaDir" || name == "__MACOSX" {
		return fs.SkipDir
	}
	if extraDirNames[strings.ToLower(name)] {
		return fs.SkipDir
	}
	return nil
}

// isScanCandidate 判断文件是否是需要入库的候选（.strm 或本地视频）；
// macOS 压缩包生成的 ._xxx.strm 是资源分叉，内容是二进制不是 STRM，跳过。
func isScanCandidate(path string) bool {
	if strings.HasPrefix(filepath.Base(path), "._") {
		return false
	}
	return strings.EqualFold(filepath.Ext(path), ".strm") || isLocalVideo(path)
}

// queueScanFile 组装 fileRef（含快速模式的未变化跳过）并投递给解析 worker。
func (s *Scanner) queueScanFile(ctx context.Context, state *scanState, root, path string, info fs.FileInfo) error {
	rel, relErr := filepath.Rel(root, path)
	if relErr != nil {
		rel = filepath.Base(path)
	}
	ref := fileRef{Path: path, RelPath: filepath.ToSlash(rel)}
	stub, hasStub := state.consumeKnown(path)
	ref.Mtime = info.ModTime().Unix()
	ref.Size = info.Size()
	ref.CTime = FileCTime(info)
	sig, sigErr := s.metaSigForFile(path)
	if sigErr != nil {
		// 目录读不到时签名会是空串，快速扫描可能误判「没变化」。
		// 单独归类，别混进本地元数据解析失败。
		s.noteFailure(failDirUnreadable, filepath.Dir(path), sigErr)
	}
	ref.MetaSig = sig
	if state.skipUnchanged(ref, stub, hasStub) {
		return nil
	}
	select {
	case state.jobs <- ref:
		s.queued.Add(1)
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// scanApply 持有写库阶段的批事务状态，把提交和单条写入拆成独立方法。
type scanApply struct {
	s          *Scanner
	state      *scanState
	cache      *applyCache
	batch      *store.Batch
	batchStart time.Time
	pending    int
	changedIDs []string
}

// commit 提交当前批次；提交后必须把 batch 置空，否则会一直占着唯一连接。
func (a *scanApply) commit() {
	if a.batch == nil {
		return
	}
	s := a.s
	s.setScanPhase("commit")
	commitStart := time.Now()
	batchPending := a.pending
	if a.pending > 0 {
		if err := a.batch.Commit(); err != nil {
			s.log.Error("commit batch", "event", "scan.commit_error",
				"library", a.state.lib.Name, "pending", batchPending, "err", err)
		}
	} else {
		_ = a.batch.Rollback()
	}
	a.batch = nil
	a.batchStart = time.Time{}
	a.pending = 0
	if dur := time.Since(commitStart); dur > 2*time.Second {
		s.log.Warn("scan commit slow", "event", "scan.commit_slow",
			"library", a.state.lib.Name, "pending", batchPending,
			"dur", dur.Round(time.Millisecond).String())
	}
	s.setScanPhase("apply")
}

// write 把一条解析结果写入当前批次（事务不可用时逐条写），返回是否写入成功。
func (a *scanApply) write(ctx context.Context, e entry) bool {
	s := a.s
	lib := a.state.lib
	if a.batch == nil {
		if nb, err := s.db.BeginBatch(context.Background()); err != nil {
			s.log.Error("begin batch, fallback to per-row", "err", err)
		} else {
			a.batch = nb
			a.batchStart = time.Now()
		}
	}
	var applyErr error
	var changedID string
	if a.batch != nil {
		changedID, applyErr = s.apply(ctx, a.batch, lib, e, a.cache)
	} else {
		changedID, applyErr = s.apply(ctx, s.db, lib, e, a.cache) // 事务不可用时逐条写，保证不丢数据
	}
	if applyErr != nil {
		s.failed.Add(1)
		s.noteFailure(failDBWrite, e.Path, applyErr)
		return false
	}
	if a.state.fast && changedID != "" {
		a.changedIDs = append(a.changedIDs, changedID)
		// 首次快扫可能几十万条都变化，先提交当前批次再分批展开演员，
		// 避免 changedIDs 无限增长，也避免和扫描事务抢写锁。
		if len(a.changedIDs) >= 20000 {
			a.commit()
			if _, err := s.db.IndexPersonsFromItems(ctx, a.changedIDs); err != nil {
				s.log.Warn("index persons batch", "library", lib.Name, "err", err)
			}
			a.changedIDs = a.changedIDs[:0]
		}
	}
	if a.batch != nil {
		a.pending++
		// 有人正在播放时写锁窗口再压短：进度心跳/停止上报也在等 SQLite 写锁。
		if shouldCommitBatch(a.pending, a.batchStart) ||
			(activity.Active() && time.Since(a.batchStart) >= 250*time.Millisecond) {
			a.commit()
		}
	}
	return true
}

// applyScanResults 消费解析结果并批量写库，返回写入条数、扫描到的内容类型
// 和快速模式下变更的条目 ID。
func (s *Scanner) applyScanResults(ctx context.Context, state *scanState) (count int, sawEpisode, sawMovie bool, changedIDs []string) {
	a := &scanApply{s: s, state: state, cache: newApplyCache()}
	defer a.commit()

	s.setScanPhase("apply")
	lastPath := ""
	lastNote := time.Now()
	for e := range state.results {
		lastPath = e.Path
		// 已请求停止：继续排空 results 让 worker 退出，但不再写库。
		if ctx.Err() != nil {
			continue
		}
		if !a.write(ctx, e) {
			continue
		}
		if e.Meta.IsEpisode {
			sawEpisode = true
		} else {
			sawMovie = true
		}
		count++

		// 500ms 节流已经足够面板 5 秒轮询看到平滑进度；不再按 100 条
		// 跳着更新，小库和最后不足 100 条也能显示。
		if time.Since(lastNote) >= 500*time.Millisecond {
			s.noteScanProgress(count, lastPath)
			lastNote = time.Now()
		}
		if count%20000 == 0 {
			s.log.Info("scan progress", "event", "scan.progress",
				"library", state.lib.Name, "done", count, "queued", s.queued.Load(), "phase", "apply")
		}
	}
	// 收尾时补一次最终值，0 条也算（清空/删除后的扫描）。
	s.noteScanProgress(count, lastPath)

	a.commit()
	return count, sawEpisode, sawMovie, a.changedIDs
}

// finishScan 是扫描收尾：回填 ctime、展开演员索引，并按扫描模式清理
// 已经消失的片源和空壳条目。
func (s *Scanner) finishScan(ctx context.Context, state *scanState, started int64, count int, sawEpisode, sawMovie bool, changedIDs []string) (int, error) {
	lib := state.lib
	if state.fast {
		if fixes := state.takeCTimeFixes(); len(fixes) > 0 {
			if n, err := s.db.BackfillSourceCTimes(ctx, fixes); err != nil {
				s.log.Warn("backfill source ctime", "library", lib.Name, "pairs", len(fixes), "err", err)
			} else {
				s.log.Info("source ctime backfilled", "event", "scan.ctime_backfill",
					"library", lib.Name, "pairs", len(fixes), "updated", n)
			}
		}
	}

	// 本地 NFO 的演员只会写进 items.people，扫描后展开到 persons 表，
	// 客户端按 PersonIds 筛演员时才能反查到名字。
	s.setScanPhase("index")
	if count > 0 {
		var n int
		var err error
		if state.fast {
			n, err = s.db.IndexPersonsFromItems(ctx, changedIDs)
		} else {
			n, err = s.db.IndexPersonsFromLibrary(ctx, lib.ID)
		}
		if err != nil {
			s.log.Warn("index persons", "library", lib.Name, "err", err)
		} else if n > 0 {
			s.log.Debug("persons indexed", "library", lib.Name, "persons", n)
		}
	}

	if state.fast {
		s.finishFastScan(state, count)
		return count, nil
	}
	return s.finishFullScan(ctx, state, started, count, sawEpisode, sawMovie)
}

// finishFastScan 是快速扫描的收尾：只清理「遍历没看到 + 文件确实不存在」
// 的片源。容器停机期间删掉的内容不会产生 fsnotify 事件，不兜底就会一直
// 留在库里；删除交给全量扫描，避免误删。
func (s *Scanner) finishFastScan(state *scanState, count int) {
	lib := state.lib
	s.log.Info("fast scan done", "event", "scan.fast_done",
		"library", lib.Name, "changed", count, "skipped", atomic.LoadInt64(&state.skipped))
	s.setScanPhase("prune")
	if !s.pruneSafe(context.Background(), lib, state.dbSources, state.rootErrors, state.rootFound) {
		return
	}
	s.pruneUnseenSources(context.Background(), lib, state.known)
	// 删除后没有其它 STRM 变化（count=0）时也要清空壳；否则本地元数据
	// 目录删掉最后一个 STRM 后会一直留着有海报、没片源的卡片。
	s.cleanupOrphanItems(context.Background(), lib)
}

// finishFullScan 是全量扫描的收尾：推断库类型，并确认片源文件确实不存在
// 后再清理条目。
func (s *Scanner) finishFullScan(ctx context.Context, state *scanState, started int64, count int, sawEpisode, sawMovie bool) (int, error) {
	lib := state.lib
	if count == 0 {
		s.log.Warn("no strm found", "library", lib.Name, "path", lib.Path)
		// 全量扫描一个媒体文件都没扫到，但根目录可读且不是空目录时，
		// 仍然要清理已经消失的片源和空壳（本地元数据库删空就属于这种）。
		s.setScanPhase("prune")
		if s.pruneSafe(ctx, lib, state.dbSources, state.rootErrors, state.rootFound) {
			// 这一轮没有任何 upsert，不能再用 updated_at 判断 stale；
			// 直接对库内全部片源核对文件是否还存在。
			if known, err := s.db.SourceSnapshotHashed(ctx, lib.ID); err != nil {
				s.log.Warn("snapshot sources for prune", "library", lib.Name, "err", err)
			} else {
				s.pruneUnseenSources(ctx, lib, known)
			}
			s.cleanupOrphanItems(ctx, lib)
			s.pruneOutsidePaths(ctx, lib)
		}
		return 0, nil
	}

	if lib.Kind == "auto" || lib.Kind == "" {
		kind := "movies"
		if sawEpisode && !sawMovie {
			kind = "tvshows"
		}
		if err := s.db.UpdateLibraryKind(ctx, lib.ID, kind); err != nil {
			s.log.Warn("update library kind", "err", err)
		}
	}

	// 不能简单地「没被本次扫描写入就删」：文件临时读不到（挂载抖动、
	// 权限变化）时条目没被 upsert，会被误删并级联删掉播放进度。
	// 改成确认片源文件确实不存在后再删。
	s.setScanPhase("prune")
	if s.pruneSafe(ctx, lib, state.dbSources, state.rootErrors, state.rootFound) {
		s.pruneStaleItems(ctx, lib, started)
		s.cleanupOrphanItems(ctx, lib)
		s.pruneOutsidePaths(ctx, lib)
	}
	return count, nil
}

// pruneSafe 判断这次扫描的结果是否足够可信，允许执行删除清理。
//
// 大库最怕的不是漏删，而是误删：Docker 在媒体盘没挂上时会静默创建一个
// 空目录，遍历「成功」但一个文件都没有；此时若照常 prune，就会把库里
// 全部片源删掉，playstates / 收藏再跟着外键级联删除，且当晚备份会把
// 空库覆盖到快照里。因此要求每个根目录真实存在且可读；根目录完全空、
// 数据库却还有该根下的片源时视为挂载异常并跳过。本地元数据库删光 STRM
// 后目录里通常还有 NFO/海报，不算空目录，允许正常清理。
func (s *Scanner) pruneSafe(ctx context.Context, lib *store.Library, total, rootErrors int, rootFound map[string]int) bool {
	if rootErrors > 0 {
		s.log.Error("prune skipped: some library directories failed to walk",
			"event", "scan.prune_skipped", "library", lib.Name, "walk_errors", rootErrors)
		return false
	}
	for root, n := range rootFound {
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			s.log.Error("prune skipped: library root unavailable",
				"event", "scan.prune_skipped", "library", lib.Name, "root", root, "err", err)
			return false
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			s.log.Error("prune skipped: library root unreadable",
				"event", "scan.prune_skipped", "library", lib.Name, "root", root, "err", err)
			return false
		}
		// 根目录完全空、数据库却有片源：大概率是媒体盘没挂上（Docker 会静默
		// 建空目录）。本地元数据库删光 STRM 后目录里通常还有 NFO/海报，不算空，
		// 应该允许清理；只有真正的空目录才跳过。
		if len(entries) == 0 && n == 0 {
			if srcs, err := s.db.SourcePathsUnder(ctx, root); err == nil && len(srcs) > 0 {
				s.log.Error("prune skipped: library root is empty but database still has sources under it",
					"event", "scan.prune_skipped", "library", lib.Name, "root", root, "db_sources", len(srcs))
				return false
			}
		}
	}
	return true
}

// pruneOutsidePaths 清理「片源路径已经不在当前库路径下」的条目。
// 只在全量扫描成功结束时调用：目录从库中移除后，扫描不会再去那个目录，
// 但文件还在磁盘上，pruneStaleItems 的 os.Stat 判定仍然存活，条目会一直留着。
// 扫描期间库路径被改过时直接跳过，避免用和本次遍历不一致的边界误删。
func (s *Scanner) pruneOutsidePaths(ctx context.Context, lib *store.Library) {
	fresh, err := s.db.GetLibrary(ctx, lib.ID)
	if err != nil {
		s.log.Warn("prune outside paths: get library", "library", lib.Name, "err", err)
		return
	}
	roots := fresh.Paths
	if len(roots) == 0 && fresh.Path != "" {
		roots = []string{fresh.Path}
	}
	scanned := lib.Paths
	if len(scanned) == 0 && lib.Path != "" {
		scanned = []string{lib.Path}
	}
	if !samePathSet(roots, scanned) {
		s.log.Info("skip path prune: library paths changed during scan", "library", lib.Name)
		return
	}
	res, err := s.db.PruneItemsOutsidePaths(ctx, lib.ID, roots)
	if err != nil {
		s.log.Warn("prune outside paths", "library", lib.Name, "err", err)
		return
	}
	if res.Sources > 0 || res.Items > 0 {
		s.log.Info("pruned items outside library paths",
			"library", lib.Name, "sources", res.Sources, "items", res.Items)
	}
}

// samePathSet 判断两组路径是否等价（顺序无关，忽略空项）。
func samePathSet(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, p := range a {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			continue
		}
		set[p] = struct{}{}
	}
	seen := make(map[string]struct{}, len(b))
	for _, p := range b {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" || p == "." {
			continue
		}
		if _, ok := set[p]; !ok {
			return false
		}
		seen[p] = struct{}{}
	}
	return len(seen) == len(set)
}

// cleanupOrphanItems 先把空壳条目上的播放进度迁到同番号的新条目，
// 再删掉本库里没有任何片源的空壳。
//
// 片源按 (drive_id, cloud_file_id) 去重，而同一朵云盘文件可能被多个
// 目录的 STRM 引用；两边条目 ID 不同时，后写入的会顶掉先写入的片源，
// 另一张卡片就只剩海报和详情页。这里兜底清理，避免一直显示死卡片。
func (s *Scanner) cleanupOrphanItems(ctx context.Context, lib *store.Library) {
	s.setScanPhase("cleanup")
	// 先把被删条目的 tombstone 迁到重新入库的条目（同云盘文件/番号/TMDB）。
	if n, err := s.db.ResolveTombstones(context.Background()); err != nil {
		s.log.Warn("resolve source tombstones", "err", err)
	} else if n > 0 {
		s.log.Info("source tombstones resolved", "count", n)
	}
	if n, err := s.db.ReassignOrphanPlaystates(context.Background()); err != nil {
		s.log.Warn("reassign orphan playstates", "err", err)
	} else if n > 0 {
		s.log.Info("orphan playstates reassigned", "count", n)
	}
	// 扫描已经确认根目录可读，允许整库片源为 0 时也清理空壳。
	if n, err := s.db.PurgeOrphanItemsInLibrary(ctx, lib.ID, true); err != nil {
		s.log.Warn("purge orphan items", "library", lib.Name, "err", err)
	} else if n > 0 {
		s.log.Info("orphan items removed", "library", lib.Name, "count", n)
	}
}

// pruneUnseenSources 删除本次遍历没看到、且 os.Stat 确认已不存在的片源。
// unseen 里只剩哈希；再流式扫一遍数据库路径，只对未命中的做 stat，
// 避免为了 prun 把整库路径字符串常驻内存。
func (s *Scanner) pruneUnseenSources(ctx context.Context, lib *store.Library, unseen map[uint64]store.SourceStub) {
	if len(unseen) == 0 {
		return
	}
	total := len(unseen)
	checked := 0
	removed := 0
	err := s.db.ForEachSourcePath(ctx, lib.ID, func(path string) error {
		if _, ok := unseen[store.PathHash(path)]; !ok {
			return nil
		}
		checked++
		if checked%200 == 0 {
			s.setPhaseProgress(checked, total)
		}
		if _, err := os.Stat(path); err == nil || !os.IsNotExist(err) {
			return nil
		}
		removed += s.removeSourceByPath(ctx, path)
		return nil
	})
	s.setPhaseProgress(total, total)
	if err != nil {
		s.log.Warn("prune unseen sources", "library", lib.Name, "err", err)
	}
	if removed > 0 {
		s.log.Info("removed missing sources", "library", lib.Name, "count", removed)
	}
}

// pruneStaleItems 清理全量扫描后 updated_at 没变的条目，但只删
// 「所有片源文件都不存在」的条目；有任一文件存在就保留。
func (s *Scanner) pruneStaleItems(ctx context.Context, lib *store.Library, since int64) {
	items, err := s.db.StaleItemsWithSources(ctx, lib.ID, since)
	if err != nil {
		s.log.Warn("list stale items", "err", err)
		return
	}
	total := len(items)
	checked := 0
	deleted := 0
	for id, paths := range items {
		checked++
		if checked%200 == 0 {
			s.setPhaseProgress(checked, total)
		}
		alive := false
		for _, p := range paths {
			if _, err := os.Stat(p); err == nil || !os.IsNotExist(err) {
				alive = true
				break
			}
		}
		if alive {
			continue
		}
		if err := s.db.DeleteItem(ctx, id); err != nil {
			s.log.Warn("delete stale item", "item", id, "err", err)
			continue
		}
		deleted++
	}
	s.setPhaseProgress(total, total)
	if deleted > 0 {
		s.log.Info("removed stale items", "library", lib.Name, "count", deleted)
	}
}

func (s *Scanner) parseEntry(f fileRef) (entry, error) {
	var info *strm.Info
	if isLocalVideo(f.Path) {
		// 本地视频没有 STRM 内容：URL 存绝对路径，Cloud=local 让播放/探测
		// 走本地文件分支，而不是 302。
		info = &strm.Info{
			RawURL:   filepath.ToSlash(f.Path),
			Cloud:    "local",
			FileName: filepath.Base(f.Path),
			Size:     f.Size,
		}
	} else {
		var err error
		info, err = strm.ParseFile(f.Path)
		if err != nil {
			return entry{}, err
		}
	}

	// 同时解析 .strm 文件名和 URL 里的 file_name。
	// PanSave 的 .strm 文件名通常没有扩展名，而 URL 里的有；
	// 但也有些同步工具会把 .strm 改成简化名，所以两边取信息更全的那个。
	base := filepath.Base(f.Path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	stemMeta := strm.Parse(stem)

	var urlMeta strm.Metadata
	if info.FileName != "" {
		urlMeta = strm.Parse(info.FileName)
	}
	meta := mergeMeta(stemMeta, urlMeta)

	// 目录名比文件名更可靠：标题干净、带年份和 TMDB ID。
	var pathMeta strm.Metadata
	pathTitled := false
	if pm, ok := strm.ParsePath(f.RelPath); ok {
		pathMeta = pm
		pathTitled = pm.Title != ""
		if pm.Title != "" {
			meta.Title = pm.Title
		}
		if pm.Year > 0 {
			meta.Year = pm.Year
			// 裸年份目录只做展示年份，剧集归并不使用。
			meta.YearFromDir = pm.YearFromDir
		}
		if pm.TmdbID != "" {
			meta.TmdbID = pm.TmdbID
		}
		// 目录里的季信息优先于文件名，包括明确的 Season 0 / Specials。
		if meta.IsEpisode && pm.SeasonExplicit {
			meta.Season = pm.Season
			meta.SeasonExplicit = true
		}
	}

	// 容器最终以 URL 里 file_name 的扩展名为准。
	if ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(info.FileName), ".")); ext != "" {
		meta.Container = ext
	}

	// 同目录 .nfo 优先于文件名解析：本地元数据是用户明确放进去的，最可信。
	// 单集的 NFO 标题只用于该集名称，不能覆盖剧名。
	dir := filepath.Dir(f.Path)
	local, nfoErr := nfo.Load(dir, stem)
	if nfoErr != nil {
		// NFO 坏了不影响条目入库：记录归因后继续按文件名/目录名解析。
		s.noteFailure(classifyNFOErr(nfoErr), dir, nfoErr)
	}
	if local != nil {
		for _, name := range local.MissingImages(dir) {
			s.noteFailure(failImgMissing, dir,
				fmt.Errorf("nfo declares image %s but file missing", name))
		}
	}
	var show *nfo.Metadata
	var seriesPoster, seriesBackdrop string
	if meta.IsEpisode {
		var showErr error
		show, showErr = s.loadSeriesNFO(dir)
		if showErr != nil {
			// 按剧集根目录去重，一季几百集只记一次。
			s.noteFailure(classifyNFOErr(showErr), seriesRootDir(dir), showErr)
		}
		seriesPoster, seriesBackdrop = s.loadSeriesArt(seriesRootDir(dir), show)
	}
	if local != nil || (meta.IsEpisode && show != nil) {
		s.nfoApplied.Add(1)
	}
	if local != nil {
		if !meta.IsEpisode && local.Title != "" {
			meta.Title = local.Title
		}
		if local.Year > 0 {
			meta.Year = local.Year
		}
		if meta.TmdbID == "" && local.TmdbID != "" {
			meta.TmdbID = local.TmdbID
		}
	}
	// 图片不依赖 NFO：有些目录只有 poster.jpg/fanart.jpg，或者 NFO 叫别的名字。
	poster := local.PosterFile(dir, stem)
	backdrop := local.BackdropFile(dir, stem)

	return entry{
		Path:           f.Path,
		RelPath:        f.RelPath,
		Mtime:          f.Mtime,
		Size:           f.Size,
		CTime:          f.CTime,
		Info:           info,
		Meta:           meta,
		SeriesMeta:     seriesMetaFor(meta, pathMeta, pathTitled, show),
		Local:          local,
		Poster:         poster,
		Backdrop:       backdrop,
		Show:           show,
		SeriesPoster:   seriesPoster,
		SeriesBackdrop: seriesBackdrop,
		MetaSig:        f.MetaSig,
	}, nil
}

// seriesMetaFor 推导剧集条目的归并字段。单集 .nfo / 文件名里的年份是
// 该集或该季的播出年份，同一部剧不同季经常不同（例如 S01 2019、S02 2021），
// 不能参与剧集归并；否则没有 TMDB ID 的本地元数据库会按季拆成多个 Series。
// 剧集年份只取 tvshow.nfo 或标题目录名里的 (YYYY)。
func seriesMetaFor(meta, pathMeta strm.Metadata, pathTitled bool, show *nfo.Metadata) strm.Metadata {
	sm := meta
	if !meta.IsEpisode {
		return sm
	}
	sm.Year = 0
	sm.YearFromDir = false
	if pathTitled && pathMeta.Year > 0 && !pathMeta.YearFromDir {
		sm.Year = pathMeta.Year
	}
	// 没有标题目录（<标题 (年份)>）时，剧名以 tvshow.nfo 为准；有标题目录时
	// 保持原有优先级，避免已有库的剧集 ID 因为 tvshow.nfo 标题不同而变化。
	if !pathTitled && show != nil && show.Title != "" {
		sm.Title = show.Title
	}
	if show != nil {
		if show.Year > 0 {
			sm.Year = show.Year
		}
		if sm.TmdbID == "" && show.TmdbID != "" {
			sm.TmdbID = show.TmdbID
		}
	}
	return sm
}

// mergeMeta 选信息更完整的一份作为主，另一份补齐空缺字段。
func mergeMeta(a, b strm.Metadata) strm.Metadata {
	if metaScore(b) > metaScore(a) {
		a, b = b, a
	}

	if a.Title == "" {
		a.Title = b.Title
	}
	if a.Year == 0 {
		a.Year = b.Year
	}
	if !a.IsEpisode && b.IsEpisode {
		a.IsEpisode = true
		a.Season = b.Season
		a.SeasonExplicit = b.SeasonExplicit
		a.Episode = b.Episode
	}
	if a.AudioLang == "" {
		a.AudioLang = b.AudioLang
		a.AudioLangName = b.AudioLangName
	}
	// 明确的 Season 0（特别篇）不能被另一份解析结果里的默认季号冲掉。
	if !a.SeasonExplicit {
		if b.SeasonExplicit {
			a.Season = b.Season
			a.SeasonExplicit = true
		} else if a.Season == 0 {
			a.Season = b.Season
		}
	}
	if a.Episode == 0 {
		a.Episode = b.Episode
	}
	if a.Resolution == "" {
		a.Resolution = b.Resolution
		if a.Width == 0 {
			a.Width, a.Height = b.Width, b.Height
		}
	}
	if a.VideoCodec == "" {
		a.VideoCodec = b.VideoCodec
	}
	if a.AudioCodec == "" {
		a.AudioCodec = b.AudioCodec
		a.Channels = b.Channels
	} else if a.Channels == 0 && (b.AudioCodec == "" || strings.EqualFold(a.AudioCodec, b.AudioCodec)) {
		// .strm 文件名常常只写 AAC，真实文件名里才是 AAC2.0，声道要以后者为准
		a.Channels = b.Channels
	}
	if a.BitDepth == 0 {
		a.BitDepth = b.BitDepth
	}
	if a.FrameRate == 0 {
		a.FrameRate = b.FrameRate
	}
	if a.VideoRange == "" {
		a.VideoRange = b.VideoRange
	}
	if a.Source == "" {
		a.Source = b.Source
	}
	if a.Platform == "" {
		a.Platform = b.Platform
	}
	if a.ReleaseGroup == "" {
		a.ReleaseGroup = b.ReleaseGroup
	}
	if a.Container == "" || a.Container == "strm" {
		a.Container = b.Container
	}
	if a.TmdbID == "" {
		a.TmdbID = b.TmdbID
	}
	return a
}

func metaScore(m strm.Metadata) int {
	s := 0
	if m.IsEpisode {
		s += 4
	}
	if m.Year > 0 {
		s += 2
	}
	if m.Resolution != "" {
		s++
	}
	if m.VideoCodec != "" {
		s++
	}
	if m.AudioCodec != "" {
		s++
	}
	if m.TmdbID != "" {
		s++
	}
	return s
}

func (s *Scanner) apply(ctx context.Context, w applier, lib *store.Library, e entry, cache *applyCache) (string, error) {
	meta := e.Meta

	// 文件名里的杜比视界线索比 strm 文件名解析更宽（Dolby Vision / 杜比视界 /
	// P5 / P8.1 等）。占位轨先用它把 DoVi 标记和 profile 补上，首屏不显示成 HDR/SDR。
	fileName := fileNameOr(e.Info.FileName, e.Path)
	hint := dovi.ParseNameHint(fileName, e.RelPath)
	if hint.DoVi && !dovi.IsDoViRange(meta.VideoRange) {
		meta.VideoRange = "DoVi"
	}
	versionLabel := versionName(meta, e.Info.Size)

	var item *store.Item

	// 首页「最近添加」按 created_at 排。用 STRM 的修改时间才反映真实入库时间，
	// 直接用 time.Now() 会让整库扫描的条目全部挤在同一秒，排序退化成扫描顺序。
	// 已在库里的条目由 UpsertItem 的 ON CONFLICT 分支保留原 created_at。
	createdAt := time.Time{}
	if e.Mtime > 0 {
		createdAt = time.Unix(e.Mtime, 0)
	}

	if meta.IsEpisode {
		seriesMeta := e.SeriesMeta
		if seriesMeta.Title == "" && seriesMeta.Year == 0 && seriesMeta.TmdbID == "" {
			seriesMeta = seriesMetaFor(meta, strm.Metadata{}, false, e.Show)
		}
		seriesName := seriesMeta.Title
		if seriesName == "" {
			seriesName = "未知剧集"
		}
		seriesSort := normalizeSort(seriesName)
		seriesKey, seriesPY, seriesAbbr := pinyinKey(seriesName, seriesSort)
		seriesID := itemID(lib.ID, "series", identityKey(seriesMeta, seriesSort))
		// 剧集条目的展示年份优先用剧集级年份；都拿不到时保持旧行为用单集年份。
		seriesYear := seriesMeta.Year
		if seriesYear == 0 {
			seriesYear = meta.Year
		}

		series := &store.Item{
			ID:             seriesID,
			LibraryID:      lib.ID,
			ParentID:       lib.ID,
			Type:           store.TypeSeries,
			Name:           seriesName,
			SortName:       seriesSort,
			SortKey:        seriesKey,
			Pinyin:         seriesPY,
			PinyinAbbr:     seriesAbbr,
			ProductionYear: seriesYear,
			TmdbID:         seriesMeta.TmdbID,
			CreatedAt:      createdAt,
		}
		// 剧集图片在剧集根目录；只清根目录下失效的 local: 图片。
		series.ScanDir = filepath.ToSlash(seriesRootDir(filepath.Dir(e.Path)))
		applySeriesLocalMeta(series, e.Show, e.SeriesPoster, e.SeriesBackdrop)
		hasSeriesLocal := e.Show != nil || e.SeriesPoster != "" || e.SeriesBackdrop != ""
		needSeries := cache == nil || !cache.series[seriesID] ||
			(hasSeriesLocal && !cache.local[seriesID])
		if needSeries {
			if err := w.UpsertItem(ctx, series); err != nil {
				return "", err
			}
			if cache != nil {
				cache.series[seriesID] = true
				if hasSeriesLocal {
					cache.local[seriesID] = true
				}
			}
		}

		seasonID := itemID(seriesID, "season", strconv.Itoa(meta.Season))
		needSeason := cache == nil || !cache.seasons[seasonID]
		if needSeason {
			seasonName := fmt.Sprintf("第 %d 季", meta.Season)
			seasonSort := fmt.Sprintf("Season %02d", meta.Season)
			if meta.Season == 0 {
				// Jellyfin 客户端的惯例：Season 0 是特别篇。
				seasonName = "特别篇"
				seasonSort = "Specials"
			}
			if err := w.UpsertItem(ctx, &store.Item{
				ID:             seasonID,
				LibraryID:      lib.ID,
				ParentID:       seriesID,
				Type:           store.TypeSeason,
				Name:           seasonName,
				SortName:       seasonSort,
				SortKey:        seasonSort,
				IndexNumber:    meta.Season,
				SeriesID:       seriesID,
				ProductionYear: meta.Year,
				TmdbID:         meta.TmdbID,
				CreatedAt:      createdAt,
			}); err != nil {
				return "", err
			}
			if cache != nil {
				cache.seasons[seasonID] = true
			}
		}

		episodeID := itemID(seriesID, "episode", strconv.Itoa(meta.Season), strconv.Itoa(meta.Episode))
		item = &store.Item{
			ID:                episodeID,
			LibraryID:         lib.ID,
			ParentID:          seasonID,
			Type:              store.TypeEpisode,
			Name:              fmt.Sprintf("第 %d 集", meta.Episode),
			SortName:          fmt.Sprintf("%04d", meta.Episode),
			SortKey:           fmt.Sprintf("%04d", meta.Episode),
			IndexNumber:       meta.Episode,
			ParentIndexNumber: meta.Season,
			SeriesID:          seriesID,
			SeasonID:          seasonID,
			ProductionYear:    meta.Year,
			TmdbID:            meta.TmdbID,
			CreatedAt:         createdAt,
		}
	} else {
		title := meta.Title
		if title == "" {
			title = e.RelPath
		}
		movieSort := normalizeSort(title)
		movieKey, moviePY, movieAbbr := pinyinKey(title, movieSort)
		movieID := itemID(lib.ID, "movie", movieIdentityKey(meta, e.RelPath, movieSort,
			s.dirIsSingleTitle(filepath.Dir(e.Path))))
		// 同一片在多个目录各有一份 STRM、指向同一个云盘文件时，复用已有
		// 条目的 ID：否则两份路径算出的 ID 不同，片源去重会把其中一条删掉，
		// 留下没有片源的空壳卡片。
		if e.Info.FileID != "" {
			if existingID, err := w.ItemIDByCloudFile(ctx, lib.ID, e.Info.DriveID, e.Info.FileID, store.TypeMovie); err != nil {
				s.log.Debug("lookup item by cloud file", "path", e.Path, "err", err)
			} else if existingID != "" {
				movieID = existingID
			}
		}
		item = &store.Item{
			ID:             movieID,
			LibraryID:      lib.ID,
			ParentID:       lib.ID,
			Type:           store.TypeMovie,
			Name:           title,
			SortName:       movieSort,
			SortKey:        movieKey,
			Pinyin:         moviePY,
			PinyinAbbr:     movieAbbr,
			ProductionYear: meta.Year,
			TmdbID:         meta.TmdbID,
			CreatedAt:      createdAt,
		}
	}

	// 本地图片只跟随本次扫描目录，避免多版本条目互相清空对方的封面。
	item.ScanDir = filepath.ToSlash(filepath.Dir(e.Path))
	applyLocalMeta(item, e)

	if err := w.UpsertItem(ctx, item); err != nil {
		return "", err
	}

	sourceID := itemID(item.ID, "src", e.Info.Cloud, e.Info.DriveID, e.Info.FileID)
	if e.Info.FileID == "" {
		sourceID = itemID(item.ID, "src", e.RelPath)
	}

	if err := w.UpsertMediaSource(ctx, &store.MediaSource{
		ID:          sourceID,
		ItemID:      item.ID,
		StrmPath:    e.Path,
		URL:         e.Info.RawURL,
		Cloud:       e.Info.Cloud,
		DriveID:     e.Info.DriveID,
		CloudFileID: e.Info.FileID,
		SHA1ETag:    e.Info.SHA1ETag,
		Size:        e.Info.Size,
		Container:   meta.Container,
		FileName:    fileName,
		VersionName: versionLabel,
		SortRank:    versionRank(meta),
		ProbeStatus: "none",
		StrmMtime:   e.Mtime,
		StrmSize:    e.Size,
		StrmCTime:   e.CTime,
		MetaSig:     e.MetaSig,
	}); err != nil {
		return "", err
	}

	return item.ID, w.ReplaceMediaStreams(ctx, sourceID, buildStreams(meta, fileName, versionLabel))
}

// applyLocalMeta 用同目录 .nfo 填充条目元数据。
// 本地元数据视为权威来源：打上 scraped_at，避免定时 TMDB 刮削再覆盖本地海报/简介。
func applyLocalMeta(item *store.Item, e entry) {
	// 图片不依赖 .nfo：目录里有 poster.jpg/fanart.jpg 就挂上。
	if e.Poster != "" {
		item.ImagePath = "local:" + filepath.ToSlash(e.Poster)
	}
	if e.Backdrop != "" {
		item.BackdropPath = "local:" + filepath.ToSlash(e.Backdrop)
	}

	m := e.Local
	if m == nil {
		return
	}
	if item.Type == store.TypeEpisode && m.Title != "" {
		item.Name = m.Title
	}
	if m.OriginalTitle != "" {
		item.OriginalTitle = m.OriginalTitle
	}
	if v := m.Overview(); v != "" {
		item.Overview = v
	}
	if v := m.PremiereDate(); v != "" {
		item.PremiereDate = v
	}
	if v := m.OfficialRating(); v != "" {
		item.OfficialRating = v
	}
	if m.Rating > 0 {
		item.CommunityRating = m.Rating
	}
	if t := m.RuntimeTicks(); t > 0 {
		item.RunTimeTicks = t
	}
	if g := m.GenresJSON(); g != "" {
		item.Genres = g
	}
	if p := m.PeopleJSON(); p != "" {
		item.People = p
	}
	item.ScrapedAt = time.Now().Unix()
}

// applySeriesLocalMeta 把剧集根目录 tvshow.nfo 的元数据写到 Series 条目。
// 单集自己的 NFO 只属于那一集；演员、简介、类型这些是剧级的。
func applySeriesLocalMeta(item *store.Item, m *nfo.Metadata, poster, backdrop string) {
	// 本地图片优先，即使没有 tvshow.nfo 也要挂上 folder.jpg/poster.jpg。
	if poster != "" {
		item.ImagePath = "local:" + filepath.ToSlash(poster)
	}
	if backdrop != "" {
		item.BackdropPath = "local:" + filepath.ToSlash(backdrop)
	}
	if m == nil {
		return
	}
	if item.Name == "" || item.Name == "未知剧集" {
		if m.Title != "" {
			item.Name = m.Title
		}
	}
	if m.OriginalTitle != "" {
		item.OriginalTitle = m.OriginalTitle
	}
	if item.ProductionYear == 0 && m.Year > 0 {
		item.ProductionYear = m.Year
	}
	if item.TmdbID == "" && m.TmdbID != "" {
		item.TmdbID = m.TmdbID
	}
	if v := m.Overview(); v != "" {
		item.Overview = v
	}
	if v := m.PremiereDate(); v != "" {
		item.PremiereDate = v
	}
	if v := m.OfficialRating(); v != "" {
		item.OfficialRating = v
	}
	if m.Rating > 0 {
		item.CommunityRating = m.Rating
	}
	if g := m.GenresJSON(); g != "" {
		item.Genres = g
	}
	if p := m.PeopleJSON(); p != "" {
		item.People = p
	}
	item.ScrapedAt = time.Now().Unix()
}

// identityKey 有 TMDB ID 时以它为准，否则用标题+年份。
// 这样同一部片的不同版本（1080p/2160p）会归并到一个条目下。
func identityKey(meta strm.Metadata, fallback string) string {
	if meta.TmdbID != "" {
		return "tmdb:" + meta.TmdbID
	}
	// 裸年份目录只提供展示年份，不参与剧集归并：同一部剧的集数
	// 可能发布在不同年份的目录里（第 1-3 话在 2001、4-6 话在 2002）。
	if meta.Year > 0 && !meta.YearFromDir {
		return fallback + "#" + strconv.Itoa(meta.Year)
	}
	return fallback
}

// dirIsSingleTitle 判断目录是不是「一部片一个目录」：
// 目录名（去掉 {tmdb-xxx}、年份、标点后）出现在超过一半的 .strm 文件名里。
// 这样 YUJ-057/、某番 (2020)/ 这类目录能按目录归并 cd1/cd2，
// 而 1990/、1969-1989/ 这种扁平年份目录不会被当成同一部片。
func (s *Scanner) dirIsSingleTitle(absDir string) bool {
	s.dirMu.Lock()
	if v, ok := s.dirTitleDir[absDir]; ok {
		s.dirMu.Unlock()
		return v
	}
	s.dirMu.Unlock()

	dirNorm := plainName(filepath.Base(absDir))
	single := false
	if len(dirNorm) >= 2 {
		if entries, err := os.ReadDir(absDir); err == nil {
			total, matched := 0, 0
			for _, e := range entries {
				if e.IsDir() || strings.HasPrefix(e.Name(), "._") {
					continue
				}
				if !strings.EqualFold(filepath.Ext(e.Name()), ".strm") {
					continue
				}
				total++
				stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
				if strings.Contains(plainName(stem), dirNorm) {
					matched++
				}
			}
			single = total > 0 && matched*2 >= total
		}
	}

	s.dirMu.Lock()
	if s.dirTitleDir == nil {
		s.dirTitleDir = make(map[string]bool)
	}
	s.dirTitleDir[absDir] = single
	s.dirMu.Unlock()
	return single
}

// plainName 只保留字母（含中日文），用于比较目录名和文件名。
func plainName(s string) string {
	s = strings.ToLower(strm.StripTmdbTag(s))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// movieIdentityKey 决定同一部电影是否归并成一个条目（一个条目可以挂多个片源）。
//
// 有 TMDB ID 时以它为准；没有时只在「片目录」里按目录归并：一片一目录的结构里，
// 同一目录常有两个 .strm——-C 后缀、cd1/cd2、中日文标题不同。早先按「标题#年份」
// 算键，标题取自各自文件名，这些文件会各成一个条目；但它们又共用同目录的
// poster.jpg，显示出来就是两张一模一样的卡片。
//
// 反过来，扁平的年份目录里一个目录几百部片，按目录归并会把它们压成一个条目。
// 只有 dirIsSingleTitle 判定为片目录时才按目录归并，否则退回标题#年份。
func movieIdentityKey(meta strm.Metadata, relPath, fallback string, singleTitleDir bool) string {
	if meta.TmdbID != "" {
		return "tmdb:" + meta.TmdbID
	}
	// 番号优先：同一部片常被整理到不同演员目录下（河北彩伽 / 河北彩花），
	// 按目录归并会变成两张卡片。番号是天然的唯一键，还能把 cd1/cd2 并成
	// 同一部片的多个片源。
	if code := strm.Code(relPath); code != "" {
		return "code:" + code
	}
	if dir := path.Dir(filepath.ToSlash(relPath)); dir != "" && dir != "." && dir != "/" && singleTitleDir {
		return "dir:" + dir
	}
	if meta.Year > 0 {
		return fallback + "#" + strconv.Itoa(meta.Year)
	}
	return fallback
}

// versionName 给多版本片源生成人类可读的名字，例如
// "2160p · HDR10 · HEVC · 5.6GB"。
func versionName(meta strm.Metadata, size int64) string {
	var parts []string
	if meta.Part > 0 {
		parts = append(parts, fmt.Sprintf("CD%d", meta.Part))
	}
	switch {
	case meta.Height >= 2000:
		parts = append(parts, "2160p")
	case meta.Height >= 1000:
		parts = append(parts, "1080p")
	case meta.Height >= 700:
		parts = append(parts, "720p")
	case meta.Resolution != "":
		parts = append(parts, meta.Resolution)
	}
	if meta.VideoRange != "" {
		parts = append(parts, meta.VideoRange)
	}
	switch strings.ToLower(meta.VideoCodec) {
	case "h264":
		parts = append(parts, "H.264")
	case "hevc":
		parts = append(parts, "HEVC")
	case "av1":
		parts = append(parts, "AV1")
	case "":
	default:
		parts = append(parts, strings.ToUpper(meta.VideoCodec))
	}
	if meta.FrameRate > 0 && meta.FrameRate < 1000 {
		parts = append(parts, fmt.Sprintf("%.0ffps", meta.FrameRate))
	}
	if size > 0 {
		if size >= 1_000_000_000 {
			parts = append(parts, fmt.Sprintf("%.1fGB", float64(size)/1e9))
		} else {
			parts = append(parts, fmt.Sprintf("%.0fMB", float64(size)/1e6))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ")
}

// versionRank 越小越先返回。服务端不解码、客户端全直连，
// 因此默认选最高画质：4K DV > 4K HDR10+ > HDR10 > HDR > 4K SDR > 1080p。
// 同一档位再按文件大小（近似码率）倒序，由 SQL 的 size DESC 决定。
func versionRank(meta strm.Metadata) int {
	rank := 9999
	switch {
	case meta.Height >= 2000:
		rank = 0
	case meta.Height >= 1000:
		rank = 1000
	case meta.Height >= 700:
		rank = 2000
	case meta.Height > 0:
		rank = 2500
	}

	r := strings.ToUpper(meta.VideoRange)
	switch {
	case strings.Contains(r, "DOVI") || r == "DV":
		// 杜比视界最高，不加分
	case r == "HDR10+":
		rank += 10
	case r == "HDR10":
		rank += 20
	case r == "HDR":
		rank += 30
	case r == "SDR" || r == "":
		rank += 100
	default:
		rank += 50
	}
	return rank
}

func buildStreams(meta strm.Metadata, names ...string) []store.MediaStream {
	streams := make([]store.MediaStream, 0, 2)
	idx := 0
	hint := dovi.ParseNameHint(names...)

	if meta.VideoCodec != "" {
		s := store.MediaStream{
			Index:      idx,
			Type:       "Video",
			Codec:      meta.VideoCodec,
			Width:      meta.Width,
			Height:     meta.Height,
			BitDepth:   meta.BitDepth,
			FrameRate:  meta.FrameRate,
			VideoRange: meta.VideoRange,
		}
		if hint.DoVi {
			s.VideoRange = "DoVi"
			// profile 只来自文件名线索，三个 PresentFlag 保持 0，
			// 接口层据此知道这是推断值，标题仍可显示 "Dolby Vision Profile 5"。
			if hint.Profile > 0 {
				s.DvProfile = hint.Profile
				s.DvBlSignalCompatibilityID = hint.Compat
			}
		}
		if s.VideoRange == "" {
			s.VideoRange = "SDR"
		}
		streams = append(streams, s)
		idx++
	}

	if meta.AudioCodec != "" {
		streams = append(streams, store.MediaStream{
			Index:    idx,
			Type:     "Audio",
			Codec:    meta.AudioCodec,
			Channels: meta.Channels,
			Language: meta.AudioLang,
			Title:    meta.AudioLangName,
		})
	}

	return streams
}

func normalizeSort(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// pinyinKey 给中文标题生成拼音排序键；非中文标题不打拼音，排序仍用原排序名。
// 返回的 key 只影响 ORDER BY，不参与 itemID 计算。
func pinyinKey(name, fallback string) (key, full, abbr string) {
	full, abbr = pinyin.Key(name)
	if full != "" {
		return full, full, abbr
	}
	return fallback, "", ""
}

func itemID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

func fileNameOr(name, path string) string {
	if name != "" {
		return name
	}
	return filepath.Base(path)
}

// RefreshItem 只重新解析一个条目已有的 STRM，供 /Items/{id}/Refresh 使用。
// 不做全库遍历，也不清理其他条目。
func (s *Scanner) RefreshItem(ctx context.Context, itemID string) (int, error) {
	item, err := s.db.GetItem(ctx, itemID)
	if err != nil {
		return 0, err
	}
	lib, err := s.db.GetLibrary(ctx, item.LibraryID)
	if err != nil {
		return 0, err
	}
	sources, err := s.db.MediaSourcesForItemTree(ctx, item.ID)
	if err != nil {
		return 0, err
	}

	s.resetMetaCaches()
	count := 0
	for _, src := range sources {
		info, err := os.Stat(src.StrmPath)
		if err != nil {
			continue
		}
		root := lib.Path
		for _, p := range lib.Paths {
			if src.StrmPath == p || strings.HasPrefix(src.StrmPath, strings.TrimRight(p, "/")+"/") {
				root = p
				break
			}
		}
		rel, relErr := filepath.Rel(root, src.StrmPath)
		if relErr != nil {
			rel = filepath.Base(src.StrmPath)
		}
		sig, sigErr := localMetaSigForFile(src.StrmPath)
		if sigErr != nil {
			s.noteFailure(failDirUnreadable, filepath.Dir(src.StrmPath), sigErr)
		}
		e, err := s.parseEntry(fileRef{
			Path:    src.StrmPath,
			RelPath: filepath.ToSlash(rel),
			Mtime:   info.ModTime().Unix(),
			Size:    info.Size(),
			CTime:   FileCTime(info),
			MetaSig: sig,
		})
		if err != nil {
			continue
		}
		if _, err := s.apply(ctx, s.db, lib, e, nil); err != nil {
			s.log.Warn("refresh item source", "path", src.StrmPath, "err", err)
			continue
		}
		count++
	}
	return count, nil
}

// RefreshFiles 只解析指定的 STRM 文件/目录（PanSave 入库通知用）。
// 不遍历整个库，适合"新增了几个文件"的精准增量。
func (s *Scanner) RefreshFiles(paths []string) (int, error) {
	n, _, err := s.RefreshFilesWithIDs(context.Background(), paths)
	return n, err
}

// RefreshFilesWithIDs 与 RefreshFiles 相同，同时返回受影响的条目 ID，
// 供入库后精准刮削使用。
func (s *Scanner) RefreshFilesWithIDs(ctx context.Context, paths []string) (int, []string, error) {
	libs, err := s.db.ListLibraries(context.Background())
	if err != nil {
		return 0, nil, err
	}
	s.resetMetaCaches()

	// 先收集待解析文件（通知目录时展开里面的 .strm/本地视频）。
	candidates := make([]string, 0, len(paths))
	seenPath := make(map[string]struct{}, len(paths))
	addPath := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seenPath[p]; ok {
			return
		}
		seenPath[p] = struct{}{}
		candidates = append(candidates, p)
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.IsDir() {
			// 通知的是目录时，扫这个目录下的 .strm 和本地视频。
			_ = walkLibraryTree(path, func(p string, isDir bool, _ fs.FileInfo) error {
				if isDir {
					name := filepath.Base(p)
					if strings.HasPrefix(name, ".") || name == "@eaDir" || name == "__MACOSX" ||
						extraDirNames[strings.ToLower(name)] {
						return fs.SkipDir
					}
					return nil
				}
				if !strings.EqualFold(filepath.Ext(p), ".strm") && !isLocalVideo(p) {
					return nil
				}
				addPath(p)
				return nil
			}, nil)
			continue
		}
		addPath(path)
	}

	// 文件解析（读 STRM/NFO、FUSE/网盘慢读）放在事务外。以前解析和写库
	// 放在同一个 batch 事务里，碰到一个慢文件就把 SQLite 写锁占 1 秒以上，
	// 播放进度心跳只能跟着等锁。现在写事务只做 SQLite 写入。
	type refreshWork struct {
		lib *store.Library
		e   entry
	}
	works := make([]refreshWork, 0, len(candidates))
	for _, path := range candidates {
		lib, e, ok := s.parseRefreshFile(libs, path)
		if !ok {
			continue
		}
		works = append(works, refreshWork{lib: lib, e: e})
	}

	count := 0
	ids := make([]string, 0, len(works))
	seen := make(map[string]struct{}, len(works))
	add := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	// PanSave 一次同步几百上千个文件时，逐个文件独立事务会产生几千次
	// 提交和写锁切换。改成 200 条或 300ms 一个批次；播放中把写锁窗口再压短。
	const refreshBatchMaxAge = 300 * time.Millisecond
	const refreshBatchMaxAgePlaying = 100 * time.Millisecond
	var batch *store.Batch
	var batchStarted time.Time
	pending := 0
	flush := func() {
		if batch == nil {
			return
		}
		if pending > 0 {
			if err := batch.Commit(); err != nil {
				s.log.Warn("refresh batch commit", "pending", pending, "err", err)
			}
		} else {
			_ = batch.Rollback()
		}
		batch = nil
		batchStarted = time.Time{}
		pending = 0
	}
	defer flush()
	for _, w := range works {
		var app applier = s.db
		if batch == nil {
			if nb, err := s.db.BeginBatch(context.Background()); err == nil {
				batch = nb
				batchStarted = time.Now()
			}
		}
		if batch != nil {
			app = batch
		}
		id, err := s.apply(ctx, app, w.lib, w.e, nil)
		if err != nil || id == "" {
			continue
		}
		count++
		add(id)
		if batch != nil {
			pending++
			age := time.Since(batchStarted)
			if pending >= 200 || age >= refreshBatchMaxAge ||
				(activity.Active() && age >= refreshBatchMaxAgePlaying) {
				flush()
			}
		}
	}
	flush()
	if len(ids) > 0 {
		if _, err := s.db.IndexPersonsFromItems(ctx, ids); err != nil {
			s.log.Warn("index persons after refresh", "err", err)
		}
	}
	return count, ids, nil
}

// RemoveMissing 清理磁盘上已经不存在的 STRM 对应片源。
// 传文件路径按精确路径清理；传目录路径会清理该目录前缀下所有缺失文件。
func (s *Scanner) RemoveMissing(ctx context.Context, paths []string) (int, error) {
	removed := 0
	for _, p := range paths {
		// 只有明确「不存在」才删；权限错误、IO 抖动一律保留。
		if _, err := os.Stat(p); err == nil || !os.IsNotExist(err) {
			continue // 又回来了（例如原子替换或临时改名），或暂时读不到
		}
		if strings.EqualFold(filepath.Ext(p), ".strm") {
			removed += s.removeSourceByPath(ctx, p)
			continue
		}
		srcs, err := s.db.SourcePathsUnder(ctx, p)
		if err != nil {
			s.log.Warn("remove missing: list sources", "path", p, "err", err)
			continue
		}
		for _, sp := range srcs {
			if _, err := os.Stat(sp); err == nil || !os.IsNotExist(err) {
				continue
			}
			removed += s.removeSourceByPath(ctx, sp)
		}
	}
	return removed, nil
}

func (s *Scanner) removeSourceByPath(ctx context.Context, p string) int {
	ds, err := s.db.DeleteSourceByPath(ctx, p)
	if err != nil {
		s.log.Warn("remove stale source", "path", p, "err", err)
		return 0
	}
	if ds == nil || ds.ItemID == "" {
		return 0
	}
	if n, err := s.db.CountSourcesForItem(ctx, ds.ItemID); err != nil || n > 0 {
		return 1
	}
	it, err := s.db.GetItem(ctx, ds.ItemID)
	if err != nil {
		return 1
	}
	// 先快照播放记录/收藏和本地元数据，再删条目；否则外键级联会把进度一起删掉。
	// 同云盘文件重新入库时由 ResolveTombstones 迁到新条目。
	if err := s.db.RecordSourceTombstone(ctx, ds); err != nil {
		s.log.Warn("record source tombstone", "item", ds.ItemID, "path", p, "err", err)
	}
	if err := s.db.DeleteItem(ctx, ds.ItemID); err != nil {
		s.log.Warn("delete empty item", "item", ds.ItemID, "err", err)
		return 1
	}
	s.pruneEmptyParents(ctx, it)
	s.log.Info("removed stale source", "path", p, "item", ds.ItemID)
	return 1
}

// pruneEmptyParents 删掉没有剩余单集的季/剧集，避免界面上留下空壳。
func (s *Scanner) pruneEmptyParents(ctx context.Context, it *store.Item) {
	if it.Type != store.TypeEpisode {
		return
	}
	if it.SeasonID != "" {
		n, err := s.db.CountItemsByParent(ctx, it.SeasonID)
		if err != nil || n > 0 {
			return
		}
		_ = s.db.DeleteItem(ctx, it.SeasonID)
	}
	if it.SeriesID != "" {
		if n, err := s.db.CountEpisodesBySeries(ctx, it.SeriesID); err == nil && n == 0 {
			_ = s.db.DeleteSeriesTree(ctx, it.SeriesID)
		}
	}
}

// parseRefreshFile 读取并解析一个变化文件，不触碰数据库。
// 调用方随后在事务里 apply，这样慢文件 IO 不会占着 SQLite 写锁。
func (s *Scanner) parseRefreshFile(libs []*store.Library, path string) (*store.Library, entry, bool) {
	lib := libraryForFile(libs, path)
	if lib == nil {
		s.log.Debug("refresh file: no matching library", "path", path)
		return nil, entry{}, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, entry{}, false
	}
	root := lib.Path
	for _, p := range lib.Paths {
		if path == p || strings.HasPrefix(path, strings.TrimRight(p, "/")+"/") {
			root = p
			break
		}
	}
	rel, relErr := filepath.Rel(root, path)
	if relErr != nil {
		rel = filepath.Base(path)
	}
	sig, sigErr := localMetaSigForFile(path)
	if sigErr != nil {
		s.noteFailure(failDirUnreadable, filepath.Dir(path), sigErr)
	}
	e, err := s.parseEntry(fileRef{
		Path:    path,
		RelPath: filepath.ToSlash(rel),
		Mtime:   info.ModTime().Unix(),
		Size:    info.Size(),
		CTime:   FileCTime(info),
		MetaSig: sig,
	})
	if err != nil {
		return nil, entry{}, false
	}
	return lib, e, true
}

func libraryForFile(libs []*store.Library, path string) *store.Library {
	// 统一成 / 再比较，否则 Windows 下 \ 前缀匹配会失败。
	p := filepath.ToSlash(path)
	for _, lib := range libs {
		roots := lib.Paths
		if len(roots) == 0 {
			roots = []string{lib.Path}
		}
		for _, root := range roots {
			r := strings.TrimRight(filepath.ToSlash(root), "/")
			if p == r || strings.HasPrefix(p, r+"/") {
				return lib
			}
		}
	}
	return nil
}
