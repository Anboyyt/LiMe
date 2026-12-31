package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lime/internal/library"
	"lime/internal/nightly"
	"lime/internal/probe"
	"lime/internal/scrape"
	"lime/internal/store"
)

// webTaskHistory 返回最近的扫描/刮削/备份执行记录。
func (h *Handler) webTaskHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	runs, err := h.db.TaskRuns(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if runs == nil {
		runs = []store.TaskRun{}
	}
	writeJSON(w, http.StatusOK, runs)
}

// taskActivity 是运维面板首页「后台任务」里的一条。
// 运行类任务带 Processed/Total 画进度条；定时类任务带 Schedule/NextRunAt。
type taskActivity struct {
	Key          string `json:"Key"`
	Title        string `json:"Title"`
	Category     string `json:"Category"` // task / service
	State        string `json:"State"`    // running / paused / idle / partial / error / off
	Processed    int    `json:"Processed"`
	Total        int    `json:"Total"`
	Failed       int    `json:"Failed,omitempty"`
	Walked       int    `json:"Walked,omitempty"`
	Queued       int    `json:"Queued,omitempty"`
	WalkDone     bool   `json:"WalkDone,omitempty"`
	Mode         string `json:"Mode,omitempty"`
	Phase        string `json:"Phase,omitempty"`
	PhaseCurrent int    `json:"PhaseCurrent,omitempty"`
	PhaseTotal   int    `json:"PhaseTotal,omitempty"`
	IdleSeconds  int    `json:"IdleSeconds,omitempty"`
	NFOApplied   int    `json:"NFOApplied,omitempty"`
	// FailedReasons 让面板直接展开「失败 1.2 万」的分类和样例路径，
	// 不用等日志，也不用开 DEBUG。
	FailedReasons []library.FailureReason `json:"FailedReasons,omitempty"`
	Detail        string                  `json:"Detail"`
	StartedAt     int64                   `json:"StartedAt"`
	LastFinished  int64                   `json:"LastFinished"`
	Schedule      string                  `json:"Schedule"`
	NextRunAt     int64                   `json:"NextRunAt"`
	// GateQueued/QueuePosition 表示任务正在全局独占门的等待队列里（第几位）。
	GateQueued    bool         `json:"GateQueued,omitempty"`
	QueuePosition int          `json:"QueuePosition,omitempty"`
	Actions       []taskAction `json:"Actions,omitempty"`
}

// taskAction 是任务行右侧可点的操作，例如暂停、继续、停止、关闭定时。
type taskAction struct {
	Key   string `json:"Key"`   // pause / resume / stop / disable / enable
	Label string `json:"Label"` // 按钮文案
}

// nfoFailureCount 统计本地 NFO 读取/编码/解析失败。这类失败不会让条目入库失败，
// 所以不计入 Failed，但必须在面板上单独可见。
func nfoFailureCount(reasons []library.FailureReason) (n int64) {
	for _, r := range reasons {
		switch r.Category {
		case "nfo_read", "nfo_encoding", "nfo_xml":
			n += r.Count
		}
	}
	return n
}

// failureKinds 把失败分类压成一行，用于「上次 处理 x · 失败 y（db_write 12000）」。
func failureKinds(reasons []library.FailureReason) string {
	parts := make([]string, 0, 3)
	for i, r := range reasons {
		if i >= 3 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d", r.Category, r.Count))
	}
	return strings.Join(parts, " · ")
}

// 关闭定时任务时记住原来的时间，重新开启时恢复，避免覆盖用户自定义的档期。
const (
	backupAtPrevKey     = "backup_daily_at_prev"
	coverAtPrevKey      = "cover_daily_at_prev"
	collectionAtPrevKey = "collection_daily_at_prev"

	// DefaultCoverDailyAt 是封面预生成的默认时间，调度器和面板共用。
	DefaultCoverDailyAt = "02:30"
	// DefaultCollectionDailyAt 是合集自动回填的默认时间，调度器和面板共用。
	DefaultCollectionDailyAt = "05:00"
)

// webTasksActive 汇总当前后台在跑什么、定时任务下次什么时候跑。
// 只读，供概览页定时轮询。
func (h *Handler) webTasksActive(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	now := time.Now()
	lastByKind := h.lastTaskRuns()
	tasks := make([]taskActivity, 0, 12)
	tasks = h.appendScanTask(tasks, now)
	tasks = h.appendScrapeTasks(tasks, now)
	tasks = h.appendProbeTask(tasks, now)
	tasks = h.appendSegmentTask(tasks)
	tasks = h.appendBackfillTasks(tasks, now)
	tasks = h.appendBackupTask(tasks, now, lastByKind)
	tasks = h.appendCoverTask(tasks, now, lastByKind)
	tasks = h.appendRealtimeTask(tasks)
	annotateTaskQueue(tasks)

	running := 0
	for _, t := range tasks {
		if t.State == "running" {
			running++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Now":     now.Unix(),
		"Running": running,
		"Tasks":   tasks,
	})
}

