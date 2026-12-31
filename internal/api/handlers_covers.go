package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"lime/internal/scrape"
	"lime/internal/store"
)

// coverState 是详情页/面板「更换封面」弹层需要的封面状态。
type coverState struct {
	ItemId         string `json:"ItemId"`
	Name           string `json:"Name"`
	Type           string `json:"Type"`
	TmdbId         string `json:"TmdbId,omitempty"`
	PosterUrl      string `json:"PosterUrl,omitempty"`
	PosterLocked   bool   `json:"PosterLocked"`
	PosterSource   string `json:"PosterSource"` // custom / tmdb / local / none
	BackdropUrl    string `json:"BackdropUrl,omitempty"`
	BackdropLocked bool   `json:"BackdropLocked"`
	BackdropSource string `json:"BackdropSource"`
	CanManage      bool   `json:"CanManage"` // 支持上传自定义封面/背景图（仅电影/剧集）
	CanReset       bool   `json:"CanReset"`  // 「恢复默认」可用：有 TMDB ID 且刮削器已启用
}

// artworkSource 归类当前图的来源：手工上传（custom）、TMDB 下载、本地海报、无图。
func artworkSource(path string, locked bool) string {
	switch {
	case locked:
		return "custom"
	case path == "":
		return "none"
	case strings.HasPrefix(path, "local:"):
		return "local"
	case store.TMDBImagePath(path):
		return "tmdb"
	default:
		return "custom"
	}
}

func artworkURL(id, imageType, rel string) string {
	if rel == "" {
		return ""
	}
	tag := imageTag(rel)
	if tag == "" {
		return ""
	}
	return "/Items/" + url.PathEscape(id) + "/Images/" + imageType + "?tag=" + url.QueryEscape(tag)
}

func (h *Handler) coverStateOf(it *store.Item) coverState {
	canManage := it.Type == store.TypeMovie || it.Type == store.TypeSeries
	return coverState{
		ItemId:         it.ID,
		Name:           it.Name,
		Type:           it.Type,
		TmdbId:         it.TmdbID,
		PosterUrl:      artworkURL(it.ID, "Primary", it.ImagePath),
		PosterLocked:   it.PosterLocked,
		PosterSource:   artworkSource(it.ImagePath, it.PosterLocked),
		BackdropUrl:    artworkURL(it.ID, "Backdrop", it.BackdropPath),
		BackdropLocked: it.BackdropLocked,
		BackdropSource: artworkSource(it.BackdropPath, it.BackdropLocked),
		CanManage:      canManage,
		CanReset:       canManage && it.TmdbID != "" && h.scraper != nil && h.scraper.Enabled(),
	}
}

// webCoverState 处理 GET /web/api/covers/{itemId}：返回当前封面/背景图与锁状态。
func (h *Handler) webCoverState(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	it, err := h.db.GetItem(r.Context(), r.PathValue("itemId"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, h.coverStateOf(it))
}

// webCoverReset 处理 POST /web/api/covers/{itemId}/reset?kind=poster|backdrop：
// 解除自定义封面并重新按 TMDB 下载默认图（剧集会级联季/单集的继承图）。
func (h *Handler) webCoverReset(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	switch kind {
	case "", "poster", "primary":
		kind = "primary"
	case "backdrop":
	default:
		writeError(w, http.StatusBadRequest, "unsupported kind")
		return
	}
	it, err := h.db.GetItem(r.Context(), r.PathValue("itemId"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "item not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if it.Type != store.TypeMovie && it.Type != store.TypeSeries {
		writeError(w, http.StatusBadRequest, "仅支持电影和剧集恢复默认封面")
		return
	}
	if it.TmdbID == "" {
		writeError(w, http.StatusBadRequest, "条目没有 TMDB ID，无法恢复默认封面")
		return
	}
	if h.scraper == nil || !h.scraper.Enabled() {
		writeError(w, http.StatusBadRequest, "未配置 TMDB Key，无法恢复默认封面")
		return
	}
	if _, err := h.scraper.RestoreArtwork(r.Context(), it.ID, kind); err != nil {
		if errors.Is(err, scrape.ErrArtworkNotSupported) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "恢复默认封面失败："+err.Error())
		return
	}
	updated, err := h.db.GetItem(r.Context(), it.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Info("custom cover reset", "item", it.ID, "kind", kind)
	writeJSON(w, http.StatusOK, h.coverStateOf(updated))
}

type coverListItem struct {
	ItemId         string `json:"ItemId"`
	Name           string `json:"Name"`
	Type           string `json:"Type"`
	ProductionYear int    `json:"ProductionYear,omitempty"`
	PosterUrl      string `json:"PosterUrl,omitempty"`
	BackdropUrl    string `json:"BackdropUrl,omitempty"`
	PosterLocked   bool   `json:"PosterLocked"`
	BackdropLocked bool   `json:"BackdropLocked"`
}

// webCoversList 处理 GET /web/api/covers：返回已手工上传封面/背景图的电影和剧集。
func (h *Handler) webCoversList(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	limit := 500
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	items, err := h.db.CustomArtworkItems(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]coverListItem, 0, len(items))
	for _, it := range items {
		out = append(out, coverListItem{
			ItemId:         it.ID,
			Name:           it.Name,
			Type:           it.Type,
			ProductionYear: it.ProductionYear,
			PosterUrl:      artworkURL(it.ID, "Primary", it.ImagePath),
			BackdropUrl:    artworkURL(it.ID, "Backdrop", it.BackdropPath),
			PosterLocked:   it.PosterLocked,
			BackdropLocked: it.BackdropLocked,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"Items": out, "Total": len(out)})
}
