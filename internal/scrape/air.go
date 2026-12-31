package scrape

import (
	"context"
	"time"

	"lime/internal/store"
	"lime/internal/tmdb"
)

// seriesAirFromTV 把 TMDB 剧集详情里的播出信息转成 series_air 行。
func seriesAirFromTV(itemID string, tv *tmdb.TV) *store.SeriesAir {
	a := &store.SeriesAir{ItemID: itemID, Status: tv.Status, UpdatedAt: time.Now().Unix()}
	if ep := tv.NextEpisodeToAir; ep != nil {
		a.NextAirDate = ep.AirDate
		a.NextSeason = ep.SeasonNumber
		a.NextEpisode = ep.EpisodeNumber
		a.NextName = ep.Name
	}
	if ep := tv.LastEpisodeToAir; ep != nil {
		a.LastAirDate = ep.AirDate
		a.LastSeason = ep.SeasonNumber
		a.LastEpisode = ep.EpisodeNumber
		a.LastName = ep.Name
	}
	return a
}

// saveSeriesAir 在刮削剧集时顺手写入播出信息；失败只告警，不影响刮削结果。
func (s *Scraper) saveSeriesAir(ctx context.Context, itemID string, tv *tmdb.TV) {
	if err := s.db.UpsertSeriesAir(ctx, seriesAirFromTV(itemID, tv)); err != nil {
		s.log.Warn("save series air failed", "item", itemID, "err", err)
	}
}

// RefreshSeriesAir 轻量刷新一部剧的播出信息（追剧日历打开时对过期剧集调用）。
// TMDB 未配置或剧集没有 TMDB ID 时什么都不做。
func (s *Scraper) RefreshSeriesAir(ctx context.Context, itemID, tmdbID string) error {
	if s == nil || tmdbID == "" {
		return nil
	}
	client := s.tmdb()
	if client == nil || !client.Enabled() {
		return nil
	}
	tv, err := client.TVEpisodeAir(ctx, tmdbID)
	if err != nil {
		return err
	}
	return s.db.UpsertSeriesAir(ctx, seriesAirFromTV(itemID, tv))
}
