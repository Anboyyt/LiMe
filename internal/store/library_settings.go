package store

import (
	"context"
	"strings"
	"time"
)

// 按媒体库覆盖的设置键。value 为空串表示删除该键、跟随全局。
// sqlNotAutoScrapeOff 排除已关闭「自动刮削」媒体库的条目，
// 用于全局后台回填（海报/背景图/缺图）；手动按库维护不受限制。
const sqlNotAutoScrapeOff = ` AND COALESCE(library_id, '') NOT IN (SELECT library_id FROM library_settings WHERE key = 'auto_scrape' AND value = 'off') `

const (
	LibSettingMetadataLanguage = "metadata_language" // 如 en-US、ja-JP
	LibSettingPosterLanguage   = "poster_language"   // original / textless / zh,ja
	LibSettingAutoScrape       = "auto_scrape"       // on / off
	LibSettingEpisodeStills    = "episode_stills"    // on / off，单集封面用剧照
	LibSettingCoverStyle       = "cover_style"       // collage / minimal / latest
	LibSettingRealtimeMonitor  = "realtime_monitor"  // on / off
	LibSettingCollectionsGroup = "collections_group" // on / off，电影库内折叠合集
	LibSettingSeriesView       = "series_view"       // seasons / episodes
)

// LibrarySetting 返回某个库的单个覆盖值；不存在时返回空串。
func (d *DB) LibrarySetting(ctx context.Context, libraryID, key string) string {
	all, err := d.allLibrarySettings(ctx)
	if err != nil {
		return ""
	}
	return all[libraryID][key]
}

// LibrarySettings 返回某个库的全部覆盖值（副本）。
func (d *DB) LibrarySettings(ctx context.Context, libraryID string) (map[string]string, error) {
	all, err := d.allLibrarySettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(all[libraryID]))
	for k, v := range all[libraryID] {
		out[k] = v
	}
	return out, nil
}

// AllLibrarySettings 返回全部库的覆盖值（副本），批量展示生效配置时用。
func (d *DB) AllLibrarySettings(ctx context.Context) (map[string]map[string]string, error) {
	all, err := d.allLibrarySettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]string, len(all))
	for id, kv := range all {
		cp := make(map[string]string, len(kv))
		for k, v := range kv {
			cp[k] = v
		}
		out[id] = cp
	}
	return out, nil
}

func (d *DB) allLibrarySettings(ctx context.Context) (map[string]map[string]string, error) {
	d.libSettingsMu.RLock()
	cached := d.libSettingsCache
	d.libSettingsMu.RUnlock()
	if cached != nil {
		return cached, nil
	}

	rows, err := d.QueryContext(ctx, `SELECT library_id, key, value FROM library_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]map[string]string)
	for rows.Next() {
		var id, key, value string
		if err := rows.Scan(&id, &key, &value); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = make(map[string]string)
		}
		out[id][key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	d.libSettingsMu.Lock()
	if d.libSettingsCache == nil {
		d.libSettingsCache = out
	} else {
		out = d.libSettingsCache
	}
	d.libSettingsMu.Unlock()
	return out, nil
}

// SetLibrarySettings 批量保存某个库的覆盖值：空串删除该键（跟随全局）。
func (d *DB) SetLibrarySettings(ctx context.Context, libraryID string, kv map[string]string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	for key, value := range kv {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" {
			continue
		}
		if value == "" {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM library_settings WHERE library_id = ? AND key = ?`, libraryID, key); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO library_settings (library_id, key, value, updated_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(library_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			libraryID, key, value, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	d.invalidateLibrarySettings()
	return nil
}

func (d *DB) invalidateLibrarySettings() {
	d.libSettingsMu.Lock()
	d.libSettingsCache = nil
	d.libSettingsMu.Unlock()
}
