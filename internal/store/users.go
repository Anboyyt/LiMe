package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

var ErrNotFound = errors.New("not found")

type User struct {
	ID                string
	Name              string
	PasswordHash      string
	Passwordless      bool // 仅 IPv4 局域网可无密码登录
	IsAdmin           bool
	IsDisabled        bool
	MaxParentalRating int // 0 = 不限制
	MaxActiveSessions int // 0 = 不限制
	AllowDownload     bool
	AllowPlayback     bool
	// PlayWindowRaw 是允许播放时段的 JSON，空表示不限制。
	PlayWindowRaw string
	CreatedAt     time.Time
	LastLoginAt   *time.Time
}

// PlayWindow 返回解析后的时段。
func (u *User) PlayWindow() PlayWindow { return ParsePlayWindow(u.PlayWindowRaw) }

// userColumns 保持所有查询列顺序一致，scanUser 依赖它。
const userColumns = `id, name, password_hash, passwordless, is_admin, is_disabled, max_parental_rating,
	max_active_sessions, allow_download, allow_playback, play_window, created_at, last_login_at`

// ---------- 口令哈希（argon2id） ----------

const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := randRead(salt); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf(
		"argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" {
		return false
	}

	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[2], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}

	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------- 查询 ----------

func (d *DB) CreateUser(ctx context.Context, name, passwordHash string, isAdmin bool) (*User, error) {
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	_, err = d.ExecContext(ctx,
		`INSERT INTO users (id, name, password_hash, is_admin, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, name, passwordHash, boolToInt(isAdmin), now,
	)
	if err != nil {
		return nil, err
	}
	return d.GetUserByID(ctx, id)
}

func (d *DB) GetUserByName(ctx context.Context, name string) (*User, error) {
	return d.scanUser(ctx, d.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE name = ?`, name,
	))
}

func (d *DB) GetUserByID(ctx context.Context, id string) (*User, error) {
	return d.scanUser(ctx, d.QueryRowContext(ctx,
		`SELECT `+userColumns+` FROM users WHERE id = ?`, id,
	))
}

