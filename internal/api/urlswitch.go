package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
)

// streamRenderCache 在单次请求内缓存渲染播放地址时要反复确定的结果。
// 一张千集剧的列表要为每个片源生成 Path/DirectStreamUrl，以前每次都
// 重新解析 token、查 access_tokens 的设备 ID、加锁记录 Host；一页下来
// 是上千次重复查询/加锁。
type streamRenderCache struct {
	deviceOnce sync.Once
	deviceID   string
	strmOnce   sync.Once
	strm       bool
	baseOnce   sync.Once
	base       string
}

type streamRenderCacheKey struct{}

func withStreamRenderCache(r *http.Request) *http.Request {
	if r.Context().Value(streamRenderCacheKey{}) != nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), streamRenderCacheKey{}, &streamRenderCache{}))
}

func streamRenderCacheFrom(r *http.Request) *streamRenderCache {
	c, _ := r.Context().Value(streamRenderCacheKey{}).(*streamRenderCache)
	return c
}

// externalBase 返回客户端访问本服务所用的 scheme://host。
// 反代（Cloudflare Tunnel / nginx）情况下优先采用转发头。
func externalBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := firstForwarded(r.Header.Get("X-Forwarded-Proto")); p != "" {
		scheme = p
	}

	host := r.Host
	if h := firstForwarded(r.Header.Get("X-Forwarded-Host")); h != "" {
		host = h
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return scheme + "://" + host
}

