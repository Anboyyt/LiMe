package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lime/internal/library"
	"lime/internal/scrape"
	"lime/internal/store"
	"lime/internal/version"
)

// webStats 是运维面板首页的数据。只读，不涉及播放。
type webStats struct {
	ServerName string `json:"ServerName"`
	// Version 是伪装给 Jellyfin 客户端的协议版本，客户端会做兼容校验。
	Version string `json:"Version"`
	// ProductVersion 是 LiMe 自身的发布版本，仅用于展示。
	ProductVersion string         `json:"ProductVersion"`
	ServerID       string         `json:"ServerId"`
	StartedAt      int64          `json:"StartedAt"`
	UptimeSec      int64          `json:"UptimeSec"`
	Scan           library.Status `json:"Scan"`
	Scrape         scrape.Status  `json:"Scrape"`
	ScrapeEnabled  bool           `json:"ScrapeEnabled"`
	WatchDirs      int            `json:"WatchDirs"`
	DiskFreeBytes  uint64         `json:"DiskFreeBytes"`
	DiskTotalBytes uint64         `json:"DiskTotalBytes"`
	// Disks 分盘展示数据盘/媒体盘/备份盘。DiskFreeBytes 仍是数据盘，
	// 兼容旧前端；新前端优先用 Disks。
	Disks         []webDisk `json:"Disks"`
	DBLatencyMs   int64     `json:"DBLatencyMs"`
	Goroutines    int       `json:"Goroutines"`
	MemAllocBytes uint64    `json:"MemAllocBytes"`
	MemSysBytes   uint64    `json:"MemSysBytes"`
	// Alerts 是需要用户注意的问题，前端在顶栏点一个红点展示。
	Alerts []string     `json:"Alerts"`
	Stats  *store.Stats `json:"Stats"`
}

// webDisk 是概览磁盘卡片的一行。
type webDisk struct {
	Name       string `json:"Name"`
	Path       string `json:"Path"`
	FreeBytes  uint64 `json:"FreeBytes"`
	TotalBytes uint64 `json:"TotalBytes"`
}

// diskSummary 统计数据盘、备份盘和媒体盘所在文件系统。
//
// 之前概览只有一个 DiskFreeBytes，取的是 LIME_DATA_DIR（数据库/图片/缓存），
// 用户会误以为那是影视盘。这里按用途分开：
//   - 数据盘：LIME_DATA_DIR
//   - 备份盘：面板 backup_dir 设置优先，其次 LIME_BACKUP_DIR
//   - 媒体盘：第一个媒体库路径（statfs 返回它所在挂载点）
//
// 同一文件系统会得到相同数字（例如媒体和 data 都在 /vol1），这是如实反映；
// statfs 失败的条目直接跳过，不影响其它盘。
func (h *Handler) diskSummary() []webDisk {
	out := make([]webDisk, 0, 3)
	add := func(name, path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		free, total, err := diskUsage(path)
		if err != nil || total == 0 {
			return
		}
		out = append(out, webDisk{Name: name, Path: path, FreeBytes: free, TotalBytes: total})
	}

	add("数据盘", h.cfg.DataDir)

	backup := h.cfg.BackupDir
	if v, err := h.db.GetSetting(context.Background(), "backup_dir"); err == nil && strings.TrimSpace(v) != "" {
		backup = v
	}
	add("备份盘", backup)

	if libs, err := h.db.ListLibraries(context.Background()); err == nil {
		for _, l := range libs {
			paths := l.Paths
			if len(paths) == 0 && l.Path != "" {
				paths = []string{l.Path}
			}
			if len(paths) > 0 {
				add("媒体盘", paths[0])
				break
			}
		}
	}
	return out
}

// buildAlerts 汇总面板上的异常。只放「需要人处理」的，正常状态返回空数组。
func buildAlerts(scan library.Status, scrapeStatus scrape.Status, m healthMetrics) []string {
	alerts := make([]string, 0, 4)

	if m.DiskTotalBytes > 0 {
		freePct := float64(m.DiskFreeBytes) * 100 / float64(m.DiskTotalBytes)
		if freePct < 5 || m.DiskFreeBytes < 10<<30 {
			alerts = append(alerts, "磁盘剩余 "+humanBytes(m.DiskFreeBytes))
		}
	}
	if m.DBLatencyMs > 1000 {
		alerts = append(alerts, "数据库响应慢 "+strconv.FormatInt(m.DBLatencyMs, 10)+"ms")
	}
	if scan.LastError != "" {
		alerts = append(alerts, "上次扫描失败")
	}
	if scrapeStatus.LastError != "" {
		alerts = append(alerts, "上次刮削失败")
	}
	return alerts
}

func (h *Handler) realtimeDirs() int {
	if h.realtime == nil {
		return 0
	}
	return h.realtime.WatchDirs()
}

const statsCacheTTL = 60 * time.Second

