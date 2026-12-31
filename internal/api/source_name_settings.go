package api

import (
	"encoding/json"
	"net/http"
)

type sourceNameFormatResponse struct {
	Format  sourceNameFormat            `json:"Format"`
	Default sourceNameFormat            `json:"Default"`
	Presets map[string]sourceNameFormat `json:"Presets"`
}

// webSourceNameFormat 读取/保存片源展示名格式。
// 只影响 MediaSource.Name，不影响播放地址。
func (h *Handler) webSourceNameFormat(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method == http.MethodPut {
		var req struct {
			Format *sourceNameFormat `json:"Format"`
		}
		if err := decodeOptionalJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}
		f := defaultSourceNameFormat()
		if req.Format != nil {
			f = normalizeSourceNameFormat(*req.Format)
		}
		raw, err := json.Marshal(f)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if err := h.db.SetSetting(r.Context(), sourceNameFormatKey, string(raw)); err != nil {
			h.log.Error("save source name format", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		h.sourceNameFormat.Store(&f)
	}

	f := h.nameFormat()
	writeJSON(w, http.StatusOK, sourceNameFormatResponse{
		Format:  f,
		Default: defaultSourceNameFormat(),
		Presets: sourceNamePresets(),
	})
}
