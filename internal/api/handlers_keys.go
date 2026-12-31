package api

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"lime/internal/store"
)

// apiKeyDto 对应 Jellyfin 旧版 /Auth/Keys 的返回结构。
type apiKeyDto struct {
	AppName     string  `json:"AppName"`
	AccessToken string  `json:"AccessToken"`
	DateCreated string  `json:"DateCreated"`
	DateRevoked *string `json:"DateRevoked"`
	UserId      string  `json:"UserId"`
	UserName    string  `json:"UserName"`
	ExpiresAt   *string `json:"ExpiresAt"`
}

func (h *Handler) apiKeys(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		keys, err := h.db.ListAPITokens(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		out := make([]apiKeyDto, 0, len(keys))
		for _, k := range keys {
			d := apiKeyDto{
				AppName:     k.Name,
				AccessToken: k.Token,
				DateCreated: k.CreatedAt.UTC().Format(time.RFC3339Nano),
				UserId:      k.UserID,
				UserName:    k.UserName,
			}
			if k.ExpiresAt != nil {
				s := k.ExpiresAt.UTC().Format(time.RFC3339)
				d.ExpiresAt = &s
			}
			out = append(out, d)
		}
		writeJSON(w, http.StatusOK, out)

	case http.MethodPost:
		app := r.URL.Query().Get("App")
		if app == "" {
			app = "API Key"
		}
		// 允许管理员给指定用户发 Key：mdc_ng 这类工具用管理员 Key +
		// userId 查演员时需要按用户权限收窄，直接给该用户发 Key 更简单。
		owner := caller
		if uid := strings.TrimSpace(r.URL.Query().Get("UserId")); uid != "" && uid != caller.ID {
			u, err := h.db.GetUserByID(r.Context(), uid)
			if err != nil {
				writeError(w, http.StatusBadRequest, "user not found")
				return
			}
			owner = u
		}
		if _, err := h.db.CreateAPIToken(r.Context(), owner.ID, app, nil); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		h.log.Info("api key created", "app", app, "user", owner.Name)
		w.WriteHeader(http.StatusNoContent)

	case http.MethodDelete:
		key := r.PathValue("key")
		if key == "" {
			writeError(w, http.StatusBadRequest, "missing key")
			return
		}
		if err := h.db.DeleteAPIToken(r.Context(), key); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "api key not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		h.log.Info("api key deleted", "user", caller.Name)
		w.WriteHeader(http.StatusNoContent)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type webCreateAPIKeyRequest struct {
	AppName       string `json:"AppName"`
	UserID        string `json:"UserId"`
	ExpiresInDays int    `json:"ExpiresInDays"`
}

type webCreatedAPIKey struct {
	Token     string  `json:"Token"`
	AppName   string  `json:"AppName"`
	UserID    string  `json:"UserId"`
	UserName  string  `json:"UserName"`
	IsAdmin   bool    `json:"IsAdmin"`
	ExpiresAt *string `json:"ExpiresAt"`
}

// webAPICreate 是运维面板专用的创建入口：返回完整 Token 供前端立即复制。
// Jellyfin 的 POST /Auth/Keys 保持 204 不变。
func (h *Handler) webAPICreate(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	var req webCreateAPIKeyRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	app := strings.TrimSpace(req.AppName)
	if app == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if utf8.RuneCountInString(app) > 60 {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}
	if req.ExpiresInDays < 0 || req.ExpiresInDays > 3650 {
		writeError(w, http.StatusBadRequest, "expires days must be 0-3650")
		return
	}

	owner := caller
	if uid := strings.TrimSpace(req.UserID); uid != "" && uid != caller.ID {
		u, err := h.db.GetUserByID(r.Context(), uid)
		if err != nil {
			writeError(w, http.StatusBadRequest, "user not found")
			return
		}
		owner = u
	}
	if owner.IsDisabled {
		writeError(w, http.StatusBadRequest, "user disabled")
		return
	}

	var expiresAt *time.Time
	if req.ExpiresInDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &t
	}
	token, err := h.db.CreateAPIToken(r.Context(), owner.ID, app, expiresAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Info("api key created", "app", app, "user", owner.Name, "expires_days", req.ExpiresInDays)

	resp := webCreatedAPIKey{
		Token:    token,
		AppName:  app,
		UserID:   owner.ID,
		UserName: owner.Name,
		IsAdmin:  owner.IsAdmin,
	}
	if expiresAt != nil {
		s := expiresAt.UTC().Format(time.RFC3339)
		resp.ExpiresAt = &s
	}
	writeJSON(w, http.StatusOK, resp)
}

// logout 吊销当前请求携带的 token。
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if token := parseAuth(r).Token; token != "" {
		if err := h.db.DeleteToken(r.Context(), token); err != nil {
			h.log.Warn("delete token", "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
