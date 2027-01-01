package store

import (
	"context"
	"path"
	"strings"
)

// PosterItem 是海报回填需要的最小条目信息。
type PosterItem struct {
	ID        string
	Type      string
	TmdbID    string
	ImagePath string // 当前本地相对路径，批量替换时按它更新同组条目
	LibraryID string // 所属媒体库，按库解析海报语言偏好
}

// PosterBackfillItems 返回带 TMDB ID 的电影和剧集，包括海报为空的条目。
// 空海报必须先处理：刮削时 TMDB 还没图、或者下载失败但没报错的条目会被
// scraped_at 挡在每日刮削之外，这里是它们唯一的重试入口。
// 面板手工上传的封面（文件名形如 <itemID>-primary-<时间戳>.jpg）和本地
// poster.jpg（local: 前缀）要跳过，否则回填会把用户自己换的图覆盖掉。
func (d *DB) PosterBackfillItems(ctx context.Context) ([]PosterItem, error) {
	rows, err := d.QueryContext(ctx,
		`SELECT id, type, tmdb_id, image_path, COALESCE(library_id, '')
		   FROM items
		  WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
		    AND poster_locked = 0
		  ORDER BY CASE WHEN image_path = '' THEN 0 ELSE 1 END,
		           CASE type WHEN ? THEN 0 ELSE 1 END, id`,
		TypeMovie, TypeSeries, TypeSeries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PosterItem
	for rows.Next() {
		var it PosterItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TmdbID, &it.ImagePath, &it.LibraryID); err != nil {
			return nil, err
		}
		// 空路径是要补的；非空时只接受 TMDB 下载的图，其余视为用户自己的封面。
		if it.ImagePath != "" && !TMDBImagePath(it.ImagePath) {
			continue
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SetPoster 给原本没有海报的条目单独写一张。
// 不能复用 ReplacePoster：旧路径为空时它按 image_path 匹配，会一次改掉所有空海报条目。
func (d *DB) SetPoster(ctx context.Context, id, rel string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET image_path = ? WHERE id = ? AND poster_locked = 0`, rel, id)
	return err
}

// TMDBImagePath 判断相对路径是否是刮削下载的图：images/<24 位十六进制>.<ext>。
// 面板上传的图、动图封面都不符合这个形状。
func TMDBImagePath(rel string) bool {
	if !strings.HasPrefix(rel, "images/") {
		return false
	}
	base := path.Base(rel)
	ext := path.Ext(base)
	if ext != ".jpg" && ext != ".png" {
		return false
	}
	name := strings.TrimSuffix(base, ext)
	if len(name) != 24 {
		return false
	}
	for _, c := range name {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ReplacePoster 把同组条目的海报一起换掉：季/集通常共享剧集海报，
// 只改主条目会让子条目继续指向旧文件。
func (d *DB) ReplacePoster(ctx context.Context, oldPath, newPath string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET image_path = ? WHERE image_path = ? AND poster_locked = 0`, newPath, oldPath)
	return err
}

// ReferencedImagePaths 返回所有条目仍在引用的 data/images 相对路径。
// 图片清理只删不在这个集合里的文件。
func (d *DB) ReferencedImagePaths(ctx context.Context) (map[string]struct{}, error) {
	rows, err := d.QueryContext(ctx, `
SELECT image_path FROM items WHERE image_path LIKE 'images/%'
UNION
SELECT backdrop_path FROM items WHERE backdrop_path LIKE 'images/%'
UNION
SELECT logo_path FROM items WHERE logo_path LIKE 'images/%'
UNION
SELECT poster_path FROM collections WHERE poster_path LIKE 'images/%'
UNION
SELECT backdrop_path FROM collections WHERE backdrop_path LIKE 'images/%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]struct{}, 1024)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = struct{}{}
	}
	return out, rows.Err()
}

// CountPosterRefs 统计还有多少条目引用这张海报（用于安全删除旧文件）。
func (d *DB) CountPosterRefs(ctx context.Context, rel string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE image_path = ?`, rel).Scan(&n)
	return n, err
}

// PosterBackfillItemsPage 按 id 游标分页返回海报回填条目。
// SQL 先排除 local: 和明显不是 TMDB 缓存的路径，再在 Go 里用 TMDBImagePath 校验。
func (d *DB) PosterBackfillItemsPage(ctx context.Context, afterID string, limit int) ([]PosterItem, error) {
	return d.posterBackfillItemsPage(ctx, "", afterID, limit)
}

// PosterBackfillItemsPageInLibrary 只返回指定媒体库的海报回填条目。
func (d *DB) PosterBackfillItemsPageInLibrary(ctx context.Context, libraryID, afterID string, limit int) ([]PosterItem, error) {
	return d.posterBackfillItemsPage(ctx, libraryID, afterID, limit)
}

func (d *DB) posterBackfillItemsPage(ctx context.Context, libraryID, afterID string, limit int) ([]PosterItem, error) {
	if limit <= 0 {
		limit = 500
	}
	query := `SELECT id, type, tmdb_id, image_path, COALESCE(library_id, '')
		   FROM items
		  WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
		    AND poster_locked = 0
		    AND id > ?
		    AND (image_path IS NULL OR image_path = '' OR image_path LIKE 'images/%')`
	args := []any{TypeMovie, TypeSeries, afterID}
	if libraryID != "" {
		query += ` AND library_id = ?`
		args = append(args, libraryID)
	} else {
		query += sqlNotAutoScrapeOff
	}
	query += ` ORDER BY id LIMIT ?`
	args = append(args, limit)
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PosterItem, 0, limit)
	for rows.Next() {
		var it PosterItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TmdbID, &it.ImagePath, &it.LibraryID); err != nil {
			return nil, err
		}
		if it.ImagePath != "" && !TMDBImagePath(it.ImagePath) {
			continue
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountPosterBackfillItems 返回海报回填候选总数（面板上传封面不计入）。
func (d *DB) CountPosterBackfillItems(ctx context.Context) (int, error) {
	return d.countPosterBackfillItems(ctx, "")
}

// CountPosterBackfillItemsInLibrary 返回指定媒体库的海报回填候选总数。
func (d *DB) CountPosterBackfillItemsInLibrary(ctx context.Context, libraryID string) (int, error) {
	return d.countPosterBackfillItems(ctx, libraryID)
}

func (d *DB) countPosterBackfillItems(ctx context.Context, libraryID string) (int, error) {
	query := `SELECT COUNT(*) FROM items
		  WHERE type IN (?, ?) AND tmdb_id <> '' AND tmdb_id IS NOT NULL
		    AND poster_locked = 0
		    AND (image_path IS NULL OR image_path = ''
		         OR (image_path LIKE 'images/%' AND image_path NOT LIKE '%-primary-%'))`
	args := []any{TypeMovie, TypeSeries}
	if libraryID != "" {
		query += ` AND library_id = ?`
		args = append(args, libraryID)
	} else {
		query += sqlNotAutoScrapeOff
	}
	var n int
	err := d.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}