func (d *DB) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := d.QueryContext(ctx,
		`SELECT `+userColumns+` FROM users ORDER BY name`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]*User, 0, 4)
	for rows.Next() {
		u, err := d.scanUser(ctx, rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (d *DB) scanUser(ctx context.Context, row interface {
	Scan(dest ...any) error
}) (*User, error) {
	var (
		u            User
		createdAt    int64
		lastLoginAt  sql.NullInt64
		passwordless int
		isAdmin      int
		isDisabled   int
		maxRating    int
		allowDL      int
		allowPlay    int
	)
	if err := row.Scan(&u.ID, &u.Name, &u.PasswordHash, &passwordless, &isAdmin, &isDisabled, &maxRating,
		&u.MaxActiveSessions, &allowDL, &allowPlay, &u.PlayWindowRaw, &createdAt, &lastLoginAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.Passwordless = passwordless != 0
	u.IsAdmin = isAdmin != 0
	u.IsDisabled = isDisabled != 0
	u.MaxParentalRating = maxRating
	u.AllowDownload = allowDL != 0
	u.AllowPlayback = allowPlay != 0
	u.CreatedAt = time.Unix(createdAt, 0)
	if lastLoginAt.Valid {
		t := time.Unix(lastLoginAt.Int64, 0)
		u.LastLoginAt = &t
	}
	return &u, nil
}

func (d *DB) TouchLogin(ctx context.Context, userID string) {
	now := time.Now().Unix()
	_, _ = d.ExecContext(ctx, `UPDATE users SET last_login_at = ?, last_active_at = ? WHERE id = ?`, now, now, userID)
}

// TouchActive 记录用户最近一次带 token 的活动（播放、浏览、进度上报）。
// 调用方负责限频：客户端进度上报是 10 秒一次，每次都写会抢 SQLite 写锁。
func (d *DB) TouchActive(ctx context.Context, userID string) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET last_active_at = ? WHERE id = ?`, time.Now().Unix(), userID)
	return err
}

// TouchDeviceSeen 刷新设备的最近活动时间。登录以外的播放/浏览也会调用，
// 面板「设备」列表按它排序，不再只停在登录那天。
func (d *DB) TouchDeviceSeen(ctx context.Context, userID, deviceID string) error {
	if deviceID == "" {
		return nil
	}
	_, err := d.ExecContext(ctx,
		`UPDATE devices SET last_seen_at = ? WHERE user_id = ? AND device_id = ?`,
		time.Now().Unix(), userID, deviceID,
	)
	return err
}

// 初始管理员的默认密码。仍使用它时，面板会一直提示改密。
const (
	DefaultAdminPassword        = "change-me"
	BootstrapAdminIDKey         = "bootstrap_admin_id"
	BootstrapDefaultPasswordKey = "bootstrap_default_password"
)

// EnsureAdmin 在用户表为空时创建初始管理员。
// 同时记下初始管理员 ID，以及密码是否仍是公开的默认值（用于首页/面板提示）。
func (d *DB) EnsureAdmin(ctx context.Context, name, password string) error {
	var count int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	user, err := d.CreateUser(ctx, name, hash, true)
	if err != nil {
		return err
	}
	if err := d.SetSetting(ctx, BootstrapAdminIDKey, user.ID); err != nil {
		return err
	}
	defaultPassword := "0"
	if password == DefaultAdminPassword {
		defaultPassword = "1"
	}
	if err := d.SetSetting(ctx, BootstrapDefaultPasswordKey, defaultPassword); err != nil {
		return err
	}
	slog.Info("created initial admin user", "name", name)
	return nil
}

// BootstrapDefaultAdmin 返回仍在使用默认密码的初始管理员；不再需要提示时返回空。
func (d *DB) BootstrapDefaultAdmin(ctx context.Context) (name string, ok bool) {
	id, err := d.GetSetting(ctx, BootstrapAdminIDKey)
	if err != nil || id == "" {
		return "", false
	}
	v, err := d.GetSetting(ctx, BootstrapDefaultPasswordKey)
	if err != nil || v != "1" {
		return "", false
	}
	u, err := d.GetUserByID(ctx, id)
	if err != nil || u.IsDisabled {
		return "", false
	}
	return u.Name, true
}

func (d *DB) UpdateUserName(ctx context.Context, userID, name string) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ?`, name, userID)
	d.invalidateAuthCache(ctx)
	return err
}

func (d *DB) UpdatePassword(ctx context.Context, userID, passwordHash string) error {
	if _, err := d.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID); err != nil {
		return err
	}
	d.invalidateAuthCache(ctx)
	// 初始管理员改过密码后，首页/面板的默认密码提示不再显示。
	if id, err := d.GetSetting(ctx, BootstrapAdminIDKey); err == nil && id == userID {
		_ = d.SetSetting(ctx, BootstrapDefaultPasswordKey, "0")
	}
	return nil
}

// SetPasswordless 开启/关闭无密码登录。
// 开启时清空密码哈希；关闭时必须同时提供新密码哈希。
func (d *DB) SetPasswordless(ctx context.Context, userID string, on bool, passwordHash string) error {
	if on {
		_, err := d.ExecContext(ctx,
			`UPDATE users SET password_hash = '', passwordless = 1 WHERE id = ?`, userID)
		d.invalidateAuthCache(ctx)
		return err
	}
	if passwordHash == "" {
		return errors.New("password required")
	}
	_, err := d.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, passwordless = 0 WHERE id = ?`, passwordHash, userID)
	d.invalidateAuthCache(ctx)
	return err
}

func (d *DB) SetUserAdmin(ctx context.Context, userID string, admin bool) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET is_admin = ? WHERE id = ?`, boolToInt(admin), userID)
	d.invalidateAuthCache(ctx)
	return err
}

