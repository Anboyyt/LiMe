package store

import (
	"context"
	"database/sql"
	"strings"
)

// NextUpOptions 是 /Shows/NextUp 的查询参数。
type NextUpOptions struct {
	UserID            string
	Limit             int
	Start             int
	SeriesID          string
	ParentID          string
	LibraryIDs        []string
	MaxRating         int
	IncludeResumable  bool  // 下一集看到一半时是否仍返回（Jellyfin enableResumable）
	IncludeRewatching bool  // 全看完的剧是否按最近一次播放继续重看
	DateCutoff        int64 // 只看最后观看时间 >= 该 Unix 秒的剧；0 表示不限
}

// NextUp 保留旧签名，默认按 Jellyfin 的 enableResumable=true 行为。
func (d *DB) NextUp(ctx context.Context, userID string, limit, start int, seriesID string, libraryIDs []string, maxRating int) ([]*Item, int, error) {
	return d.NextUpQuery(ctx, NextUpOptions{
		UserID:           userID,
		Limit:            limit,
		Start:            start,
		SeriesID:         seriesID,
		LibraryIDs:       libraryIDs,
		MaxRating:        maxRating,
		IncludeResumable: true,
	})
}

// NextUpQuery 返回每个看过的剧集「接下来该看的一集」，按最近播放倒序。
// 只看上一集已看完的剧；IncludeResumable=false 时，下一集若有播放进度
// 就跳过整部剧，避免和「继续观看」出现同一条目。
//
// 以前逐部剧调用 nextEpisodeForSeries，每部 2~5 条 SQL，看过的剧一多首页
// 就要几百次查询。现在用两条批量 SQL 算完所有剧的下一集（重看分支只在
// 开启且确实有剧全看完时再跑一条），顺序与语义保持不变。
// NextUpQuery 计算下一集列表，SQL 全部随 ctx 取消。
func (d *DB) NextUpQuery(ctx context.Context, opts NextUpOptions) ([]*Item, int, error) {
	if opts.UserID == "" {
		return []*Item{}, 0, nil
	}

	seriesID := strings.TrimSpace(opts.SeriesID)
	parentID := strings.TrimSpace(opts.ParentID)
	libraryIDs := opts.LibraryIDs
	if parentID != "" {
		if it, err := d.getItem(ctx, parentID); err == nil {
			switch it.Type {
			case TypeSeries:
				seriesID = it.ID
			case TypeSeason, TypeEpisode:
				if it.SeriesID != "" {
					seriesID = it.SeriesID
				} else {
					return []*Item{}, 0, nil
				}
			default:
				if it.LibraryID != "" {
					libraryIDs = []string{it.LibraryID}
				}
			}
		} else if lib, err := d.getLibrary(ctx, parentID); err == nil {
			libraryIDs = []string{lib.ID}
		} else {
			return []*Item{}, 0, nil
		}
	}

	// watched：看过的剧按最近播放倒序；lastk：每部剧最后看完一集的排序键。
	// 相关子查询借助 idx_items_series_season_ep 取第一个「未看完且在 lastk
	// 之后」的集；没有看完过任何一集（lastk 为空）时从头取。
	query := `
WITH watched AS (
  SELECT p.series_id AS sid, MAX(p.updated_at) AS last_at
  FROM playstates p INDEXED BY idx_playstates_user_updated
  WHERE p.user_id = ?
    AND p.item_type = 'Episode'
    AND p.series_id <> ''
    AND (p.played = 1 OR p.position_ticks > 0)`
	args := []any{opts.UserID}
	if seriesID != "" {
		query += "\n    AND p.series_id = ?"
		args = append(args, seriesID)
	}
	if len(libraryIDs) > 0 {
		query += "\n    AND p.library_id IN (" + placeholders(len(libraryIDs)) + ")"
		for _, id := range libraryIDs {
			args = append(args, id)
		}
	}
	query += `
  GROUP BY p.series_id`
	// 指定 SeriesId/ParentId=剧集 时不过滤日期：详情页要能显示老剧的下一集。
	// Jellyfin 的 NextUpDateCutoff 只用于挑选剧集列表，不作用于单剧查询。
	if opts.DateCutoff > 0 && seriesID == "" {
		query += `
  HAVING MAX(p.updated_at) >= ?`
		args = append(args, opts.DateCutoff)
	}
	args = append(args, opts.UserID) // lastk 的 p.user_id
	query += `
),
lastk AS (
  SELECT i.series_id AS sid, MAX(i.parent_index_number * 10000 + i.index_number) AS k
  FROM items i
  JOIN playstates p ON p.user_id = ? AND p.item_id = i.id
  WHERE p.played = 1
    AND i.type = 'Episode'
    AND i.parent_index_number <> 0
    AND i.series_id IN (SELECT sid FROM watched)
  GROUP BY i.series_id
)
SELECT w.sid,
  (SELECT it.id
   FROM items it
   WHERE it.series_id = w.sid
     AND it.type = 'Episode'
     AND it.parent_index_number <> 0
     AND (lk.k IS NULL OR it.parent_index_number * 10000 + it.index_number > lk.k)
     AND NOT EXISTS (
       SELECT 1 FROM playstates p2
       WHERE p2.user_id = ? AND p2.item_id = it.id AND p2.played = 1
     )
   ORDER BY it.parent_index_number, it.index_number
   LIMIT 1) AS next_id
FROM watched w
LEFT JOIN lastk lk ON lk.sid = w.sid
ORDER BY w.last_at DESC`
	args = append(args, opts.UserID)

	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var seriesOrder []string
	nextBySeries := make(map[string]string)
	for rows.Next() {
		var sid string
		var nextID sql.NullString
		if err := rows.Scan(&sid, &nextID); err != nil {
			return nil, 0, err
		}
		seriesOrder = append(seriesOrder, sid)
		if nextID.Valid && nextID.String != "" {
			nextBySeries[sid] = nextID.String
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	// 全剧看完：没开重看就不出现；开了则按最近一次播放的位置继续。
	if opts.IncludeRewatching {
		var missing []string
		for _, sid := range seriesOrder {
			if nextBySeries[sid] == "" {
				missing = append(missing, sid)
			}
		}
		if len(missing) > 0 {
			if err := d.rewatchNextEpisodes(ctx, opts.UserID, missing, nextBySeries); err != nil {
				return nil, 0, err
			}
		}
	}

	ids := make([]string, 0, len(seriesOrder))
	for _, sid := range seriesOrder {
		if id := nextBySeries[sid]; id != "" {
			ids = append(ids, id)
		}
	}

	// 下一集本身看到一半：官方默认保留（会和继续观看重复）；
	// 面板默认关闭，跳过整部剧，等这一集看完再出现。
	if !opts.IncludeResumable && len(ids) > 0 {
		states, err := d.playstates(ctx, opts.UserID, ids)
		if err != nil {
			return nil, 0, err
		}
		kept := ids[:0]
		for _, id := range ids {
			if st, ok := states[id]; !ok || st.PositionTicks <= 0 {
				kept = append(kept, id)
			}
		}
		ids = kept
	}

	// 把库权限/家长分级过滤放在分页之前，否则过滤后 total 会变成页大小。
	ids, err = d.filterItemIDs(ctx, ids, libraryIDs, opts.MaxRating)
	if err != nil {
		return nil, 0, err
	}

	total := len(ids)
	start := opts.Start
	if start < 0 {
		start = 0
	}
	if start >= total {
		return []*Item{}, total, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 25
	}
	end := start + limit
	if end > total {
		end = total
	}

	page := ids[start:end]
	byID, err := d.itemsByIDs(ctx, page)
	if err != nil {
		return nil, 0, err
	}
	items := make([]*Item, 0, len(page))
	for _, id := range page {
		if it, ok := byID[id]; ok {
			items = append(items, it)
		}
	}
	return items, total, nil
}

// rewatchNextEpisodes 给全看完的剧按最近一次播放的集往后找下一集
// （不要求未看完），结果写入 out。批量查询，单次最多 400 部剧。
func (d *DB) rewatchNextEpisodes(ctx context.Context, userID string, seriesIDs []string, out map[string]string) error {
	const chunk = 400
	for start := 0; start < len(seriesIDs); start += chunk {
		end := start + chunk
		if end > len(seriesIDs) {
			end = len(seriesIDs)
		}
		part := seriesIDs[start:end]

		query := `
WITH rw AS (
  SELECT i.series_id AS sid,
         i.parent_index_number * 10000 + i.index_number AS k,
         ROW_NUMBER() OVER (PARTITION BY i.series_id ORDER BY p.updated_at DESC) AS rn
  FROM items i
  JOIN playstates p ON p.user_id = ? AND p.item_id = i.id
  WHERE p.played = 1
    AND i.type = 'Episode'
    AND i.parent_index_number <> 0
    AND i.series_id IN (` + placeholders(len(part)) + `)
)
SELECT r.sid,
  (SELECT it.id
   FROM items it
   WHERE it.series_id = r.sid
     AND it.type = 'Episode'
     AND it.parent_index_number <> 0
     AND it.parent_index_number * 10000 + it.index_number > r.k
   ORDER BY it.parent_index_number, it.index_number
   LIMIT 1) AS next_id
FROM rw r
WHERE r.rn = 1`
		args := make([]any, 0, len(part)+1)
		args = append(args, userID)
		for _, sid := range part {
			args = append(args, sid)
		}
		rows, err := d.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sid string
			var nextID sql.NullString
			if err := rows.Scan(&sid, &nextID); err != nil {
				return err
			}
			if nextID.Valid && nextID.String != "" {
				out[sid] = nextID.String
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// filterItemIDs 按媒体库和家长分级过滤 ID 列表，保持原顺序。
// 空 libraryIDs 表示不限库；maxRating <= 0 表示不限分级。
func (d *DB) filterItemIDs(ctx context.Context, ids, libraryIDs []string, maxRating int) ([]string, error) {
	if len(ids) == 0 || (len(libraryIDs) == 0 && maxRating <= 0) {
		return ids, nil
	}

	keep := make(map[string]struct{}, len(ids))
	const chunk = 2000
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]

		where := []string{"id IN (" + placeholders(len(part)) + ")"}
		args := make([]any, 0, len(part)+len(libraryIDs)+1)
		for _, id := range part {
			args = append(args, id)
		}
		if len(libraryIDs) > 0 {
			where = append(where, "library_id IN ("+placeholders(len(libraryIDs))+")")
			for _, id := range libraryIDs {
				args = append(args, id)
			}
		}
		if maxRating > 0 {
			where = append(where, "(rating_score = 0 OR rating_score <= ?)")
			args = append(args, maxRating)
		}

		rows, err := d.QueryContext(ctx, `SELECT id FROM items WHERE `+strings.Join(where, " AND "), args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			keep[id] = struct{}{}
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}

	out := ids[:0]
	for _, id := range ids {
		if _, ok := keep[id]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}