// lastTaskRuns 取最近执行记录，按 kind 保留最新一条做「上次结果」。
func (h *Handler) lastTaskRuns() map[string]store.TaskRun {
	lastByKind := map[string]store.TaskRun{}
	if runs, err := h.db.TaskRuns(context.Background(), 60); err == nil {
		for _, run := range runs {
			if _, ok := lastByKind[run.Kind]; !ok {
				lastByKind[run.Kind] = run
			}
		}
	}
	return lastByKind
}

// gateTaskKey 把全局门的任务名映射到面板任务 key（只有重试任务名字不同）。
func gateTaskKey(owner string) string {
	if owner == "scrape-retry" {
		return "retry"
	}
	return owner
}

// annotateTaskQueue 把全局门等待队列映射到面板任务行：排队中的任务标成 queued
// 并给出排队位次，面板一眼能看出谁在等锁、前面还有几个任务。
func annotateTaskQueue(tasks []taskActivity) {
	pos := make(map[string]int)
	for i, owner := range nightly.Queue() {
		pos[gateTaskKey(owner)] = i + 1
	}
	for i := range tasks {
		p, ok := pos[tasks[i].Key]
		if !ok {
			continue
		}
		tasks[i].GateQueued = true
		tasks[i].QueuePosition = p
		tasks[i].State = "queued"
		tasks[i].Detail = "排队中，等待其它任务释放后自动开始"
	}
}

func lastFinishedAt(lastByKind map[string]store.TaskRun, kind string) int64 {
	if t, ok := lastByKind[kind]; ok {
		return t.FinishedAt
	}
	return 0
}

// appendScanTask 追加媒体库扫描行。
func (h *Handler) appendScanTask(tasks []taskActivity, now time.Time) []taskActivity {
	if h.scanner == nil {
		return tasks
	}
	st := h.scanner.Status()
	detail := ""
	switch {
	case st.Running && st.Library != "":
		detail = "《" + st.Library + "》扫描中"
	case st.Running:
		detail = "扫描中"
	case st.LastError != "":
		detail = "上次失败：" + st.LastError
	case st.Canceled:
		detail = fmt.Sprintf("上次已手动停止，处理 %d 条", st.LastCount)
	case st.LastCount > 0 || st.LastSkipped > 0 || st.Failed > 0:
		detail = scanLastDetail(st)
	}
	at := h.cfg.ScanDailyAt
	if v, err := h.db.GetSetting(context.Background(), "scan_daily_at"); err == nil && v != "" {
		at = v
	}
	var actions []taskAction
	if st.Running {
		actions = append(actions, taskAction{Key: "stop", Label: "停止"})
	} else {
		actions = append(actions, taskAction{Key: "start", Label: "开始扫描"})
	}
	scanState := taskState(st.Running, st.LastError)
	if !st.Running && st.Canceled && st.LastError == "" {
		scanState = "partial"
	}
	return append(tasks, taskActivity{
		Key: "scan", Title: "媒体库扫描", Category: "task",
		State:     scanState,
		Processed: st.Current, Total: st.Total,
		Failed: st.Failed, Walked: st.Walked, Queued: st.Queued,
		WalkDone: st.WalkDone, Mode: st.Mode,
		Phase: st.Phase, PhaseCurrent: st.PhaseCurrent, PhaseTotal: st.PhaseTotal,
		IdleSeconds:   st.IdleSeconds,
		NFOApplied:    st.NFOApplied,
		FailedReasons: st.FailedReasons,
		Detail:        detail,
		StartedAt:     st.LastStarted,
		LastFinished:  st.LastFinished,
		Schedule:      dailySchedule(at),
		NextRunAt:     nextDailyUnix(at, now),
		Actions:       actions,
	})
}

// scanLastDetail 拼「上次 处理 x 条 · 跳过 y · 失败 z」的摘要。
func scanLastDetail(st library.Status) string {
	parts := make([]string, 0, 5)
	if st.LastCount > 0 {
		parts = append(parts, fmt.Sprintf("处理 %d 条", st.LastCount))
	}
	if st.LastSkipped > 0 {
		parts = append(parts, fmt.Sprintf("跳过 %d", st.LastSkipped))
	}
	if st.Failed > 0 {
		txt := fmt.Sprintf("失败 %d", st.Failed)
		if kinds := failureKinds(st.FailedReasons); kinds != "" {
			txt += "（" + kinds + "）"
		}
		parts = append(parts, txt)
	} else if n := nfoFailureCount(st.FailedReasons); n > 0 {
		// 条目本身入库成功，只是本地 NFO 解析失败：单独说清楚。
		parts = append(parts, fmt.Sprintf("本地元数据问题 %d", n))
	}
	if st.NFOApplied > 0 {
		parts = append(parts, fmt.Sprintf("本地 NFO %d", st.NFOApplied))
	}
	if st.LastDurationMs > 0 {
		parts = append(parts, "耗时 "+
			(time.Duration(st.LastDurationMs)*time.Millisecond).Round(time.Second).String())
	}
	return "上次 " + strings.Join(parts, " · ")
}

