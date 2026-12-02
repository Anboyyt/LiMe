package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	runs, err := h.db.TaskRuns(limit)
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
	State        string `json:"State"`    // running / idle / partial / error / off
	Processed    int    `json:"Processed"`
	Total        int    `json:"Total"`
	Detail       string `json:"Detail"`
	StartedAt    int64  `json:"StartedAt"`
	LastFinished int64  `json:"LastFinished"`
	Schedule     string `json:"Schedule"`
	NextRunAt    int64  `json:"NextRunAt"`
}

// webTasksActive 汇总当前后台在跑什么、定时任务下次什么时候跑。
// 只读，供概览页定时轮询。
func (h *Handler) webTasksActive(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	now := time.Now()
	tasks := make([]taskActivity, 0, 12)

	// 最近执行记录，按 kind 取最新一条做「上次结果」。
	lastByKind := map[string]store.TaskRun{}
	if runs, err := h.db.TaskRuns(60); err == nil {
		for _, run := range runs {
			if _, ok := lastByKind[run.Kind]; !ok {
				lastByKind[run.Kind] = run
			}
		}
	}
	lastFinished := func(kind string) int64 {
		if t, ok := lastByKind[kind]; ok {
			return t.FinishedAt
		}
		return 0
	}

	// ---- 媒体库扫描 ----
	if h.scanner != nil {
		st := h.scanner.Status()
		detail := ""
		switch {
		case st.Running && st.Library != "":
			detail = "《" + st.Library + "》扫描中"
		case st.Running:
			detail = "扫描中"
		case st.LastError != "":
			detail = "上次失败：" + st.LastError
		case st.LastCount > 0:
			detail = fmt.Sprintf("上次处理 %d 条", st.LastCount)
		}
		at := h.cfg.ScanDailyAt
		if v, err := h.db.GetSetting("scan_daily_at"); err == nil && v != "" {
			at = v
		}
		tasks = append(tasks, taskActivity{
			Key: "scan", Title: "媒体库扫描", Category: "task",
			State:     taskState(st.Running, st.LastError),
			Processed: st.Current, Total: st.Total,
			Detail:       detail,
			StartedAt:    st.LastStarted,
			LastFinished: st.LastFinished,
			Schedule:     dailySchedule(at),
			NextRunAt:    nextDailyUnix(at, now),
		})
	}

	// ---- TMDB 刮削 ----
	if h.scraper != nil {
		st := h.scraper.Status()
		if !h.scraper.Enabled() {
			tasks = append(tasks, taskActivity{
				Key: "scrape", Title: "TMDB 刮削", Category: "task",
				State: "off", Detail: "未配置 TMDB API Key",
			})
		} else {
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
			at := ""
			if v, err := h.db.GetSetting("scrape_daily_at"); err == nil {
				at = v
			}
			tasks = append(tasks, taskActivity{
				Key: "scrape", Title: "TMDB 刮削", Category: "task",
				State: state, Processed: st.Processed, Total: st.Total,
				Detail:       detail,
				LastFinished: st.LastFinished,
				Schedule:     dailySchedule(at),
				NextRunAt:    nextDailyUnix(at, now),
			})
		}
	}

	// ---- 片源探测 ----
	if h.prober != nil && h.prober.Enabled() {
		qs := h.prober.QueueStats()
		backlog, _, _ := h.probeCountsSnapshot()
		parts := make([]string, 0, 3)
		if qs.Inflight > 0 {
			parts = append(parts, fmt.Sprintf("处理中 %d", qs.Inflight))
		}
		if qs.Pending > 0 {
			parts = append(parts, fmt.Sprintf("队列 %d", qs.Pending))
		}
		if backlog > 0 {
			parts = append(parts, fmt.Sprintf("待探测 %d", backlog))
		}
		state := "idle"
		if qs.Inflight > 0 || qs.Pending > 0 {
			state = "running"
		}
		detail := strings.Join(parts, " · ")
		if detail == "" {
			detail = "没有待探测的片源"
		}
		tasks = append(tasks, taskActivity{
			Key: "probe", Title: "片源探测", Category: "task",
			State: state, Detail: detail,
		})
	}

	// ---- 片头片尾分析（片段目标队列）----
	// 功能没开且没在跑时连表都不查，避免概览轮询白扫。
	if h.segmentExtractEnabled() || (h.prober != nil && h.prober.FingerprintRunning()) {
		if counts, err := h.db.SegmentTargetCounts(); err == nil {
			queued := counts["queued"]
			running := counts["running"]
			done := counts["done"]
			failed := counts["failed"]
			total := queued + running + done + failed
			if total > 0 || (h.prober != nil && h.prober.FingerprintRunning()) {
				processed := done + failed
				state := "idle"
				switch {
				case running > 0 || queued > 0 || (h.prober != nil && h.prober.FingerprintRunning()):
					state = "running"
				case failed > 0:
					state = "error"
				}
				detail := fmt.Sprintf("完成 %d / 共 %d", processed, total)
				if failed > 0 {
					detail += fmt.Sprintf("（失败 %d）", failed)
				}
				tasks = append(tasks, taskActivity{
					Key: "segment", Title: "片头片尾分析", Category: "task",
					State: state, Processed: processed, Total: total, Detail: detail,
				})
			}
		}
	}

	// ---- 图片回填（背景图 / 海报 / 剧照）----
	if h.scraper != nil {
		backfills := []struct {
			key, title string
			st         scrape.BackfillStatus
		}{
			{"backdrop", "背景图回填", h.scraper.BackdropStatus()},
			{"poster", "海报回填", h.scraper.PosterStatus()},
			{"still", "剧照回填", h.scraper.StillStatus()},
		}
		for _, bf := range backfills {
			st := bf.st
			if !st.Running && st.LastFinished == 0 && st.Total == 0 {
				continue // 从未跑过且没在跑，不占版面
			}
			state := "idle"
			detail := ""
			switch {
			case st.Running:
				state, detail = "running", fmt.Sprintf("下载中 %d / %d", st.Processed, st.Total)
			case st.LastError != "":
				state, detail = "error", "上次失败："+st.LastError
			default:
				detail = fmt.Sprintf("上次完成 %d 张", st.Processed)
			}
			tasks = append(tasks, taskActivity{
				Key: bf.key, Title: bf.title, Category: "task",
				State: state, Processed: st.Processed, Total: st.Total,
				Detail: detail, LastFinished: st.LastFinished,
			})
		}
	}

	// ---- 备份 ----
	backupAt := h.cfg.BackupDailyAt
	if v, err := h.db.GetSetting("backup_daily_at"); err == nil && v != "" {
		backupAt = v
	}
	{
		bState := "idle"
		bDetail := ""
		if strings.EqualFold(strings.TrimSpace(backupAt), "off") {
			bState, bDetail, backupAt = "off", "已关闭定时备份", ""
		} else if t, ok := lastByKind["backup"]; ok {
			bDetail = t.Detail
			if t.Status == "error" {
				bState = "error"
			}
		}
		tasks = append(tasks, taskActivity{
			Key: "backup", Title: "数据库备份", Category: "task",
			State: bState, Detail: bDetail,
			LastFinished: lastFinished("backup"),
			Schedule:     dailySchedule(backupAt),
			NextRunAt:    nextDailyUnix(backupAt, now),
		})
	}

	// ---- 库封面预生成（每日定时）----
	{
		coverAt := "04:10"
		if v, err := h.db.GetSetting("cover_daily_at"); err == nil && strings.TrimSpace(v) != "" {
			coverAt = v
		}
		tasks = append(tasks, taskActivity{
			Key: "covers", Title: "库封面预生成", Category: "task",
			State:     "idle",
			Schedule:  dailySchedule(coverAt),
			NextRunAt: nextDailyUnix(coverAt, now),
		})
	}

	// ---- 实时监控（常驻服务）----
	if h.realtime != nil {
		enabled := h.realtime.Enabled()
		state, detail := "idle", fmt.Sprintf("监控 %d 个目录", h.realtime.WatchDirs())
		if !enabled {
			state = "off"
			detail = "已关闭"
		}
		tasks = append(tasks, taskActivity{
			Key: "realtime", Title: "实时监控", Category: "service",
			State: state, Detail: detail,
		})
	}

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
