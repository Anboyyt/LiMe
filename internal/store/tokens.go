package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (d *DB) CreateToken(ctx context.Context, userID, deviceID string) (string, error) {
	token, err := randomHex(16) // 32 hex 字符
	if err != nil {
		return "", err
	}
	_, err = d.ExecContext(ctx,
		`INSERT INTO access_tokens (token, user_id, device_id, created_at) VALUES (?, ?, ?, ?)`,
		token, userID, deviceID, time.Now().Unix(),
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

const authCacheTTL = 15 * time.Second

type authCacheEntry struct {
	user *User
	exp  time.Time
}

// invalidateAuthCache 清空 token 鉴权缓存。用户/令牌相关写操作后调用，
// 保证改密码、禁用、删 token、改权限立即生效。
func (d *DB) invalidateAuthCache(ctx context.Context) {
	if d == nil {
		return
	}
	d.authMu.Lock()
	d.authCache = nil
	d.authMu.Unlock()
	d.invalidateLibraryAccessCache(ctx)
}

func (d *DB) UserByToken(ctx context.Context, token string) (*User, error) {
	if token == "" {
		return nil, ErrNotFound
	}
	now := time.Now()
	d.authMu.Lock()
	if e, ok := d.authCache[token]; ok && now.Before(e.exp) {
		u := *e.user
		d.authMu.Unlock()
		return &u, nil
	}
	d.authMu.Unlock()

	// 单条查询同时校验 token 有效期并取用户，避免 token + user 两次往返。
	user, err := d.scanUser(ctx, d.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users
		 WHERE id = (SELECT user_id FROM access_tokens
		             WHERE token = ? AND (expires_at IS NULL OR expires_at > ?))`,
		token, now.Unix(),
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if user.IsDisabled {
		return nil, ErrNotFound
	}
	u := *user
	d.authMu.Lock()
	if d.authCache == nil {
		d.authCache = make(map[string]authCacheEntry, 8)
	}
	if len(d.authCache) >= 512 {
		for k, e := range d.authCache {
			if !now.Before(e.exp) {
				delete(d.authCache, k)
			}
		}
		if len(d.authCache) >= 512 {
			d.authCache = make(map[string]authCacheEntry, 8)
		}
	}
	d.authCache[token] = authCacheEntry{user: &u, exp: now.Add(authCacheTTL)}
	d.authMu.Unlock()
	return user, nil
}

// DeviceIDByToken 返回 token 绑定的设备 ID。客户端请求 stream 时不一定带
// 设备头，用登录时记下的这份能补上，PanSave 的副本分配靠它区分设备。
func (d *DB) DeviceIDByToken(ctx context.Context, token string) string {
	if token == "" {
		return ""
	}
	var id string
	_ = d.QueryRowContext(ctx, `SELECT device_id FROM access_tokens WHERE token = ?`, token).Scan(&id)
	return id
}

// APIToken 是给第三方客户端/脚本用的长期 key。
type APIToken struct {
	Token     string
	UserID    string
	UserName  string
	Name      string
	CreatedAt time.Time
	ExpiresAt *time.Time // nil 表示永久
}

// CreateAPIToken 创建 API Key；expiresAt 为 nil 表示永久有效。
func (d *DB) CreateAPIToken(ctx context.Context, userID, app string, expiresAt *time.Time) (string, error) {
	token, err := randomHex(16)
	if err != nil {
		return "", err
	}
	var exp any
	if expiresAt != nil {
		exp = expiresAt.Unix()
	}
	_, err = d.ExecContext(ctx,
		`INSERT INTO access_tokens (token, user_id, device_id, name, created_at, expires_at)
		 VALUES (?, ?, 'api-key', ?, ?, ?)`,
		token, userID, app, time.Now().Unix(), exp,
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

// ListAPITokens 只列 API Key，不列登录 token。
func (d *DB) ListAPITokens(ctx context.Context) ([]*APIToken, error) {
	rows, err := d.QueryContext(ctx, `
SELECT t.token, t.user_id, COALESCE(u.name, ''), t.name, t.created_at, t.expires_at
FROM access_tokens t
LEFT JOIN users u ON u.id = t.user_id
WHERE t.name <> ''
ORDER BY t.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*APIToken, 0, 4)
	for rows.Next() {
		var (
			t       APIToken
			created int64
			expires sql.NullInt64
		)
		if err := rows.Scan(&t.Token, &t.UserID, &t.UserName, &t.Name, &created, &expires); err != nil {
			return nil, err
		}
		t.CreatedAt = time.Unix(created, 0)
		if expires.Valid {
			exp := time.Unix(expires.Int64, 0)
			t.ExpiresAt = &exp
		}
		out = append(out, &t)
	}
	return out, rows.Err()
}

// DeleteTokensForUserExcept 改密码后让其他设备重新登录，保留当前会话。
func (d *DB) DeleteTokensForUserExcept(ctx context.Context, userID, keep string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM access_tokens WHERE user_id = ? AND token <> ?`, userID, keep)
	d.invalidateAuthCache(ctx)
	return err
}

func (d *DB) DeleteToken(ctx context.Context, token string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM access_tokens WHERE token = ?`, token)
	d.invalidateAuthCache(ctx)
	return err
}

// DeleteAPIToken 只删除 API Key，避免 /Auth/Keys 误删登录 token。
func (d *DB) DeleteAPIToken(ctx context.Context, token string) error {
	res, err := d.ExecContext(ctx,
		`DELETE FROM access_tokens WHERE token = ? AND name <> ''`,
		token,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	d.invalidateAuthCache(ctx)
	return nil
}

func (d *DB) DeleteTokensForUser(ctx context.Context, userID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM access_tokens WHERE user_id = ?`, userID)
	d.invalidateAuthCache(ctx)
	return err
}
