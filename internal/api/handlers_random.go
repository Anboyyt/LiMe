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
		Type:           normalizeRandomType(q.Get("type")),
		Genre:          strings.TrimSpace(q.Get("genre")),
		YearFrom:       funAtoi(q.Get("yearFrom"), 1900, 2100),
		YearTo:         funAtoi(q.Get("yearTo"), 1900, 2100),
		MinRating:      funAtof(q.Get("minRating"), 0, 10),
		MaxRatingScore: user.MaxParentalRating, // 0 表示不限分级
		ExcludeIDs:     funSplitCSV(q.Get("exclude"), 60),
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
	// 家长分级已经下推到 RandomFilter 的 SQL 里，这里只用随机补抽兜底
	// 重复 / 过期数据，保证受限账号也能抽满候选，老虎机动画转得起来。
	visible, err := h.randomVisibleItems(r, user, f, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "random pick failed")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"Items": h.itemsToDto(r, user, visible)})
}

// randomVisibleItems 抽 limit 条当前用户可见的条目；最多补抽 3 轮。
func (h *Handler) randomVisibleItems(r *http.Request, user *store.User, f store.RandomFilter, limit int) ([]*store.Item, error) {
	ctx := r.Context()
	seen := make(map[string]bool, len(f.ExcludeIDs)+limit)
	excluded := append([]string(nil), f.ExcludeIDs...)
	for _, id := range excluded {
		seen[id] = true
	}
	visible := make([]*store.Item, 0, limit)
	for attempt := 0; attempt < 3 && len(visible) < limit; attempt++ {
		want := limit - len(visible)
		if want < 3 {
			want = 3
		}
		if want > 24 {
			want = 24
		}
		ff := f
		ff.ExcludeIDs = excluded
		items, err := h.db.RandomItems(ctx, ff, want)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			if seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			excluded = append(excluded, it.ID)
			if ratingAllowed(user, it) {
				visible = append(visible, it)
			}
		}
		// 本轮候选已经被库里的条目全部给完了，再抽也是空。
		if len(items) < want {
			break
		}
	}
	return visible, nil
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
