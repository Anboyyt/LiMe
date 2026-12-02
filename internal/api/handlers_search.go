package api

import (
	"net/http"
	"strings"

	"lime/internal/dto"
	"lime/internal/store"
)

// searchHints 实现 Jellyfin / Emby 的 GET /Search/Hints。
// VidHub、SenPlayer 在 Emby 模式下搜演员走这个接口；Jellyfin 系客户端
// （Android TV、Swiftfin）的搜索联想也用它。返回媒体条目 + 人物两类 hint。
func (h *Handler) searchHints(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	term := strings.TrimSpace(v.Get("SearchTerm"))
	limit := atoiDefault(v.Get("Limit"), 0)
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	result := dto.SearchHintResult{SearchHints: []dto.SearchHint{}, TotalRecordCount: 0}
	if term == "" {
		writeJSON(w, http.StatusOK, result)
		return
	}

	// IncludeMedia / IncludePeople 没传时按 Jellyfin 的默认值处理：
	// 媒体默认开，人物默认关（Jellyfin 客户端会显式传 IncludePeople=true）。
	includeMedia := queryBoolDefault(v.Get("IncludeMedia"), true)
	includePeople := queryBoolDefault(v.Get("IncludePeople"), false)

	q := h.parseItemQuery(r, user.ID)
	mediaTypes := mediaTypesOnly(q.Types)
	// IncludeItemTypes=Person 也表示要人物（部分 Emby 客户端只传这一项）。
	if containsFold(q.Types, "Person") {
		includePeople = true
	}
	// 只点名了 Person 时不要再查媒体，否则会把整库当媒体结果返回。
	if len(q.Types) > 0 && len(mediaTypes) == 0 {
		includeMedia = false
	}

	// 先查人物：演员名精确/包含匹配通常只有几条，占不满 limit，
	// 剩下的名额留给媒体结果。人物排在前面，客户端的「人物」分组更容易命中。
	if includePeople {
		peopleCap := limit
		if peopleCap > 10 {
			peopleCap = 10
		}
		list, _, err := h.db.ListPersons(term, 0, peopleCap)
		if err != nil {
			h.log.Error("search hints persons", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		for i := range list {
			p := h.personToDto(&list[i])
			result.SearchHints = append(result.SearchHints, dto.SearchHint{
				ItemId:          p.Id,
				Id:              p.Id,
				Name:            p.Name,
				MatchedTerm:     term,
				Type:            "Person",
				PrimaryImageTag: p.PrimaryImageTag,
			})
		}
	}

	if includeMedia && len(result.SearchHints) < limit {
		q.SearchTerm = term
		q.Types = mediaTypes
		q.StartIndex = 0
		q.Limit = limit - len(result.SearchHints)
		q.SkipTotal = true
		// 搜索是全局的，客户端不一定带 Recursive；不带的话会退化成
		// 只查父级子项（媒体库视图），这里强制递归。
		if q.ParentID == "" {
			q.Recursive = true
		}

		allowed, all, aerr := h.allowedLibraries(user)
		if aerr != nil {
			h.log.Error("search hints library access", "err", aerr)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !all {
			q.LibraryIDs = allowed
		}
		applyRatingLimit(user, &q)

		items, _, err := h.db.QueryItems(q)
		if err != nil {
			h.log.Error("search hints items", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		for _, it := range items {
			result.SearchHints = append(result.SearchHints, h.itemSearchHint(it, term))
		}
	}

	result.TotalRecordCount = len(result.SearchHints)
	writeJSON(w, http.StatusOK, result)
}

// itemSearchHint 把条目转成 SearchHint；可空字段保持 null。
func (h *Handler) itemSearchHint(it *store.Item, term string) dto.SearchHint {
	hint := dto.SearchHint{
		ItemId:      it.ID,
		Id:          it.ID,
		Name:        displayName(it.Name, it.OriginalTitle),
		MatchedTerm: term,
		Type:        it.Type,
		IsFolder:    it.Type == store.TypeSeries || it.Type == store.TypeSeason,
	}
	if it.ProductionYear > 0 {
		y := it.ProductionYear
		hint.ProductionYear = &y
	}
	if it.RunTimeTicks > 0 {
		t := it.RunTimeTicks
		hint.RunTimeTicks = &t
	}
	if it.IndexNumber > 0 {
		n := it.IndexNumber
		hint.IndexNumber = &n
	}
	if it.ParentIndexNumber > 0 {
		n := it.ParentIndexNumber
		hint.ParentIndexNumber = &n
	}
	hint.PrimaryImageTag = imageTag(it.ImagePath)
	switch it.Type {
	case store.TypeMovie, store.TypeEpisode:
		hint.MediaType = "Video"
	}
	return hint
}

// searchPersonFallback 读取「搜索词等于演员名时一并返回其作品」的兜底开关。
// 默认开启：爆米花/Filmly 这类客户端搜索时不会请求人物，只能靠它把演员
// 的作品带进普通搜索结果；面板「搜索」里可以随时关掉。
func (h *Handler) searchPersonFallback() bool {
	v, err := h.db.GetSetting("search_person_fallback")
	if err != nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "true", "1", "on", "yes":
		return true
	default:
		return false
	}
}

// mediaTypesOnly 去掉 Person，避免 /Search/Hints?IncludeItemTypes=Person
// 时又去 items 表里找根本不存在的人物行。
func mediaTypesOnly(types []string) []string {
	if len(types) == 0 {
		return nil
	}
	out := make([]string, 0, len(types))
	for _, t := range types {
		if !strings.EqualFold(t, "Person") {
			out = append(out, t)
		}
	}
	return out
}

// onlyPersonTypes 判断客户端是不是只要人物（/Items?IncludeItemTypes=Person）。
func onlyPersonTypes(types []string) bool {
	if len(types) == 0 {
		return false
	}
	for _, t := range types {
		if !strings.EqualFold(t, "Person") {
			return false
		}
	}
	return true
}

// queryBoolDefault 解析客户端的布尔 query 参数；空值走默认。
func queryBoolDefault(raw string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return def
	case "true", "1", "yes":
		return true
	case "false", "0", "no":
		return false
	default:
		return def
	}
}
