package api

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"lime/internal/dto"
	"lime/internal/store"
)

func (h *Handler) getCurrentUser(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.userDto(user))
}

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	// 普通用户只能看到自己，避免泄露其他账户信息。
	if !user.IsAdmin {
		writeJSON(w, http.StatusOK, []*dto.UserDto{h.userDto(user)})
		return
	}

	users, err := h.db.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	out := make([]*dto.UserDto, 0, len(users))
	for _, u := range users {
		out = append(out, h.userDto(u))
	}
	writeJSON(w, http.StatusOK, out)
}

// publicUsers 登录界面用来列出可选账户。
func (h *Handler) publicUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.db.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	out := make([]*dto.UserDto, 0, len(users))
	for _, u := range users {
		if u.IsDisabled {
			continue
		}
		out = append(out, h.userDto(u))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getUser(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	id := r.PathValue("userId")
	if caller.ID != id && !caller.IsAdmin {
		writeError(w, http.StatusForbidden, "Forbidden")
		return
	}
	user, err := h.db.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, h.userDto(user))
}

type createUserRequest struct {
	Name     string `json:"Name"`
	Password string `json:"Password"`
	Pw       string `json:"Pw"`
}

// createUser 对应 POST /Users/New，只有管理员能建号。
func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	var req createUserRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	password := req.Password
	if password == "" {
		password = req.Pw
	}
	if msg := validatePassword(name, password); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	hash, err := store.HashPassword(password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	user, err := h.db.CreateUser(r.Context(), name, hash, false)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "user already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	h.log.Info("user created", "name", user.Name)
	writeJSON(w, http.StatusOK, h.userDto(user))
}

