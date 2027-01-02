package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"lime/internal/strm"
)

// ReassignOrphanPlaystates 把「已经没有片源、但还留着播放记录」的电影
// 条目的进度迁到同番号的新条目上。归并键从目录改成番号后，旧条目会
// 变成空壳；不迁移的话，已看和续播会跟着丢。
func (d *DB) ReassignOrphanPlaystates(ctx context.Context) (int64, error) {
	rows, err := d.QueryContext(ctx, `
SELECT i.id, i.name FROM items i
WHERE i.type = 'Movie'
  AND EXISTS (SELECT 1 FROM playstates p WHERE p.item_id = i.id)
  AND NOT EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = i.id)`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type orphan struct{ id, name string }
	var list []orphan
	for rows.Next() {
		var o orphan
		if err := rows.Scan(&o.id, &o.name); err != nil {
			return 0, err
		}
		list = append(list, o)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	var moved int64
	for _, o := range list {
		code := strm.Code(o.name)
		if code == "" {
			continue
		}
		var target string
		err := d.QueryRowContext(ctx, `
SELECT i.id FROM items i
WHERE i.type = 'Movie' AND i.id <> ? AND i.name LIKE ?
  AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = i.id)
LIMIT 1`, o.id, code+"%").Scan(&target)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return moved, err
		}
		if err := d.movePlaystates(ctx, o.id, target); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}

func (d *DB) movePlaystates(ctx context.Context, from, to string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := movePlaystatesWith(ctx, tx, from, to); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// movePlaystatesWith 在给定连接/事务上把 from 的播放进度与收藏并到 to。
func movePlaystatesWith(ctx context.Context, e execer, from, to string) error {
	if _, err := e.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, updated_at)
SELECT user_id, ?, position_ticks, played, is_favorite, updated_at
FROM playstates WHERE item_id = ?
ON CONFLICT(user_id, item_id) DO UPDATE SET
  played = MAX(playstates.played, excluded.played),
  position_ticks = CASE
    WHEN excluded.played = 1 THEN 0
    WHEN excluded.position_ticks > playstates.position_ticks THEN excluded.position_ticks
    ELSE playstates.position_ticks END,
  is_favorite = MAX(playstates.is_favorite, excluded.is_favorite),
  updated_at = MAX(playstates.updated_at, excluded.updated_at)`, to, from); err != nil {
		return err
	}
	_, err := e.ExecContext(ctx, `DELETE FROM playstates WHERE item_id = ?`, from)
	return err
}

// CountSources 返回库内片源数量，用于扫描进度估算，避免扫描前再遍历一遍目录。
func (d *DB) CountSources(ctx context.Context, libraryID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `
SELECT COUNT(*) FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ?`, libraryID).Scan(&n)
	return n, err
}

// SourcePathsUnder 返回 strm_path 位于 prefix 目录下的片源路径。
// Linux 上用索引范围查询；Windows 测试路径是反斜杠，退回字符串匹配。
func (d *DB) SourcePathsUnder(ctx context.Context, prefix string) ([]string, error) {
	prefix = strings.TrimRight(filepath.ToSlash(prefix), "/") + "/"
	var (
		rows *sql.Rows
		err  error
	)
	if filepath.Separator == '\\' {
		rows, err = d.QueryContext(ctx, `
SELECT strm_path FROM media_sources
WHERE instr(replace(strm_path, '\', '/'), ?) = 1`, prefix)
	} else {
		// 前缀以 "/" 结尾，把 "/" 递增成 "0" 得到范围上界，能走 idx_media_sources_strm。
		upper := prefix[:len(prefix)-1] + "0"
		rows, err = d.QueryContext(ctx, `
SELECT strm_path FROM media_sources
WHERE strm_path >= ? AND strm_path < ?`, prefix, upper)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// pathsWithinSQL 生成「strm_path 位于 roots 任一目录内」的 SQL 条件。
// roots 为空时返回空串。Linux 用索引范围查询；Windows 测试路径是反斜杠，
// 退回 replace/instr 匹配，和 SourcePathsUnder 保持一致。
func pathsWithinSQL(roots []string) (string, []any) {
	roots = normalizePaths(roots)
	if len(roots) == 0 {
		return "", nil
	}
	var parts []string
	var args []any
	for _, root := range roots {
		prefix := strings.TrimRight(filepath.ToSlash(root), "/") + "/"
		if filepath.Separator == '\\' {
			parts = append(parts, `instr(replace(strm_path, '\', '/'), ?) = 1`)
			args = append(args, prefix)
			continue
		}
		// 前缀以 "/" 结尾，把 "/" 递增成 "0" 得到范围上界，能走 idx_media_sources_strm。
		upper := prefix[:len(prefix)-1] + "0"
		parts = append(parts, `(strm_path >= ? AND strm_path < ?)`)
		args = append(args, prefix, upper)
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// PruneResult 是 PruneItemsOutsidePaths 的清理结果。
type PruneResult struct {
	Sources int
	Items   int
}

// PruneItemsOutsidePaths 清理「片源路径不在当前库路径下」的条目。
// 全量扫描结束后调用：目录从库中移除后，扫描不会再到那个目录里走一遍，
// 但文件还在磁盘上，靠 pruneStaleItems 的 os.Stat 永远删不掉。
// 这里按当前库路径作为边界，先删越界片源，再删因此变空的条目。
//
// 只删「本次确实删掉了片源」的条目，不碰本来就因为云盘文件去重而
// 没有片源的空壳，避免误伤。只动 libraryID 这个库，跨库不受影响。
func (d *DB) PruneItemsOutsidePaths(ctx context.Context, libraryID string, roots []string) (PruneResult, error) {
	var res PruneResult
	inside, insideArgs := pathsWithinSQL(roots)
	if inside == "" {
		return res, nil
	}

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	// 临时表只在当前连接可见；事务结束前一直复用同一个连接。
	for _, q := range []string{
		`CREATE TEMP TABLE IF NOT EXISTS prune_outside_items (id TEXT PRIMARY KEY)`,
		`DELETE FROM prune_outside_items`,
		`CREATE TEMP TABLE IF NOT EXISTS prune_outside_parents (id TEXT PRIMARY KEY)`,
		`DELETE FROM prune_outside_parents`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return res, err
		}
	}

	args := append([]any{libraryID}, insideArgs...)
	if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO prune_outside_items (id)
SELECT DISTINCT ms.item_id
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ? AND ms.strm_path <> '' AND NOT `+inside, args...); err != nil {
		return res, err
	}

	r, err := tx.ExecContext(ctx, `
DELETE FROM media_sources
WHERE item_id IN (SELECT id FROM prune_outside_items)
  AND strm_path <> ''
  AND NOT `+inside, insideArgs...)
	if err != nil {
		return res, err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		res.Sources = int(n)
	}

	// 被删片源的条目如果是单集，先记下它的季/剧，稍后按剩余子项兜底。
	if _, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO prune_outside_parents (id)
SELECT season_id FROM items
WHERE id IN (SELECT id FROM prune_outside_items) AND COALESCE(season_id, '') <> ''
UNION
SELECT series_id FROM items
WHERE id IN (SELECT id FROM prune_outside_items) AND COALESCE(series_id, '') <> ''`); err != nil {
		return res, err
	}

	// 片源删完后，电影/单集为空说明只剩被移除目录的引用，条目一起删。
	r, err = tx.ExecContext(ctx, `
DELETE FROM items
WHERE library_id = ?
  AND id IN (SELECT id FROM prune_outside_items)
  AND NOT EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = items.id)`, libraryID)
	if err != nil {
		return res, err
	}
	if n, _ := r.RowsAffected(); n > 0 {
		res.Items += int(n)
	}

	// 季/剧只在「受影响的父项」里清空壳，别动本来就空的历史条目。
	for _, q := range []string{
		`DELETE FROM items
		  WHERE id IN (SELECT id FROM prune_outside_parents) AND type = 'Season'
		    AND NOT EXISTS (SELECT 1 FROM items e WHERE e.parent_id = items.id)`,
		`DELETE FROM items
		  WHERE id IN (SELECT id FROM prune_outside_parents) AND type = 'Series'
		    AND NOT EXISTS (SELECT 1 FROM items e WHERE e.series_id = items.id AND e.type = 'Episode')`,
	} {
		r, err := tx.ExecContext(ctx, q)
		if err != nil {
			return res, err
		}
		if n, _ := r.RowsAffected(); n > 0 {
			res.Items += int(n)
		}
	}

	for _, q := range []string{
		`DROP TABLE IF EXISTS prune_outside_parents`,
		`DROP TABLE IF EXISTS prune_outside_items`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return res, err
		}
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// DeleteSourceByPath 删除指定 .strm 对应的片源，返回删除前的条目/片源快照。
// 路径不存在时返回 nil, nil。
func (d *DB) DeleteSourceByPath(ctx context.Context, path string) (*DeletedSource, error) {
	ds := &DeletedSource{}
	err := d.QueryRowContext(ctx, `
SELECT ms.item_id, ms.strm_path, ms.drive_id, COALESCE(ms.cloud_file_id, ''), COALESCE(ms.sha1_etag, ''),
       i.library_id, i.type, COALESCE(i.series_id, ''), COALESCE(i.season_id, ''),
       i.index_number, i.parent_index_number, i.name, COALESCE(i.original_title, ''),
       COALESCE(i.tmdb_id, ''), COALESCE(i.image_path, ''), COALESCE(i.backdrop_path, ''),
       COALESCE(i.overview, ''), COALESCE(i.official_rating, ''), COALESCE(i.people, ''),
       COALESCE(i.genres, ''), i.community_rating, i.production_year
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE ms.strm_path = ? LIMIT 1`, path).Scan(
		&ds.ItemID, &ds.StrmPath, &ds.DriveID, &ds.CloudFileID, &ds.SHA1ETag,
		&ds.LibraryID, &ds.ItemType, &ds.SeriesID, &ds.SeasonID,
		&ds.IndexNumber, &ds.ParentIndexNumber, &ds.Name, &ds.OriginalTitle,
		&ds.TmdbID, &ds.ImagePath, &ds.BackdropPath,
		&ds.Overview, &ds.OfficialRating, &ds.People,
		&ds.Genres, &ds.CommunityRating, &ds.ProductionYear,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM media_sources WHERE strm_path = ?`, path); err != nil {
		return nil, err
	}
	return ds, nil
}

// CountSourcesForItem 返回条目还剩几个片源。
func (d *DB) CountSourcesForItem(ctx context.Context, itemID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_sources WHERE item_id = ?`, itemID).Scan(&n)
	return n, err
}

// DeleteItem 删除条目；片源、流信息、播放状态由外键级联清理。
func (d *DB) DeleteItem(ctx context.Context, id string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM items WHERE id = ?`, id)
	return err
}

// CountItemsByParent 返回直接子条目数量（季下的集数）。
func (d *DB) CountItemsByParent(ctx context.Context, parentID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE parent_id = ?`, parentID).Scan(&n)
	return n, err
}

// CountEpisodesBySeries 返回剧集下剩余的单集数量。
func (d *DB) CountEpisodesBySeries(ctx context.Context, seriesID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE series_id = ? AND type = ?`, seriesID, TypeEpisode).Scan(&n)
	return n, err
}

// DeleteSeriesTree 删除剧集及其所有季/集条目；只应在没有单集时调用。
func (d *DB) DeleteSeriesTree(ctx context.Context, seriesID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM items WHERE id = ? OR series_id = ?`, seriesID, seriesID)
	return err
}

// DeleteEntry 删除运维面板里手动移除的整个条目。
// 只删 LiMe 数据库，不动 STRM/网盘；下次扫描看到文件会重新入库。
// 电影/单集删自己；单集变空时顺手清空季/剧；季删整季；剧删整棵。
func (d *DB) DeleteEntry(ctx context.Context, id string) (int, error) {
	it, err := d.GetItem(ctx, id)
	if err != nil {
		return 0, err
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	n, err := deleteEntryTx(ctx, tx, it)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

func deleteEntryTx(ctx context.Context, e execer, it *Item) (int, error) {
	seriesID := it.SeriesID
	seasonID := it.SeasonID
	if it.Type == TypeSeason {
		if seriesID == "" {
			seriesID = it.ParentID
		}
		seasonID = it.ID
	}

	n := 0
	add := func(query string, args ...any) error {
		res, err := e.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		rows, _ := res.RowsAffected()
		n += int(rows)
		return nil
	}

	switch it.Type {
	case TypeSeries:
		// 正常扫描写入的季/集都带 series_id；parent_id 分支兼容早期数据。
		if err := deleteSeriesTreeTx(ctx, e, it.ID, &n); err != nil {
			return 0, err
		}
	case TypeSeason:
		if err := add(`DELETE FROM items WHERE parent_id = ?`, seasonID); err != nil {
			return 0, err
		}
		if err := add(`DELETE FROM items WHERE id = ?`, seasonID); err != nil {
			return 0, err
		}
		if seriesID != "" {
			empty, err := noEpisodesLeft(ctx, e, seriesID)
			if err != nil {
				return 0, err
			}
			if empty {
				if err := deleteSeriesTreeTx(ctx, e, seriesID, &n); err != nil {
					return 0, err
				}
			}
		}
	case TypeEpisode:
		if err := add(`DELETE FROM items WHERE id = ?`, it.ID); err != nil {
			return 0, err
		}
		if seasonID != "" {
			empty, err := noEpisodesInSeason(ctx, e, seasonID)
			if err != nil {
				return 0, err
			}
			if empty {
				if err := add(`DELETE FROM items WHERE id = ? AND type = 'Season'`, seasonID); err != nil {
					return 0, err
				}
			}
		}
		if seriesID != "" {
			empty, err := noEpisodesLeft(ctx, e, seriesID)
			if err != nil {
				return 0, err
			}
			if empty {
				if err := deleteSeriesTreeTx(ctx, e, seriesID, &n); err != nil {
					return 0, err
				}
			}
		}
	default:
		if err := add(`DELETE FROM items WHERE id = ?`, it.ID); err != nil {
			return 0, err
		}
	}
	return n, nil
}

func deleteSeriesTreeTx(ctx context.Context, e execer, seriesID string, n *int) error {
	steps := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM items WHERE id = ? OR series_id = ?`, []any{seriesID, seriesID}},
		{`DELETE FROM items WHERE type = 'Episode' AND parent_id IN
			(SELECT id FROM items WHERE parent_id = ? AND type = 'Season')`, []any{seriesID}},
		{`DELETE FROM items WHERE parent_id = ? AND type = 'Season'`, []any{seriesID}},
	}
	for _, step := range steps {
		res, err := e.ExecContext(ctx, step.query, step.args...)
		if err != nil {
			return err
		}
		rows, _ := res.RowsAffected()
		*n += int(rows)
	}
	return nil
}

func noEpisodesLeft(ctx context.Context, e execer, seriesID string) (bool, error) {
	var n int
	if err := e.QueryRowContext(ctx, `
SELECT COUNT(*) FROM items
WHERE type = 'Episode' AND (
  series_id = ? OR parent_id IN (SELECT id FROM items WHERE parent_id = ? AND type = 'Season')
)`, seriesID, seriesID).Scan(&n); err != nil {
		return false, err
	}
	return n == 0, nil
}

func noEpisodesInSeason(ctx context.Context, e execer, seasonID string) (bool, error) {
	var n int
	if err := e.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE type = 'Episode' AND parent_id = ?`, seasonID).Scan(&n); err != nil {
		return false, err
	}
	return n == 0, nil
}

// StaleItemsWithSources 返回库内 updated_at < before 的条目及其片源路径。
// 全量扫描用它做安全清理：调用方确认所有路径都不存在后才删除条目，
// 避免文件临时不可读时误删条目和播放进度。
func (d *DB) StaleItemsWithSources(ctx context.Context, libraryID string, before int64) (map[string][]string, error) {
	rows, err := d.QueryContext(ctx, `
SELECT i.id, COALESCE(ms.strm_path, '')
FROM items i
LEFT JOIN media_sources ms ON ms.item_id = i.id
WHERE i.library_id = ? AND i.updated_at < ?
GROUP BY i.id, ms.strm_path`, libraryID, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string][]string)
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		paths, ok := out[id]
		if !ok {
			paths = []string{}
		}
		if path != "" {
			paths = append(paths, path)
		}
		out[id] = paths
	}
	return out, rows.Err()
}

// PurgeOrphanItemsInLibrary 清理指定库里没有任何片源的电影，以及因此变空的季/剧。
// 扫描结束时调用：同一个云盘文件被多份 STRM 引用时，片源去重会把旧
// 条目的片源删掉，留着它就会变成「有详情页和海报、没有视频链接」的空壳。
// 单集空壳在 upsertMediaSource 去重时已当场清掉，这里再兜底收尾空季/空剧，
// 以及历史遗留的电影/单集空壳。只动指定库；本库片源表为空时跳过，
// 避免挂载异常时把整库清空。
func (d *DB) PurgeOrphanItemsInLibrary(ctx context.Context, libraryID string, allowEmpty ...bool) (int, error) {
	allow := len(allowEmpty) > 0 && allowEmpty[0]
	if !allow {
		var sources int
		if err := d.QueryRowContext(ctx, `
SELECT COUNT(*) FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ?`, libraryID).Scan(&sources); err != nil {
			return 0, err
		}
		if sources == 0 {
			return 0, nil
		}
	}

	total := 0
	steps := []string{
		`DELETE FROM items WHERE library_id = ? AND type IN ('Movie', 'Episode')
 AND NOT EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = items.id)`,
		`DELETE FROM items WHERE library_id = ? AND type = 'Season'
 AND NOT EXISTS (SELECT 1 FROM items e WHERE e.parent_id = items.id)`,
		`DELETE FROM items WHERE library_id = ? AND type = 'Series'
 AND NOT EXISTS (SELECT 1 FROM items e WHERE e.series_id = items.id AND e.type = 'Episode')`,
	}
	for _, q := range steps {
		res, err := d.ExecContext(ctx, q, libraryID)
		if err != nil {
			return total, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += int(n)
		}
	}
	return total, nil
}

// PurgeOrphanItems 清理没有任何片源的电影/单集，以及因此变空的季和剧。
// 正常删除由实时监控/扫描负责；这里兜底历史版本留下的空壳。
// 片源表为空时直接跳过，避免挂载异常时把整库清空。
func (d *DB) PurgeOrphanItems(ctx context.Context) (int, error) {
	var sources int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_sources`).Scan(&sources); err != nil {
		return 0, err
	}
	if sources == 0 {
		return 0, nil
	}

	steps := []struct{ check, del string }{
		{`SELECT 1 FROM items WHERE type IN ('Movie', 'Episode')
		 AND NOT EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = items.id) LIMIT 1`,
			`DELETE FROM items WHERE type IN ('Movie', 'Episode')
		 AND NOT EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = items.id)`},
		{`SELECT 1 FROM items WHERE type = 'Season'
		 AND NOT EXISTS (SELECT 1 FROM items e WHERE e.parent_id = items.id) LIMIT 1`,
			`DELETE FROM items WHERE type = 'Season'
		 AND NOT EXISTS (SELECT 1 FROM items e WHERE e.parent_id = items.id)`},
		{`SELECT 1 FROM items WHERE type = 'Series'
		 AND NOT EXISTS (SELECT 1 FROM items e WHERE e.series_id = items.id) LIMIT 1`,
			`DELETE FROM items WHERE type = 'Series'
		 AND NOT EXISTS (SELECT 1 FROM items e WHERE e.series_id = items.id)`},
	}
	total := 0
	for _, step := range steps {
		// 先只读确认有孤儿再写：全表扫描不拿写锁，避免启动时堵住播放进度/活动写入。
		var one int
		err := d.QueryRowContext(ctx, step.check).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return total, err
		}
		res, err := d.ExecContext(ctx, step.del)
		if err != nil {
			return total, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += int(n)
		}
	}
	return total, nil
}
