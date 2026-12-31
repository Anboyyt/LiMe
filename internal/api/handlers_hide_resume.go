package api

import (
	"net/http"
	"strings"
)

// setHideFromResume 实现 Emby / Jellyfin 的
// POST|DELETE /Users/{userId}/Items/{itemId}/HideFromResume。
//
// SenPlayer、VidHub、Hills、Filmly、Yamby 的「移除观看记录」都走这里。
// POST 默认隐藏，?Hide=false 或 DELETE 取消隐藏；只影响「继续观看」
// 列表，不清播放进度，也不动已看/收藏。
func (h *Handler) setHideFromResume(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if uid := r.PathValue("userId"); uid != "" && uid != user.ID && !user.IsAdmin {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	it, err := h.db.GetItem(r.Context(), r.PathValue("itemId"))
	if err != nil {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}
	if !h.canAccessLibrary(r.Context(), user, it.LibraryID) || !ratingAllowed(user, it) {
		writeError(w, http.StatusNotFound, "item not found")
		return
	}

	hide := r.Method != http.MethodDelete
	raw := r.URL.Query().Get("Hide")
	if raw == "" {
		raw = r.URL.Query().Get("hide")
	}
	if strings.TrimSpace(raw) != "" {
		hide = queryBoolDefault(raw, true)
	}
	// 少数客户端把 Hide 放在 JSON body 里。
	var body struct {
		Hide *bool `json:"Hide"`
	}
	if err := decodeOptionalJSON(r, &body); err == nil && body.Hide != nil {
		hide = *body.Hide
	}

	if err := h.db.SetHideFromResume(r.Context(), user.ID, it.ID, hide); err != nil {
		h.log.Error("hide from resume", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
