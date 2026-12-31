package store

import (
	"context"
	"strings"
	"time"
)

// PlayedPercent 是自动标记已播的进度阈值，和 Jellyfin/Emby 客户端习惯一致。
const PlayedPercent = 90

const (
	// PlayedTailTicks 是「离结尾这么近也算看完」的容差。客户端普遍在片尾曲
	// 开始时停，位置停在 88–90% 之间，只按 90% 判定会漏标。例如 1500s 的
	// 番剧停在 1349s（89.9%），差 1.4 秒没标上。
	PlayedTailTicks = int64(3 * 60 * 10_000_000)
	// PlayedTailFloorPercent 是尾部容差生效的最低进度，避免短片停在
	// 七八成就被当成看完。
	PlayedTailFloorPercent = 80
)

// IsPlayed 判断进度是否算看完：过 90%，或已进最低进度且离结尾在容差内。
// 时长未知时无法判定，返回 false。
func IsPlayed(positionTicks, runTimeTicks int64) bool {
	if runTimeTicks <= 0 {
		return false
	}
	if positionTicks >= runTimeTicks*PlayedPercent/100 {
		return true
	}
	return positionTicks >= runTimeTicks*PlayedTailFloorPercent/100 &&
		runTimeTicks-positionTicks <= PlayedTailTicks
}

const (
	// PlaybackSessionTTL 是会话被视为「仍在播放」的最长静默时间。
	// 部分客户端不发 /Sessions/Playing/Stopped，只能靠 TTL 兜底。
	PlaybackSessionTTL = 30 * time.Minute
	// PlaybackSessionRetention 是数据库里保留会话记录的时间。
	// 暂停超过 TTL 的会话只是不显示，但记录要留久一点，
	// 这样恢复播放时还能判断「暂停 → 继续」并补历史/通知。
	PlaybackSessionRetention = 24 * time.Hour
)

type PlaybackSession struct {
	ID            string
	UserID        string
	UserName      string
	DeviceID      string
	DeviceName    string
	Client        string
	AppVersion    string
	LastIP        string
	ItemID        string
	PositionTicks int64
	IsPaused      bool
	StartedAt     time.Time
	UpdatedAt     time.Time
}

// UpsertPlaybackSession 记录/更新一次播放会话。
func (d *DB) UpsertPlaybackSession(ctx context.Context, s *PlaybackSession) error {
	now := time.Now().Unix()
	if s.StartedAt.IsZero() {
		s.StartedAt = time.Unix(now, 0)
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO playback_sessions (id, user_id, device_id, item_id, position_ticks, is_paused, started_at, updated_at)
VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  user_id        = excluded.user_id,
  device_id      = excluded.device_id,
  item_id        = excluded.item_id,
  position_ticks = excluded.position_ticks,
  is_paused      = excluded.is_paused,
  updated_at     = excluded.updated_at`,
		s.ID, s.UserID, s.DeviceID, s.ItemID, s.PositionTicks, boolInt(s.IsPaused),
		s.StartedAt.Unix(), now,
	)
	return err
}

func (d *DB) DeletePlaybackSession(ctx context.Context, id string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM playback_sessions WHERE id = ?`, id)
	return err
}

