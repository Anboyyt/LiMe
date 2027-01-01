package store

import (
	"context"
	"math"
	"time"
)

// MissingArtworkItem 是缺图回填需要的最小条目信息。
type MissingArtworkItem struct {
	ID           string
	Type         string
	TmdbID       string
	ImagePath    string // 当前本地海报相对路径
	BackdropPath string // 当前本地背景图相对路径
}

// ArtworkCooldown 控制缺图候选的冷却时间。
// 老条目 TMDB 确认无图后隔一个月再查；失败重试隔一天。
// 新条目（刚入库或在近期上映/首播的）资料往往过几天才补全，无图也按
// RetryBefore 的短冷却天天复查，不能一上来就锁 30 天。
type ArtworkCooldown struct {
	NoSourceBefore int64  // art_missing=1 的老条目：art_checked_at 早于它才算到期
	RetryBefore    int64  // art_missing=0 的失败条目与新条目的复查阈值
	FreshSince     int64  // created_at >= FreshSince 的条目算新条目
	FreshDate      string // premiere_date >= FreshDate 的条目算新条目（YYYY-MM-DD，空表示不启用）
}

// where 返回缺图候选的公共过滤条件与参数。
func (c ArtworkCooldown) where() (string, []any) {
	freshSince := c.FreshSince
	if freshSince <= 0 {
		freshSince = math.MaxInt64 // 未配置时没有任何条目算新条目
	}
	freshDate := c.FreshDate
	if freshDate == "" {
		freshDate = "9999-12-31"
	}
	return `
  AND (art_checked_at = 0
       OR (art_missing = 1 AND art_checked_at < CASE
             WHEN created_at >= ? OR (premiere_date <> '' AND premiere_date >= ?) THEN ?
             ELSE ? END)
       OR (art_missing = 0 AND art_checked_at < ?))`,
		[]any{freshSince, freshDate, c.RetryBefore, c.NoSourceBefore, c.RetryBefore}
}

// MissingArtworkCandidates 返回需要补图的电影/剧集。
// 只挑有 TMDB ID、海报或背景图为空的条目；art_checked_at 控制冷却：
//   - 从没检查过的立即处理；
//   - 新条目（近期入库或近期上映）无图也隔 RetryBefore 就复查；
//   - TMDB 确认无图的老条目隔 NoSourceBefore 再试；
//   - 上次下载/接口失败、还没补上的隔 RetryBefore 再试。
func (d *DB) MissingArtworkCandidates(ctx context.Context, c ArtworkCooldown) ([]MissingArtworkItem, error) {
	cond, cargs := c.where()
	args := []any{TypeMovie, TypeSeries}
	args = append(args, cargs...)
	args = append(args, TypeSeries)
	rows, err := d.QueryContext(ctx, `
SELECT id, type, tmdb_id, image_path, backdrop_path
FROM items
WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
  AND (image_path IS NULL OR image_path = '' OR backdrop_path IS NULL OR backdrop_path = '')`+cond+`
ORDER BY CASE WHEN image_path IS NULL OR image_path = '' THEN 0 ELSE 1 END,
         CASE type WHEN ? THEN 0 ELSE 1 END, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MissingArtworkItem
	for rows.Next() {
		var it MissingArtworkItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TmdbID, &it.ImagePath, &it.BackdropPath); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// MarkArtworkChecked 记录一次缺图检查。noSource=true 表示 TMDB 图片列表里
// 确实没有可用图片，面板的「缺图」不再统计它，隔一个月再复查。
func (d *DB) MarkArtworkChecked(ctx context.Context, id string, noSource bool) error {
	v := 0
	if noSource {
		v = 1
	}
	_, err := d.ExecContext(ctx, `UPDATE items SET art_checked_at = ?, art_missing = ? WHERE id = ?`,
		time.Now().Unix(), v, id)
	return err
}

// CountArtworkRefs 统计仍引用某张图的条目与合集总数（用于删除旧文件前的安全检查）。
// kind 口径与 ReplaceArtwork 一致：primary/poster/image 查海报列，backdrop 查背景图列。
func (d *DB) CountArtworkRefs(ctx context.Context, kind, rel string) (int, error) {
	if rel == "" {
		return 0, nil
	}
	var itemCol, collectionCol string
	switch kind {
	case "primary", "poster", "image":
		itemCol, collectionCol = "image_path", "poster_path"
	case "backdrop":
		itemCol, collectionCol = "backdrop_path", "backdrop_path"
	default:
		return 0, ErrNotFound
	}
	var n int
	err := d.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM items WHERE `+itemCol+` = ?) +
		        (SELECT COUNT(*) FROM collections WHERE `+collectionCol+` = ?)`,
		rel, rel).Scan(&n)
	return n, err
}

