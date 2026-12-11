package library

import (
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"time"

	"lime/internal/nfo"
	"lime/internal/strm"
)

// 扫描失败分类。用固定类别聚合，而不是把完整 err 文本当 key：
// err 里带路径，几十万条失败会变成几十万个"类别"，反而看不出问题。
const (
	failStrmEmpty      = "strm_empty"      // STRM 文件为空
	failStrmMissing    = "strm_missing"    // 文件不存在（遍历后被删/挂载抖动）
	failStrmPermission = "strm_permission" // 没有读权限
	failStrmRead       = "strm_read"       // 打开/读取失败（I/O、路径过长等）
	failNFORead        = "nfo_read"        // NFO 读不出来
	failNFOEncoding    = "nfo_encoding"    // NFO 不是合法 UTF-8（GBK/UTF-16 常见）
	failNFOXML         = "nfo_xml"         // NFO XML 解析失败
	failImgMissing     = "img_missing"     // NFO 声明了图片但文件不存在
	failDirUnreadable  = "dir_unreadable"  // 目录 ReadDir 失败
	failDBWrite        = "db_write"        // 写库失败
	failOther          = "other"
)

// FailureReason 是一类失败的聚合结果，供日志、面板和诊断包使用。
// 样例只保留前几条，避免几十万条失败全部驻留内存。
type FailureReason struct {
	Category   string `json:"Category"`
	Count      int64  `json:"Count"`
	SamplePath string `json:"SamplePath,omitempty"`
	SampleErr  string `json:"SampleErr,omitempty"`
	LastAt     int64  `json:"LastAt,omitempty"`
}

type failureSample struct {
	path string
	err  string
}

type failureStat struct {
	count   int64
	lastAt  int64
	samples []failureSample
}

// failureTracker 按类别聚合一轮扫描里的失败。
// 并发：12 个解析 worker + 写库循环同时调用，用一把锁保护。
type failureTracker struct {
	mu    sync.Mutex
	stats map[string]*failureStat
	// seen 用于「同一类别 + 同一路径」去重：一个目录里多个版本 STRM
	// 会重复报同一个缺失图片；目录不可读也会被每个文件命中一次。
	// 有上限，防止极端情况下 map 无限增长。
	seen map[string]struct{}
}

const (
	maxFailureSamples = 3
	maxFailureSeen    = 50000
	maxErrText        = 200
)

func newFailureTracker() *failureTracker {
	return &failureTracker{
		stats: make(map[string]*failureStat),
		seen:  make(map[string]struct{}),
	}
}

func (t *failureTracker) reset() {
	t.mu.Lock()
	t.stats = make(map[string]*failureStat)
	t.seen = make(map[string]struct{})
	t.mu.Unlock()
}

// note 记录一次失败。返回该类别当前累计次数，以及是否要立刻打一条日志。
//
// 日志策略：每类前 3 条逐条打，之后每 1000 条打一条汇总。
// 这样 1.2 万条同类失败不会刷爆轮转日志，也不会完全消失。
func (t *failureTracker) note(category, path string, err error) (count int64, logNow bool) {
	if category == "" {
		category = failOther
	}
	errText := truncateErr(err)
	key := category + "\x00" + path

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stats == nil {
		t.stats = make(map[string]*failureStat)
	}
	if t.seen == nil {
		t.seen = make(map[string]struct{})
	}
	if _, ok := t.seen[key]; ok {
		st := t.stats[category]
		if st == nil {
			st = &failureStat{}
			t.stats[category] = st
		}
		st.lastAt = time.Now().Unix()
		return st.count, false
	}
	if len(t.seen) < maxFailureSeen {
		t.seen[key] = struct{}{}
	}

	st := t.stats[category]
	if st == nil {
		st = &failureStat{}
		t.stats[category] = st
	}
	st.count++
	st.lastAt = time.Now().Unix()
	if len(st.samples) < maxFailureSamples {
		st.samples = append(st.samples, failureSample{path: path, err: errText})
	}
	count = st.count
	return count, count <= maxFailureSamples || count%1000 == 0
}

