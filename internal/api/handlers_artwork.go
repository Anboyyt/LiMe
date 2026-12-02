package api

import (
	"net/http"

	"lime/internal/scrape"
)

// webArtworkBackfill 查看/启动缺图回填。
// 只处理有 TMDB ID、海报或背景图为空的电影/剧集；TMDB 确实没图的条目
// 会记 art_missing，待处理里不再反复出现。
func (h *Handler) webArtworkBackfill(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		if h.scraper == nil {
			writeJSON(w, http.StatusOK, scrape.BackfillStatus{})
			return
		}
		writeJSON(w, http.StatusOK, h.scraper.ArtworkStatus())
	case http.MethodPost:
		if h.scraper == nil || !h.scraper.Enabled() {
			writeError(w, http.StatusBadRequest, "未配置 TMDB Key，无法补齐缺图")
			return
		}
		if !h.scraper.StartArtworkBackfill() {
			writeError(w, http.StatusConflict, "已有图片回填任务在运行")
			return
		}
		h.invalidateFailureSummary()
		w.WriteHeader(http.StatusAccepted)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
