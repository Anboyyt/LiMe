package api

import (
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
	"time"

	"lime/internal/store"
)

const failureCacheTTL = 60 * time.Second

// cachedFailureSummary 缓存失败计数和「没 ID / 缺图」存量统计。
// 两个查询都要扫全库，系统页和待处理页来回切时没必要重复算。
// 过期时先返回旧值并后台刷新，避免空闲后首次打开「待处理」同步卡 2-3 秒。
func (h *Handler) cachedFailureSummary() (map[string]int, store.ScrapeHealth, error) {
	h.failureMu.Lock()
	if h.failureCache != nil && time.Since(h.failureAt) < failureCacheTTL {
		counts, health := h.failureCache, h.failureHealth
		h.failureMu.Unlock()
		return counts, health, nil
	}
	counts, health := h.failureCache, h.failureHealth
	stale := h.failureCache != nil
	gen := h.failureGen
	h.failureMu.Unlock()
	if stale {
		h.triggerAttentionRefresh()
		return counts, health, nil
	}

	counts, err := h.db.ScrapeFailureCounts(context.Background())
	if err != nil {
		return nil, store.ScrapeHealth{}, err
	}
	health, err = h.db.ScrapeHealth(context.Background())
	if err != nil {
		return nil, store.ScrapeHealth{}, err
	}
	h.failureMu.Lock()
	if h.failureGen == gen {
		h.failureCache = counts
		h.failureHealth = health
		h.failureAt = time.Now()
	}
	h.failureMu.Unlock()
	return counts, health, nil
}

func (h *Handler) invalidateFailureSummary() {
	h.failureMu.Lock()
	h.failureGen++
	h.failureCache = nil
	h.failureAt = time.Time{}
	h.dupAt = time.Time{}
	h.failureMu.Unlock()
}

// cachedDuplicateCount 重复条目组数，和失败计数共用 60 秒缓存。
func (h *Handler) cachedDuplicateCount() (int, error) {
	h.failureMu.Lock()
	if !h.dupAt.IsZero() && time.Since(h.dupAt) < failureCacheTTL {
		n := h.dupCount
		h.failureMu.Unlock()
		return n, nil
	}
	n, stale := h.dupCount, !h.dupAt.IsZero()
	gen := h.failureGen
	h.failureMu.Unlock()
	if stale {
		h.triggerAttentionRefresh()
		return n, nil
	}

	n, err := h.db.DuplicateTmdbCount(context.Background())
	if err != nil {
		return 0, err
	}
	h.failureMu.Lock()
	if h.failureGen == gen {
		h.dupCount, h.dupAt = n, time.Now()
	}
	h.failureMu.Unlock()
	return n, nil
}

// triggerAttentionRefresh 后台单飞重算失败汇总/重复计数并刷新两份缓存。
func (h *Handler) triggerAttentionRefresh() {
	h.failureMu.Lock()
	if h.failureRefreshing {
		h.failureMu.Unlock()
		return
	}
	h.failureRefreshing = true
	gen := h.failureGen
	h.failureMu.Unlock()
	go func() {
		counts, err1 := h.db.ScrapeFailureCounts(context.Background())
		health, err2 := h.db.ScrapeHealth(context.Background())
		dup, err3 := h.db.DuplicateTmdbCount(context.Background())
		now := time.Now()
		h.failureMu.Lock()
		h.failureRefreshing = false
		if err1 == nil && err2 == nil && err3 == nil && h.failureGen == gen {
			h.failureCache, h.failureHealth, h.failureAt = counts, health, now
			h.dupCount, h.dupAt = dup, now
		}
		h.failureMu.Unlock()
	}()
}

// refreshAttentionCache 定时重算面板计数，保证用户打开「待处理」时永远
// 命中缓存，不会撞上冷启动的那一次全表聚合。
func (h *Handler) refreshAttentionCache() {
	h.failureMu.Lock()
	gen := h.failureGen
	h.failureMu.Unlock()
	counts, err1 := h.db.ScrapeFailureCounts(context.Background())
	health, err2 := h.db.ScrapeHealth(context.Background())
	dup, err3 := h.db.DuplicateTmdbCount(context.Background())
	now := time.Now()
	h.failureMu.Lock()
	h.failureRefreshing = false
	if err1 == nil && err2 == nil && err3 == nil && h.failureGen == gen {
		h.failureCache, h.failureHealth, h.failureAt = counts, health, now
		h.dupCount, h.dupAt = dup, now
	}
	h.failureMu.Unlock()
}

// webScrapeFailures 输出刮削失败报告：JSON 给面板展示，CSV 给人工排查。
func (h *Handler) webScrapeFailures(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	counts, health, err := h.cachedFailureSummary()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if r.URL.Query().Get("format") == "csv" {
		items, err := h.db.ScrapeFailures(r.Context(), 20000)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="scrape-failures.csv"`)
		// Excel 打开 UTF-8 CSV 需要 BOM
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"类型", "名称", "TMDB ID", "条目 ID", "片源路径", "问题", "详情", "更新时间"})
		for _, f := range items {
			_ = cw.Write([]string{
				failureTypeLabel(f.Type), failureDisplayName(f), f.TmdbID, f.ItemID, f.Path,
				failureKindLabel(f.Kind), f.Detail,
				time.Unix(f.UpdatedAt, 0).Format("2006-01-02 15:04:05"),
			})
		}
		cw.Flush()
		return
	}

	limit := 500
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	items, err := h.db.ScrapeFailures(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if items == nil {
		items = []store.ScrapeFailure{} // 数组不能是 null
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Counts": counts,
		"Health": health,
		"Items":  items,
	})
}

// failureDisplayName 给季/单集补上剧名，避免「第 3 季」这种看不出是哪部剧。
func failureDisplayName(f store.ScrapeFailure) string {
	if (f.Type == store.TypeSeason || f.Type == store.TypeEpisode) && f.SeriesName != "" {
		return f.SeriesName + " · " + f.Name
	}
	return f.Name
}

func failureTypeLabel(t string) string {
	switch t {
	case "Movie":
		return "电影"
	case "Series":
		return "剧集"
	case "Season":
		return "季"
	case "Episode":
		return "单集"
	}
	return t
}

func failureKindLabel(k string) string {
	switch k {
	case "not_found":
		return "TMDB ID 失效"
	case "api_error":
		return "TMDB 接口错误"
	case "poster":
		return "海报下载失败"
	case "backdrop":
		return "背景图下载失败"
	case "logo":
		return "标题图下载失败"
	}
	return k
}