// BackfillPlayedFromProgress 把进度已到阈值、但仍未标记已播的记录补齐。
// 老版本只在 Stopped 时判定，很多客户端没发或位置为 0，留下了大量「快看完但未播」。
func (d *DB) BackfillPlayedFromProgress(ctx context.Context, percent int) (int64, error) {
	if percent <= 0 {
		percent = PlayedPercent
	}
	res, err := d.ExecContext(ctx, `
UPDATE playstates SET played = 1, position_ticks = 0
WHERE played = 0 AND position_ticks > 0
  AND EXISTS (
    SELECT 1 FROM items i
    WHERE i.id = playstates.item_id
      AND i.run_time_ticks > 0
      AND (
        playstates.position_ticks * 100 >= i.run_time_ticks * ?
        OR (
          playstates.position_ticks * 100 >= i.run_time_ticks * ?
          AND i.run_time_ticks - playstates.position_ticks <= ?
        )
      )
  )`, percent, PlayedTailFloorPercent, PlayedTailTicks)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ActiveSessionCountExcluding 统计用户在 since 之后仍有心跳的会话数。
// excludeDevice 用来排除当前设备：同一台机器切集时旧会话还在表里，
// 不排除会把自己算成多路并发。
func (d *DB) ActiveSessionCountExcluding(ctx context.Context, userID, excludeDevice string, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM playback_sessions
		  WHERE user_id = ? AND updated_at > ? AND (? = '' OR device_id <> ?)`,
		userID, since.Unix(), excludeDevice, excludeDevice,
	).Scan(&n)
	return n, err
}

// PurgeStalePlaybackSessions 删除超过 TTL 没更新的会话记录。
func (d *DB) PurgeStalePlaybackSessions(ctx context.Context, before time.Time) (int64, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM playback_sessions WHERE updated_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *DB) ListPlaybackSessions(ctx context.Context) ([]*PlaybackSession, error) {
	rows, err := d.QueryContext(ctx, `
SELECT s.id, s.user_id, COALESCE(u.name, ''), s.device_id,
       COALESCE(d.name, ''), COALESCE(d.client, ''), COALESCE(d.app_version, ''),
       COALESCE(d.last_ip, ''),
       s.item_id, s.position_ticks, s.is_paused, s.started_at, s.updated_at
FROM playback_sessions s
LEFT JOIN users u ON u.id = s.user_id
LEFT JOIN devices d ON d.user_id = s.user_id AND d.device_id = s.device_id
WHERE s.updated_at >= ?
ORDER BY s.updated_at DESC
LIMIT 50`, time.Now().Add(-PlaybackSessionTTL).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*PlaybackSession, 0, 8)
	for rows.Next() {
		var (
			s     PlaybackSession
			pause int
			start int64
			upd   int64
		)
		if err := rows.Scan(
			&s.ID, &s.UserID, &s.UserName, &s.DeviceID, &s.DeviceName, &s.Client,
			&s.AppVersion, &s.LastIP,
			&s.ItemID, &s.PositionTicks,
			&pause, &start, &upd,
		); err != nil {
			return nil, err
		}
		s.IsPaused = pause != 0
		s.StartedAt = time.Unix(start, 0)
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}

// UpsertPlaystate 写入播放进度。played 一旦为真就不再回退。
func (d *DB) UpsertPlaystate(ctx context.Context, userID, itemID string, positionTicks int64, played bool) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, hide_from_resume, updated_at)
VALUES (?,?,?,?,0,0,?)
ON CONFLICT(user_id, item_id) DO UPDATE SET
  position_ticks = excluded.position_ticks,
  played         = CASE WHEN excluded.played = 1 THEN 1 ELSE playstates.played END,
  -- 重新播放/上报进度说明用户又要看这部片了，取消「从继续观看移除」。
  hide_from_resume = 0,
  updated_at     = excluded.updated_at`,
		userID, itemID, positionTicks, boolInt(played), time.Now().Unix(),
	)
	return err
}