// appendScrapeTasks 追加 TMDB 刮削与失败重试两行。
func (h *Handler) appendScrapeTasks(tasks []taskActivity, now time.Time) []taskActivity {
	if h.scraper == nil {
		return tasks
	}
	tasks = h.appendScrapeTask(tasks, now)
	return h.appendScrapeRetryTask(tasks)
}

func (h *Handler) appendScrapeTask(tasks []taskActivity, now time.Time) []taskActivity {
	st := h.scraper.Status()
	if !h.scraper.Enabled() {
		return append(tasks, taskActivity{
			Key: "scrape", Title: "TMDB 刮削", Category: "task",
			State: "off", Detail: "未配置 TMDB API Key",
		})
	}
	detail := ""
	state := "idle"
	switch {
	case st.Running:
		state, detail = "running", "刮削中"
	case st.LastError != "":
		state, detail = "error", "上次失败："+st.LastError
	case st.Partial:
		state, detail = "partial", st.LastNote
	case st.Processed > 0:
		detail = fmt.Sprintf("上次处理 %d 条", st.Processed)
	}
	at := h.cfg.ScrapeDailyAt
	if v, err := h.db.GetSetting(context.Background(), "scrape_daily_at"); err == nil && v != "" {
		at = v
	}
	var actions []taskAction
	if st.Running {
		actions = append(actions, taskAction{Key: "stop", Label: "停止"})
	} else {
		actions = append(actions, taskAction{Key: "start", Label: "开始刮削"})
	}
	return append(tasks, taskActivity{
		Key: "scrape", Title: "TMDB 刮削", Category: "task",
		State: state, Processed: st.Processed, Total: st.Total,
		Detail:       detail,
		LastFinished: st.LastFinished,
		Schedule:     dailySchedule(at),
		NextRunAt:    nextDailyUnix(at, now),
		Actions:      actions,
	})
}

func (h *Handler) appendScrapeRetryTask(tasks []taskActivity) []taskActivity {
	rs := h.scraper.RetryFailedStatus()
	if !rs.Running && rs.LastFinished <= 0 {
		return tasks
	}
	state := "idle"
	detail := fmt.Sprintf("成功 %d · 失败 %d", rs.Succeeded, rs.Failed)
	switch {
	case rs.Running:
		state = "running"
		detail = fmt.Sprintf("完成 %d / 共 %d · 成功 %d · 失败 %d",
			rs.Processed, rs.Total, rs.Succeeded, rs.Failed)
	case rs.LastError != "":
		state, detail = "error", rs.LastError
	case rs.Stopped:
		state, detail = "partial", "已停止 · "+detail
	}
	var actions []taskAction
	if rs.Running {
		actions = append(actions, taskAction{Key: "stop", Label: "停止"})
	} else {
		actions = append(actions, taskAction{Key: "start", Label: "开始重试"})
	}
	return append(tasks, taskActivity{
		Key: "retry", Title: "刮削重试", Category: "task",
		State: state, Processed: rs.Processed, Total: rs.Total,
		Detail: detail, LastFinished: rs.LastFinished,
		Actions: actions,
	})
}

// appendProbeTask 追加片源探测行。
func (h *Handler) appendProbeTask(tasks []taskActivity, now time.Time) []taskActivity {
	if h.prober == nil || !h.prober.Enabled() {
		return tasks
	}
	qs := h.prober.QueueStats()
	backlog, _, _, _ := h.probeCountsSnapshot()
	parts := make([]string, 0, 4)
	if qs.Inflight > 0 {
		parts = append(parts, fmt.Sprintf("处理中 %d", qs.Inflight))
	}
	if qs.Pending > 0 {
		parts = append(parts, fmt.Sprintf("队列 %d", qs.Pending))
	}
	if backlog > 0 {
		parts = append(parts, fmt.Sprintf("待探测 %d", backlog))
	}
	if qs.Failed > 0 {
		txt := fmt.Sprintf("累计失败 %d", qs.Failed)
		if qs.FailedKinds != "" {
			txt += "（" + qs.FailedKinds + "）"
		}
		parts = append(parts, txt)
	}
	stats := strings.Join(parts, " · ")
	full := h.prober.FullRequested()
	immediate := full && h.prober.FullImmediate()
	state := "idle"
	switch {
	case qs.Paused:
		state = "paused"
	case qs.Inflight > 0 || qs.Pending > 0 || (full && (immediate || h.prober.NightlyOpen())):
		state = "running"
	}
	detail := probeTaskDetail(qs.Paused, full, immediate, h.prober.NightlyOpen(), stats)
	action := taskAction{Key: "pause", Label: "暂停"}
	if qs.Paused {
		action = taskAction{Key: "resume", Label: "继续"}
	}
	actions := []taskAction{action}
	if full {
		if !immediate {
			actions = append(actions, taskAction{Key: "probe-full-now", Label: "立即全量"})
		}
		actions = append(actions, taskAction{Key: "probe-full-cancel", Label: "取消全量"})
	} else {
		actions = append(actions,
			taskAction{Key: "probe-full-now", Label: "立即全量"},
			taskAction{Key: "probe-full-start", Label: "夜间全量"})
	}
	schedule, next := nightlyProbeSchedule(h.warmupConfig())
	processed, total := h.prober.FullProgress()
	return append(tasks, taskActivity{
		Key: "probe", Title: "片源探测", Category: "task",
		State: state, Detail: detail,
		Processed: processed, Total: total,
		Schedule: schedule, NextRunAt: next,
		Actions: actions,
	})
}

