package api

import (
	"context"
	"net/http"
	"strings"

	"lime/internal/store"
)

// seriesViewValue 返回剧集详情默认视图：seasons（按季）/ episodes（全部集数）。
// 未配置或值非法时按 seasons 处理，保持旧行为。
func (h *Handler) seriesViewValue() string {
	v, err := h.db.GetSetting(context.Background(), "series_view")
	if err != nil {
		return "seasons"
	}
	return normalizeSeriesView(v)
}

// seriesViewForLibrary 返回媒体库生效的默认剧集视图（单库覆盖优先）。
func (h *Handler) seriesViewForLibrary(libraryID string) string {
	if libraryID != "" {
		if v := strings.TrimSpace(
			h.db.LibrarySetting(context.Background(), libraryID, store.LibSettingSeriesView)); v != "" {
			return normalizeSeriesView(v)
		}
	}
	return h.seriesViewValue()
}

func normalizeSeriesView(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), "episodes") {
		return "episodes"
	}
	return "seasons"
}

// webUIConfig 是给自带 WebUI 读的只读展示配置。
// /web/api/settings 只有管理员能访问，普通账号的媒体界面需要一个公开读取入口；
// 只包含不影响安全性的展示偏好。
func (h *Handler) webUIConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	// 设置页保存后刷新就要立即生效，不能吃 60 秒浏览器缓存。
	w.Header().Set("Cache-Control", "private, no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"SeriesView":             h.seriesViewForLibrary(r.URL.Query().Get("libraryId")),
		"CollectionsEnabled":     h.collectionsEnabled(),
		"CollectionsAutoEnabled": h.collectionsAutoEnabled(),
		// AI 找片是否可用（管理员已启用且接口配置完整）：决定搜索页是否显示入口。
		"AISearchEnabled": h.aiConfigReady(),
	})
}