// SavePlaybackProgress 在同一事务里写入一次进度心跳：更新（或删除）播放会话
// 并 upsert 条目观看进度。原来两次独立提交各写一次 WAL，心跳每 10 秒一次，
// 还会和探测、扫描抢写锁；合并后一次提交完成。
// session 非空时更新会话；session 为空且 deleteSessionID 非空时删除会话。
func (d *DB) SavePlaybackProgress(ctx context.Context, session *PlaybackSession, deleteSessionID, userID, itemID string, positionTicks int64, played bool) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	switch {
	case session != nil:
		if session.StartedAt.IsZero() {
			session.StartedAt = time.Unix(now, 0)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO playback_sessions (id, user_id, device_id, item_id, position_ticks, is_paused, started_at, updated_at)
VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  user_id        = excluded.user_id,
  device_id      = excluded.device_id,
  item_id        = excluded.item_id,
  position_ticks = excluded.position_ticks,
  is_paused      = excluded.is_paused,
  updated_at     = excluded.updated_at`,
			session.ID, session.UserID, session.DeviceID, session.ItemID, session.PositionTicks,
			boolInt(session.IsPaused), session.StartedAt.Unix(), now); err != nil {
			return err
		}
	case deleteSessionID != "":
		if _, err := tx.ExecContext(ctx, `DELETE FROM playback_sessions WHERE id = ?`, deleteSessionID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, hide_from_resume, updated_at)
VALUES (?,?,?,?,0,0,?)
ON CONFLICT(user_id, item_id) DO UPDATE SET
  position_ticks = excluded.position_ticks,
  played         = CASE WHEN excluded.played = 1 THEN 1 ELSE playstates.played END,
  -- 重新播放/上报进度说明用户又要看这部片了，取消「从继续观看移除」。
  hide_from_resume = 0,
  updated_at     = excluded.updated_at`,
		userID, itemID, positionTicks, boolInt(played), now); err != nil {
		return err
	}
	return tx.Commit()
}

// SetHideFromResume 把条目从「继续观看」里隐藏/恢复。
// 只改标记，不清 position_ticks，也不动已看和收藏。
func (d *DB) SetHideFromResume(ctx context.Context, userID, itemID string, hide bool) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, hide_from_resume, updated_at)
VALUES (?,?,0,0,0,?,?)
ON CONFLICT(user_id, item_id) DO UPDATE SET
  hide_from_resume = excluded.hide_from_resume,
  updated_at       = excluded.updated_at`,
		userID, itemID, boolInt(hide), time.Now().Unix())
	return err
}

// Playstate 是某用户在某条目上的观看状态。
type Playstate struct {
	ItemID        string
	PositionTicks int64
	Played        bool
	IsFavorite    bool
	UpdatedAt     time.Time
}

// WatchProgress 是剧集/季的观看聚合，用于客户端的「未看集数」角标。
type WatchProgress struct {
	Unplayed int
	Total    int
}

// Playstates 批量取播放状态；没有记录的条目不进 map。
func (d *DB) Playstates(ctx context.Context, userID string, itemIDs []string) (map[string]Playstate, error) {
	return d.playstates(context.Background(), userID, itemIDs)
}

func (d *DB) playstates(ctx context.Context, userID string, itemIDs []string) (map[string]Playstate, error) {
	out := make(map[string]Playstate, len(itemIDs))
	if userID == "" || len(itemIDs) == 0 {
		return out, nil
	}

	// SQLite 变量数有上限，分批查。
	const chunk = 400
	for start := 0; start < len(itemIDs); start += chunk {
		end := start + chunk
		if end > len(itemIDs) {
			end = len(itemIDs)
		}
		ids := itemIDs[start:end]

		q := `SELECT item_id, position_ticks, played, is_favorite, updated_at