// probeTaskDetail 生成探测行的状态文案。
func probeTaskDetail(paused, full, immediate, nightlyOpen bool, stats string) string {
	if full {
		name := "全量探测"
		if immediate {
			name = "立即全量探测"
		}
		switch {
		case paused:
			return joinDetail("已暂停 · "+name, stats)
		case !immediate && !nightlyOpen:
			return joinDetail(name+" · 等待夜间窗口", stats)
		case stats != "":
			return name + " · " + stats
		default:
			return name + " · 即将开始"
		}
	}
	if paused {
		if stats == "" {
			return "已暂停"
		}
		return "已暂停 · " + stats
	}
	if stats == "" {
		return "没有待探测的片源"
	}
	return stats
}

func joinDetail(head, tail string) string {
	if tail == "" {
		return head
	}
	return head + " · " + tail
}

// appendSegmentTask 追加片头片尾分析行。
// 关闭时也保留这一行：用户要能直接在概览里打开/关闭，并看到待分析量和队列进度。
func (h *Handler) appendSegmentTask(tasks []taskActivity) []taskActivity {
	enabled := h.segmentExtractEnabled()
	counts, _ := h.db.SegmentTargetCounts(context.Background())
	queued := counts["queued"]
	runningTargets := counts["running"]
	done := counts["done"]
	failed := counts["failed"]
	total := queued + runningTargets + done + failed
	processed := done + failed
	pending := h.segmentPendingCached()
	fp := probe.FingerprintStatus{}
	segQueued, segActive := 0, 0
	probeReady := h.prober != nil && h.prober.Enabled()
	if h.prober != nil {
		fp = h.prober.FingerprintStatus()
		segQueued, segActive = h.prober.SegmentQueueStats()
	}

	state := "idle"
	switch {
	case !enabled:
		state = "off"
	case queued > 0 || runningTargets > 0 || fp.Running || segQueued > 0 || segActive > 0:
		state = "running"
	case failed > 0 && done == 0:
		state = "error"
	case failed > 0:
		state = "partial"
	}

	parts := segmentTaskParts(h, segmentTaskCounts{
		enabled: enabled, probeReady: probeReady, pending: pending,
		queued: queued, running: runningTargets, done: done, failed: failed,
		total: total, processed: processed,
	}, fp, segQueued, segActive)

	var actions []taskAction
	if enabled {
		if queued == 0 && runningTargets == 0 && !fp.Running && segQueued == 0 && segActive == 0 && probeReady {
			actions = append(actions, taskAction{Key: "start", Label: "开始一批"})
		}
		actions = append(actions, taskAction{Key: "disable", Label: "关闭"})
	} else {
		actions = append(actions, taskAction{Key: "enable", Label: "开启"})
	}

	// 只在精准队列正在消化时画确定进度条；只跑指纹时用不确定条。
	taskProcessed, taskTotal := 0, 0
	if enabled && (queued > 0 || runningTargets > 0) && total > 0 {
		taskProcessed, taskTotal = processed, total
	}
	return append(tasks, taskActivity{
		Key: "segment", Title: "片头片尾分析", Category: "task",
		State: state, Processed: taskProcessed, Total: taskTotal,
		Detail: strings.Join(parts, " · "), Actions: actions,
	})
}

type segmentTaskCounts struct {
	enabled    bool
	probeReady bool
	pending    int
	queued     int
	running    int
	done       int
	failed     int
	total      int
	processed  int
}

// segmentTaskParts 生成片头片尾分析行的明细片段。
func segmentTaskParts(h *Handler, c segmentTaskCounts, fp probe.FingerprintStatus, segQueued, segActive int) []string {
	parts := make([]string, 0, 5)
	if !c.enabled {
		parts = append(parts, "已关闭")
	} else {
		if !c.probeReady {
			parts = append(parts, "探测未启用")
		}
		if fp.Running {
			parts = append(parts, fingerprintRunningLabel(h, fp))
		}
		if segQueued > 0 || segActive > 0 {
			parts = append(parts, fmt.Sprintf("章节回填 排队 %d · 分析中 %d", segQueued, segActive))
		}
		if c.total > 0 {
			queue := fmt.Sprintf("精准队列 完成 %d/共 %d", c.processed, c.total)
			if c.queued > 0 {
				queue += fmt.Sprintf("（待跑 %d）", c.queued)
			}
			if c.failed > 0 {
				queue += fmt.Sprintf(" · 失败 %d", c.failed)
			}
			parts = append(parts, queue)
		}
		parts = append(parts, fmt.Sprintf("待分析 %d 个条目", c.pending))
	}
	if !c.enabled && c.pending > 0 {
		parts = append(parts, fmt.Sprintf("待分析 %d 个条目", c.pending))
	}
	if !c.enabled && c.total > 0 {
		parts = append(parts, fmt.Sprintf("队列 待跑 %d · 完成 %d · 失败 %d", c.queued, c.done, c.failed))
	}
	return parts
}

