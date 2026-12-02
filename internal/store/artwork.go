package store

import "time"

// MissingArtworkItem 是缺图回填需要的最小条目信息。
type MissingArtworkItem struct {
	ID           string
	Type         string
	TmdbID       string
	ImagePath    string // 当前本地海报相对路径
	BackdropPath string // 当前本地背景图相对路径
}

// MissingArtworkCandidates 返回需要补图的电影/剧集。
// 只挑有 TMDB ID、海报或背景图为空的条目；art_checked_at 控制冷却：
//   - 从没检查过的立即处理；
//   - TMDB 确认无图的隔 noSourceBefore 再试；
//   - 上次下载/接口失败、还没补上的隔 retryBefore 再试。
func (d *DB) MissingArtworkCandidates(noSourceBefore, retryBefore int64) ([]MissingArtworkItem, error) {
	rows, err := d.Query(`
SELECT id, type, tmdb_id, image_path, backdrop_path
FROM items
WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
  AND (image_path IS NULL OR image_path = '' OR backdrop_path IS NULL OR backdrop_path = '')
  AND (art_checked_at = 0
       OR (art_missing = 1 AND art_checked_at < ?)
       OR (art_missing = 0 AND art_checked_at < ?))
ORDER BY CASE WHEN image_path IS NULL OR image_path = '' THEN 0 ELSE 1 END,
         CASE type WHEN ? THEN 0 ELSE 1 END, id`,
		TypeMovie, TypeSeries, noSourceBefore, retryBefore, TypeSeries)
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
func (d *DB) MarkArtworkChecked(id string, noSource bool) error {
	v := 0
	if noSource {
		v = 1
	}
	_, err := d.Exec(`UPDATE items SET art_checked_at = ?, art_missing = ? WHERE id = ?`,
		time.Now().Unix(), v, id)
	return err
}
