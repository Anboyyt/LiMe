package api

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"lime/internal/logbuf"
	"lime/internal/version"
)

// webLogs 返回最近的内存日志，供运维面板查看。
func (h *Handler) webLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	v := r.URL.Query()
	limit := atoiDefault(v.Get("limit"), 300)
	if limit <= 0 {
		limit = 300
	}
	if limit > 5000 {
		limit = 5000
	}
	level, debugUntil := logbuf.LevelState()
	// 面板「自动跟随」把最后一条的 Time 原样带回来做增量拉取；格式不合法就当没传，不报 500。
	var after time.Time
	if raw := strings.TrimSpace(v.Get("after")); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			after = t
		}
	}
	entries := logbuf.Default().Query(logbuf.Filter{
		Limit:     limit,
		Level:     v.Get("level"),
		Component: v.Get("component"),
		Q:         v.Get("q"),
		After:     after,
	})
	out := map[string]any{
		"Entries":    entries,
		"ServerTime": time.Now().UTC().Format(time.RFC3339Nano),
		"Level":      level,
		"LogDir":     h.cfg.LogDir,
		"FileLog":    h.cfg.LogFileMB > 0,
	}
	if !debugUntil.IsZero() {
		out["DebugUntil"] = debugUntil.Unix()
	}
	writeJSON(w, http.StatusOK, out)
}

