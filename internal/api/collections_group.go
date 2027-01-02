package api

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"lime/internal/dto"
	"lime/internal/store"
)

// 电影库内的合集分组（Jellyfin「Group movies into collections」/ Emby
// 「Group items into collections」）：浏览电影媒体库时，把属于可见合集的影片
// 折叠成合集条目（BoxSet）放回列表里；不属于任何合集的影片照常显示。
//
// 客户端约定：
//   - Emby：Query 参数 GroupItemsIntoCollections=true（新）或
//     CollapseBoxSetItems=true（旧，3.6 起弃用但客户端仍会带）
//   - Jellyfin：Query 参数 collapseBoxSetItems（不区分大小写，true/false）
//   - GroupItemsIntoCollections 优先：Emby 客户端为了兼容旧服务端会继续发
//     CollapseBoxSetItems=false，只靠 GroupItemsIntoCollections 表达分组意图
//   - 两者都没带时按服务端设置 collections_group_in_library（默认开启，与
//     Jellyfin 12 的 EnableGroupingMoviesIntoCollections 默认值一致）
//
// 只对「电影媒体库 + 电影列表」生效：合集成员只查当前请求可见（未隐藏、来源
// 开关允许、可见成员 ≥ 2、库权限与家长分级过滤）的合集，受限用户不会从分组
// 列表里看到无权合集。

// collectionGroupingParam 解析客户端显式传来的分组参数（参数名不区分大小写）。
func collectionGroupingParam(r *http.Request) (value, ok bool) {
	q := r.URL.Query()
	if v, found := queryBoolFold(q, "GroupItemsIntoCollections"); found {
		return v, true
	}
	return queryBoolFold(q, "CollapseBoxSetItems")
}

// queryBoolFold 在 Query 里按不区分大小写查找布尔参数；多次出现时以后一个可解析值为准。
func queryBoolFold(v map[string][]string, key string) (bool, bool) {
	val := false
	found := false
	for k, list := range v {
		if !strings.EqualFold(k, key) {
			continue
		}
		for _, raw := range list {
			switch strings.ToLower(strings.TrimSpace(raw)) {
			case "true", "1", "yes", "on":
				val, found = true, true
			case "false", "0", "no", "off":
				val, found = false, true
			}
		}
	}
	return val, found
}

// collectionsGroupInLibrary 读取「电影库内分组显示合集」全局开关，默认开启。
func (h *Handler) collectionsGroupInLibrary() bool {
	return h.boolSettingDefault(settingCollectionsGroup, true)
}

// collectionsGroupForLibrary 返回某个媒体库生效的合集折叠开关（单库覆盖优先）。
func (h *Handler) collectionsGroupForLibrary(libraryID string) bool {
	if libraryID != "" {
		switch strings.ToLower(strings.TrimSpace(
			h.db.LibrarySetting(context.Background(), libraryID, store.LibSettingCollectionsGroup))) {
		case "on":
			return true
		case "off":
			return false
		}
	}
	return h.collectionsGroupInLibrary()
}

// groupLibraryCollections 判断本次 /Items 查询是否要把合集折叠进列表。
func (h *Handler) groupLibraryCollections(r *http.Request, q store.ItemQuery) bool {
	if !h.collectionsEnabled() {
		return false
	}
	if q.ParentID == "" || q.ParentID == collectionsViewID {
		return false
	}
	// 搜索、按 ID 批取等不是「浏览电影库」，保持原始条目返回。
	if strings.TrimSpace(q.SearchTerm) != "" || len(q.IDs) > 0 || q.NameStartsWith != "" ||
		q.SeasonID != "" || q.SeriesID != "" {
		return false
	}
	// 收藏 / 已看 / 未看 / 继续观看是按用户状态列条目（播放器的收藏页会带
	// ParentId=电影库 + Filters=IsFavorite 来查），不是浏览电影库：折叠成
	// 合集后收藏页会显示成合集成片，还会把没收藏的同合集影片一起带出来。
	if q.FavoriteOnly || q.PlayedOnly || q.UnplayedOnly || q.ResumableOnly {
		return false
	}
	// IncludeItemTypes 需要包含 Movie（为空视为不限类型）；显式要 BoxSet 时
	// 已由 tryQueryCollections 处理，这里不重复折叠。
	if len(q.Types) > 0 {
		if !containsFold(q.Types, store.TypeMovie) || containsFold(q.Types, boxSetType) {
			return false
		}
	}
	if containsFold(q.ExcludeTypes, store.TypeMovie) || containsFold(q.ExcludeTypes, boxSetType) {
		return false
	}
	lib, err := h.db.GetLibrary(r.Context(), q.ParentID)
	if err != nil || lib == nil || lib.Kind != "movies" {
		return false
	}
	if v, explicit := collectionGroupingParam(r); explicit {
		return v
	}
	return h.collectionsGroupForLibrary(lib.ID)
}

