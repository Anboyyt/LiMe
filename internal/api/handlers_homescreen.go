package api

import (
	"net/http"
	"time"

	"lime/internal/dto"
	"lime/internal/store"
)

// HomeScreen Sections 兼容层。
//
// Jellyfin 的「Modular Home Screen」由 IAmParadox27 的插件提供，Flow 等客户端
// 会先请求 /HomeScreen/Meta 判断插件是否存在，再拉 /HomeScreen/Sections 和
// /HomeScreen/Section/{sectionType}。没有这套接口时 Flow 会退回默认布局
// （只有媒体库和最近添加），首页的沉浸式推荐大图不会出现。
//
// 这里按插件公开的响应结构实现一个最小子集：Meta + Sections + Section 内容。

// homeScreenSectionInfo 对应插件的 HomeScreenSectionInfo。
// Flow 的 SectionInfoDto 只读 Section / DisplayText / AdditionalData /
// ViewMode / OriginalPayload；ViewMode 必须是 Portrait、Landscape、Square、
// Small 之一（没有 Immersive），写成未知值会让客户端整段反序列化失败。
type homeScreenSectionInfo struct {
	Section         string  `json:"Section"`
	DisplayText     string  `json:"DisplayText"`
	AdditionalData  *string `json:"AdditionalData"`
	ViewMode        string  `json:"ViewMode"`
	OriginalPayload any     `json:"OriginalPayload"`
}

func (h *Handler) homeScreenMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"Enabled":           true,
		"AllowUserOverride": true,
		"PaginationEnabled": false,
		"NumResultsPerPage": 0,
	})
}

func (h *Handler) homeScreenSections(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}

	sections := []homeScreenSectionInfo{
		{Section: "RecentlyAddedMovies", DisplayText: "最近添加", ViewMode: "Landscape"},
		{Section: "ContinueWatching", DisplayText: "继续观看", ViewMode: "Landscape"},
		{Section: "NextUp", DisplayText: "接下来观看", ViewMode: "Landscape"},
		{Section: "MyMedia", DisplayText: "媒体库", ViewMode: "Landscape"},
	}

	writeJSON(w, http.StatusOK, homeScreenSectionsResult{
		Items:            sections,
		TotalRecordCount: len(sections),
		StartIndex:       0,
	})
}

type homeScreenSectionsResult struct {
	Items            []homeScreenSectionInfo `json:"Items"`
	TotalRecordCount int                     `json:"TotalRecordCount"`
	StartIndex       int                     `json:"StartIndex"`
}

func (h *Handler) homeScreenSection(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}

	allowed, all, err := h.allowedLibraries(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	var libIDs []string
	if !all {
		libIDs = allowed
	}

	items := []*dto.BaseItemDto{}
	switch r.PathValue("sectionType") {
	case "RecentlyAddedMovies":
		q := store.ItemQuery{
			Recursive:  true,
			Types:      []string{store.TypeMovie},
			LibraryIDs: libIDs,
			SortBy:     []string{"DateCreated"},
			Descending: true,
			Limit:      20,
		}
		applyRatingLimit(user, &q)
		rows, _, err := h.db.QueryItems(r.Context(), q)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		items = h.itemsToDto(r, user, filterByRating(user, rows))

	case "ContinueWatching":
		ids, _, err := h.db.ResumeItemIDs(r.Context(), user.ID, nil, libIDs, maxRatingOf(user), 12, 0, "")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		byID, err := h.db.ItemsByIDs(r.Context(), ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		rows := make([]*store.Item, 0, len(ids))
		for _, id := range ids {
			if it, ok := byID[id]; ok {
				rows = append(rows, it)
			}
		}
		if direct := h.resolveDirectURLs(r, rows); len(direct) > 0 {
			r = r.WithContext(withDirectURLs(r.Context(), direct))
		}
		items = h.itemsToDto(r, user, rows)

	case "NextUp":
		v := r.URL.Query()
		includeResumable := queryBoolDefault(v.Get("EnableResumable"), h.nextUpIncludeResumable())
		includeRewatching := queryBoolDefault(v.Get("EnableRewatching"), false)
		cutoff := parseNextUpCutoff(v.Get("NextUpDateCutoff"))
		if cutoff == 0 {
			if days := h.nextUpLookbackDays(); days > 0 {
				cutoff = time.Now().AddDate(0, 0, -days).Unix()
			}
		}
		rows, _, err := h.db.NextUpQuery(r.Context(), store.NextUpOptions{
			UserID:            user.ID,
			Limit:             12,
			LibraryIDs:        libIDs,
			MaxRating:         maxRatingOf(user),
			IncludeResumable:  includeResumable,
			IncludeRewatching: includeRewatching,
			DateCutoff:        cutoff,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if direct := h.resolveDirectURLs(r, rows); len(direct) > 0 {
			r = r.WithContext(withDirectURLs(r.Context(), direct))
		}
		items = h.itemsToDto(r, user, rows)

	case "MyMedia":
		views, err := h.libraryViews(user)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		items = filterViewsByAccess(views, allowed, all)
	}

	writeJSON(w, http.StatusOK, dto.QueryResult{
		Items:            items,
		TotalRecordCount: len(items),
		StartIndex:       0,
	})
}
