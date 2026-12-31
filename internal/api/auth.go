package api

import (
	"net/http"
	"strings"

	"lime/internal/store"
)

type authInfo struct {
	Client   string
	Device   string
	DeviceID string
	Version  string
	Token    string
}

func parseAuth(r *http.Request) authInfo {
	var a authInfo

	raw := r.Header.Get("X-Emby-Authorization")
	if raw == "" {
		raw = r.Header.Get("Authorization")
	}
	if raw != "" {
		a = parseAuthValue(raw)
	}

	if a.Token == "" {
		a.Token = r.Header.Get("X-Emby-Token")
	}
	if a.Token == "" {
		a.Token = r.Header.Get("X-MediaBrowser-Token")
	}
	if a.Token == "" {
		a.Token = r.URL.Query().Get("api_key")
	}
	if a.Token == "" {
		a.Token = r.URL.Query().Get("ApiKey")
	}
	// 部分客户端（如 SenPlayer 直连 LiMe）只在单独的头里带设备 ID，
	// PanSave 的 115 复制同播要靠它区分设备，这里一并取出来。
	if a.DeviceID == "" {
		a.DeviceID = r.Header.Get("X-Emby-Device-Id")
	}
	if a.DeviceID == "" {
		a.DeviceID = r.Header.Get("X-MediaBrowser-Device-Id")
	}
	return a
}

// parseAuthValue 解析形如：
//
//	MediaBrowser Client="x", Device="y", DeviceId="z", Version="1", Token="t"
//
// 以及 Emby 前缀的变体。逗号可能出现在引号内，顺序也不固定。
func parseAuthValue(v string) authInfo {
	var a authInfo

	if i := strings.Index(v, " "); i > 0 && !strings.Contains(v[:i], "=") {
		v = v[i+1:]
	}

	var parts []string
	var cur strings.Builder
	inQuote := false
	for _, r := range v {
		switch {
		case r == '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case r == ',' && !inQuote:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}

	for _, p := range parts {
		kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.Trim(strings.TrimSpace(kv[1]), `"`)

		switch key {
		case "client":
			a.Client = val
		case "device":
			a.Device = val
		case "deviceid":
			a.DeviceID = val
		case "version":
			a.Version = val
		case "token":
			a.Token = val
		}
	}
	return a
}

// requireAdmin 在 requireUser 基础上要求管理员权限。
func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	u, ok := h.requireUser(w, r)
	if !ok {
		return nil, false
	}
	if !u.IsAdmin {
		writeError(w, http.StatusForbidden, "Forbidden")
		return nil, false
	}
	h.markAdminActive()
	return u, true
}

// requireUser 校验 token 并返回用户；失败时已写好 401 响应。
func (h *Handler) requireUser(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	a := parseAuth(r)
	if a.Token == "" {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return nil, false
	}

	u, err := h.db.UserByToken(r.Context(), a.Token)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return nil, false
	}
	// 无密码账号的 token 也只允许在 IPv4 局域网内使用，
	// 防止局域网登录后把 token 带到公网。
	if u.Passwordless && !passwordlessSourceAllowed(r) {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return nil, false
	}
	// 播放、进度上报、浏览都走这里：记一次最近活动，
	// 面板的「最后活动」才不会停在换 token 的那一天。
	// 面板自身的 /web/api 请求不算，否则管理员开着面板就把自己刷成「刚刚」。
	if !strings.HasPrefix(r.URL.Path, "/web/api/") {
		h.markActivity(r.Context(), u.ID, a.DeviceID, a.Token)
	}
	return u, true
}

// actingUser 解析请求实际以哪个用户身份执行。
//
// Emby/Jellyfin 的第三方工具（mdc_ng、mdcx 等）用一个管理员 API Key，
// 再通过 ?userId= 指定要看的用户；LiMe 之前只认 token 所属用户，导致
// userId 被忽略、演员/条目权限缩放不了。这里统一：userId 优先，
// 管理员可以指定任意用户，普通用户只能指定自己。
func (h *Handler) actingUser(w http.ResponseWriter, r *http.Request, caller *store.User) (*store.User, bool) {
	id := strings.TrimSpace(r.URL.Query().Get("userId"))
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("UserId"))
	}
	if id == "" {
		id = strings.TrimSpace(r.PathValue("userId"))
	}
	if id == "" || id == caller.ID {
		return caller, true
	}
	if !caller.IsAdmin {
		writeError(w, http.StatusForbidden, "Forbidden")
		return nil, false
	}
	u, err := h.db.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return nil, false
	}
	if u.IsDisabled {
		writeError(w, http.StatusForbidden, "user disabled")
		return nil, false
	}
	return u, true
}