func fingerprintRunningLabel(h *Handler, fp probe.FingerprintStatus) string {
	if it, err := h.db.GetItem(context.Background(), fp.SeriesID); err == nil && it != nil && it.Name != "" {
		return fmt.Sprintf("指纹分析中《%s》第 %d 季", it.Name, fp.Season)
	}
	if fp.Season > 0 {
		return fmt.Sprintf("指纹分析中 S%d", fp.Season)
	}
	return "指纹分析中"
}

// appendBackfillTasks 追加背景图 / 海报 / 剧照 / 缺图回填行。合集回填行还带
// 每日定时回填的下次时间与开关。
func (h *Handler) appendBackfillTasks(tasks []taskActivity, now time.Time) []taskActivity {
	if h.scraper == nil {
		return tasks
	}
	backfills := []struct {
		key, title string
		st         scrape.BackfillStatus
	}{
		{"collection", "合集回填", h.scraper.CollectionStatus()},
		{"backdrop", "背景图回填", h.scraper.BackdropStatus()},
		{"poster", "海报回填", h.scraper.PosterStatus()},
		{"still", "剧照回填", h.scraper.StillStatus()},
		{"artwork", "缺图回填", h.scraper.ArtworkStatus()},
	}
	for _, bf := range backfills {
		st := bf.st
		// 从未跑过且没在跑的补图任务不占版面；合集回填要常驻显示，
		// 否则升级后「合集管理」页里根本没有「开始回填」按钮可以点。
		neverRan := !st.Running && st.LastFinished == 0 && st.Total == 0
		if neverRan && bf.key != "collection" {
			continue
		}
		unit := "张"
		if bf.key == "collection" {
			unit = "项"
		}
		state := "idle"
		detail := ""
		switch {
		case st.Running:
			state, detail = "running", fmt.Sprintf("下载中 %d / %d", st.Processed, st.Total)
			if bf.key == "collection" {
				detail = fmt.Sprintf("处理中 %d / %d", st.Processed, st.Total)
			}
		case st.LastError != "":
			state, detail = "error", "上次失败："+st.LastError
		case neverRan:
			detail = "尚未运行，点击「开始回填」为存量电影补齐 TMDB 合集"
		default:
			detail = fmt.Sprintf("上次完成 %d %s", st.Processed, unit)
		}
		var actions []taskAction
		if st.Running {
			actions = append(actions, taskAction{Key: "stop", Label: "停止"})
		} else {
			actions = append(actions, taskAction{Key: "start", Label: "开始回填"})
		}
		schedule, nextRun := "", int64(0)
		if bf.key == "collection" {
			colAt := DefaultCollectionDailyAt
			if v, err := h.db.GetSetting(context.Background(), "collection_daily_at"); err == nil && strings.TrimSpace(v) != "" {
				colAt = v
			}
			action := taskAction{Key: "disable", Label: "关闭定时"}
			if strings.EqualFold(strings.TrimSpace(colAt), "off") {
				colAt, action = "", taskAction{Key: "enable", Label: "开启定时"}
			}
			schedule, nextRun = dailySchedule(colAt), nextDailyUnix(colAt, now)
			actions = append(actions, action)
		}
		tasks = append(tasks, taskActivity{
			Key: bf.key, Title: bf.title, Category: "task",
			State: state, Processed: st.Processed, Total: st.Total,
			Detail: detail, LastFinished: st.LastFinished,
			Schedule: schedule, NextRunAt: nextRun,
			Actions: actions,
		})
	}
	return tasks
}

// appendBackupTask 追加数据库备份行。
func (h *Handler) appendBackupTask(tasks []taskActivity, now time.Time, lastByKind map[string]store.TaskRun) []taskActivity {
	backupAt := h.cfg.BackupDailyAt
	if v, err := h.db.GetSetting(context.Background(), "backup_daily_at"); err == nil && v != "" {
		backupAt = v
	}
	bState := "idle"
	bDetail := ""
	bAction := taskAction{Key: "disable", Label: "关闭定时"}
	if strings.EqualFold(strings.TrimSpace(backupAt), "off") {
		bState, bDetail, backupAt = "off", "已关闭定时备份", ""
		bAction = taskAction{Key: "enable", Label: "开启定时"}
	} else if t, ok := lastByKind["backup"]; ok {
		bDetail = t.Detail
		if t.Status == "error" {
			bState = "error"
		}
	}
	return append(tasks, taskActivity{
		Key: "backup", Title: "数据库备份", Category: "task",
		State: bState, Detail: bDetail,
		LastFinished: lastFinishedAt(lastByKind, "backup"),
		Schedule:     dailySchedule(backupAt),
		NextRunAt:    nextDailyUnix(backupAt, now),
		Actions:      []taskAction{{Key: "run", Label: "立即备份"}, bAction},
	})
}