func (h *Handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	id := r.PathValue("userId")
	target, err := h.db.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if target.ID == caller.ID {
		writeError(w, http.StatusBadRequest, "cannot delete yourself")
		return
	}
	if target.IsAdmin {
		n, err := h.db.CountAdmins(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if n <= 1 {
			writeError(w, http.StatusBadRequest, "cannot delete the last admin")
			return
		}
	}
	if err := h.db.DeleteUser(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Info("user deleted", "name", target.Name)
	w.WriteHeader(http.StatusNoContent)
}

type updateUserRequest struct {
	Name string `json:"Name"`
}

// updateUser 对应 POST /Users/{userId}，目前只处理改名。
// 本人可以改自己的用户名，其他人必须管理员操作。
func (h *Handler) updateUser(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	id := r.PathValue("userId")
	target, err := h.db.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if caller.ID != target.ID && !caller.IsAdmin {
		writeError(w, http.StatusForbidden, "Forbidden")
		return
	}

	var req updateUserRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name != "" && name != target.Name {
		if err := h.db.UpdateUserName(r.Context(), target.ID, name); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				writeError(w, http.StatusConflict, "user already exists")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		h.log.Info("user renamed", "from", target.Name, "to", name)
	}

	updated, err := h.db.GetUserByID(r.Context(), target.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, h.userDto(updated))
}

type updatePasswordRequest struct {
	CurrentPw     string `json:"CurrentPw"`
	NewPw         string `json:"NewPw"`
	ResetPassword bool   `json:"ResetPassword"`
}

func (h *Handler) updatePassword(w http.ResponseWriter, r *http.Request) {
	caller, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	id := r.PathValue("userId")
	target, err := h.db.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if caller.ID != target.ID && !caller.IsAdmin {
		writeError(w, http.StatusForbidden, "Forbidden")
		return
	}

	var req updatePasswordRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}

	// 管理员重置其他账号时不需要旧密码
	adminReset := caller.IsAdmin && req.ResetPassword && caller.ID != target.ID
	if !adminReset {
		if !store.VerifyPassword(target.PasswordHash, req.CurrentPw) {
			writeError(w, http.StatusBadRequest, "current password is incorrect")
			return
		}
	}

	if msg := validatePassword(target.Name, req.NewPw); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	hash, err := store.HashPassword(req.NewPw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// 给无密码账号重置密码时，一并关闭无密码模式，避免出现
	// “哈希存在但 passwordless=1” 的不一致状态。
	var saveErr error
	if target.Passwordless {
		saveErr = h.db.SetPasswordless(r.Context(), target.ID, false, hash)
	} else {
		saveErr = h.db.UpdatePassword(r.Context(), target.ID, hash)
	}
	if saveErr != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// 其他设备上的登录失效，当前会话保留
	if err := h.db.DeleteTokensForUserExcept(r.Context(), target.ID, parseAuth(r).Token); err != nil {
		h.log.Warn("revoke tokens after password change", "user", target.Name, "err", err)
	}
	h.log.Info("password changed", "user", target.Name)
	w.WriteHeader(http.StatusNoContent)
}

type passwordlessRequest struct {
	Enabled  *bool  `json:"Enabled"`
	Password string `json:"Password"`
}

// setUserPasswordless 处理 POST /web/api/users/{id}/passwordless。
// 开启后账号不再需要密码，但只允许 IPv4 局域网登录；
// 关闭时必须同时设置新密码，否则账号无法再登录。
func (h *Handler) setUserPasswordless(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	target, err := h.db.GetUserByID(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if target.IsAdmin {
		writeError(w, http.StatusBadRequest, "管理员账号必须使用密码")
		return
	}

	var req passwordlessRequest
	if err := decodeOptionalJSON(r, &req); err != nil || req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}

	if *req.Enabled {
		if err := h.db.SetPasswordless(r.Context(), target.ID, true, ""); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if err := h.db.DeleteTokensForUser(r.Context(), target.ID); err != nil {
			h.log.Warn("revoke tokens after enabling passwordless", "user", target.Name, "err", err)
		}
		h.log.Info("passwordless enabled", "user", target.Name)
		writeJSON(w, http.StatusOK, map[string]any{"Passwordless": true})
		return
	}

	if msg := validatePassword(target.Name, req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	hash, err := store.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := h.db.SetPasswordless(r.Context(), target.ID, false, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := h.db.DeleteTokensForUser(r.Context(), target.ID); err != nil {
		h.log.Warn("revoke tokens after disabling passwordless", "user", target.Name, "err", err)
	}
	h.log.Info("passwordless disabled", "user", target.Name)
	writeJSON(w, http.StatusOK, map[string]any{"Passwordless": false})
}

// validatePassword 只做最基本的强度检查：密码不能为空，
// 至少 4 位且不能等于用户名。无密码账号走单独的 passwordless 开关。
func validatePassword(name, pw string) string {
	if pw == "" {
		return "密码不能为空"
	}
	if utf8.RuneCountInString(pw) < 4 {
		return "密码至少 4 位"
	}
	if strings.EqualFold(strings.TrimSpace(pw), name) {
		return "密码不能和用户名相同"
	}
	return ""
}

type updatePolicyRequest struct {
	IsAdministrator   *bool `json:"IsAdministrator"`
	IsDisabled        *bool `json:"IsDisabled"`
	MaxParentalRating *int  `json:"MaxParentalRating"`
	MaxActiveSessions *int  `json:"MaxActiveSessions"`
	// 面板用的字段名，与 Jellyfin Policy 保持一致。
	EnableContentDownloading *bool `json:"EnableContentDownloading"`
	EnableMediaPlayback      *bool `json:"EnableMediaPlayback"`
	// PlayWindow 为 nil 表示不改；传 {Start:"",End:""} 表示清除限制。
	PlayWindow *store.PlayWindow `json:"PlayWindow"`
}

// updateUserPolicy 处理管理员、禁用、分级、并发和播放/下载开关。
func (h *Handler) updateUserPolicy(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	id := r.PathValue("userId")
	target, err := h.db.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}

	var req updatePolicyRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}

	demote := req.IsAdministrator != nil && !*req.IsAdministrator && target.IsAdmin
	disable := req.IsDisabled != nil && *req.IsDisabled && target.IsAdmin
	if demote || disable {
		n, err := h.db.CountAdmins(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if n <= 1 {
			writeError(w, http.StatusBadRequest, "cannot remove the last admin")
			return
		}
	}

	if req.IsAdministrator != nil {
		if *req.IsAdministrator && target.Passwordless {
			writeError(w, http.StatusBadRequest, "无密码账号不能设为管理员")
			return
		}
		if err := h.db.SetUserAdmin(r.Context(), target.ID, *req.IsAdministrator); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if req.IsDisabled != nil {
		if err := h.db.SetUserDisabled(r.Context(), target.ID, *req.IsDisabled); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if req.MaxParentalRating != nil {
		v := *req.MaxParentalRating
		if v < 0 || v > 5 {
			writeError(w, http.StatusBadRequest, "MaxParentalRating must be 0-5")
			return
		}
		if err := h.db.SetUserMaxRating(r.Context(), target.ID, v); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if req.MaxActiveSessions != nil {
		v := *req.MaxActiveSessions
		if v < 0 || v > 100 {
			writeError(w, http.StatusBadRequest, "MaxActiveSessions must be 0-100")
			return
		}
		if err := h.db.SetUserMaxActiveSessions(r.Context(), target.ID, v); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if req.EnableContentDownloading != nil {
		if err := h.db.SetUserAllowDownload(r.Context(), target.ID, *req.EnableContentDownloading); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if req.EnableMediaPlayback != nil {
		if err := h.db.SetUserAllowPlayback(r.Context(), target.ID, *req.EnableMediaPlayback); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if req.PlayWindow != nil {
		if err := req.PlayWindow.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := h.db.SetUserPlayWindow(r.Context(), target.ID, req.PlayWindow.Marshal()); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}

	// 权限变更后清掉管理员缓存，避免中间件继续用旧身份放行。
	h.invalidateAdminCache()

	updated, err := h.db.GetUserByID(r.Context(), target.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, h.userDto(updated))
}
