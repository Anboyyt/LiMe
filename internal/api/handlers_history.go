package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"lime/internal/store"
)

// webPlaybackHistory 是运维面板「播放记录」用的响应结构。
type webPlaybackHistory struct {
	Id            int64  `json:"Id"`
	UserName      string `json:"UserName"`
	DeviceName    string `json:"DeviceName"`
	ItemName      string `json:"ItemName"`
	ItemType      string `json:"ItemType"`
	Event         string `json:"Event"`
	PositionTicks int64  `json:"PositionTicks"`
	CreatedAt     int64  `json:"CreatedAt"`
}

func (h *Handler) webPlaybackHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := h.db.PlaybackHistory(r.Context(), limit)
	if err != nil {
		h.log.Error("load playback history", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	out := make([]webPlaybackHistory, 0, len(rows))
	for _, row := range rows {
		out = append(out, webPlaybackHistory{
			Id:            row.ID,
			UserName:      row.UserName,
			DeviceName:    row.DeviceName,
			ItemName:      row.ItemName,
			ItemType:      row.ItemType,
			Event:         row.Event,
			PositionTicks: row.PositionTicks,
			CreatedAt:     row.CreatedAt.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// webPlaybackHistoryDelete 删除播放记录：单条走 /{id}，
// 清空全部走 ?all=1&confirm=1。只删流水，不动观看进度。
func (h *Handler) webPlaybackHistoryDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	if raw := r.PathValue("id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid id")
			return
		}
		if err := h.db.DeletePlaybackHistory(r.Context(), id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "record not found")
				return
			}
			h.log.Error("delete playback history", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	q := r.URL.Query()
	all := q.Get("all") == "1" || strings.EqualFold(q.Get("all"), "true")
	if !all {
		writeError(w, http.StatusBadRequest, "missing filter")
		return
	}
	confirm := q.Get("confirm") == "1" || strings.EqualFold(q.Get("confirm"), "true")
	if !confirm {
		writeError(w, http.StatusBadRequest, "confirm required")
		return
	}
	n, err := h.db.ClearPlaybackHistory(r.Context())
	if err != nil {
		h.log.Error("clear playback history", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"Deleted": n})
}