// appendCoverTask 追加库封面预生成行。
func (h *Handler) appendCoverTask(tasks []taskActivity, now time.Time, lastByKind map[string]store.TaskRun) []taskActivity {
	coverAt := DefaultCoverDailyAt
	if v, err := h.db.GetSetting(context.Background(), "cover_daily_at"); err == nil && strings.TrimSpace(v) != "" {
		coverAt = v
	}
	state, detail := "idle", ""
	action := taskAction{Key: "disable", Label: "关闭定时"}
	if strings.EqualFold(strings.TrimSpace(coverAt), "off") {
		state, detail, coverAt = "off", "已关闭定时预生成", ""
		action = taskAction{Key: "enable", Label: "开启定时"}
	} else if coverRunning.Load() {
		state = "running"
		detail = "正在预生成封面"
	} else if t, ok := lastByKind["covers"]; ok {
		detail = t.Detail
		switch t.Status {
		case "error":
			state = "error"
		case "partial":
			state = "partial"
		}
	}
	return append(tasks, taskActivity{
		Key: "covers", Title: "库封面预生成", Category: "task",
		State: state, Detail: detail,
		LastFinished: lastFinishedAt(lastByKind, "covers"),
		Schedule:     dailySchedule(coverAt),
		NextRunAt:    nextDailyUnix(coverAt, now),
		Actions:      []taskAction{{Key: "run", Label: "立即生成"}, action},
	})
}

// appendRealtimeTask 追加实时监控（常驻服务）行。
func (h *Handler) appendRealtimeTask(tasks []taskActivity) []taskActivity {
	if h.realtime == nil {
		return tasks
	}
	enabled := h.realtime.Enabled()
	state, detail := "idle", fmt.Sprintf("监控 %d 个目录", h.realtime.WatchDirs())
	action := taskAction{Key: "disable", Label: "关闭"}
	if !enabled {
		state = "off"
		detail = "已关闭"
		action = taskAction{Key: "enable", Label: "开启"}
	}
	return append(tasks, taskActivity{
		Key: "realtime", Title: "实时监控", Category: "service",
		State: state, Detail: detail,
		Actions: []taskAction{action},
	})
}

func nightlyProbeSchedule(c probe.WarmupConfig) (string, int64) {
	if c.StartMin < 0 || c.EndMin < 0 || c.StartMin == c.EndMin {
		return "全天", 0
	}
	label := fmt.Sprintf("夜间 %02d:%02d-%02d:%02d",
		c.StartMin/60, c.StartMin%60, c.EndMin/60, c.EndMin%60)
	at := fmt.Sprintf("%02d:%02d", c.StartMin/60, c.StartMin%60)
	return label, nextDailyUnix(at, time.Now())
}

// taskActionHandler 执行单个后台任务动作；返回 false 表示已经写过错误响应。
type taskActionHandler func(w http.ResponseWriter, key, action string) bool

