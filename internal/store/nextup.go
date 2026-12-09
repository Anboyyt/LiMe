package store

import (
	"database/sql"
	"errors"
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
func (d *DB) NextUp(userID string, limit, start int, seriesID string, libraryIDs []string, maxRating int) ([]*Item, int, error) {
	return d.NextUpQuery(NextUpOptions{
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
func (d *DB) NextUpQuery(opts NextUpOptions) ([]*Item, int, error) {
	if opts.UserID == "" {
		return []*Item{}, 0, nil
	}

	seriesID := strings.TrimSpace(opts.SeriesID)
	parentID := strings.TrimSpace(opts.ParentID)
	libraryIDs := opts.LibraryIDs
	if parentID != "" {
		if it, err := d.GetItem(parentID); err == nil {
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
		} else if lib, err := d.GetLibrary(parentID); err == nil {
			libraryIDs = []string{lib.ID}
		} else {
			return []*Item{}, 0, nil
		}
	}

	query := `
SELECT i.series_id, MAX(p.updated_at)
FROM playstates p
JOIN items i ON i.id = p.item_id
WHERE p.user_id = ?
  AND i.type = 'Episode'
  AND i.series_id <> ''
  AND (p.played = 1 OR p.position_ticks > 0)`
	args := []any{opts.UserID}
	if seriesID != "" {
		query += " AND i.series_id = ?"
		args = append(args, seriesID)
	}
	if len(libraryIDs) > 0 {
		query += " AND i.library_id IN (" + placeholders(len(libraryIDs)) + ")"
		for _, id := range libraryIDs {
			args = append(args, id)
		}
	}
	query += " GROUP BY i.series_id"
	// 指定 SeriesId/ParentId=剧集 时不过滤日期：详情页要能显示老剧的下一集。
	// Jellyfin 的 NextUpDateCutoff 只用于挑选剧集列表，不作用于单剧查询。
	if opts.DateCutoff > 0 && seriesID == "" {
		query += " HAVING MAX(p.updated_at) >= ?"
		args = append(args, opts.DateCutoff)
	}
	query += " ORDER BY MAX(p.updated_at) DESC"

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}

	// 先把剧集列表读完再逐部查下一集：连接只有一条，
	// 在 rows 迭代中发新查询会自己把自己锁死。
	var seriesIDs []string
	for rows.Next() {
		var sid string
		var ts int64
		if err := rows.Scan(&sid, &ts); err != nil {
			rows.Close()
			return nil, 0, err
		}
		seriesIDs = append(seriesIDs, sid)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}

	var ids []string
	for _, sid := range seriesIDs {
		it, err := d.nextEpisodeForSeries(opts.UserID, sid, opts.IncludeResumable, opts.IncludeRewatching)
		if err != nil {
			return nil, 0, err
		}
		if it != nil {
			ids = append(ids, it.ID)
		}
	}

	// 把库权限/家长分级过滤放在分页之前，否则过滤后 total 会变成页大小。
	ids, err = d.filterItemIDs(ids, libraryIDs, opts.MaxRating)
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
	byID, err := d.ItemsByIDs(page)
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

// nextEpisodeForSeries 找一部剧的下一集；没有可看的返回 nil。
// 规则对齐 Jellyfin：
//   - 以最后一次「看完」的集为基准，找它之后第一个没看过的；
//   - 还没看完过任何一集时，从第一集没看过的开始；
//   - IncludeRewatching 时，全看完的剧按最近一次播放继续往后找（重看）。
func (d *DB) nextEpisodeForSeries(userID, seriesID string, includeResumable, includeRewatching bool) (*Item, error) {
	lastKey, hasLast, err := d.lastPlayedKey(seriesID, userID)
	if err != nil {
		return nil, err
	}

	var it *Item
	if hasLast {
		it, err = d.nextEpisode(seriesID, userID, lastKey, true)
	} else {
		it, err = d.nextEpisode(seriesID, userID, 0, true)
	}
	if err != nil {
		return nil, err
	}

	// 全剧看完：没开重看就不出现；开了则按最近一次播放的位置继续。
	if it == nil && includeRewatching {
		rewatchKey, ok, rerr := d.lastRewatchKey(seriesID, userID)
		if rerr != nil {
			return nil, rerr
		}
		if ok {
			it, err = d.nextEpisode(seriesID, userID, rewatchKey, false)
			if err != nil {
				return nil, err
			}
		}
	}
	if it == nil {
		return nil, nil
	}

	// 下一集本身看到一半：官方默认保留（会和继续观看重复）；
	// 面板默认关闭，跳过整部剧，等这一集看完再出现。
	if !includeResumable {
		var pos int64
		perr := d.QueryRow(
			`SELECT COALESCE(position_ticks, 0) FROM playstates WHERE user_id = ? AND item_id = ?`,
			userID, it.ID).Scan(&pos)
		if perr != nil && !errors.Is(perr, sql.ErrNoRows) {
			return nil, perr
		}
		if pos > 0 {
			return nil, nil
		}
	}
	return it, nil
}

// lastPlayedKey 返回最后看完的一集的排序键（季*10000+集）。
func (d *DB) lastPlayedKey(seriesID, userID string) (int64, bool, error) {
	var key int64
	err := d.QueryRow(`
SELECT i.parent_index_number * 10000 + i.index_number
FROM items i
JOIN playstates p ON p.user_id = ? AND p.item_id = i.id
WHERE i.type = 'Episode' AND i.series_id = ?
  AND i.parent_index_number <> 0
  AND p.played = 1
ORDER BY i.parent_index_number DESC, i.index_number DESC
LIMIT 1`, userID, seriesID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return key, err == nil, err
}

// lastRewatchKey 按最近一次播放时间取一集，用于 EnableRewatching。
func (d *DB) lastRewatchKey(seriesID, userID string) (int64, bool, error) {
	var key int64
	err := d.QueryRow(`
SELECT i.parent_index_number * 10000 + i.index_number
FROM items i
JOIN playstates p ON p.user_id = ? AND p.item_id = i.id
WHERE i.type = 'Episode' AND i.series_id = ?
  AND i.parent_index_number <> 0
  AND p.played = 1
ORDER BY p.updated_at DESC
LIMIT 1`, userID, seriesID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return key, err == nil, err
}

// nextEpisode 返回排序键在 afterKey 之后的第一集；afterKey=0 表示从头找。
// unplayedOnly=true 时跳过已看完的集。
func (d *DB) nextEpisode(seriesID, userID string, afterKey int64, unplayedOnly bool) (*Item, error) {
	where := `type = 'Episode' AND series_id = ? AND parent_index_number <> 0`
	args := []any{seriesID}
	if afterKey > 0 {
		where += ` AND parent_index_number * 10000 + index_number > ?`
		args = append(args, afterKey)
	}
	if unplayedOnly {
		where += ` AND NOT EXISTS (
			SELECT 1 FROM playstates p
			WHERE p.user_id = ? AND p.item_id = items.id AND p.played = 1)`
		args = append(args, userID)
	}
	row := d.QueryRow(`SELECT `+itemColumns+` FROM items WHERE `+where+
		` ORDER BY parent_index_number, index_number LIMIT 1`, args...)
	it, err := scanItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return it, err
}

// filterItemIDs 按媒体库和家长分级过滤 ID 列表，保持原顺序。
// 空 libraryIDs 表示不限库；maxRating <= 0 表示不限分级。
func (d *DB) filterItemIDs(ids, libraryIDs []string, maxRating int) ([]string, error) {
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

		rows, err := d.Query(`SELECT id FROM items WHERE `+strings.Join(where, " AND "), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			keep[id] = struct{}{}
		}
		err = rows.Err()
		rows.Close()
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