func firstForwarded(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// absoluteStreamURL 生成客户端可直接请求的播放地址。
// 客户端拿到后请求 LiMe，LiMe 再 302 到网盘。
func (h *Handler) absoluteStreamURL(r *http.Request, itemID, sourceID string) string {
	return externalBase(r) + h.streamPath(itemID, sourceID)
}

// streamBase 决定 PlaybackInfo 里 Path 用哪个前缀。
//
// 走 PanSave 反代时请求的 Host 是内网地址，必须给内网上游地址，否则反代
// 探测 302 会回环；客户端直接从公网域名（Cloudflare 隧道 / 端口映射）访问时
// 给外部地址，否则它拿到的 http://192.168.x.x 根本连不上。
func (h *Handler) streamBase(r *http.Request) string {
	if c := streamRenderCacheFrom(r); c != nil {
		c.baseOnce.Do(func() { c.base = h.streamBaseUncached(r) })
		return c.base
	}
	return h.streamBaseUncached(r)
}

func (h *Handler) streamBaseUncached(r *http.Request) string {
	// 反代（PanSave/Cloudflare）转发时会把 Host 改成上游地址，必须优先看
	// X-Forwarded-Host 才能判断客户端是从哪个入口进来的：
	//   ps 域名 → 返回 ps 域名，播放继续走反代
	//   lime 域名 → 返回 lime 域名，LiMe 自己 302
	origHost := r.Host
	if hf := firstForwarded(r.Header.Get("X-Forwarded-Host")); hf != "" {
		origHost = hf
	}
	base := externalBase(r)
	if entry := h.sameStreamEntry(); entry != "" && isPrivateHost(origHost) {
		// 已经过反代（有 X-Forwarded-Host）时 externalBase 就是反代入口，
		// 不能再覆盖回 LiMe 端口，否则客户端绕开反代拿不到副本。
		// 私网直连 LiMe 时则覆盖成反代入口，把播放引导过去。
		if !h.mediaPathStrm(r) || firstForwarded(r.Header.Get("X-Forwarded-Host")) == "" {
			base = entry
		}
	}
	// 诊断日志：每个 PlaybackInfo / 详情请求都会走这里，反代下量很大
	// （20 分钟 160+ 条），降成 Debug 避免刷屏，排查时再开级别看。
	if xfh := r.Header.Get("X-Forwarded-Host"); xfh != "" {
		h.log.Debug("stream base via proxy", "host", r.Host, "xfh", xfh, "base", base)
	}
	return base
}

// streamPath 生成播放路径。playSessionID 可选：PlaybackInfo 会带上，
// 反代（PanSave）据此区分不同播放会话；列表场景没有会话就不带。
func (h *Handler) streamPath(itemID, sourceID string, playSessionID ...string) string {
	u := "/Videos/" + itemID + "/stream?static=true&MediaSourceId=" + url.QueryEscape(sourceID)
	if len(playSessionID) > 0 && playSessionID[0] != "" {
		u += "&PlaySessionId=" + url.QueryEscape(playSessionID[0])
	}
	return u
}

// mediaStreamURL 生成 MediaSources 里的播放地址。
// 播放器不会带 Authorization 头，开启流鉴权时必须把 token 放进 api_key，
// 否则拿 DirectStreamUrl 直连会 401。
func (h *Handler) mediaStreamURL(r *http.Request, itemID, sourceID string, playSessionID ...string) string {
	u := h.streamPath(itemID, sourceID, playSessionID...)
	// PanSave 的 115 复制同播按 device_id 区分设备。客户端请求 stream 时
	// 不一定带 X-Emby-Device-Id，但会原样请求这个 URL，所以把设备 ID 拼进
	// 查询参数，反代那边就能识别第二个设备并分配副本。
	if d := h.requestDeviceID(r); d != "" {
		u += "&DeviceId=" + url.QueryEscape(d)
	}
	// Yamby 会把服务器地址和 DirectStreamUrl 直接拼接，给绝对地址会变成
	// /embyhttps://cdn... 这种非法路径。对它只返回相对路径。
	if !usesRelativeStreamURL(r) {
		u = h.streamBase(r) + u
	}
	if h.streamAuth.Load() {
		if tok := parseAuth(r).Token; tok != "" {
			u += "&api_key=" + url.QueryEscape(tok)
		}
	}
	return u
}

// sourcePath 生成 MediaSources[].Path / DirectStreamUrl。
//
// 默认给本服务的 302 端点；开启 MediaPathStrm 时直接给 STRM 里的原始地址。
// PanSave 的 Emby 反代只认 /strm 形状的片源路径来启用 115 复制同播：返回
// /Videos/... 会被当成普通外部 HTTP 源，第二个设备拿到的还是同一条直链，
// 播放时就 403。地址仍过一遍 streamLocation，保证 rewrite 后的 host 可达。
// mediaPathStrm 判断当前请求是否要走「Path 返回 STRM 原文」的模式。
//
// auto（默认）只在请求经过内网反代时启用：PanSave 的 Emby 反代会把
// X-Forwarded-Host 设成它自己的监听地址（192.168.x.x:1888 这种），而
// Cloudflare 隧道转发的是公网域名。这样同一个容器既能服务内网反代
// （开同播），又不会把外网客户端的 Path 改成它连不上的内网 STRM 地址。
func (h *Handler) mediaPathStrm(r *http.Request) bool {
	if c := streamRenderCacheFrom(r); c != nil {
		c.strmOnce.Do(func() { c.strm = h.mediaPathStrmUncached(r) })
		return c.strm
	}
	return h.mediaPathStrmUncached(r)
}

func (h *Handler) mediaPathStrmUncached(r *http.Request) bool {
	// 顺手记一下 host，面板里用「最近见过」的列表让用户勾选。
	h.noteRequestHosts(r)

	// 环境变量显式设置优先，已有部署行为不变。
	switch h.cfg.MediaPathStrm {
	case "true", "1", "on", "yes":
		return true
	case "false", "0", "off", "no":
		return false
	}

	// 面板开关：on / off / auto。
	mode, entries, hosts := h.sameStreamConfig()
	switch mode {
	case "on":
		return true
	case "off":
		return false
	}

	if xfh := firstForwarded(r.Header.Get("X-Forwarded-Host")); xfh != "" {
		return isPrivateHost(xfh) || hostInList(hosts, xfh) || h.hostInProxyList(xfh)
	}
	// 私网直连 LiMe 时，只有配了反代入口才启用：播放地址会被引导到反代
	// 端口，副本才能分配。没配就保持原行为，避免把 Path 换成客户端可能
	// 直接拿去播的内网 STRM 地址。
	if isPrivateHost(r.Host) {
		if h.sameStreamEntry() != "" {
			return true
		}
		for _, e := range entries {
			if isPrivateHost(e) {
				return true
			}
		}
		return false
	}
	// 公网域名直连时只有显式列出的才算 PanSave 反代。
	return hostInList(hosts, r.Host) || h.hostInProxyList(r.Host)
}

// hostInProxyList 判断 host 是否在环境变量 LIME_PROXY_HOSTS 里（忽略端口）。
func (h *Handler) hostInProxyList(host string) bool {
	return hostInList(h.cfg.ProxyHosts, host)
}

func (h *Handler) sourcePath(r *http.Request, itemID, sourceID, rawURL string, playSessionID ...string) string {
	// Yamby / 爆米花会把服务器地址和这个字段直接拼接，绝对地址会拼成
	// /embyhttps://... 这种非法路径，对它们保持 LiMe 的相对地址。
	// 本地视频的 rawURL 是绝对文件路径，不能当 STRM 地址透传。
	if h.mediaPathStrm(r) && strings.TrimSpace(rawURL) != "" &&
		!filepath.IsAbs(rawURL) && !usesRelativeStreamURL(r) {
		return h.streamLocation(r, rawURL)
	}
	return h.mediaStreamURL(r, itemID, sourceID, playSessionID...)
}

// requestDeviceID 取当前请求的设备 ID：优先请求头，缺了用 token 反查登录
// 时记录的值。SenPlayer 之类只在登录/PlaybackInfo 带设备信息，请求播放地址
// 时可能什么都不带，PanSave 那头就分不出第二台设备。
func (h *Handler) requestDeviceID(r *http.Request) string {
	if c := streamRenderCacheFrom(r); c != nil {
		c.deviceOnce.Do(func() { c.deviceID = h.requestDeviceIDUncached(r) })
		return c.deviceID
	}
	return h.requestDeviceIDUncached(r)
}

func (h *Handler) requestDeviceIDUncached(r *http.Request) string {
	a := parseAuth(r)
	if a.DeviceID != "" {
		return a.DeviceID
	}
	if a.Token == "" {
		return ""
	}
	return h.db.DeviceIDByToken(r.Context(), a.Token)
}

// usesRelativeStreamURL 判断客户端是否要求 MediaSources 里的播放地址是相对路径。
// Yamby 和网易爆米花（Filmly）都会把服务器地址和拿到的地址直接拼接：
// 给绝对地址会变成 "/embyhttps://cdn..." 这种非法路径，直接播不了。
func usesRelativeStreamURL(r *http.Request) bool {
	ua := strings.ToLower(strings.TrimSpace(r.UserAgent()))
	return strings.HasPrefix(ua, "yamby/") || strings.HasPrefix(ua, "filmly/")
}

// streamLocation 返回最终的 302 目标地址：STRM 里的原始 URL，
// 按配置把 PanSave 的 host 改写成客户端可达的地址。
func (h *Handler) streamLocation(r *http.Request, raw string) string {
	if !h.cfg.RewriteEnabled {
		return safeLocation(raw)
	}
	target := h.rewriteTarget(r)
	if target == "" {
		return safeLocation(raw)
	}
	from := h.cfg.RewriteFrom
	if from != "" && !strings.EqualFold(hostOnly(raw), from) {
		// STRM 里已经是别的地址（例如 CDN 直链），不再改写。
		return safeLocation(raw)
	}
	return safeLocation(rewriteHost(raw, target))
}

// safeLocation 保证 Location 头是合法的 ASCII URI。
// PanSave 的 file_name 参数偶尔带未编码中文，直接放进头会导致部分客户端解析失败。
//
// 只做逐字节百分号转义，绝不 url.Parse + ParseQuery/Encode：
//   - Encode 会把参数按字母排序、把 %20 改成 +，带签名的地址会直接失效；
//   - ParseQuery 会按 & 拆分，未编码的 file_name=A&B.mkv 会被切成两个参数。
func safeLocation(raw string) string {
	needEscape := false
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c <= 0x20 || c >= 0x7f {
			needEscape = true
			break
		}
	}
	if !needEscape {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw) + 32)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		// 保留已有的 %XX 编码：% 本身不转义，只转非 ASCII 和非法可见字符。
		if c <= 0x20 || c >= 0x7f || strings.IndexByte("\"<>\\^`{|}", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// rewriteTarget 判断当前客户端应使用哪个地址：局域网用 local，公网用 public。
func (h *Handler) rewriteTarget(r *http.Request) string {
	local, public := h.cfg.RewriteLocal, h.cfg.RewritePublic

	if public == "" {
		return local
	}
	if local == "" {
		return public
	}

	if ip := accessClientIP(r); ip != nil && !isPrivateIP(ip) {
		return public
	}
	if !isPrivateHost(r.Host) {
		return public
	}
	return local
}

// clientAddrIP 取最可信的客户端地址：CF-Connecting-IP → X-Real-IP → XFF 首项 → RemoteAddr。
func clientAddrIP(r *http.Request) net.IP {
	for _, h := range []string{"CF-Connecting-IP", "X-Real-IP"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return net.ParseIP(v)
		}
	}
	if v := firstForwarded(r.Header.Get("X-Forwarded-For")); v != "" {
		if ip := net.ParseIP(v); ip != nil {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(strings.Trim(host, "[]"))
}

func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// isIPv4LAN 只认 IPv4 私有网段（含回环）。IPv6 一律 false：
// 无密码账号按产品约定只允许 IPv4 局域网使用。
func isIPv4LAN(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4.IsLoopback() || v4.IsPrivate()
}

// passwordlessSourceAllowed 判断请求是否来自允许无密码登录的 IPv4 局域网。
// 走 accessClientIP 的信任边界，反代还原后的公网 IP 会被拒绝。
func passwordlessSourceAllowed(r *http.Request) bool {
	return isIPv4LAN(accessClientIP(r))
}

// isPrivateHost 判断请求 Host 是否是局域网地址。
// 裸主机名（如 nas）也按局域网处理，公网域名按公网处理。
func isPrivateHost(host string) bool {
	host = hostOnly(host)
	if host == "" {
		return true
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return isPrivateIP(ip)
	}
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	return false
}

// hostOnly 去掉 scheme 和路径，只留下 host[:port]。
func hostOnly(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

// rewriteHost 把 rawURL 的 host（以及可选的 scheme）替换成 target。
// target 可以是 "192.0.2.155:16868"，也可以是 "https://pan.example.com"。
func rewriteHost(rawURL, target string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if i := strings.Index(target, "://"); i >= 0 {
		u.Scheme = target[:i]
		u.Host = target[i+3:]
	} else {
		u.Host = target
	}
	if u.Host == "" {
		return rawURL
	}
	return u.String()
}
