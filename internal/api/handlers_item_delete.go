package api

import (
	"errors"
	"net/http"

	"lime/internal/store"
)

// webItemDelete 处理运维面板的「从库中移除」。
// 只删 LiMe 数据库条目，不碰 STRM/网盘；下次扫描看到文件会重新入库。
func (h *Handler) webItemDelete(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("itemId")
	if id == "" {
		writeError(w, http.StatusBadRequest, "item id is required")
		return
	}
	it, err := h.db.GetItem(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
		h.log.Error("load item for delete", "item", id, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if h.scanner != nil && h.scanner.Status().Running {
		writeError(w, http.StatusConflict, "扫描进行中，稍后再删除")
		return
	}

	n, err := h.db.DeleteEntry(r.Context(), id)
	if err != nil {
		h.log.Error("delete item", "item", id, "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Info("item removed from library",
		"event", "item.manual_delete", "item", id, "name", it.Name,
		"type", it.Type, "deleted", n, "admin", admin.Name)
	w.WriteHeader(http.StatusNoContent)
}
