package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// WatchIncrement 是一次播放进度上报折算出的观看增量。
// Seconds 是该次上报相比上次前进的秒数（已由调用方限制在合理范围内），
// Played 为 true 表示本次上报把条目判定为「已看完」。
type WatchIncrement struct {
	UserID  string
	ItemID  string
	Seconds int64
	Played  bool
	At      time.Time
}

// AddWatchTime 把观看时长累加进日 / 时段 / 条目三张聚合表。
// 观影年报依赖的数据只能从上线这天开始积累，所以写入要尽量轻：
// 单事务三次 UPSERT，WAL 下只占一次提交。
func (d *DB) AddWatchTime(ctx context.Context, inc WatchIncrement) error {
	if inc.UserID == "" || inc.ItemID == "" {
		return nil
	}
	if inc.Seconds <= 0 && !inc.Played {
		return nil
	}
	at := inc.At
	if at.IsZero() {
		at = time.Now()
	}
	plays := 0
	if inc.Played {
		plays = 1
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO watch_daily (user_id, day, seconds, plays) VALUES (?, ?, ?, ?)
ON CONFLICT(user_id, day) DO UPDATE SET
  seconds = seconds + excluded.seconds,
  plays = plays + excluded.plays`,
		inc.UserID, at.Format("2006-01-02"), inc.Seconds, plays); err != nil {
		return err
	}
	if inc.Seconds > 0 {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO watch_hourly (user_id, year, hour, seconds) VALUES (?, ?, ?, ?)
ON CONFLICT(user_id, year, hour) DO UPDATE SET seconds = seconds + excluded.seconds`,
			inc.UserID, at.Year(), at.Hour(), inc.Seconds); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO watch_items (user_id, item_id, seconds, plays, last_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(user_id, item_id) DO UPDATE SET
  seconds = seconds + excluded.seconds,
  plays = plays + excluded.plays,
  last_at = MAX(last_at, excluded.last_at)`,
		inc.UserID, inc.ItemID, inc.Seconds, plays, at.Unix()); err != nil {
		return err
	}
	// 按年单独累计：年报看某一年的偏好 / 看得最多，不能拿条目的终身累计值。
	if _, err := tx.ExecContext(ctx, `
INSERT INTO watch_item_years (user_id, year, item_id, seconds, plays, last_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(user_id, year, item_id) DO UPDATE SET
  seconds = seconds + excluded.seconds,
  plays = plays + excluded.plays,
  last_at = MAX(last_at, excluded.last_at)`,
		inc.UserID, at.Year(), inc.ItemID, inc.Seconds, plays, at.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// WatchDay 是某一天的观看汇总。
type WatchDay struct {
	Day     string `json:"Day"`
	Seconds int64  `json:"Seconds"`
	Plays   int64  `json:"Plays"`
}

// WatchDays 返回 [from, to] 日期区间内有观看记录的每天汇总（按日期升序）。
// from / to 为本地日期字符串 YYYY-MM-DD。
func (d *DB) WatchDays(ctx context.Context, userID, from, to string) ([]WatchDay, error) {
	rows, err := d.QueryContext(ctx, `
SELECT day, seconds, plays FROM watch_daily
WHERE user_id = ? AND day >= ? AND day <= ?
ORDER BY day`, userID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WatchDay, 0, 64)
	for rows.Next() {
		var w WatchDay
		if err := rows.Scan(&w.Day, &w.Seconds, &w.Plays); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WatchHours 返回某年 0-23 点各时段的累计观看秒数。
func (d *DB) WatchHours(ctx context.Context, userID string, year int) ([24]int64, error) {
	var hours [24]int64
	rows, err := d.QueryContext(ctx, `
SELECT hour, seconds FROM watch_hourly WHERE user_id = ? AND year = ?`, userID, year)
	if err != nil {
		return hours, err
	}
	defer rows.Close()
	for rows.Next() {
		var h int
		var sec int64
		if err := rows.Scan(&h, &sec); err != nil {
			return hours, err
		}
		if h >= 0 && h < 24 {
			hours[h] += sec
		}
	}
	return hours, rows.Err()
}

// WatchItemStat 是单个条目在统计周期内的观看情况，已经归并到剧集一级：
// 单集按所属剧集汇总（Title 为剧名，Genres 为剧集类型），电影保持自身。
type WatchItemStat struct {
	ItemID   string // 代表条目：剧集 ID 或电影 ID
	Type     string // Movie / Series
	Title    string
	Year     int
	Rating   float64
	Seconds  int64
	Plays    int64
	Genres   string // JSON 数组
	LastAt   int64
	Episodes int // 看过的单集数（电影为 0）
}

// WatchItemStats 把某一年（year <= 0 表示全部年份）的观看记录归并到剧集一级后返回，
// 按观看秒数降序。数据来自按年聚合的 watch_item_years，同一部片跨年观看时
// 不会把往年的时长算进今年的报告。
func (d *DB) WatchItemStats(ctx context.Context, userID string, year int) ([]*WatchItemStat, error) {
	q := `
SELECT w.item_id, w.seconds, w.plays, w.last_at,
       i.type, i.name, i.series_id, i.genres, i.production_year, i.community_rating,
       COALESCE(s.type, ''), COALESCE(s.name, ''), COALESCE(s.genres, ''),
       COALESCE(s.production_year, 0), COALESCE(s.community_rating, 0)
FROM watch_item_years w
JOIN items i ON i.id = w.item_id
LEFT JOIN items s ON s.id = i.series_id
WHERE w.user_id = ?`
	args := []any{userID}
	if year > 0 {
		q += ` AND w.year = ?`
		args = append(args, year)
	}
	q += `
ORDER BY w.seconds DESC
LIMIT 5000`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byKey := make(map[string]*WatchItemStat, 64)
	order := make([]string, 0, 64)
	// 全部年份汇总时同一集可能出现在多个年份行里，Episodes 按单集去重计数。
	epSeen := make(map[string]bool, 64)
	for rows.Next() {
		var (
			itemID, typ, name, seriesID, genres, sType, sName, sGenres string
			seconds, plays, lastAt                                     int64
			prodYear, sYear                                            int
			rating, sRating                                            float64
		)
		if err := rows.Scan(&itemID, &seconds, &plays, &lastAt,
			&typ, &name, &seriesID, &genres, &prodYear, &rating,
			&sType, &sName, &sGenres, &sYear, &sRating); err != nil {
			return nil, err
		}
		st := &WatchItemStat{ItemID: itemID, Type: typ, Title: name, Year: prodYear, Rating: rating, Genres: genres}
		isEpisode := typ == TypeEpisode && seriesID != ""
		if isEpisode {
			st.ItemID = seriesID
			st.Type = TypeSeries
			if sName != "" {
				st.Title = sName
			}
			if sGenres != "" {
				st.Genres = sGenres
			}
			if sYear > 0 {
				st.Year = sYear
			}
			st.Rating = sRating
		}
		if _, ok := byKey[st.ItemID]; !ok {
			byKey[st.ItemID] = st
			order = append(order, st.ItemID)
		}
		agg := byKey[st.ItemID]
		agg.Seconds += seconds
		agg.Plays += plays
		if lastAt > agg.LastAt {
			agg.LastAt = lastAt
		}
		if isEpisode && !epSeen[itemID] {
			epSeen[itemID] = true
			agg.Episodes++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*WatchItemStat, 0, len(order))
	for _, id := range order {
		out = append(out, byKey[id])
	}
	// SQL 的排序是单集 / 单条口径；归并到剧集后必须按合计时长重排，
	// 否则「看得最多」会被某一集时长特别长的条目带偏。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Seconds != out[j].Seconds {
			return out[i].Seconds > out[j].Seconds
		}
		if out[i].Plays != out[j].Plays {
			return out[i].Plays > out[j].Plays
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

// FollowedSeries 返回用户「在追」的剧集：收藏的剧集，或看过至少一集
// （有进度 / 已看完）的剧集。追剧日历只关心这些，避免把整库几千部剧
// 都去查一遍 TMDB。limit <= 0 时默认 100。
func (d *DB) FollowedSeries(ctx context.Context, userID string, limit int) ([]*Item, error) {
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	// 先在 playstates 上算「在追剧集 ID」（item_type / series_id 由触发器冗余维护，
	// 见 playstates_meta.go），再回 items 取整行。旧写法对每部剧做两个相关子查询，
	// 7500 部剧要逐个回查 items/playstates，单次约 900ms；改写后约 10ms。
	rows, err := d.QueryContext(ctx, `
WITH followed(sid) AS (
  SELECT p.item_id FROM playstates p
  WHERE p.user_id = ? AND p.is_favorite = 1 AND p.item_type = ?
  UNION
  SELECT p.series_id FROM playstates p
  WHERE p.user_id = ? AND p.series_id <> '' AND (p.played = 1 OR p.position_ticks > 0)
)
SELECT `+itemColumns+` FROM items s
JOIN followed f ON f.sid = s.id
WHERE s.type = ?
ORDER BY s.updated_at DESC
LIMIT ?`, userID, TypeSeries, userID, TypeSeries, limit)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, limit)
}

// PlaybackSessionPosition 返回会话上一次记录的播放位置（ticks）。
// 观影统计用它和新上报的位置做差，得到这次心跳实际看了多久。
func (d *DB) PlaybackSessionPosition(ctx context.Context, id string) (int64, bool, error) {
	var pos int64
	err := d.QueryRowContext(ctx, `SELECT position_ticks FROM playback_sessions WHERE id = ?`, id).Scan(&pos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return pos, true, nil
}
