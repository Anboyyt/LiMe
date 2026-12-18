package api

import (
	"strconv"

	"lime/internal/store"
)

// prefetchExternalForItem 在打开详情/起播前把外部片头片尾库的查询排进后台队列。
// 对单集按整季预取（当前集附近的集优先），电影只查自身；队列有上限且去重。
func (h *Handler) prefetchExternalForItem(it *store.Item) {
	if h == nil || h.prober == nil || it == nil {
		return
	}
	switch it.Type {
	case store.TypeEpisode:
		if it.SeriesID != "" && it.ParentIndexNumber >= 0 {
			h.prober.PrefetchExternalSeason(it.SeriesID, it.ParentIndexNumber, it.IndexNumber, 40)
		}
	case store.TypeMovie:
		h.prober.PrefetchExternalItem(it.ID)
	}
}

// prefetchExternalForItems 给剧集列表批量预取：按季合并成一次查询，
// 最多前 3 季（每季 24 集）和 10 部电影，避免大列表把队列和数据库打满。
func (h *Handler) prefetchExternalForItems(items []*store.Item) {
	if h == nil || h.prober == nil {
		return
	}
	seen := make(map[string]bool, 4)
	seasons := 0
	movies := 0
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Type {
		case store.TypeEpisode:
			if seasons >= 3 || it.SeriesID == "" || it.ParentIndexNumber < 0 {
				continue
			}
			key := it.SeriesID + "|" + strconv.Itoa(it.ParentIndexNumber)
			if seen[key] {
				continue
			}
			seen[key] = true
			seasons++
			h.prober.PrefetchExternalSeason(it.SeriesID, it.ParentIndexNumber, it.IndexNumber, 24)
		case store.TypeMovie:
			if movies >= 10 {
				continue
			}
			movies++
			h.prober.PrefetchExternalItem(it.ID)
		}
	}
}