// webTaskAction 从概览页「后台任务」直接控制任务：
// 停止扫描/刮削、暂停/恢复探测、开关定时备份/封面和实时监控。
func (h *Handler) webTaskAction(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	var body struct {
		Key    string `json:"Key"`
		Action string `json:"Action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	key := strings.ToLower(strings.TrimSpace(body.Key))
	action := strings.ToLower(strings.TrimSpace(body.Action))
	handlers := map[string]taskActionHandler{
		"scan":       h.taskActionScan,
		"scrape":     h.taskActionScrape,
		"probe":      h.taskActionProbe,
		"artwork":    h.taskActionArtwork,
		"collection": h.taskActionCollection,
		"backdrop":   h.taskActionImageBackfill,
		"poster":     h.taskActionImageBackfill,
		"still":      h.taskActionImageBackfill,
		"retry":      h.taskActionRetry,
		"segment":    h.taskActionSegment,
		"backup":     h.taskActionBackup,
		"covers":     h.taskActionCovers,
		"realtime":   h.taskActionRealtime,
	}
	handler, ok := handlers[key]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown task")
		return
	}
	if !handler(w, key, action) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"Ok": true})
}

// failTask 写出错误响应并返回 false，配合 return failTask(...) 简化处理函数。
func failTask(w http.ResponseWriter, status int, msg string) bool {
	writeError(w, status, msg)
	return false
}

func (h *Handler) taskActionScan(w http.ResponseWriter, _, action string) bool {
	if h.scanner == nil {
		return failTask(w, http.StatusBadRequest, "扫描未初始化")
	}
	switch action {
	case "start":
		if h.scanner.Status().Running {
			return failTask(w, http.StatusConflict, "扫描正在进行")
		}
		go func() {
			count, err := h.scanner.ScanAll()
			h.invalidateFilterCache()
			if err != nil {
				if errors.Is(err, context.Canceled) {
					h.log.Info("library refresh stopped by user", "strm", count)
					return
				}
				h.log.Error("library refresh failed", "err", err)
				return
			}
			h.log.Info("library refresh done", "strm", count)
		}()
	case "stop":
		if !h.scanner.Cancel() {
			return failTask(w, http.StatusConflict, "没有正在运行的扫描")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionScrape(w http.ResponseWriter, _, action string) bool {
	if h.scraper == nil {
		return failTask(w, http.StatusBadRequest, "刮削未初始化")
	}
	switch action {
	case "start":
		if !h.scraper.Enabled() {
			return failTask(w, http.StatusBadRequest, "未配置 TMDB Key")
		}
		if h.scraper.Status().Running {
			return failTask(w, http.StatusConflict, "刮削正在进行")
		}
		go func() {
			if _, err := h.scraper.Run(); err != nil {
				h.log.Error("scrape failed", "err", err)
				return
			}
			if h.scraper.StartArtworkBackfillQueued() {
				h.log.Info("artwork backfill queued after scrape")
			} else {
				h.log.Warn("artwork backfill not started after scrape", "reason", "another image backfill is running")
			}
		}()
	case "stop":
		if !h.scraper.Cancel() {
			return failTask(w, http.StatusConflict, "没有正在运行的刮削")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionProbe(w http.ResponseWriter, _, action string) bool {
	if h.prober == nil || !h.prober.Enabled() {
		return failTask(w, http.StatusBadRequest, "探测未启用")
	}
	switch action {
	case "pause", "resume":
		paused := action == "pause"
		h.prober.SetPaused(paused)
		if err := h.db.SetSetting(context.Background(), "probe_paused", strconv.FormatBool(paused)); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	case "start", "probe-full-start":
		if err := h.prober.RequestFullProbe(); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	case "probe-full-now":
		if err := h.prober.RequestFullProbeNow(); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	case "probe-full-cancel":
		if err := h.prober.CancelFullProbe(); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionArtwork(w http.ResponseWriter, _, action string) bool {
	if h.scraper == nil {
		return failTask(w, http.StatusBadRequest, "刮削未初始化")
	}
	switch action {
	case "start":
		if !h.scraper.Enabled() {
			return failTask(w, http.StatusBadRequest, "未配置 TMDB Key")
		}
		if !h.scraper.StartArtworkBackfill() {
			return failTask(w, http.StatusConflict, "图片回填正在进行")
		}
	case "stop":
		if !h.scraper.StopArtworkBackfill() {
			return failTask(w, http.StatusConflict, "没有正在运行的缺图回填")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionCollection(w http.ResponseWriter, _, action string) bool {
	if h.scraper == nil {
		return failTask(w, http.StatusBadRequest, "刮削未初始化")
	}
	switch action {
	case "enable", "disable":
		// 定时开关不依赖 TMDB Key，允许随时启停。
		return h.toggleCollectionDaily(context.Background(), w, action == "enable")
	}
	if !h.scraper.Enabled() {
		return failTask(w, http.StatusBadRequest, "未配置 TMDB Key")
	}
	switch action {
	case "start":
		if !h.collectionsAutoEnabled() {
			return failTask(w, http.StatusConflict, "自动合集已关闭，请先在设置中开启")
		}
		if !h.scraper.StartCollectionBackfill() {
			return failTask(w, http.StatusConflict, "回填任务正在进行")
		}
	case "stop":
		if !h.scraper.StopCollectionBackfill() {
			return failTask(w, http.StatusConflict, "没有正在运行的合集回填")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

// toggleCollectionDaily 开启/关闭合集每日定时回填；关闭时记住原时间，
// 重新开启时恢复自定义档期（和备份、封面定时同一套逻辑）。
func (h *Handler) toggleCollectionDaily(ctx context.Context, w http.ResponseWriter, enable bool) bool {
	if !enable {
		cur := DefaultCollectionDailyAt
		if v, err := h.db.GetSetting(ctx, "collection_daily_at"); err == nil && strings.TrimSpace(v) != "" {
			cur = strings.TrimSpace(v)
		}
		if cur != "" && !strings.EqualFold(cur, "off") {
			_ = h.db.SetSetting(ctx, collectionAtPrevKey, cur)
		}
		if err := h.db.SetSetting(ctx, "collection_daily_at", "off"); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
		return true
	}
	at := DefaultCollectionDailyAt
	if v, err := h.db.GetSetting(ctx, collectionAtPrevKey); err == nil {
		if v = strings.TrimSpace(v); v != "" && !strings.EqualFold(v, "off") {
			at = v
		}
	}
	if err := h.db.SetSetting(ctx, "collection_daily_at", at); err != nil {
		return failTask(w, http.StatusInternalServerError, err.Error())
	}
	return true
}

func (h *Handler) taskActionImageBackfill(w http.ResponseWriter, key, action string) bool {
	if h.scraper == nil {
		return failTask(w, http.StatusBadRequest, "刮削未初始化")
	}
	if !h.scraper.Enabled() {
		return failTask(w, http.StatusBadRequest, "未配置 TMDB Key")
	}
	switch action {
	case "start":
		var ok bool
		switch key {
		case "backdrop":
			ok = h.scraper.StartBackdropBackfill()
		case "poster":
			ok = h.scraper.StartPosterBackfill()
		case "still":
			ok = h.scraper.StartStillBackfill()
		}
		if !ok {
			return failTask(w, http.StatusConflict, "图片回填正在进行")
		}
	case "stop":
		var ok bool
		switch key {
		case "backdrop":
			ok = h.scraper.StopBackdropBackfill()
		case "poster":
			ok = h.scraper.StopPosterBackfill()
		case "still":
			ok = h.scraper.StopStillBackfill()
		}
		if !ok {
			return failTask(w, http.StatusConflict, "没有正在运行的图片回填")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionRetry(w http.ResponseWriter, _, action string) bool {
	if h.scraper == nil {
		return failTask(w, http.StatusBadRequest, "刮削未初始化")
	}
	switch action {
	case "start":
		if !h.scraper.Enabled() {
			return failTask(w, http.StatusBadRequest, "未配置 TMDB Key")
		}
		if !h.scraper.StartFailedRetry() {
			return failTask(w, http.StatusConflict, "重试任务正在运行")
		}
		h.invalidateFailureSummary()
	case "stop":
		if !h.scraper.StopFailedRetry() {
			return failTask(w, http.StatusConflict, "没有正在运行的刮削重试")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionSegment(w http.ResponseWriter, _, action string) bool {
	switch action {
	case "enable", "disable":
		on := action == "enable"
		if err := h.db.SetSetting(context.Background(), "segment_extract", strconv.FormatBool(on)); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
		if h.prober != nil {
			h.prober.SetSegmentsEnabled(on)
		}
	case "start":
		if h.prober == nil || !h.prober.Enabled() {
			return failTask(w, http.StatusBadRequest, "探测未启用")
		}
		if !h.segmentExtractEnabled() {
			return failTask(w, http.StatusBadRequest, "片头片尾提取未开启")
		}
		if n := h.prober.QueueSegmentBackfill(200); n == 0 {
			return failTask(w, http.StatusConflict, "没有待分析的片源")
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionBackup(w http.ResponseWriter, _, action string) bool {
	switch action {
	case "run":
		go func() {
			if _, _, _, _, err := h.doBackup(); err != nil {
				h.log.Error("task backup failed", "err", err)
			}
		}()
	case "disable":
		cur := h.cfg.BackupDailyAt
		if v, err := h.db.GetSetting(context.Background(), "backup_daily_at"); err == nil && strings.TrimSpace(v) != "" {
			cur = strings.TrimSpace(v)
		}
		if cur != "" && !strings.EqualFold(cur, "off") {
			_ = h.db.SetSetting(context.Background(), backupAtPrevKey, cur)
		}
		if err := h.db.SetSetting(context.Background(), "backup_daily_at", "off"); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	case "enable":
		at := "01:30"
		if v, err := h.db.GetSetting(context.Background(), backupAtPrevKey); err == nil {
			if v = strings.TrimSpace(v); v != "" && !strings.EqualFold(v, "off") {
				at = v
			}
		}
		if err := h.db.SetSetting(context.Background(), "backup_daily_at", at); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionCovers(w http.ResponseWriter, _, action string) bool {
	switch action {
	case "run":
		go h.RunPreGenerateCovers("手动")
	case "disable":
		cur := DefaultCoverDailyAt
		if v, err := h.db.GetSetting(context.Background(), "cover_daily_at"); err == nil && strings.TrimSpace(v) != "" {
			cur = strings.TrimSpace(v)
		}
		if cur != "" && !strings.EqualFold(cur, "off") {
			_ = h.db.SetSetting(context.Background(), coverAtPrevKey, cur)
		}
		if err := h.db.SetSetting(context.Background(), "cover_daily_at", "off"); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	case "enable":
		at := DefaultCoverDailyAt
		if v, err := h.db.GetSetting(context.Background(), coverAtPrevKey); err == nil {
			if v = strings.TrimSpace(v); v != "" && !strings.EqualFold(v, "off") {
				at = v
			}
		}
		if err := h.db.SetSetting(context.Background(), "cover_daily_at", at); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

func (h *Handler) taskActionRealtime(w http.ResponseWriter, _, action string) bool {
	if h.realtime == nil {
		return failTask(w, http.StatusBadRequest, "实时监控未初始化")
	}
	switch action {
	case "disable", "enable":
		if err := h.realtime.SetEnabled(action == "enable"); err != nil {
			return failTask(w, http.StatusInternalServerError, err.Error())
		}
	default:
		return failTask(w, http.StatusBadRequest, "unsupported action")
	}
	return true
}

// taskState 把「在跑 / 上次报错 / 空闲」收敛成一个状态串。
func taskState(running bool, lastErr string) string {
	switch {
	case running:
		return "running"
	case lastErr != "":
		return "error"
	default:
		return "idle"
	}
}

// dailySchedule 把 "04:30" 变成「每天 04:30」，空值或 off 返回空。
func dailySchedule(at string) string {
	v, ok := normalizeDailyTime(at)
	if !ok || v == "" {
		return ""
	}
	return "每天 " + v
}

// nextDailyUnix 返回下一次到达 HH:MM 的 Unix 时间；非法或空返回 0。
func nextDailyUnix(at string, now time.Time) int64 {
	v, ok := normalizeDailyTime(at)
	if !ok || v == "" {
		return 0
	}
	parts := strings.SplitN(v, ":", 2)
	hh, _ := strconv.Atoi(parts[0])
	mm, _ := strconv.Atoi(parts[1])
	next := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	return next.Unix()
}