// snapshot 返回按次数从多到少排序的失败聚合，最多 limit 类。
func (t *failureTracker) snapshot(limit int) []FailureReason {
	if limit <= 0 {
		limit = 10
	}
	t.mu.Lock()
	out := make([]FailureReason, 0, len(t.stats))
	for category, st := range t.stats {
		reason := FailureReason{Category: category, Count: st.count, LastAt: st.lastAt}
		if len(st.samples) > 0 {
			reason.SamplePath = st.samples[0].path
			reason.SampleErr = st.samples[0].err
		}
		out = append(out, reason)
	}
	t.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Category < out[j].Category
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// countPrefix 统计某类前缀的失败总数，例如 nfo_。
func (t *failureTracker) countPrefix(prefix string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var n int64
	for category, st := range t.stats {
		if strings.HasPrefix(category, prefix) {
			n += st.count
		}
	}
	return n
}

// summary 生成 "db_write=11000,strm_empty=1345" 这样的紧凑文本，供日志和任务详情。
func (t *failureTracker) summary(limit int) string {
	reasons := t.snapshot(limit)
	if len(reasons) == 0 {
		return ""
	}
	parts := make([]string, 0, len(reasons))
	for _, r := range reasons {
		parts = append(parts, fmt.Sprintf("%s=%d", r.Category, r.Count))
	}
	return strings.Join(parts, ",")
}

// noteFailure 记录一次失败，并按限流策略立刻打日志。
// 第一类失败的前 3 条和每 1000 条会出现一条 WARN，其余只计数，
// 扫描结束再统一输出分类汇总。
func (s *Scanner) noteFailure(category, path string, err error) {
	if s.fails == nil || err == nil {
		return
	}
	n, logNow := s.fails.note(category, path, err)
	if !logNow {
		return
	}
	s.log.Warn("scan failure", "event", "scan.fail",
		"category", category, "path", path, "err", err, "count", n)
}

// logFailureSummary 在扫描结束后按类别输出一行 INFO 汇总，方便 grep。
func (s *Scanner) logFailureSummary(reasons []FailureReason) {
	for _, r := range reasons {
		s.log.Info("scan failure summary", "event", "scan.failure_summary",
			"category", r.Category, "count", r.Count,
			"path", r.SamplePath, "err", r.SampleErr)
	}
}

// formatReasons 输出 "db_write=12000,nfo_xml=860" 形式，limit<=0 表示全部。
func formatReasons(reasons []FailureReason, limit int) string {
	if limit <= 0 || limit > len(reasons) {
		limit = len(reasons)
	}
	parts := make([]string, 0, limit)
	for _, r := range reasons[:limit] {
		parts = append(parts, fmt.Sprintf("%s=%d", r.Category, r.Count))
	}
	return strings.Join(parts, ",")
}

// mergeFailureReasons 把多个媒体库的失败汇总合并，用于全库扫描的任务记录。
// 保留已有的样例路径，数量累加。
func mergeFailureReasons(dst, add []FailureReason) []FailureReason {
	if len(add) == 0 {
		return dst
	}
	idx := make(map[string]int, len(dst))
	for i, r := range dst {
		idx[r.Category] = i
	}
	for _, r := range add {
		if i, ok := idx[r.Category]; ok {
			dst[i].Count += r.Count
			if dst[i].SamplePath == "" {
				dst[i].SamplePath = r.SamplePath
				dst[i].SampleErr = r.SampleErr
			}
			if r.LastAt > dst[i].LastAt {
				dst[i].LastAt = r.LastAt
			}
			continue
		}
		idx[r.Category] = len(dst)
		dst = append(dst, r)
	}
	sort.Slice(dst, func(i, j int) bool {
		if dst[i].Count != dst[j].Count {
			return dst[i].Count > dst[j].Count
		}
		return dst[i].Category < dst[j].Category
	})
	return dst
}

func truncateErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > maxErrText {
		s = s[:maxErrText] + "…"
	}
	return s
}

func classifyStrmErr(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, strm.ErrEmpty):
		return failStrmEmpty
	case errors.Is(err, fs.ErrNotExist):
		return failStrmMissing
	case errors.Is(err, fs.ErrPermission):
		return failStrmPermission
	default:
		return failStrmRead
	}
}

func classifyNFOErr(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, nfo.ErrEncoding):
		return failNFOEncoding
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission):
		return failNFORead
	default:
		return failNFOXML
	}
}