// SetUserMaxRating 设置用户最高允许分级，0 表示不限制。
func (d *DB) SetUserMaxRating(ctx context.Context, userID string, rating int) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET max_parental_rating = ? WHERE id = ?`, rating, userID)
	d.invalidateAuthCache(ctx)
	return err
}

// SetUserMaxActiveSessions 设置并发播放上限，0 表示不限制。
func (d *DB) SetUserMaxActiveSessions(ctx context.Context, userID string, n int) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET max_active_sessions = ? WHERE id = ?`, n, userID)
	d.invalidateAuthCache(ctx)
	return err
}

func (d *DB) SetUserAllowDownload(ctx context.Context, userID string, allow bool) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET allow_download = ? WHERE id = ?`, boolToInt(allow), userID)
	d.invalidateAuthCache(ctx)
	return err
}

func (d *DB) SetUserAllowPlayback(ctx context.Context, userID string, allow bool) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET allow_playback = ? WHERE id = ?`, boolToInt(allow), userID)
	d.invalidateAuthCache(ctx)
	return err
}

// SetUserPlayWindow 保存允许播放时段，空字符串表示不限制。
func (d *DB) SetUserPlayWindow(ctx context.Context, userID, raw string) error {
	_, err := d.ExecContext(ctx, `UPDATE users SET play_window = ? WHERE id = ?`, raw, userID)
	d.invalidateAuthCache(ctx)
	return err
}

// SetUserDisabled 禁用用户时顺手吊销其所有 token。
func (d *DB) SetUserDisabled(ctx context.Context, userID string, disabled bool) error {
	if _, err := d.ExecContext(ctx, `UPDATE users SET is_disabled = ? WHERE id = ?`, boolToInt(disabled), userID); err != nil {
		return err
	}
	d.invalidateAuthCache(ctx)
	if disabled {
		return d.DeleteTokensForUser(ctx, userID)
	}
	return nil
}

func (d *DB) DeleteUser(ctx context.Context, userID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
	d.invalidateAuthCache(ctx)
	return err
}

