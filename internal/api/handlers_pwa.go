package api

import (
	"encoding/json"
	"io/fs"
	"net/http"
)

// pwaManifest 让手机浏览器「添加到主屏幕」后以独立应用形态打开媒体界面。
// 图标直接复用品牌方形图标（/Branding/brand-icon.png，256×256 PNG）。
func (h *Handler) pwaManifest(w http.ResponseWriter, r *http.Request) {
	raw, err := json.Marshal(map[string]any{
		"id":               "/",
		"name":             "LiMe 私人放映室",
		"short_name":       "LiMe",
		"description":      "轻量 Jellyfin 兼容媒体服务器",
		"lang":             "zh-CN",
		"dir":              "ltr",
		"categories":       []string{"entertainment", "video"},
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"orientation":      "any",
		"background_color": "#0b0a08",
		"theme_color":      "#0b0a08",
		"icons": []map[string]string{
			{"src": "/Branding/brand-icon.png", "sizes": "256x256", "type": "image/png", "purpose": "any"},
			{"src": "/Branding/brand-icon.png", "sizes": "256x256", "type": "image/png", "purpose": "maskable"},
		},
		"shortcuts": []map[string]any{
			{"name": "追剧日历", "short_name": "追剧日历", "url": "/#/calendar",
				"icons": []map[string]string{{"src": "/Branding/brand-icon.png", "sizes": "256x256", "type": "image/png"}}},
			{"name": "观影年报", "short_name": "观影年报", "url": "/#/report",
				"icons": []map[string]string{{"src": "/Branding/brand-icon.png", "sizes": "256x256", "type": "image/png"}}},
		},
	})
	if err != nil {
		http.Error(w, "manifest unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(raw)
}

// serviceWorker 托管媒体界面的 Service Worker（/sw.js，作用域为整个站点）。
// 它只负责让站点满足可安装条件，不做任何离线缓存，避免发版后缓存旧页面。
func (h *Handler) serviceWorker(appFS fs.FS, w http.ResponseWriter, r *http.Request) {
	raw, err := fs.ReadFile(appFS, "sw.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Service-Worker-Allowed", "/")
	_, _ = w.Write(raw)
}
