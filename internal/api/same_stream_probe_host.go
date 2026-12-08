package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// webSameStreamProbeHost 检查公网入口是否能到达 LiMe，并尽量识别它是否经过
// PanSave 反代。面板上的「测试」只测内网 1886；这里测对外域名（可带端口），
// 避免域名指向 LiMe 自己的 886/888 时「本地测试能过、公网其实直连」。
func (h *Handler) webSameStreamProbeHost(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req struct {
		Url string `json:"Url"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	base, err := normalizeProbeBase(req.Url)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	client := &http.Client{
		Timeout: 8 * time.Second,
		// 反代一般在内网，不能被 HTTP_PROXY 带走。
		// 关闭自动 gzip：不发送 Accept-Encoding，PanSave 会回 Vary + chunked，
		// 直连 LiMe 则是普通 Content-Length，便于区分。
		Transport: &http.Transport{
			Proxy:              nil,
			DisableCompression: true,
			ForceAttemptHTTP2:  true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	status, headers, body, err := probeGet(client, base+"/health")
	if err != nil {
		h.log.Info("same-stream host probe", "host", hostOnly(base), "err", err)
		writeJSON(w, http.StatusOK, map[string]any{
			"Ok":    false,
			"Url":   base,
			"Error": err.Error(),
		})
		return
	}

	var health struct {
		Name           string `json:"name"`
		ProductVersion string `json:"productVersion"`
		Version        string `json:"version"`
		Status         string `json:"status"`
	}
	_ = json.Unmarshal(body, &health)
	isLiMe := strings.EqualFold(strings.TrimSpace(health.Name), "LiMe")
	ok := status < 400 && isLiMe

	out := map[string]any{
		"Ok":      ok,
		"Url":     base,
		"Status":  status,
		"Name":    health.Name,
		"Version": health.ProductVersion,
		"Headers": map[string]string{
			"Vary":              headers.Get("Vary"),
			"Content-Length":    headers.Get("Content-Length"),
			"Transfer-Encoding": headers.Get("Transfer-Encoding"),
			"Server":            headers.Get("Server"),
		},
		"Proxied": looksLikePanSaveProxy(headers),
	}
	if !ok {
		if status >= 400 {
			out["Error"] = "HTTP " + http.StatusText(status)
		} else {
			out["Error"] = "返回的不是 LiMe"
		}
	}

	// 顺手取一次 System/Info/Public，确认 LiMe 看到的对外地址就是测试地址。
	// 如果 LocalAddress 变成内网地址，外网客户端拿到的 DirectStreamUrl 会不可达。
	infoStatus, _, infoBody, infoErr := probeGet(client, base+"/System/Info/Public")
	var info struct {
		LocalAddress string `json:"LocalAddress"`
	}
	if infoErr == nil && infoStatus < 400 {
		_ = json.Unmarshal(infoBody, &info)
	}
	if info.LocalAddress != "" {
		out["LocalAddress"] = info.LocalAddress
		out["HostMatches"] = hostPortEqual(base, info.LocalAddress)
	}

	h.log.Info("same-stream host probe",
		"host", hostOnly(base),
		"status", status,
		"proxied", out["Proxied"],
		"host_match", out["HostMatches"],
	)
	writeJSON(w, http.StatusOK, out)
}

func probeGet(client *http.Client, raw string) (int, http.Header, []byte, error) {
	resp, err := client.Get(raw)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, resp.Header, body, nil
}

// normalizeProbeBase 只保留 scheme://host[:port]，忽略路径和查询串。
// 面板里的测试地址允许直接填域名，默认按 https 处理。
func normalizeProbeBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("地址不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("地址需要以 http:// 或 https:// 开头")
	}
	return u.Scheme + "://" + u.Host, nil
}

// looksLikePanSaveProxy 用响应头做反代特征判断：
// PanSave 转发 /health 时会加 Vary: Accept-Encoding，并去掉 Content-Length
// （HTTP/1.1 下变成 chunked）；直连 LiMe 只有 Content-Length，没有 Vary。
func looksLikePanSaveProxy(h http.Header) bool {
	if !strings.Contains(strings.ToLower(h.Get("Vary")), "accept-encoding") {
		return false
	}
	cl := strings.TrimSpace(h.Get("Content-Length"))
	te := strings.ToLower(h.Get("Transfer-Encoding"))
	return cl == "" || strings.Contains(te, "chunked")
}

// hostPortEqual 比较两个地址的 host + 有效端口，缺省端口按 scheme 补。
func hostPortEqual(a, b string) bool {
	ka, kb := hostPortKey(a), hostPortKey(b)
	return ka != "" && ka == kb
}

func hostPortKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.ToLower(hostOnly(raw))
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		if u.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return host + ":" + port
}
