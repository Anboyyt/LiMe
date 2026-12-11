package probe

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 探测失败分类。和扫描失败一样用固定类别聚合：错误文本里带完整 URL，
// 直接按文本分组会得到几万个"类别"，日志也会被刷爆。
const (
	failHTTP4xx   = "http_4xx"
	failHTTP5xx   = "http_5xx"
	failHTTP      = "http"
	failConnect   = "connect"
	failTimeout   = "timeout"
	failNoStreams = "no_streams"
	failDBBusy    = "db_busy"
	failDBWrite   = "db_write"
	failDecode    = "decode"
	failOther     = "other"
)

type probeFailStat struct {
	count   int64
	lastAt  int64
	samples []string
}

type probeFailTracker struct {
	mu    sync.Mutex
	stats map[string]*probeFailStat
}

func newProbeFailTracker() *probeFailTracker {
	return &probeFailTracker{stats: make(map[string]*probeFailStat)}
}

// note 记录一次失败；返回该类别累计次数和是否现在打日志。
// 每类前 3 条逐条打，之后每 1000 条打一条，避免探测失败刷爆轮转日志。
func (t *probeFailTracker) note(category, item, errText string) (int64, bool) {
	if category == "" {
		category = failOther
	}
	errText = truncateText(errText, 200)

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stats == nil {
		t.stats = make(map[string]*probeFailStat)
	}
	st := t.stats[category]
	if st == nil {
		st = &probeFailStat{}
		t.stats[category] = st
	}
	st.count++
	st.lastAt = time.Now().Unix()
	if len(st.samples) < 3 {
		st.samples = append(st.samples, item+" — "+errText)
	}
	return st.count, st.count <= 3 || st.count%1000 == 0
}

func (t *probeFailTracker) total() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var n int64
	for _, st := range t.stats {
		n += st.count
	}
	return n
}

// summary 输出 "http_4xx=3348,connect=965" 形式，供日志和面板使用。
func (t *probeFailTracker) summary(limit int) string {
	t.mu.Lock()
	type kv struct {
		cat string
		n   int64
	}
	list := make([]kv, 0, len(t.stats))
	for cat, st := range t.stats {
		list = append(list, kv{cat, st.count})
	}
	t.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].cat < list[j].cat
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	parts := make([]string, 0, len(list))
	for _, e := range list {
		parts = append(parts, fmt.Sprintf("%s=%d", e.cat, e.n))
	}
	return strings.Join(parts, ",")
}

// classifyProbeFailure 把 ffprobe / 写库错误归到固定类别。
func classifyProbeFailure(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "SQLITE_BUSY"), strings.Contains(s, "database is locked"):
		return failDBBusy
	case strings.Contains(s, "timeout after"):
		return failTimeout
	case strings.Contains(s, "Connection refused"),
		strings.Contains(s, "Connection reset"),
		strings.Contains(s, "No route to host"):
		return failConnect
	case strings.Contains(s, "Server returned"):
		if code := serverStatusCode(s); code > 0 {
			return fmt.Sprintf("http_%dxx", code/100)
		}
		return failHTTP
	case strings.Contains(s, "decode ffprobe output"):
		return failDecode
	case strings.Contains(s, "no streams"):
		return failNoStreams
	case strings.Contains(s, "probe result"):
		return failDBWrite
	default:
		return failOther
	}
}

// serverStatusCode 从 "Server returned 404 Not Found" 里取 404。
func serverStatusCode(s string) int {
	i := strings.Index(s, "Server returned")
	if i < 0 {
		return 0
	}
	fields := strings.Fields(s[i:])
	if len(fields) < 3 {
		return 0
	}
	code, err := strconv.Atoi(fields[2])
	if err != nil || code < 100 || code > 599 {
		return 0
	}
	return code
}

// noteProbeFailure 记录并按限流策略打日志。
func (p *Prober) noteProbeFailure(category, item, errText string) {
	if p.fails == nil {
		return
	}
	n, logNow := p.fails.note(category, item, errText)
	if !logNow {
		return
	}
	p.log.Warn("probe failure", "event", "probe.fail",
		"category", category, "item", item, "err", errText, "count", n)
	if n%1000 == 0 {
		p.log.Info("probe failure summary", "event", "probe.fail_summary",
			"total", p.fails.total(), "kinds", p.fails.summary(6))
	}
}