func (d *DB) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE is_admin = 1`).Scan(&n)
	return n, err
}

// UserSummary 是运维面板用户列表用的扁平结构，一次查询带上设备数。
type UserSummary struct {
	ID                string
	Name              string
	Passwordless      bool
	IsAdmin           bool
	IsDisabled        bool
	MaxParentalRating int
	MaxActiveSessions int
	AllowDownload     bool
	AllowPlayback     bool
	PlayWindowRaw     string
	LastLoginAt       *time.Time
	LastActiveAt      *time.Time
	DeviceCount       int
}

func (d *DB) UserSummaries(ctx context.Context) ([]*UserSummary, error) {
	// DeviceCount 只算还有有效登录凭据的设备：改密码/开关无密码会吊销旧 token，
	// 但 devices 表保留历史记录，直接 COUNT 会一直显示曾经登录过的全部设备。
	now := time.Now().Unix()
	rows, err := d.QueryContext(ctx,
		`SELECT u.id, u.name, u.passwordless, u.is_admin, u.is_disabled, u.max_parental_rating,
		        u.max_active_sessions, u.allow_download, u.allow_playback, u.play_window,
		        u.last_login_at, u.last_active_at,
		        (SELECT COUNT(*) FROM devices d
		          WHERE d.user_id = u.id
		            AND EXISTS (
		              SELECT 1 FROM access_tokens t
		               WHERE t.user_id = d.user_id
		                 AND t.device_id = d.device_id
		                 AND (t.expires_at IS NULL OR t.expires_at > ?)
		            ))
		   FROM users u
		  ORDER BY u.is_admin DESC, u.is_disabled ASC, u.name`,
		now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*UserSummary, 0, 4)
	for rows.Next() {
		var (
			v            UserSummary
			passwordless int
			admin        int
			disabled     int
			allowDL      int
			allowPlay    int
			last         sql.NullInt64
			active       sql.NullInt64
		)
		if err := rows.Scan(&v.ID, &v.Name, &passwordless, &admin, &disabled, &v.MaxParentalRating,
			&v.MaxActiveSessions, &allowDL, &allowPlay, &v.PlayWindowRaw, &last, &active, &v.DeviceCount); err != nil {
			return nil, err
		}
		v.Passwordless = passwordless != 0
		v.IsAdmin = admin != 0
		v.IsDisabled = disabled != 0
		v.AllowDownload = allowDL != 0
		v.AllowPlayback = allowPlay != 0
		if last.Valid {
			t := time.Unix(last.Int64, 0)
			v.LastLoginAt = &t
		}
		if active.Valid {
			t := time.Unix(active.Int64, 0)
			v.LastActiveAt = &t
		}
		out = append(out, &v)
	}
	return out, rows.Err()
}

// ---------- 设备 ----------

func (d *DB) UpsertDevice(ctx context.Context, userID, deviceID, client, name, ip, appVersion string) error {
	if deviceID == "" {
		deviceID = "unknown"
	}
	now := time.Now().Unix()
	_, err := d.ExecContext(ctx,
		`INSERT INTO devices (id, user_id, device_id, client, name, last_ip, app_version, last_seen_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (user_id, device_id) DO UPDATE SET
		   client = excluded.client,
		   name = excluded.name,
		   last_ip = CASE WHEN excluded.last_ip <> '' THEN excluded.last_ip ELSE devices.last_ip END,
		   app_version = CASE WHEN excluded.app_version <> '' THEN excluded.app_version ELSE devices.app_version END,
		   last_seen_at = excluded.last_seen_at`,
		mustID(), userID, deviceID, client, name, ip, appVersion, now,
	)
	return err
}

// Device 是「设备管理」列表的一行。
type Device struct {
	DeviceID   string
	Client     string
	Name       string
	LastIP     string
	LastSeenAt time.Time
	TokenCount int
}

// ListDevices 列出某个用户登录过的设备，附带该设备当前有效的 token 数。
func (d *DB) ListDevices(ctx context.Context, userID string) ([]*Device, error) {
	now := time.Now().Unix()
	rows, err := d.QueryContext(ctx,
		`SELECT d.device_id, d.client, d.name, d.last_ip, COALESCE(d.last_seen_at, 0),
		        (SELECT COUNT(*) FROM access_tokens t
		          WHERE t.user_id = d.user_id
		            AND t.device_id = d.device_id
		            AND (t.expires_at IS NULL OR t.expires_at > ?))
		   FROM devices d
		  WHERE d.user_id = ?
		  ORDER BY COALESCE(d.last_seen_at, 0) DESC`,
		now, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*Device, 0, 4)
	for rows.Next() {
		var (
			v    Device
			seen int64
		)
		if err := rows.Scan(&v.DeviceID, &v.Client, &v.Name, &v.LastIP, &seen, &v.TokenCount); err != nil {
			return nil, err
		}
		if seen > 0 {
			v.LastSeenAt = time.Unix(seen, 0)
		}
		out = append(out, &v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 有效设备优先，失效的历史记录沉到底部；同组内保持按最近活动倒序。
	sort.SliceStable(out, func(i, j int) bool {
		ai, aj := out[i].TokenCount > 0, out[j].TokenCount > 0
		if ai != aj {
			return ai
		}
		return out[i].LastSeenAt.After(out[j].LastSeenAt)
	})
	return out, nil
}

// DeleteDevice 吊销该设备的登录凭据并移除设备记录。
func (d *DB) DeleteDevice(ctx context.Context, userID, deviceID string) error {
	if _, err := d.ExecContext(ctx,
		`DELETE FROM access_tokens WHERE user_id = ? AND device_id = ?`, userID, deviceID,
	); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM devices WHERE user_id = ? AND device_id = ?`, userID, deviceID)
	return err
}

// ---------- 工具 ----------

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func AtoiOr0(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}
