package store

import (
	"context"
	"database/sql"
	"errors"
)

// GetSetting 读取运行时配置；不存在时返回空字符串。
// 结果缓存在内存：settings 只通过 SetSetting 写入，写入时同步更新缓存。
func (d *DB) GetSetting(ctx context.Context, key string) (string, error) {
	d.settingsMu.RLock()
	if d.settingsCache != nil {
		if v, ok := d.settingsCache[key]; ok {
			d.settingsMu.RUnlock()
			return v, nil
		}
	}
	d.settingsMu.RUnlock()

	var v string
	err := d.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		v, err = "", nil
	}
	if err != nil {
		return "", err
	}
	d.settingsMu.Lock()
	if d.settingsCache != nil {
		d.settingsCache[key] = v
	}
	d.settingsMu.Unlock()
	return v, nil
}

// SetSetting 写入运行时配置。
func (d *DB) SetSetting(ctx context.Context, key, value string) error {
	_, err := d.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return err
	}
	d.settingsMu.Lock()
	if d.settingsCache != nil {
		d.settingsCache[key] = value
	}
	d.settingsMu.Unlock()
	return nil
}

// ServerID 返回持久化的服务器 ID，首次调用时生成。
func (d *DB) ServerID(ctx context.Context) (string, error) {
	v, err := d.GetSetting(ctx, "server_id")
	if err != nil {
		return "", err
	}
	if v != "" {
		return v, nil
	}
	id := MustRandomHex(16)
	if err := d.SetSetting(ctx, "server_id", id); err != nil {
		return "", err
	}
	return id, nil
}
