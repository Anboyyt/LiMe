package api

import (
	"net/http"
	"strconv"
)

// webFeatured 返回首页大图候选：最近入库、且已下载背景图的电影/剧集。
//
// 候选池只包含有 backdrop 的条目，前端在本会话内随机固定一条；换会话才会
// 重新挑，避免每次从详情页退回首页大图都在变。
func (h *Handler) webFeatured(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 50 {
			limit = n
		}
	}
	items, err := h.db.HeroCandidates(r.Context(), limit)
	if err != nil {
		h.log.Error("featured items", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := h.itemsToDto(r, user, items)
	writeJSON(w, http.StatusOK, map[string]any{
		"Items":            out,
		"TotalRecordCount": len(out),
	})
}