FROM playstates WHERE user_id = ? AND item_id IN (` + placeholders(len(ids)) + `)`
		args := make([]any, 0, len(ids)+1)
		args = append(args, userID)
		for _, id := range ids {
			args = append(args, id)
		}

		rows, err := d.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				ps  Playstate
				pl  int
				fav int
				upd int64
			)
			if err := rows.Scan(&ps.ItemID, &ps.PositionTicks, &pl, &fav, &upd); err != nil {
				return nil, err
			}
			ps.Played = pl != 0
			ps.IsFavorite = fav != 0
			ps.UpdatedAt = time.Unix(upd, 0)
			out[ps.ItemID] = ps
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ResumeItemIDs 返回「继续观看」条目：有进度且未看完，按最近播放倒序。
// libraryIDs 为空表示不限库；maxRating > 0 时过滤超过家长分级的条目。
// 两个过滤条件都进 SQL，保证 TotalRecordCount 和分页一致。
// parentID 用变参保持旧调用兼容：库内「继续观看」必须按父级过滤，
// 否则会把其它库的进度混进来。
func (d *DB) ResumeItemIDs(ctx context.Context, userID string, types, libraryIDs []string, maxRating, limit, start int, parentID ...string) ([]string, int, error) {
	where := []string{"p.user_id = ?", "p.played = 0", "p.position_ticks > 0", "p.hide_from_resume = 0"}
	args := []any{userID}
	if len(types) > 0 {
		where = append(where, "i.type IN ("+placeholders(len(types))+")")
		for _, t := range types {
			args = append(args, t)
		}
	}
	if len(libraryIDs) > 0 {
		where = append(where, "i.library_id IN ("+placeholders(len(libraryIDs))+")")
		for _, id := range libraryIDs {
			args = append(args, id)
		}
	}
	if maxRating > 0 {
		where = append(where, "(i.rating_score = 0 OR i.rating_score <= ?)")
		args = append(args, maxRating)
	}
	if len(parentID) > 0 && parentID[0] != "" {
		pid := parentID[0]
		if it, err := d.GetItem(ctx, pid); err == nil {
			switch it.Type {
			case TypeSeries:
				where = append(where, "i.series_id = ?")
			case TypeSeason:
				where = append(where, "i.season_id = ?")
			default:
				where = append(where, "i.parent_id = ?")
			}
			args = append(args, it.ID)
		} else if _, err := d.GetLibrary(ctx, pid); err == nil {
			where = append(where, "i.library_id = ?")
			args = append(args, pid)
		} else {
			// 未知父级返回空，不能退化成全量列表。
			return []string{}, 0, nil
		}
	}

	cond := strings.Join(where, " AND ")

	// 同一部剧的多个单集都有进度时，只保留最近看的那一集，
	// 否则「继续观看」会整季铺满同一张海报。电影按自身 ID 分组。
	const resumeGroup = `CASE WHEN i.type = 'Episode'
		AND i.series_id IS NOT NULL AND i.series_id <> ''
		THEN i.series_id ELSE i.id END`

	var total int
	if err := d.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT `+resumeGroup+`)
FROM playstates p JOIN items i ON i.id = p.item_id WHERE `+cond,
		args...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}

	if limit <= 0 {
		limit = 20
	}
	q := `WITH base AS (
	SELECT p.item_id, p.updated_at, ` + resumeGroup + ` AS grp
	FROM playstates p JOIN items i ON i.id = p.item_id
	WHERE ` + cond + `
), ranked AS (
	SELECT item_id, updated_at,
	       ROW_NUMBER() OVER (PARTITION BY grp ORDER BY updated_at DESC, item_id) AS rn
	FROM base
)
SELECT item_id FROM ranked WHERE rn = 1
ORDER BY updated_at DESC, item_id
LIMIT ? OFFSET ?`

	rows, err := d.QueryContext(ctx, q, append(args, limit, max0(start))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	return ids, total, rows.Err()
}

// SetPlayed 标记已看/未看。标记已看时把进度清零，符合 Jellyfin 的语义。
func (d *DB) SetPlayed(ctx context.Context, userID, itemID string, played bool) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, updated_at)
VALUES (?,?,0,?,0,?)
ON CONFLICT(user_id, item_id) DO UPDATE SET
  played = excluded.played,
  position_ticks = CASE WHEN excluded.played = 1 THEN 0 ELSE playstates.position_ticks END,
  updated_at = excluded.updated_at`,
		userID, itemID, boolInt(played), time.Now().Unix())
	return err
}

// SetFavorite 切换收藏，不影响进度和已看状态。
func (d *DB) SetFavorite(ctx context.Context, userID, itemID string, favorite bool) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO playstates (user_id, item_id, position_ticks, played, is_favorite, updated_at)
VALUES (?,?,0,0,?,?)
ON CONFLICT(user_id, item_id) DO UPDATE SET
  is_favorite = excluded.is_favorite,
  updated_at = excluded.updated_at`,
		userID, itemID, boolInt(favorite), time.Now().Unix())
	return err
}

