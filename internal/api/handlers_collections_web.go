package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lime/internal/store"
)

// 运维面板的合集管理接口与合集设置（总开关 / 自动合集开关）。
//
//	GET    /web/api/collections          列表（含隐藏）
//	POST   /web/api/collections          新建手动合集
//	GET    /web/api/collections/{id}     合集详情 + 全部成员
//	PUT    /web/api/collections/{id}     改名称/简介/隐藏/成员（成员仅手动合集）
//	DELETE /web/api/collections/{id}     删除手动合集

type webCollectionItem struct {
	Id       string `json:"Id"`
	Name     string `json:"Name"`
	Overview string `json:"Overview"`
	Source   string `json:"Source"`
	TmdbId   string `json:"TmdbId"`
	Hidden   bool   `json:"Hidden"`
	// ClientVisible 表示该合集在客户端（WebUI / Jellyfin / Emby）是否可见：
	// 总开关/来源开关开启、未隐藏且成员数 ≥ MinCollectionMembers。管理端列表
	// 仍展示单部/空合集，但名称不再链接到会 404 的客户端详情页。
	ClientVisible   bool   `json:"ClientVisible"`
	MemberCount     int    `json:"MemberCount"`
	PlayedCount     int    `json:"PlayedCount"`
	PosterTag       string `json:"PosterTag"`
	BackdropTag     string `json:"BackdropTag"`
	MetadataChecked bool   `json:"MetadataChecked"`
	CreatedAt       string `json:"CreatedAt"`
	UpdatedAt       string `json:"UpdatedAt"`
}

func (h *Handler) webCollectionView(c *store.Collection, art store.CollectionArtwork) webCollectionItem {
	poster := c.PosterPath
	if poster == "" {
		poster = art.PosterPath
	}
	backdrop := c.BackdropPath
	if backdrop == "" {
		backdrop = art.BackdropPath
	}
	posterTag, backdropTag := "", ""
	if poster != "" {
		posterTag = imageTag(poster)
	}
	if backdrop != "" {
		backdropTag = imageTag(backdrop)
	}
	created := c.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	updated := c.UpdatedAt
	if updated.IsZero() {
		updated = created
	}
	return webCollectionItem{
		Id:              c.ID,
		Name:            c.Name,
		Overview:        c.Overview,
		Source:          c.Source,
		TmdbId:          c.TmdbID,
		Hidden:          c.Hidden,
		ClientVisible:   h.webCollectionClientVisible(c),
		MemberCount:     c.MemberCount,
		PlayedCount:     c.PlayedCount,
		PosterTag:       posterTag,
		BackdropTag:     backdropTag,
		MetadataChecked: c.MetadataChecked,
		CreatedAt:       created.UTC().Format(time.RFC3339),
		UpdatedAt:       updated.UTC().Format(time.RFC3339),
	}
}

// webCollectionClientVisible 判断合集会不会出现在客户端（与 collectionDetailDto、
// ListCollections 的默认过滤口径一致；管理端按全量成员数判断）。
func (h *Handler) webCollectionClientVisible(c *store.Collection) bool {
	if c == nil || !h.collectionsEnabled() || c.Hidden || !h.collectionSourceAllowed(c) {
		return false
	}
	return c.MemberCount >= store.MinCollectionMembers
}

func (h *Handler) webCollectionViews(ctx context.Context, cols []*store.Collection) []webCollectionItem {
	out := make([]webCollectionItem, 0, len(cols))
	if len(cols) == 0 {
		return out
	}
	var needArt []string
	for _, c := range cols {
		if c.PosterPath == "" || c.BackdropPath == "" {
			needArt = append(needArt, c.ID)
		}
	}
	art := map[string]store.CollectionArtwork{}
	if len(needArt) > 0 {
		if m, err := h.db.CollectionFallbackArtwork(ctx, needArt, nil, 0); err == nil {
			art = m
		}
	}
	for _, c := range cols {
		out = append(out, h.webCollectionView(c, art[c.ID]))
	}
	return out
}