// webLogsDebug 临时打开 DEBUG 日志，方便用户复现问题后导出诊断包。
func (h *Handler) webLogsDebug(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	var body struct {
		Minutes int `json:"Minutes"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	minutes := body.Minutes
	if minutes <= 0 {
		minutes = 30
	}
	if minutes > 24*60 {
		minutes = 24 * 60
	}
	until := logbuf.EnableDebug(time.Duration(minutes) * time.Minute)
	h.log.Info("diagnostic logging enabled", "event", "log.debug_on",
		"minutes", minutes, "until", until.Format(time.RFC3339))
	writeJSON(w, http.StatusOK, map[string]any{
		"Level":      "DEBUG",
		"DebugUntil": until.Unix(),
	})
}

func (h *Handler) webLogsDebugOff(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	logbuf.DisableDebug()
	h.log.Info("diagnostic logging disabled", "event", "log.debug_off")
	writeJSON(w, http.StatusOK, map[string]any{"Level": logbuf.LevelName(logbuf.LevelVar().Level())})
}

// webLogsExport 导出诊断包。除了日志，还把版本、配置、任务状态和任务历史
// 一起打包，用户出问题只需要发一个 zip，不用来回问环境。
func (h *Handler) webLogsExport(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	level := r.URL.Query().Get("level")
	entries := logbuf.Default().Snapshot(5000, level)
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}

	now := time.Now().In(time.Local)
	filename := "lime-diagnostics-" + now.Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))

	zw := zip.NewWriter(w)
	defer func() { _ = zw.Close() }()

	scanStatus := map[string]any{}
	if h.scanner != nil {
		scanStatus["scan"] = h.scanner.Status()
	}
	if h.scraper != nil {
		scanStatus["scrape"] = h.scraper.Status()
	}
	libCount := 0
	if libs, err := h.db.ListLibraries(r.Context()); err == nil {
		libCount = len(libs)
	}
	levelName, debugUntil := logbuf.LevelState()
	summary := fmt.Sprintf(`LiMe 诊断包
导出时间: %s
版本: %s
服务器: %s
运行时长: %s
日志级别: %s
诊断模式截止: %s
数据目录: %s
数据库: %s
日志目录: %s
媒体库数量: %d
当前任务: %s
`,
		now.Format("2006-01-02 15:04:05 -0700"),
		version.Version, h.cfg.ServerName, time.Since(h.startedAt).Round(time.Second),
		levelName, formatDebugUntil(debugUntil), h.cfg.DataDir, h.cfg.DBPath,
		h.cfg.LogDir, libCount, mustJSON(scanStatus))
	writeZipFile(zw, "summary.txt", summary)
	writeZipFile(zw, "config.txt", h.safeConfigText())
	writeZipFile(zw, "logs.txt", formatLogEntries(entries, level))
	fileLog := logbuf.Tail(h.cfg.LogDir, 2<<20)
	if strings.TrimSpace(fileLog) == "" {
		fileLog = "（没有文件日志。可能未启用 LIME_LOG_FILE_MB，或日志目录不可写。）\n"
	}
	writeZipFile(zw, "logs-file.txt", fileLog)
	if runs, err := h.db.TaskRuns(r.Context(), 100); err == nil {
		raw, _ := json.MarshalIndent(runs, "", "  ")
		writeZipFile(zw, "tasks.json", string(raw))
	}
	raw, _ := json.MarshalIndent(scanStatus, "", "  ")
	writeZipFile(zw, "status.json", string(raw))
}

func writeZipFile(zw *zip.Writer, name, content string) {
	f, err := zw.Create(name)
	if err != nil {
		return
	}
	_, _ = f.Write([]byte(content))
}

func formatDebugUntil(t time.Time) string {
	if t.IsZero() {
		return "未开启"
	}
	return t.In(time.Local).Format("2006-01-02 15:04:05")
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func formatLogEntries(entries []logbuf.Entry, level string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "LiMe 内存日志（最近 %d 条，级别过滤: %s）\n", len(entries), orAll(level))
	b.WriteString(strings.Repeat("-", 72))
	b.WriteString("\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "%s [%s] %s", e.Time.In(time.Local).Format("2006-01-02 15:04:05.000"), e.Level, e.Message)
		if len(e.Attrs) > 0 {
			keys := make([]string, 0, len(e.Attrs))
			for k := range e.Attrs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, " %s=%s", k, e.Attrs[k])
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (h *Handler) safeConfigText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "版本: %s\n", h.cfg.Version)
	fmt.Fprintf(&b, "HTTP: %s\n", h.cfg.HTTPAddr)
	fmt.Fprintf(&b, "数据目录: %s\n", h.cfg.DataDir)
	fmt.Fprintf(&b, "数据库: %s\n", h.cfg.DBPath)
	fmt.Fprintf(&b, "日志级别: %s\n", h.cfg.LogLevel)
	fmt.Fprintf(&b, "日志目录: %s\n", h.cfg.LogDir)
	fmt.Fprintf(&b, "日志文件: %d MB × %d 份\n", h.cfg.LogFileMB, h.cfg.LogKeep)
	fmt.Fprintf(&b, "启动扫描: %v\n", h.cfg.ScanOnStart)
	fmt.Fprintf(&b, "每日扫描: %s\n", h.cfg.ScanDailyAt)
	fmt.Fprintf(&b, "每日刮削: %s\n", h.cfg.ScrapeDailyAt)
	fmt.Fprintf(&b, "实时监控: %v\n", h.cfg.RealtimeMonitor)
	fmt.Fprintf(&b, "片源探测: %v\n", h.cfg.ProbeEnabled)
	fmt.Fprintf(&b, "片头片尾: %v\n", h.cfg.SegmentExtract)
	fmt.Fprintf(&b, "解析 302: %v（auto=%v）\n", h.cfg.ResolveRedirect, h.cfg.ResolveRedirectAuto)
	fmt.Fprintf(&b, "直链播放: %v（auto=%v）\n", h.cfg.PlaybackDirectURL, h.cfg.PlaybackDirectURLAuto)
	fmt.Fprintf(&b, "HTTP 访问日志: %v\n", h.cfg.HTTPLog)
	fmt.Fprintf(&b, "备份时间: %s，保留 %d 份，目录: %s\n", h.cfg.BackupDailyAt, h.cfg.BackupKeep, h.cfg.BackupDir)
	fmt.Fprintf(&b, "TMDB 已配置: %v\n", len(h.cfg.TMDBAPIKeys) > 0)
	fmt.Fprintf(&b, "Telegram 通知: %v\n", h.cfg.TelegramNotify)
	return b.String()
}

func orAll(s string) string {
	if strings.TrimSpace(s) == "" {
		return "全部"
	}
	return strings.ToUpper(strings.TrimSpace(s))
}