// WatchProgress 统计剧集/季下有多少集没看。
// column 只接受 "series_id" 或 "season_id"（不接受外部输入，调用方写死）。
func (d *DB) WatchProgress(ctx context.Context, userID, column string, ids []string) (map[string]WatchProgress, error) {
	out := make(map[string]WatchProgress, len(ids))
	if userID == "" || len(ids) == 0 {
		return out, nil
	}

	// 剧集：总集数来自 (series_id, type) 覆盖索引，已看集数直接按用户的
	// playstates 冗余列聚合（playstates 已带 series_id/item_type），
	// 不再用 items LEFT JOIN playstates 逐集回表（200 部剧热查询也要 150ms+）。
	if column == "series_id" {
		// 400 一条时每块只按 400 个 series_id 走索引，7159 部剧要 3.2s；
		// 4000 一条降到 0.6s。modernc 的变量上限是 32766，4000 很安全。
		const chunk = 4000
		totals := make(map[string]int, len(ids))
		for start := 0; start < len(ids); start += chunk {
			end := start + chunk
			if end > len(ids) {
				end = len(ids)
			}
			part := ids[start:end]
			args := make([]any, 0, len(part))
			for _, id := range part {
				args = append(args, id)
			}
			rows, err := d.QueryContext(ctx, `SELECT series_id, COUNT(*) FROM items INDEXED BY idx_items_series_type
WHERE series_id <> '' AND type = 'Episode' AND series_id IN (`+placeholders(len(part))+`)
GROUP BY series_id, type`, args...)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				var n int
				if err := rows.Scan(&id, &n); err != nil {
					return nil, err
				}
				totals[id] = n
			}
			err = rows.Err()
			if err != nil {
				return nil, err
			}
		}

		watched := make(map[string]int, len(totals))
		for start := 0; start < len(ids); start += chunk {
			end := start + chunk
			if end > len(ids) {
				end = len(ids)
			}
			part := ids[start:end]
			args := make([]any, 0, len(part)+1)
			args = append(args, userID)
			for _, id := range part {
				args = append(args, id)
			}
			rows, err := d.QueryContext(ctx, `SELECT series_id, COUNT(*) FROM playstates INDEXED BY idx_playstates_user_played
WHERE user_id = ? AND played = 1 AND item_type = 'Episode' AND series_id IN (`+placeholders(len(part))+`)
GROUP BY series_id`, args...)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				var n int
				if err := rows.Scan(&id, &n); err != nil {
					return nil, err
				}
				watched[id] = n
			}
			err = rows.Err()
			if err != nil {
				return nil, err
			}
		}
		for id, total := range totals {
			w := watched[id]
			if w > total {
				w = total
			}
			out[id] = WatchProgress{Total: total, Unplayed: total - w}
		}
		return out, nil
	}

	// 季维度：仍按 season_id 聚合（季列表页用，数据量小）。
	// 400 一条时每块只按 400 个 series_id 走索引，7159 部剧要 3.2s；
	// 4000 一条降到 0.6s。modernc 的变量上限是 32766，4000 很安全。
	const chunk = 4000
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]

		q := `SELECT i.` + column + `,
       COUNT(*),
       SUM(CASE WHEN COALESCE(p.played, 0) = 0 THEN 1 ELSE 0 END)
FROM items i
LEFT JOIN playstates p ON p.user_id = ? AND p.item_id = i.id
WHERE i.type = 'Episode' AND i.` + column + ` IN (` + placeholders(len(part)) + `)
GROUP BY i.` + column

		args := make([]any, 0, len(part)+1)
		args = append(args, userID)
		for _, id := range part {
			args = append(args, id)
		}

		rows, err := d.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id    string
				total int
				unwat int
			)
			if err := rows.Scan(&id, &total, &unwat); err != nil {
				return nil, err
			}
			out[id] = WatchProgress{Unplayed: unwat, Total: total}
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// PlaybackStall 是一条播放卡顿记录。
type PlaybackStall struct {
	ID            string `json:"Id"`
	UserID        string `json:"UserId"`
	UserName      string `json:"UserName"`
	DeviceID      string `json:"DeviceId"`
	DeviceName    string `json:"DeviceName"`
	Client        string `json:"Client"`
	SessionID     string `json:"SessionId"`
	ItemID        string `json:"ItemId"`
	ItemName      string `json:"ItemName"`
	ItemType      string `json:"ItemType"`
	SourceID      string `json:"SourceId"`
	PositionTicks int64  `json:"PositionTicks"`
	StalledSec    int64  `json:"StalledSec"`
	CreatedAt     int64  `json:"CreatedAt"`
	RecoveredAt   int64  `json:"RecoveredAt"`
}