// fillCollectionCounts 用全量成员口径重算单合集的成员数与已看数（管理端不受库权限过滤）。
func (h *Handler) fillCollectionCounts(ctx context.Context, c *store.Collection, userID string) {
	if n, err := h.db.CollectionVisibleCount(ctx, c.ID, nil, 0); err == nil {
		c.MemberCount = n
	}
	played := 0
	if members, err := h.db.CollectionMembers(ctx, c.ID, nil, 0); err == nil {
		if states, err := h.db.Playstates(ctx, userID, itemIDs(members)); err == nil {
			for _, m := range members {
				if ps, ok := states[m.ID]; ok && ps.Played {
					played++
				}
			}
		}
	}
	c.PlayedCount = played
}

func (h *Handler) webCollections(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.webCollectionsList(w, r, admin)
	case http.MethodPost:
		h.webCollectionCreate(w, r, admin)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) webCollectionsList(w http.ResponseWriter, r *http.Request, admin *store.User) {
	v := r.URL.Query()
	includeHidden := !strings.EqualFold(v.Get("includeHidden"), "0")
	source := strings.ToLower(strings.TrimSpace(v.Get("source")))
	// 管理端合集可达上千个，强制分页（默认 50、上限 200），避免一次返回全部拖慢渲染。
	limit := atoiDefault(v.Get("limit"), 50)
	if limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	start := atoiDefault(v.Get("start"), 0)
	if start < 0 {
		start = 0
	}
	// library 限定只看某个媒体库里有成员（≥1 部在该库）的合集。
	var libIDs []string
	if lib := strings.TrimSpace(v.Get("library")); lib != "" {
		libIDs = []string{lib}
	}
	cols, total, err := h.db.ListCollections(r.Context(), store.CollectionFilter{
		UserID: admin.ID,
		// 管理端要能看到空合集和单成员合集（新建后还没补成员），否则列表里会凭空消失。
		MinMembers:    -1,
		LibraryIDs:    libIDs,
		IncludeAuto:   source == "" || source == store.CollectionSourceTMDB,
		IncludeManual: source == "" || source == store.CollectionSourceManual,
		IncludeHidden: includeHidden,
		Search:        v.Get("search"),
		SortBy:        "name",
		StartIndex:    start,
		Limit:         limit,
	})
	if err != nil {
		h.log.Error("web list collections", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	auto, manual, hidden := 0, 0, 0
	if a, m, hd, serr := h.db.CollectionStats(r.Context()); serr == nil {
		auto, manual, hidden = a, m, hd
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Items":                     h.webCollectionViews(r.Context(), cols),
		"TotalRecordCount":          total,
		"CollectionsEnabled":        h.collectionsEnabled(),
		"CollectionsAutoEnabled":    h.collectionsAutoEnabled(),
		"CollectionsGroupInLibrary": h.collectionsGroupInLibrary(),
		"AutoCount":                 auto,
		"ManualCount":               manual,
		"HiddenCount":               hidden,
	})
}

func (h *Handler) webCollectionCreate(w http.ResponseWriter, r *http.Request, admin *store.User) {
	var p struct {
		Name     string   `json:"Name"`
		Overview string   `json:"Overview"`
		ItemIds  []string `json:"ItemIds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "合集名称不能为空")
		return
	}
	c, err := h.db.CreateManualCollection(r.Context(), name, p.Overview, p.ItemIds)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.fillCollectionCounts(r.Context(), c, admin.ID)
	writeJSON(w, http.StatusOK, map[string]any{"Item": h.webCollectionView(c, store.CollectionArtwork{})})
}

// webCollectionByID 处理 /web/api/collections/{id} 的 GET / PUT / DELETE。
func (h *Handler) webCollectionByID(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	c, err := h.db.GetCollection(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "collection not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.fillCollectionCounts(r.Context(), c, admin.ID)
		members, err := h.db.CollectionMembers(r.Context(), c.ID, nil, 0)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"Item":  h.webCollectionViews(r.Context(), []*store.Collection{c})[0],
			"Items": h.itemsToDto(r, admin, members),
		})
	case http.MethodPut:
		h.webCollectionUpdate(w, r, admin, c)
	case http.MethodDelete:
		if c.Source != store.CollectionSourceManual {
			writeError(w, http.StatusBadRequest, "自动合集不支持删除，可改为隐藏或关闭自动合集")
			return
		}
		if err := h.db.DeleteCollection(r.Context(), c.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) webCollectionUpdate(w http.ResponseWriter, r *http.Request, admin *store.User, c *store.Collection) {
	var p struct {
		Name     *string   `json:"Name"`
		Overview *string   `json:"Overview"`
		Hidden   *bool     `json:"Hidden"`
		ItemIds  *[]string `json:"ItemIds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var name *string
	if p.Name != nil {
		trimmed := strings.TrimSpace(*p.Name)
		if trimmed == "" {
			writeError(w, http.StatusBadRequest, "合集名称不能为空")
			return
		}
		name = &trimmed
	}
	if p.ItemIds != nil && c.Source != store.CollectionSourceManual {
		writeError(w, http.StatusBadRequest, "自动合集的成员由 TMDB 同步，不能手动编辑")
		return
	}
	if p.ItemIds != nil {
		// 手动合集：名称/简介/隐藏与成员替换放在同一个事务里，避免只改了一半。
		if err := h.db.UpdateManualCollection(r.Context(), c.ID, name, p.Overview, p.Hidden, *p.ItemIds); err != nil {
			h.log.Error("update manual collection", "collection", c.ID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	} else if name != nil || p.Overview != nil || p.Hidden != nil {
		if err := h.db.UpdateCollectionMeta(r.Context(), c.ID, name, p.Overview, p.Hidden); err != nil {
			h.log.Error("update collection meta", "collection", c.ID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	updated, err := h.db.GetCollection(r.Context(), c.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.fillCollectionCounts(r.Context(), updated, admin.ID)
	writeJSON(w, http.StatusOK, map[string]any{"Item": h.webCollectionViews(r.Context(), []*store.Collection{updated})[0]})
}

// fillCollectionSettingsView 把合集开关与数量统计写入设置页视图。
func (h *Handler) fillCollectionSettingsView(out map[string]any) {
	out["CollectionsEnabled"] = h.collectionsEnabled()
	out["CollectionsAutoEnabled"] = h.collectionsAutoEnabled()
	out["CollectionsGroupInLibrary"] = h.collectionsGroupInLibrary()
	auto, manual, hidden := 0, 0, 0
	if a, m, hd, err := h.db.CollectionStats(context.Background()); err == nil {
		auto, manual, hidden = a, m, hd
	}
	out["CollectionAutoCount"] = auto
	out["CollectionManualCount"] = manual
	out["CollectionHiddenCount"] = hidden
}

// applyCollectionSettings 保存合集总开关与自动合集开关。
func (h *Handler) applyCollectionSettings(p *webSettingsPayload) error {
	if p.CollectionsEnabled != nil {
		if err := h.saveSetting(settingCollectionsOn, strconv.FormatBool(*p.CollectionsEnabled)); err != nil {
			return err
		}
	}
	if p.CollectionsAutoEnabled != nil {
		if err := h.saveSetting(settingCollectionsAuto, strconv.FormatBool(*p.CollectionsAutoEnabled)); err != nil {
			return err
		}
	}
	if p.CollectionsGroupInLibrary != nil {
		if err := h.saveSetting(settingCollectionsGroup, strconv.FormatBool(*p.CollectionsGroupInLibrary)); err != nil {
			return err
		}
	}
	return nil
}