// ClearImageRefs 把已经不存在的 images/ 引用从条目字段里清空，并重置对应
// 的检查状态，让缺图回填 / 每日刮削重新补齐。只更新传入的缺失路径，
// 其它条目和 local: 本地海报不受影响。
func (d *DB) ClearImageRefs(ctx context.Context, missing []string) (int64, error) {
	if len(missing) == 0 {
		return 0, nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	const chunk = 400
	var total int64
	for start := 0; start < len(missing); start += chunk {
		end := start + chunk
		if end > len(missing) {
			end = len(missing)
		}
		part := missing[start:end]
		args := make([]any, 0, len(part))
		for _, p := range part {
			args = append(args, p)
		}
		ph := placeholders(len(part))
		stmts := []string{
			// 图片文件丢失时同步清锁：回退到自动回填 TMDB 图，避免「锁还在、图永远 404」。
			`UPDATE items SET image_path = '', poster_locked = 0, art_checked_at = 0, art_missing = 0 WHERE image_path IN (` + ph + `)`,
			`UPDATE items SET backdrop_path = '', backdrop_locked = 0, art_checked_at = 0, art_missing = 0 WHERE backdrop_path IN (` + ph + `)`,
			`UPDATE items SET logo_path = '', logo_checked = 0 WHERE logo_path IN (` + ph + `)`,
			// 合集海报/背景图同样参与引用核对：文件丢了就清引用并重置详情标记，
			// 下一次「合集回填」会重新拉取。
			`UPDATE collections SET poster_path = '', metadata_checked = 0 WHERE poster_path IN (` + ph + `)`,
			`UPDATE collections SET backdrop_path = '', metadata_checked = 0 WHERE backdrop_path IN (` + ph + `)`,
		}
		for _, stmt := range stmts {
			res, err := tx.ExecContext(ctx, stmt, args...)
			if err != nil {
				return 0, err
			}
			n, _ := res.RowsAffected()
			total += n
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

// MissingArtworkCandidatesPage 按 id 游标分页取缺图候选，避免一次性把
// 大库的全部缺图条目加载进内存。
func (d *DB) MissingArtworkCandidatesPage(ctx context.Context, c ArtworkCooldown, afterID string, limit int) ([]MissingArtworkItem, error) {
	if limit <= 0 {
		limit = 500
	}
	cond, cargs := c.where()
	args := []any{TypeMovie, TypeSeries}
	args = append(args, cargs...)
	args = append(args, afterID, limit)
	rows, err := d.QueryContext(ctx, `
SELECT id, type, tmdb_id, image_path, backdrop_path
FROM items
WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
  AND (image_path IS NULL OR image_path = '' OR backdrop_path IS NULL OR backdrop_path = '')`+cond+`
  AND id > ?
  `+sqlNotAutoScrapeOff+`
ORDER BY id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]MissingArtworkItem, 0, limit)
	for rows.Next() {
		var it MissingArtworkItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TmdbID, &it.ImagePath, &it.BackdropPath); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountMissingArtworkCandidates 返回缺图候选总数，供面板进度使用。
func (d *DB) CountMissingArtworkCandidates(ctx context.Context, c ArtworkCooldown) (int, error) {
	cond, cargs := c.where()
	args := []any{TypeMovie, TypeSeries}
	args = append(args, cargs...)
	var n int
	err := d.QueryRowContext(ctx, `
SELECT COUNT(*) FROM items
WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
  AND (image_path IS NULL OR image_path = '' OR backdrop_path IS NULL OR backdrop_path = '')`+cond+`
  `+sqlNotAutoScrapeOff+``, args...).Scan(&n)
	return n, err
}