// InsertPlaybackStall 记录一次卡顿。
func (d *DB) InsertPlaybackStall(ctx context.Context, s *PlaybackStall) error {
	if s.ID == "" {
		s.ID = MustRandomHex(16)
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = time.Now().Unix()
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO playback_stalls (id, user_id, user_name, device_id, device_name, client,
  session_id, item_id, item_name, item_type, source_id, position_ticks,
  stalled_sec, created_at, recovered_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.UserName, s.DeviceID, s.DeviceName, s.Client,
		s.SessionID, s.ItemID, s.ItemName, s.ItemType, s.SourceID, s.PositionTicks,
		s.StalledSec, s.CreatedAt, s.RecoveredAt)
	return err
}

// RecoverPlaybackStall 把同一会话未恢复的卡顿记录标记为已恢复。
func (d *DB) RecoverPlaybackStall(ctx context.Context, sessionID string, stalledSec int64, at int64) error {
	if sessionID == "" {
		return nil
	}
	if at == 0 {
		at = time.Now().Unix()
	}
	_, err := d.ExecContext(ctx, `
UPDATE playback_stalls
SET recovered_at = ?, stalled_sec = CASE WHEN ? > 0 THEN ? ELSE stalled_sec END
WHERE session_id = ? AND recovered_at = 0`,
		at, stalledSec, stalledSec, sessionID)
	return err
}

// ListPlaybackStalls 返回 since 之后的卡顿记录，新的在前。
func (d *DB) ListPlaybackStalls(ctx context.Context, since int64, limit int) ([]*PlaybackStall, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := d.QueryContext(ctx, `
SELECT id, user_id, user_name, device_id, device_name, client, session_id,
       item_id, item_name, item_type, source_id, position_ticks, stalled_sec,
       created_at, recovered_at
FROM playback_stalls WHERE created_at >= ? ORDER BY created_at DESC LIMIT ?`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*PlaybackStall, 0, limit)
	for rows.Next() {
		var s PlaybackStall
		if err := rows.Scan(&s.ID, &s.UserID, &s.UserName, &s.DeviceID, &s.DeviceName,
			&s.Client, &s.SessionID, &s.ItemID, &s.ItemName, &s.ItemType, &s.SourceID,
			&s.PositionTicks, &s.StalledSec, &s.CreatedAt, &s.RecoveredAt); err != nil {
			return nil, err
		}
		out = append(out, &s)
	}
	return out, rows.Err()
}

// PurgePlaybackStalls 清理过旧的卡顿记录，避免长期运行无限增长。
func (d *DB) PurgePlaybackStalls(ctx context.Context, before int64) (int64, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM playback_stalls WHERE created_at < ?`, before)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
