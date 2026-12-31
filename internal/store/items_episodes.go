package store

import (
	"context"
	"time"
)

// SeasonEpisodes 是一季里还没刮削的单集，按季聚合后一次 TMDB 请求补齐。
type SeasonEpisodes struct {
	SeasonID   string
	SeriesID   string
	TmdbID     string
	Season     int
	LibraryID  string
	EpisodeIDs []string
}

const (
	// EpisodeRecheckNew 是新剧未匹配单集的复查间隔。
	EpisodeRecheckNew = 7 * 24 * time.Hour
	// EpisodeRecheckOld 是老剧未匹配单集的复查间隔：TMDB 一般不会补老剧缺集，
	// 没必要每晚重拉同一季。
	EpisodeRecheckOld = 30 * 24 * time.Hour
	// EpisodeNewSeriesWindow 是「新剧」的判定窗口：剧集条目入库不满这么久
	// 按新剧处理，TMDB 可能陆续补全分集信息。
	EpisodeNewSeriesWindow = 30 * 24 * time.Hour
)

// EpisodeRecheckDue 判断一个未匹配单集是否到了重新尝试的时间。
// checkedAt 为 0（从未标记）立即到期；否则新剧满 7 天、老剧满 30 天再试。
// checkedAt 晚于 now 视为未到期，兼容错峰时间戳与时钟回拨。
func EpisodeRecheckDue(checkedAt, seriesCreatedAt, now int64) bool {
	if checkedAt <= 0 {
		return true
	}
	cooldown := int64(EpisodeRecheckOld / time.Second)
	if seriesCreatedAt >= now-int64(EpisodeNewSeriesWindow/time.Second) {
		cooldown = int64(EpisodeRecheckNew / time.Second)
	}
	return now-checkedAt >= cooldown
}

// SeasonsWithUnscrapedEpisodes 找出「季本身已刮过、但里面有单集没刮」的组。
// 全局刮削只处理电影/剧集/季，不直接处理单集；新增集数需要单独补。
// 已尝试过但 TMDB 季详情里没有对应集的单集按冷却期过滤（见 EpisodeRecheckDue），
// 避免每晚重复请求同一批季详情。
func (d *DB) SeasonsWithUnscrapedEpisodes(ctx context.Context) ([]SeasonEpisodes, error) {
	return d.SeasonsWithUnscrapedEpisodesAt(ctx, time.Now())
}

// SeasonsWithUnscrapedEpisodesAt 是 SeasonsWithUnscrapedEpisodes 的可注入时间版本，供测试使用。
func (d *DB) SeasonsWithUnscrapedEpisodesAt(ctx context.Context, now time.Time) ([]SeasonEpisodes, error) {
	rows, err := d.QueryContext(ctx, `
SELECT s.id, s.parent_id, COALESCE(s.tmdb_id, ''), s.index_number, e.id, e.episode_checked_at, COALESCE(ser.created_at, 0), COALESCE(s.library_id, '')
FROM items e
JOIN items s ON s.id = e.season_id
LEFT JOIN items ser ON ser.id = s.parent_id
WHERE e.type = 'Episode' AND e.scraped_at = 0 AND e.season_id <> ''
  AND s.type = 'Season' AND s.tmdb_id <> ''
ORDER BY s.id, e.parent_index_number, e.index_number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	nowUnix := now.Unix()
	out := make([]SeasonEpisodes, 0, 64)
	index := make(map[string]int, 64)
	for rows.Next() {
		var (
			seasonID, seriesID, tmdbID, episodeID, libraryID string
			season                                           int
			checkedAt, seriesCreatedAt                       int64
		)
		if err := rows.Scan(&seasonID, &seriesID, &tmdbID, &season, &episodeID, &checkedAt, &seriesCreatedAt, &libraryID); err != nil {
			return nil, err
		}
		if !EpisodeRecheckDue(checkedAt, seriesCreatedAt, nowUnix) {
			continue
		}
		i, ok := index[seasonID]
		if !ok {
			i = len(out)
			index[seasonID] = i
			out = append(out, SeasonEpisodes{
				SeasonID:  seasonID,
				SeriesID:  seriesID,
				TmdbID:    tmdbID,
				Season:    season,
				LibraryID: libraryID,
			})
		}
		out[i].EpisodeIDs = append(out[i].EpisodeIDs, episodeID)
	}
	return out, rows.Err()
}
