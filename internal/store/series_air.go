package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SeriesAir 是剧集在 TMDB 的播出状态：最新一集与下一集。
type SeriesAir struct {
	ItemID      string // 剧集条目 ID
	Status      string // Returning Series / Ended / Canceled ...
	NextAirDate string // YYYY-MM-DD，空表示没有下一集
	NextSeason  int
	NextEpisode int
	NextName    string
	LastAirDate string
	LastSeason  int
	LastEpisode int
	LastName    string
	UpdatedAt   int64
}

// UpsertSeriesAir 写入（覆盖）一部剧的播出信息；刮削和日历刷新都走这里。
func (d *DB) UpsertSeriesAir(ctx context.Context, a *SeriesAir) error {
	if a == nil || a.ItemID == "" {
		return nil
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO series_air (
  item_id, status, next_air_date, next_season, next_episode, next_name,
  last_air_date, last_season, last_episode, last_name, updated_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(item_id) DO UPDATE SET
  status = excluded.status,
  next_air_date = excluded.next_air_date,
  next_season = excluded.next_season,
  next_episode = excluded.next_episode,
  next_name = excluded.next_name,
  last_air_date = excluded.last_air_date,
  last_season = excluded.last_season,
  last_episode = excluded.last_episode,
  last_name = excluded.last_name,
  updated_at = excluded.updated_at`,
		a.ItemID, a.Status, a.NextAirDate, a.NextSeason, a.NextEpisode, a.NextName,
		a.LastAirDate, a.LastSeason, a.LastEpisode, a.LastName, a.UpdatedAt)
	return err
}

// SeriesAirForItems 批量读取剧集的播出信息，缺失的条目不在返回 map 里。
func (d *DB) SeriesAirForItems(ctx context.Context, itemIDs []string) (map[string]*SeriesAir, error) {
	out := make(map[string]*SeriesAir, len(itemIDs))
	if len(itemIDs) == 0 {
		return out, nil
	}
	rows, err := d.QueryContext(ctx, `
SELECT item_id, status, next_air_date, next_season, next_episode, next_name,
       last_air_date, last_season, last_episode, last_name, updated_at
FROM series_air WHERE item_id IN (`+placeholders(len(itemIDs))+`)`, stringsToAny(itemIDs)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a SeriesAir
		if err := rows.Scan(&a.ItemID, &a.Status, &a.NextAirDate, &a.NextSeason, &a.NextEpisode, &a.NextName,
			&a.LastAirDate, &a.LastSeason, &a.LastEpisode, &a.LastName, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out[a.ItemID] = &a
	}
	return out, rows.Err()
}

func stringsToAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// EpisodeRef 定位一部剧的某一集。
type EpisodeRef struct {
	SeriesID string
	Season   int
	Episode  int
}

// EpisodeExistence 一次性判断一批单集是否已入库，返回存在的集合。
// 追剧日历原先逐部、逐集调用 EpisodeExists，在追剧集多时一次请求要发上百条
// SQL；这里按 120 个三元组一组拼 OR 条件批量查，一次往返解决。
func (d *DB) EpisodeExistence(ctx context.Context, refs []EpisodeRef) (map[EpisodeRef]bool, error) {
	out := make(map[EpisodeRef]bool, len(refs))
	uniq := make([]EpisodeRef, 0, len(refs))
	seen := make(map[EpisodeRef]bool, len(refs))
	for _, ref := range refs {
		if ref.SeriesID == "" || ref.Episode <= 0 || seen[ref] {
			continue
		}
		seen[ref] = true
		uniq = append(uniq, ref)
	}
	const chunk = 120
	for start := 0; start < len(uniq); start += chunk {
		end := min(start+chunk, len(uniq))
		part := uniq[start:end]
		var q strings.Builder
		q.WriteString(`SELECT series_id, parent_index_number, index_number FROM items WHERE type = ? AND (`)
		args := make([]any, 0, 1+len(part)*3)
		args = append(args, TypeEpisode)
		for i, ref := range part {
			if i > 0 {
				q.WriteString(" OR ")
			}
			q.WriteString("(series_id = ? AND parent_index_number = ? AND index_number = ?)")
			args = append(args, ref.SeriesID, ref.Season, ref.Episode)
		}
		q.WriteString(")")
		err := func() error {
			rows, err := d.QueryContext(ctx, q.String(), args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var ref EpisodeRef
				if err := rows.Scan(&ref.SeriesID, &ref.Season, &ref.Episode); err != nil {
					return err
				}
				out[ref] = true
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// EpisodeExists 判断某剧的「第 season 季第 episode 集」是否已经入库，
// 返回存在的单集条目 ID；不存在时返回空串。追剧日历用它标「已到货」。
func (d *DB) EpisodeExists(ctx context.Context, seriesID string, season, episode int) (string, error) {
	if seriesID == "" || episode <= 0 {
		return "", nil
	}
	var id string
	err := d.QueryRowContext(ctx, `
SELECT id FROM items
WHERE series_id = ? AND type = ? AND parent_index_number = ? AND index_number = ?
LIMIT 1`, seriesID, TypeEpisode, season, episode).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}
