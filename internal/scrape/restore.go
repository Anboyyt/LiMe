package scrape

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"lime/internal/store"
)

// ErrArtworkNotSupported 表示该条目类型不支持恢复默认封面/背景图。
var ErrArtworkNotSupported = errors.New("仅支持电影和剧集")

// RestoreArtwork 按 TMDB 重新下载默认海报/背景图并解锁（「恢复默认」），
// 返回新路径（空字符串表示 TMDB 没有这张图，已清空并解锁）。
// kind 支持 primary/poster 和 backdrop。
func (s *Scraper) RestoreArtwork(ctx context.Context, itemID, kind string) (string, error) {
	if s == nil || !s.Enabled() {
		return "", errors.New("未配置 TMDB Key，无法恢复默认封面")
	}
	it, err := s.db.GetItem(ctx, itemID)
	if err != nil {
		return "", err
	}
	col := strings.ToLower(strings.TrimSpace(kind))
	switch col {
	case "primary", "poster", "image":
		col = "primary"
	case "backdrop":
	default:
		return "", fmt.Errorf("unsupported artwork kind: %s", kind)
	}
	if it.Type != store.TypeMovie && it.Type != store.TypeSeries {
		return "", ErrArtworkNotSupported
	}
	if it.TmdbID == "" {
		return "", errors.New("条目没有 TMDB ID，无法恢复默认图")
	}

	var posterPath, backdropPath string
	if it.Type == store.TypeMovie {
		m, err := s.tmdb().Movie(ctx, it.TmdbID)
		if err != nil {
			return "", err
		}
		posterPath, backdropPath = m.PosterPath, m.BackdropPath
	} else {
		tv, err := s.tmdb().TVShow(ctx, it.TmdbID)
		if err != nil {
			return "", err
		}
		posterPath, backdropPath = tv.PosterPath, tv.BackdropPath
	}

	var rel string
	if col == "primary" {
		if posterPath != "" {
			rel, err = s.tmdb().DownloadImage(ctx, posterPath, s.PosterSize(), s.cfg.DataDir)
			if err != nil {
				return "", err
			}
		}
	} else if backdropPath != "" {
		rel, err = s.tmdb().DownloadImage(ctx, backdropPath, s.BackdropSize(), s.cfg.DataDir)
		if err != nil {
			return "", err
		}
	}

	// 下载成功才替换并解锁；剧集换图会级联季/单集的继承图（见 store.ReplaceArtwork）。
	oldRel, err := s.db.ReplaceArtwork(ctx, itemID, col, rel, false)
	if err != nil {
		return "", err
	}
	if col == "primary" {
		s.removeOldPoster(oldRel)
	} else {
		s.removeOldBackdrop(oldRel)
	}
	_ = s.db.ClearScrapeFailure(ctx, itemID, store.FailurePoster, store.FailureBackdrop)
	return rel, nil
}
