package store

import (
	"context"
	"time"
)

const libraryAccessCacheTTL = 15 * time.Second

type accessCacheEntry struct {
	ids []string
	exp time.Time
}

// invalidateLibraryAccessCache 清空用户库权限缓存；授权或用户相关写操作后调用。
func (d *DB) invalidateLibraryAccessCache(ctx context.Context) {
	if d == nil {
		return
	}
	d.accessMu.Lock()
	d.accessCache = nil
	d.accessMu.Unlock()
}

// LibraryAccess 返回用户显式授权的媒体库。
// 空列表表示没配置过，按默认放开全部库处理。
// 结果短 TTL 缓存：图片接口每个请求都会查一次权限，缓存减少重复查询。
func (d *DB) LibraryAccess(ctx context.Context, userID string) ([]string, error) {
	now := time.Now()
	d.accessMu.Lock()
	if e, ok := d.accessCache[userID]; ok && now.Before(e.exp) {
		out := append([]string(nil), e.ids...)
		d.accessMu.Unlock()
		return out, nil
	}
	d.accessMu.Unlock()

	rows, err := d.QueryContext(ctx, `SELECT library_id FROM user_library_access WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, 4)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	d.accessMu.Lock()
	if d.accessCache == nil {
		d.accessCache = make(map[string]accessCacheEntry, 8)
	}
	if len(d.accessCache) >= 512 {
		for k, e := range d.accessCache {
			if !now.Before(e.exp) {
				delete(d.accessCache, k)
			}
		}
		if len(d.accessCache) >= 512 {
			d.accessCache = make(map[string]accessCacheEntry, 8)
		}
	}
	d.accessCache[userID] = accessCacheEntry{
		ids: append([]string(nil), out...),
		exp: now.Add(libraryAccessCacheTTL),
	}
	d.accessMu.Unlock()
	return out, nil
}

// SetLibraryAccess 覆盖用户的库权限；传空表示恢复默认（全部可见）。
func (d *DB) SetLibraryAccess(ctx context.Context, userID string, libraryIDs []string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_library_access WHERE user_id = ?`, userID); err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, id := range libraryIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO user_library_access (user_id, library_id) VALUES (?, ?)`,
			userID, id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.invalidateLibraryAccessCache(ctx)
	return nil
}
