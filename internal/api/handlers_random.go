package api

import (
	"net/http"
	"strconv"
	"strings"

	"lime/internal/store"
)

// webRandom 是「今晚看什么」抽片机 / 盲盒的候选接口。
// GET /web/api/random?libraryId=&type=&genre=&yearFrom=&yearTo=&minRating=&exclude=a,b&limit=9
// 返回随机排列的若干条候选，第一条就是本次结果，其余给老虎机滚动动画用。
func (h *Handler) webRandom(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()

	f := store.RandomFilter{
		Type:       normalizeRandomType(q.Get("type")),
		Genre:      strings.TrimSpace(q.Get("genre")),
		YearFrom:   funAtoi(q.Get("yearFrom"), 1900, 2100),
		YearTo:     funAtoi(q.Get("yearTo"), 1900, 2100),
		MinRating:  funAtof(q.Get("minRating"), 0, 10),
		ExcludeIDs: funSplitCSV(q.Get("exclude"), 60),
	}
	if f.YearFrom > 0 && f.YearTo > 0 && f.YearFrom > f.YearTo {
		f.YearFrom, f.YearTo = f.YearTo, f.YearFrom
	}

	if libID := strings.TrimSpace(q.Get("libraryId")); libID != "" && libID != "all" {
		if !h.canAccessLibrary(ctx, user, libID) {
			writeError(w, http.StatusNotFound, "library not found")
			return
		}
		f.LibraryIDs = []string{libID}
	} else {
		ids, all, err := h.allowedLibraries(ctx, user)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "load library access failed")
			return
		}
		if !all {
			f.LibraryIDs = ids
		}
	}

	limit := funAtoi(q.Get("limit"), 1, 24)
	if limit == 0 {
		limit = 9
	}
	items, err := h.db.RandomItems(ctx, f, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "random pick failed")
		return
	}
	// 分级限制兜底：过滤掉当前用户不能看的条目。
	visible := make([]*store.Item, 0, len(items))
	for _, it := range items {
		if ratingAllowed(user, it) {
			visible = append(visible, it)
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"Items": h.itemsToDto(r, user, visible)})
}

func normalizeRandomType(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "movie", "movies", "电影":
		return store.TypeMovie
	case "series", "tv", "tvshows", "剧集":
		return store.TypeSeries
	}
	return ""
}

// funAtoi 解析整数并夹到 [lo, hi]；空串或非法值返回 0，调用方按「不限」处理。
func funAtoi(v string, lo, hi int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

func funAtof(v string, lo, hi float64) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0
	}
	if f < lo {
		return lo
	}
	if f > hi {
		return hi
	}
	return f
}

// funSplitCSV 按逗号切分并去重，最多保留 max 项，避免超长 exclude 拖慢 SQL。
func funSplitCSV(v string, max int) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	seen := make(map[string]bool, 16)
	out := make([]string, 0, 16)
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if max > 0 && len(out) >= max {
			break
		}
	}
	return out
}
