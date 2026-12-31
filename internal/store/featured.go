package store

import "context"

// HeroCandidates 返回首页大图候选：最近入库、且已经下载了背景图的电影/剧集。
//
// 首页大图是 16:9 的满屏图，2:3 海报铺上去只会露出中间一条，所以直接在
// SQL 里排除没有 backdrop_path 的条目——"没有就换下一条"在候选池阶段完成，
// 前端不会先选中一张没有大图的片子再回退。
//
// 先按 created_at 倒序取最近 500 条，再按媒体库轮转取样：一次批量入库
// 几百部同一个分类时，首页不会连续几天都只推荐同一类片。
func (d *DB) HeroCandidates(ctx context.Context, limit int) ([]*Item, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	// 走 (created_at DESC, type) 覆盖索引：按时间倒序扫描时先用索引列
	// 跳过单集/季，只对电影/剧集回表检查 backdrop_path，避免旧计划扫
	// 7800+ 行整条条目（含 Overview/People 大字段）。候选池只取 id 和
	// 库 ID 做轮转，最终只回表这 limit 条。
	rows, err := d.QueryContext(ctx, `
SELECT id, library_id
FROM items INDEXED BY idx_items_created_type
WHERE type IN (?, ?)
  AND backdrop_path IS NOT NULL AND backdrop_path <> ''
ORDER BY created_at DESC
LIMIT 500`, TypeMovie, TypeSeries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := make([]*Item, 0, 500)
	for rows.Next() {
		var id, libID string
		if err := rows.Scan(&id, &libID); err != nil {
			return nil, err
		}
		candidates = append(candidates, &Item{ID: id, LibraryID: libID})
	}
	err = rows.Err()
	if err != nil {
		return nil, err
	}
	picked := pickByLibrary(candidates, limit)
	if len(picked) == 0 {
		return []*Item{}, nil
	}
	ids := make([]string, 0, len(picked))
	for _, it := range picked {
		ids = append(ids, it.ID)
	}
	byID, err := d.ItemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*Item, 0, len(ids))
	for _, id := range ids {
		if it, ok := byID[id]; ok {
			out = append(out, it)
		}
	}
	return out, nil
}

// pickByLibrary 按库轮转取样，在保持时间倒序的前提下尽量让多个库都露面。
// 组内顺序不变；第一轮每个库取一条，不够再第二轮。
func pickByLibrary(items []*Item, limit int) []*Item {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	groups := make(map[string][]*Item, 8)
	order := make([]string, 0, 8)
	for _, it := range items {
		if _, ok := groups[it.LibraryID]; !ok {
			order = append(order, it.LibraryID)
		}
		groups[it.LibraryID] = append(groups[it.LibraryID], it)
	}

	out := make([]*Item, 0, limit)
	for len(out) < limit {
		progressed := false
		for _, lib := range order {
			g := groups[lib]
			if len(g) == 0 {
				continue
			}
			out = append(out, g[0])
			groups[lib] = g[1:]
			progressed = true
			if len(out) >= limit {
				break
			}
		}
		if !progressed {
			break
		}
	}
	return out
}
