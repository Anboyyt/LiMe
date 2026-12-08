package store

import (
	"database/sql"
	"errors"
	"time"
)

func (d *DB) CreateToken(userID, deviceID string) (string, error) {
	token, err := randomHex(16) // 32 hex 字符
	if err != nil {
		return "", err
	}
	_, err = d.Exec(
		`INSERT INTO access_tokens (token, user_id, device_id, created_at) VALUES (?, ?, ?, ?)`,
		token, userID, deviceID, time.Now().Unix(),
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

func (d *DB) UserByToken(token string) (*User, error) {
	if token == "" {
		return nil, ErrNotFound
	}
	var userID string
	err := d.QueryRow(
		`SELECT user_id FROM access_tokens
		 WHERE token = ? AND (expires_at IS NULL OR expires_at > ?)`,
		token, time.Now().Unix(),
	).Scan(&userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	user, err := d.GetUserByID(userID)
	if err != nil {
		return nil, err
	}
	if user.IsDisabled {
		return nil, ErrNotFound
	}
	return user, nil
}

// DeviceIDByToken 返回 token 绑定的设备 ID。客户端请求 stream 时不一定带
// 设备头，用登录时记下的这份能补上，PanSave 的副本分配靠它区分设备。
func (d *DB) DeviceIDByToken(token string) string {
	if token == "" {
		return ""
	}
	var id string
	_ = d.QueryRow(`SELECT device_id FROM access_tokens WHERE token = ?`, token).Scan(&id)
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
func (d *DB) CreateAPIToken(userID, app string, expiresAt *time.Time) (string, error) {
	token, err := randomHex(16)
	if err != nil {
		return "", err
	}
	var exp any
	if expiresAt != nil {
		exp = expiresAt.Unix()
	}
	_, err = d.Exec(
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
func (d *DB) ListAPITokens() ([]*APIToken, error) {
	rows, err := d.Query(`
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
func (d *DB) DeleteTokensForUserExcept(userID, keep string) error {
	_, err := d.Exec(`DELETE FROM access_tokens WHERE user_id = ? AND token <> ?`, userID, keep)
	return err
}

func (d *DB) DeleteToken(token string) error {
	_, err := d.Exec(`DELETE FROM access_tokens WHERE token = ?`, token)
	return err
}

// DeleteAPIToken 只删除 API Key，避免 /Auth/Keys 误删登录 token。
func (d *DB) DeleteAPIToken(token string) error {
	res, err := d.Exec(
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
	return nil
}

func (d *DB) DeleteTokensForUser(userID string) error {
	_, err := d.Exec(`DELETE FROM access_tokens WHERE user_id = ?`, userID)
	return err
}
