package store

import (
	"context"
	"strings"
	"time"
)

// 刮削失败类型。同一条目可以同时有多条（比如 ID 失效 + 海报没下到）。
const (
	FailureNotFound = "not_found" // TMDB 返回 404：ID 失效或被合并
	FailureAPI      = "api_error" // 其他接口错误：网络、限流、5xx
	FailurePoster   = "poster"    // 海报下载失败
	FailureBackdrop = "backdrop"  // 背景图下载失败
	FailureLogo     = "logo"      // 标题图下载失败
)

// ScrapeFailure 是报告里的一行。
// SeriesName 是季/单集所属剧集的名字，用来把「第 3 季」显示成「某剧 · 第 3 季」。
type ScrapeFailure struct {
	ItemID     string `json:"ItemId"`
	Name       string `json:"Name"`
	Type       string `json:"Type"`
	TmdbID     string `json:"TmdbId"`
	Path       string `json:"Path"`
	Kind       string `json:"Kind"`
	Detail     string `json:"Detail"`
	UpdatedAt  int64  `json:"UpdatedAt"`
	SeriesName string `json:"SeriesName"`
}

// HasScrapeFailure 判断条目是否还有任何失败记录。
func (d *DB) HasScrapeFailure(ctx context.Context, itemID string) (bool, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM scrape_failures WHERE item_id = ?`, itemID).Scan(&n)
	return n > 0, err
}

// FailedScrapeItem 是一键重试需要的最小条目信息。
type FailedScrapeItem struct {
	ID     string
	Type   string
	TmdbID string
	Name   string
}

// FailedScrapeItems 返回失败表里去重后的条目。删掉的条目不在 items 表里，
// JOIN 会自然跳过；同一个条目有多条失败（比如 ID + 海报）也只返回一次。
func (d *DB) FailedScrapeItems(ctx context.Context) ([]FailedScrapeItem, error) {
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT i.id, i.type, i.tmdb_id, i.name
FROM scrape_failures f
JOIN items i ON i.id = f.item_id
WHERE i.type IN (?, ?, ?, ?)
ORDER BY i.type, i.name`, TypeMovie, TypeSeries, TypeSeason, TypeEpisode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []FailedScrapeItem
	for rows.Next() {
		var it FailedScrapeItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TmdbID, &it.Name); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ScrapeHealth 是没法从失败表里直接看出来的存量问题计数。
type ScrapeHealth struct {
	NoTmdbID        int `json:"NoTmdbId"`
	Unscraped       int `json:"Unscraped"`
	MissingPoster   int `json:"MissingPoster"`
	MissingBackdrop int `json:"MissingBackdrop"`
	MissingArtwork  int `json:"MissingArtwork"`
	NoArtwork       int `json:"NoArtwork"` // 已确认 TMDB 本身没有图
}

// RecordScrapeFailure 记录（或覆盖）某个条目某类失败。detail 只留前 400 字。
func (d *DB) RecordScrapeFailure(ctx context.Context, itemID, kind, detail string) error {
	if itemID == "" || kind == "" {
		return nil
	}
	if len(detail) > 400 {
		detail = detail[:400]
	}
	_, err := d.ExecContext(ctx,
		`INSERT INTO scrape_failures(item_id, kind, detail, updated_at)
		 VALUES(?, ?, ?, ?)
		 ON CONFLICT(item_id, kind) DO UPDATE SET
		   detail = excluded.detail, updated_at = excluded.updated_at`,
		itemID, kind, detail, time.Now().Unix())
	return err
}

// ClearScrapeFailure 清除条目的一类或多类失败记录。kinds 为空时清全部。
func (d *DB) ClearScrapeFailure(ctx context.Context, itemID string, kinds ...string) error {
	if itemID == "" {
		return nil
	}
	if len(kinds) == 0 {
		_, err := d.ExecContext(ctx, `DELETE FROM scrape_failures WHERE item_id = ?`, itemID)
		return err
	}
	ph := make([]string, len(kinds))
	args := make([]any, 0, len(kinds)+1)
	args = append(args, itemID)
	for i, k := range kinds {
		ph[i] = "?"
		args = append(args, k)
	}
	_, err := d.ExecContext(ctx,
		`DELETE FROM scrape_failures WHERE item_id = ? AND kind IN (`+strings.Join(ph, ",")+`)`,
		args...)
	return err
}

// PurgeOrphanScrapeFailures 删除条目已经不存在的历史失败记录。
// 扫描/去重删掉条目时不会级联清理这张表（没有外键），旧版本留下的
// 失败行会让「待处理」页显示一串裸 item ID，点重试也没有对象。
func (d *DB) PurgeOrphanScrapeFailures(ctx context.Context) (int, error) {
	var has int
	if err := d.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM scrape_failures
		WHERE NOT EXISTS (SELECT 1 FROM items i WHERE i.id = scrape_failures.item_id))`).Scan(&has); err != nil {
		return 0, err
	}
	if has == 0 {
		return 0, nil
	}
	res, err := d.ExecContext(ctx, `
DELETE FROM scrape_failures
WHERE NOT EXISTS (SELECT 1 FROM items i WHERE i.id = scrape_failures.item_id)`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ScrapeFailureCounts 按类型统计失败条目数。
func (d *DB) ScrapeFailureCounts(ctx context.Context) (map[string]int, error) {
	rows, err := d.QueryContext(ctx, `SELECT kind, COUNT(*) FROM scrape_failures GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// ScrapeFailures 返回失败列表（最新的在前），带条目名和第一条片源路径。
func (d *DB) ScrapeFailures(ctx context.Context, limit int) ([]ScrapeFailure, error) {
	if limit <= 0 || limit > 50000 {
		limit = 5000
	}
	rows, err := d.QueryContext(ctx, `
		SELECT f.item_id,
		       COALESCE(i.name, ''), COALESCE(i.type, ''), COALESCE(i.tmdb_id, ''),
		       COALESCE((SELECT s.strm_path FROM media_sources s WHERE s.item_id = i.id LIMIT 1), ''),
		       f.kind, f.detail, f.updated_at,
		       COALESCE(si.name, '')
		  FROM scrape_failures f
		  LEFT JOIN items i ON i.id = f.item_id
		  LEFT JOIN items si ON si.id = i.series_id AND i.series_id <> ''
		 ORDER BY f.updated_at DESC, f.item_id
		 LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScrapeFailure
	for rows.Next() {
		var f ScrapeFailure
		if err := rows.Scan(&f.ItemID, &f.Name, &f.Type, &f.TmdbID, &f.Path,
			&f.Kind, &f.Detail, &f.UpdatedAt, &f.SeriesName); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ScrapeHealth 统计「没 ID / 没刮 / 缺图」的存量条目。这些不是接口报错，
// 但同样是刮削没覆盖到的地方，报告里一起给出来。
func (d *DB) ScrapeHealth(ctx context.Context) (ScrapeHealth, error) {
	var h ScrapeHealth
	err := d.QueryRowContext(ctx, `
		SELECT
		  COALESCE(SUM(CASE WHEN (tmdb_id IS NULL OR tmdb_id = '') AND scraped_at = 0 THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN tmdb_id <> '' AND scraped_at = 0 THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN COALESCE(art_missing, 0) = 0 AND (image_path IS NULL OR image_path = '') THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN COALESCE(art_missing, 0) = 0 AND (backdrop_path IS NULL OR backdrop_path = '') THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN COALESCE(art_missing, 0) = 0 AND (image_path IS NULL OR image_path = '' OR backdrop_path IS NULL OR backdrop_path = '') THEN 1 ELSE 0 END), 0),
		  COALESCE(SUM(CASE WHEN COALESCE(art_missing, 0) = 1 AND (image_path IS NULL OR image_path = '' OR backdrop_path IS NULL OR backdrop_path = '') THEN 1 ELSE 0 END), 0)
		FROM items WHERE type IN (?, ?)`,
		TypeMovie, TypeSeries).Scan(&h.NoTmdbID, &h.Unscraped,
		&h.MissingPoster, &h.MissingBackdrop, &h.MissingArtwork, &h.NoArtwork)
	return h, err
}

// FailedScrapeItemsPage 按条目 id 游标分页取失败重试候选。
func (d *DB) FailedScrapeItemsPage(ctx context.Context, afterID string, limit int) ([]FailedScrapeItem, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT i.id, i.type, i.tmdb_id, i.name
FROM scrape_failures f
JOIN items i ON i.id = f.item_id
WHERE i.type IN (?, ?, ?, ?) AND i.id > ?
ORDER BY i.id LIMIT ?`, TypeMovie, TypeSeries, TypeSeason, TypeEpisode, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]FailedScrapeItem, 0, limit)
	for rows.Next() {
		var it FailedScrapeItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TmdbID, &it.Name); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountFailedScrapeItems 返回去重后的失败条目总数。
func (d *DB) CountFailedScrapeItems(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `
SELECT COUNT(*) FROM (
  SELECT DISTINCT i.id FROM scrape_failures f
  JOIN items i ON i.id = f.item_id
  WHERE i.type IN (?, ?, ?, ?)
)`, TypeMovie, TypeSeries, TypeSeason, TypeEpisode).Scan(&n)
	return n, err
}