// cachedStats 缓存全库统计。COUNT 子查询要扫几十万行，面板来回切换时
// 没必要每次都重算；库有增删改时调用 invalidateStats 立即失效。
// 缓存过期时先返回旧值并后台单飞刷新，避免管理员空闲后首次打开面板时
// 同步等 2-3 秒；只有进程启动后第一次请求会同步计算。
func (h *Handler) cachedStats() (*store.Stats, error) {
	ttl := statsCacheTTL
	var lastFinished int64
	if h.scanner != nil {
		st := h.scanner.Status()
		if st.Running {
			// 扫描过程中计数一直在变，缓存短一点，页面能跟上进度。
			ttl = 3 * time.Second
		}
		lastFinished = st.LastFinished
	}

	h.statsMu.Lock()
	cached := h.statsCache
	fresh := cached != nil && time.Since(h.statsCacheAt) < ttl &&
		h.statsCacheAt.Unix() >= lastFinished
	h.statsMu.Unlock()
	if fresh {
		return cached, nil
	}
	if cached != nil {
		h.triggerStatsRefresh()
		return cached, nil
	}

	h.statsMu.Lock()
	gen := h.statsGen
	h.statsMu.Unlock()
	s, err := h.db.Stats(context.Background())
	if err != nil {
		return nil, err
	}
	h.statsMu.Lock()
	if h.statsGen == gen {
		h.statsCache = s
		h.statsCacheAt = time.Now()
	}
	h.statsMu.Unlock()
	return s, nil
}

// triggerStatsRefresh 后台刷新全库统计，已有刷新在跑时不重复启动。
func (h *Handler) triggerStatsRefresh() {
	h.statsMu.Lock()
	if h.statsRefreshing {
		h.statsMu.Unlock()
		return
	}
	h.statsRefreshing = true
	gen := h.statsGen
	h.statsMu.Unlock()
	go func() {
		s, err := h.db.Stats(context.Background())
		h.statsMu.Lock()
		h.statsRefreshing = false
		if err == nil && h.statsGen == gen {
			h.statsCache = s
			h.statsCacheAt = time.Now()
		}
		h.statsMu.Unlock()
	}()
}

// refreshStats 后台重算全库统计。面板概览的缓存 60 秒过期，配合定时
// 刷新可以保证用户点开时永远命中，不会撞上冷启动的第一次全表统计。
func (h *Handler) refreshStats() {
	h.statsMu.Lock()
	gen := h.statsGen
	h.statsMu.Unlock()
	s, err := h.db.Stats(context.Background())
	if err != nil {
		return
	}
	h.statsMu.Lock()
	h.statsRefreshing = false
	if h.statsGen == gen {
		h.statsCache = s
		h.statsCacheAt = time.Now()
	}
	h.statsMu.Unlock()
}

func (h *Handler) invalidateStats() {
	h.statsMu.Lock()
	h.statsGen++
	h.statsCache = nil
	h.statsCacheAt = time.Time{}
	h.statsMu.Unlock()
}

func (h *Handler) webStatsHandler(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	stats, err := h.cachedStats()
	if err != nil {
		h.log.Error("load stats", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	var scrapeStatus scrape.Status
	if h.scraper != nil {
		scrapeStatus = h.scraper.Status()
	}

	health := h.healthMetrics()
	alloc, sys := cachedMem()
	writeJSON(w, http.StatusOK, webStats{
		ServerName:     h.cfg.ServerName,
		Version:        h.cfg.Version,
		ProductVersion: version.Version,
		ServerID:       h.serverID,
		StartedAt:      h.startedAt.Unix(),
		UptimeSec:      int64(time.Since(h.startedAt).Seconds()),
		Scan:           h.scanner.Status(),
		Scrape:         scrapeStatus,
		ScrapeEnabled:  h.scraper != nil && h.scraper.Enabled(),
		WatchDirs:      h.realtimeDirs(),
		DiskFreeBytes:  health.DiskFreeBytes,
		DiskTotalBytes: health.DiskTotalBytes,
		Disks:          h.diskSummary(),
		DBLatencyMs:    health.DBLatencyMs,
		Goroutines:     health.Goroutines,
		MemAllocBytes:  alloc,
		MemSysBytes:    sys,
		Alerts:         buildAlerts(h.scanner.Status(), scrapeStatus, health),
		Stats:          stats,
	})
}

// webScan 返回扫描状态；POST 另外触发一次异步全量扫描。
func (h *Handler) webScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	if r.Method == http.MethodPost {
		if h.scanner.Status().Running {
			writeJSON(w, http.StatusConflict, map[string]any{
				"Started": false,
				"Reason":  "scan already running",
				"Scan":    h.scanner.Status(),
			})
			return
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
		// 让 UI 立刻看到 running=true，避免连点两次都显示「已开始」。
		writeJSON(w, http.StatusAccepted, map[string]any{"Started": true})
		return
	}

	writeJSON(w, http.StatusOK, h.scanner.Status())
}
