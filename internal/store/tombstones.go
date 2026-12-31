package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"lime/internal/strm"
)

// DeletedSource 是 DeleteSourceByPath 返回的删除前快照。
// 最后一个片源被删除时，扫描器用它记 tombstone，保住播放记录和本地元数据。
type DeletedSource struct {
	LibraryID         string
	ItemID            string
	ItemType          string
	StrmPath          string
	DriveID           string
	CloudFileID       string
	SHA1ETag          string
	Name              string
	OriginalTitle     string
	TmdbID            string
	SeriesID          string
	SeasonID          string
	IndexNumber       int
	ParentIndexNumber int
	ImagePath         string
	BackdropPath      string
	Overview          string
	OfficialRating    string
	People            string
	Genres            string
	CommunityRating   float64
	ProductionYear    int
}

// RecordSourceTombstone 把条目的播放记录/本地元数据快照进 tombstone。
// 必须在删除条目之前调用，否则播放记录会被外键级联删掉。
func (d *DB) RecordSourceTombstone(ctx context.Context, ds *DeletedSource) error {
	if ds == nil || ds.ItemID == "" {
		return nil
	}
	code := strm.Code(ds.StrmPath)
	if code == "" {
		code = strm.Code(ds.Name)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
INSERT INTO source_tombstones (
  library_id, item_id, item_type, strm_path, drive_id, cloud_file_id, sha1_etag,
  name, original_title, tmdb_id, code, series_id, season_id,
  index_number, parent_index_number, image_path, backdrop_path, overview,
  official_rating, people, genres, community_rating, production_year, removed_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ds.LibraryID, ds.ItemID, ds.ItemType, ds.StrmPath, ds.DriveID, ds.CloudFileID, ds.SHA1ETag,
		ds.Name, ds.OriginalTitle, ds.TmdbID, code, ds.SeriesID, ds.SeasonID,
		ds.IndexNumber, ds.ParentIndexNumber, ds.ImagePath, ds.BackdropPath, ds.Overview,
		ds.OfficialRating, ds.People, ds.Genres, ds.CommunityRating, ds.ProductionYear,
		time.Now().Unix())
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO tombstone_playstates (tombstone_id, user_id, position_ticks, played, is_favorite, updated_at)
SELECT ?, user_id, position_ticks, played, is_favorite, updated_at
FROM playstates WHERE item_id = ?`, id, ds.ItemID); err != nil {
		return err
	}
	return tx.Commit()
}

type tombstoneRow struct {
	id                                                                                int64
	oldItemID, itemType, driveID, cloudFileID, sha1, tmdbID, code, seriesID, seasonID string
	index, parentIndex                                                                int
}

// ResolveTombstones 尝试把 tombstone 的播放记录/本地元数据迁到重新入库的条目。
// 找到匹配目标就迁移并删掉 tombstone；找不到就保留，等以后再试。
func (d *DB) ResolveTombstones(ctx context.Context) (int, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, item_id, item_type, drive_id, cloud_file_id, sha1_etag,
       tmdb_id, code, series_id, season_id, index_number, parent_index_number
FROM source_tombstones ORDER BY id`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var list []tombstoneRow
	for rows.Next() {
		var t tombstoneRow
		if err := rows.Scan(&t.id, &t.oldItemID, &t.itemType, &t.driveID, &t.cloudFileID, &t.sha1,
			&t.tmdbID, &t.code, &t.seriesID, &t.seasonID, &t.index, &t.parentIndex); err != nil {
			return 0, err
		}
		list = append(list, t)
	}
	err = rows.Err()
	if err != nil {
		return 0, err
	}

	resolved := 0
	for _, t := range list {
		target, err := d.tombstoneTarget(ctx, t)
		if err != nil {
			return resolved, err
		}
		if target == "" {
			continue
		}
		if err := d.applyTombstone(ctx, t.id, target); err != nil {
			return resolved, err
		}
		resolved++
	}
	return resolved, nil
}

func (d *DB) tombstoneTarget(ctx context.Context, t tombstoneRow) (string, error) {
	var target string
	// 重新入库的条目 ID 常常与原条目相同（番号/TMDB 决定）。旧条目如果
	// 已经重新带上片源，直接迁回同一个 ID。
	{
		var one int
		err := d.QueryRowContext(ctx, `
SELECT 1 FROM items i
WHERE i.id = ? AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = i.id)
LIMIT 1`, t.oldItemID).Scan(&one)
		if err == nil {
			return t.oldItemID, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	try := func(query string, args ...any) error {
		err := d.QueryRowContext(ctx, query, args...).Scan(&target)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if t.cloudFileID != "" {
		// `cloud_file_id <> ''` 不能省：idx_media_sources_cloud 是部分索引，
		// 少了这个条件 SQLite 用不上它，每条 tombstone 都要全表扫 30 万行。
		if err := try(`
SELECT ms.item_id FROM media_sources ms
WHERE ms.item_id <> ? AND ms.drive_id = ? AND ms.cloud_file_id = ? AND ms.cloud_file_id <> ''
LIMIT 1`, t.oldItemID, t.driveID, t.cloudFileID); err != nil || target != "" {
			return target, err
		}
	}
	if t.sha1 != "" {
		if err := try(`
SELECT ms.item_id FROM media_sources ms
WHERE ms.item_id <> ? AND ms.sha1_etag = ? AND ms.sha1_etag <> ''
LIMIT 1`, t.oldItemID, t.sha1); err != nil || target != "" {
			return target, err
		}
	}
	if t.itemType == TypeMovie && t.tmdbID != "" {
		if err := try(`
SELECT i.id FROM items i
WHERE i.id <> ? AND i.type = 'Movie' AND i.tmdb_id = ?
  AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = i.id)
LIMIT 1`, t.oldItemID, t.tmdbID); err != nil || target != "" {
			return target, err
		}
	}
	if t.itemType == TypeEpisode && t.seriesID != "" {
		if err := try(`
SELECT i.id FROM items i
WHERE i.id <> ? AND i.type = 'Episode' AND i.series_id = ?
  AND i.parent_index_number = ? AND i.index_number = ?
  AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = i.id)
LIMIT 1`, t.oldItemID, t.seriesID, t.parentIndex, t.index); err != nil || target != "" {
			return target, err
		}
	}
	if t.code != "" {
		if err := try(`
SELECT i.id FROM items i
WHERE i.id <> ? AND (i.name LIKE ? OR i.original_title LIKE ?)
  AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = i.id)
LIMIT 1`, t.oldItemID, t.code+"%", t.code+"%"); err != nil || target != "" {
			return target, err
		}
	}
	return target, nil
}

func (d *DB) applyTombstone(ctx context.Context, tombID int64, target string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, updated_at)
SELECT user_id, ?, position_ticks, played, is_favorite, updated_at
FROM tombstone_playstates WHERE tombstone_id = ?
ON CONFLICT(user_id, item_id) DO UPDATE SET
  played = MAX(playstates.played, excluded.played),
  position_ticks = CASE
    WHEN excluded.played = 1 THEN 0
    WHEN excluded.position_ticks > playstates.position_ticks THEN excluded.position_ticks
    ELSE playstates.position_ticks END,
  is_favorite = MAX(playstates.is_favorite, excluded.is_favorite),
  updated_at = MAX(playstates.updated_at, excluded.updated_at)`, target, tombID); err != nil {
		return err
	}

	// 新条目缺图/缺简介时，用旧条目的本地元数据补齐；已有的不覆盖。
	if _, err := tx.ExecContext(ctx, `
UPDATE items SET
  image_path = CASE WHEN image_path = '' THEN (SELECT image_path FROM source_tombstones WHERE id = ?) ELSE image_path END,
  backdrop_path = CASE WHEN backdrop_path = '' THEN (SELECT backdrop_path FROM source_tombstones WHERE id = ?) ELSE backdrop_path END,
  overview = CASE WHEN overview = '' THEN (SELECT overview FROM source_tombstones WHERE id = ?) ELSE overview END,
  official_rating = CASE WHEN official_rating = '' THEN (SELECT official_rating FROM source_tombstones WHERE id = ?) ELSE official_rating END,
  people = CASE WHEN people = '' THEN (SELECT people FROM source_tombstones WHERE id = ?) ELSE people END,
  genres = CASE WHEN genres = '' THEN (SELECT genres FROM source_tombstones WHERE id = ?) ELSE genres END,
  community_rating = CASE WHEN community_rating = 0 THEN (SELECT community_rating FROM source_tombstones WHERE id = ?) ELSE community_rating END,
  production_year = CASE WHEN production_year = 0 THEN (SELECT production_year FROM source_tombstones WHERE id = ?) ELSE production_year END,
  tmdb_id = CASE WHEN tmdb_id = '' THEN (SELECT tmdb_id FROM source_tombstones WHERE id = ?) ELSE tmdb_id END
WHERE id = ?`, tombID, tombID, tombID, tombID, tombID, tombID, tombID, tombID, tombID, target); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM source_tombstones WHERE id = ?`, tombID); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneTombstones 删除超过保留期的 tombstone，避免无限增长。
func (d *DB) PruneTombstones(ctx context.Context, before int64) (int, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM source_tombstones WHERE removed_at < ?`, before)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// TombstoneCount 返回当前 tombstone 数量，供测试/日志使用。
func (d *DB) TombstoneCount(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM source_tombstones`).Scan(&n)
	return n, err
}