// writeGroupedLibraryCollections 处理折叠后的电影库列表；返回 false 表示本次
// 没有可折叠的合集或查询异常，调用方继续按原逻辑普通查询。
func (h *Handler) writeGroupedLibraryCollections(w http.ResponseWriter, r *http.Request, user *store.User, q store.ItemQuery, allowed []string, all bool) bool {
	libIDs, maxRating := h.collectionScope(user, allowed, all)
	colFilter := store.CollectionFilter{
		LibraryIDs:    libIDs,
		MaxRating:     maxRating,
		UserID:        user.ID,
		IncludeAuto:   h.collectionsAutoEnabled(),
		IncludeManual: true,
		// 全部可见合集：折叠时按合集排序名决定同一影片属于多个合集时的次序。
		SortBy: "SortName",
		Limit:  100000,
	}
	// 先只取可见合集的有序 ID（不扫合集文本列），最后再按当前页补详情。
	colIDs, err := h.db.ListCollectionIDs(r.Context(), colFilter)
	if err != nil {
		h.log.Warn("list collections for grouping", "err", err)
		return false
	}
	if len(colIDs) == 0 {
		return false
	}
	colOrder := make(map[string]int, len(colIDs))
	for i, id := range colIDs {
		colOrder[id] = i
	}
	links, err := h.db.CollectionItemLinks(r.Context(), colIDs)
	if err != nil {
		h.log.Warn("load collection links for grouping", "err", err)
		return false
	}
	if len(links) == 0 {
		return false
	}
	ids, err := h.db.QueryItemIDs(r.Context(), q)
	if err != nil {
		if r.Context().Err() != nil {
			return true
		}
		h.log.Error("query item ids for grouping", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return true
	}

	// 按原排序遍历全部匹配条目：属于可见合集的影片折叠为合集条目（放在首个
	// 成员的位置，同一合集只出现一次），独立影片原样保留。
	type groupedRef struct {
		id         string
		collection bool
	}
	seen := make(map[string]bool, len(colIDs))
	refs := make([]groupedRef, 0, len(ids))
	replaced := false
	for _, id := range ids {
		colList := links[id]
		if len(colList) == 0 {
			refs = append(refs, groupedRef{id: id})
			continue
		}
		if len(colList) > 1 {
			sorted := append([]string(nil), colList...)
			sort.SliceStable(sorted, func(i, j int) bool { return colOrder[sorted[i]] < colOrder[sorted[j]] })
			colList = sorted
		}
		// 属于任一可见合集的影片不再单独出现：首次遇到时输出合集条目，
		// 之后同一合集的成员继续折叠掉（与 Jellyfin / Emby 一致）。
		belongs := false
		for _, cid := range colList {
			if _, ok := colOrder[cid]; !ok {
				continue
			}
			belongs = true
			if seen[cid] {
				continue
			}
			seen[cid] = true
			refs = append(refs, groupedRef{id: cid, collection: true})
		}
		if !belongs {
			refs = append(refs, groupedRef{id: id})
			continue
		}
		replaced = true
	}
	// 没有任何条目被折叠时交回普通查询，返回结果与以前完全一致。
	if !replaced {
		return false
	}

	total := len(refs)
	start := q.StartIndex
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := total
	if q.Limit > 0 && start+q.Limit < end {
		end = start + q.Limit
	}
	page := refs[start:end]

	fields := parseItemFields(r)
	movieIDs := make([]string, 0, len(page))
	pageColIDs := make([]string, 0, len(page))
	for _, ref := range page {
		if ref.collection {
			pageColIDs = append(pageColIDs, ref.id)
		} else {
			movieIDs = append(movieIDs, ref.id)
		}
	}
	movies, err := h.db.ItemsByIDs(r.Context(), movieIDs)
	if err != nil {
		h.log.Error("load grouped items", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return true
	}
	orderedMovies := make([]*store.Item, 0, len(movieIDs))
	for _, id := range movieIDs {
		if it, ok := movies[id]; ok {
			orderedMovies = append(orderedMovies, it)
		}
	}
	movieDtos := make(map[string]*dto.BaseItemDto, len(orderedMovies))
	for _, d := range h.itemsToDto(r, user, orderedMovies, fields) {
		movieDtos[d.Id] = d
	}
	// 只按当前页的合集补详情与成员/已看计数，避免每次列表都扫全部合集宽行。
	pageCols := make([]*store.Collection, 0, len(pageColIDs))
	colByID := make(map[string]*store.Collection, len(pageColIDs))
	if len(pageColIDs) > 0 {
		colFilter.IDs = pageColIDs
		colFilter.Limit = len(pageColIDs)
		if cols, _, cerr := h.db.ListCollections(r.Context(), colFilter); cerr == nil {
			for _, c := range cols {
				colByID[c.ID] = c
			}
		} else {
			h.log.Warn("load page collections for grouping", "err", cerr)
		}
		for _, id := range pageColIDs {
			if c := colByID[id]; c != nil {
				pageCols = append(pageCols, c)
			}
		}
	}
	colDtos := make(map[string]*dto.BaseItemDto, len(pageCols))
	for _, d := range h.collectionsToDto(r.Context(), user.ID, pageCols, libIDs, maxRating, fields) {
		colDtos[d.Id] = d
	}
	items := make([]*dto.BaseItemDto, 0, len(page))
	for _, ref := range page {
		if ref.collection {
			if d := colDtos[ref.id]; d != nil {
				items = append(items, d)
			}
		} else if d := movieDtos[ref.id]; d != nil {
			items = append(items, d)
		}
	}
	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            items,
		TotalRecordCount: total,
		StartIndex:       q.StartIndex,
	})
	return true
}
