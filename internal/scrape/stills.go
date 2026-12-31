package scrape

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/nightly"
	"lime/internal/store"
)

// StillStatus 返回单集剧照回填进度。
func (s *Scraper) StillStatus() BackfillStatus {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	return s.still
}

// StartStillBackfill 按当前尺寸重新下载单集剧照；与海报/背景图任务互斥。
func (s *Scraper) StartStillBackfill() bool {
	s.backdropMu.Lock()
	if s.backdrop.Running || s.poster.Running || s.still.Running || s.art.Running || s.collection.Running {
		s.backdropMu.Unlock()
		return false
	}
	if !nightly.TryLock("still") {
		s.backdropMu.Unlock()
		return false
	}
	ctx, cancel := s.newBackfillContext()
	s.still = BackfillStatus{Running: true}
	s.stillCancel = cancel
	s.backdropMu.Unlock()
	go func() {
		defer cancel()
		s.runStillBackfill(ctx)
	}()
	return true
}

// StopStillBackfill 停止剧照回填，已处理的条目保留。
func (s *Scraper) StopStillBackfill() bool {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	if !s.still.Running || s.stillCancel == nil {
		return false
	}
	s.stillCancel()
	return true
}

func (s *Scraper) runStillBackfill(ctx context.Context) {
	total, err := s.db.CountSeriesSeasonsForStills(ctx)
	if err != nil {
		s.finishStill(err)
		return
	}
	s.backdropMu.Lock()
	s.still.Total = total
	s.backdropMu.Unlock()
	if total == 0 {
		s.finishStill(nil)
		return
	}

	workers := s.cfg.BackdropWorkers
	if workers <= 0 {
		workers = 5
	}
	if workers > 16 {
		workers = 16
	}
	jobs := make(chan store.SeriesSeason)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ss := range jobs {
				if err := s.refreshSeasonStills(ctx, ss); err != nil {
					failed.Add(1)
					s.log.Warn("episode stills refresh failed",
						"series", ss.SeriesID, "season", ss.Season, "err", err)
				}
				n := int(done.Add(1))
				s.backdropMu.Lock()
				s.still.Processed = n
				s.backdropMu.Unlock()
			}
		}()
	}

	afterID := ""
	processedTotal := int64(0)
	var feedErr error
feed:
	for {
		seasons, qerr := s.db.SeriesSeasonsForStillsPage(ctx, afterID, 200)
		if qerr != nil {
			feedErr = qerr
			break
		}
		if len(seasons) == 0 {
			break
		}
		afterID = seasons[len(seasons)-1].SeasonID
		processedTotal += int64(len(seasons))
		for _, ss := range seasons {
			select {
			case jobs <- ss:
			case <-ctx.Done():
				break feed
			}
		}
	}
	close(jobs)
	wg.Wait()

	if ctx.Err() != nil {
		s.finishStill(nil)
		return
	}
	if feedErr != nil {
		s.log.Warn("stills candidate page failed", "err", feedErr)
	}
	if processedTotal > 0 && failed.Load() == processedTotal {
		s.finishStill(errors.New("全部单集剧照下载失败，检查 TMDB Key / 代理"))
		return
	}
	s.finishStill(nil)
}

func (s *Scraper) finishStill(err error) {
	s.backdropMu.Lock()
	s.still.Running = false
	s.still.LastFinished = time.Now().Unix()
	if err != nil {
		s.still.LastError = err.Error()
	} else {
		s.still.LastError = ""
	}
	s.stillCancel = nil
	s.backdropMu.Unlock()
	nightly.Unlock("still")
}

// refreshSeasonStills 按当前尺寸重下一季的剧照。替换成功后删掉旧尺寸文件，
// 每个单集只保留一个版本。
func (s *Scraper) refreshSeasonStills(ctx context.Context, ss store.SeriesSeason) error {
	if !s.episodeStillsFor(ss.LibraryID) {
		s.advance()
		return nil
	}
	sd, err := s.tmdb().SeasonDetailLang(ctx, ss.TmdbID, ss.Season, s.metadataLanguageFor(ss.LibraryID))
	if err != nil {
		return err
	}
	for _, ep := range sd.Episodes {
		if ep.StillPath == "" {
			continue
		}
		item, err := s.db.EpisodeByNumber(ctx, ss.SeriesID, ss.Season, ep.EpisodeNumber)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		still, err := s.tmdb().DownloadImage(ctx, ep.StillPath, s.StillSize(), s.cfg.DataDir)
		if err != nil {
			s.log.Warn("download episode still failed", "item", item.ID, "err", err)
			continue
		}
		if still == "" || still == item.ImagePath {
			continue
		}
		old := item.ImagePath
		if err := s.db.UpdateItemImage(ctx, item.ID, still); err != nil {
			s.log.Warn("update episode still failed", "item", item.ID, "err", err)
			continue
		}
		s.removeReplacedStill(old, still)
	}
	if ss.SeasonID != "" {
		_ = s.db.MarkSeasonStillsChecked(ctx, ss.SeasonID)
	}
	s.advance()
	s.pace()
	return nil
}

// removeReplacedStill 删掉已被替换、且没有任何条目再引用的旧剧照文件。
func (s *Scraper) removeReplacedStill(old, current string) {
	if old == "" || old == current || !store.TMDBImagePath(old) || strings.Contains(old, "..") {
		return
	}
	n, err := s.db.CountPosterRefs(s.baseCtx(), old)
	if err != nil || n > 0 {
		return
	}
	if err := os.Remove(filepath.Join(s.cfg.DataDir, filepath.FromSlash(old))); err != nil && !os.IsNotExist(err) {
		s.log.Warn("remove old episode still failed", "path", old, "err", err)
	}
}

// CleanupEpisodeStills 把单集封面改回剧集海报，并删除不再被引用的剧照文件。
// 返回删除的文件数。刮削或图片任务进行中时拒绝执行，避免删到正在写入的图。
func (s *Scraper) CleanupEpisodeStills() (int, error) {
	if s.maintenanceBusy() {
		return 0, errors.New("刮削或图片任务进行中")
	}

	paths, err := s.db.EpisodeStillPaths(context.Background())
	if err != nil {
		return 0, err
	}
	if _, err := s.db.RepointEpisodeImagesToSeriesPoster(context.Background()); err != nil {
		return 0, err
	}

	removed := 0
	for _, rel := range paths {
		if !store.TMDBImagePath(rel) || strings.Contains(rel, "..") {
			continue
		}
		refs, err := s.db.CountPosterRefs(s.baseCtx(), rel)
		if err != nil || refs > 0 {
			continue
		}
		if err := os.Remove(filepath.Join(s.cfg.DataDir, filepath.FromSlash(rel))); err != nil {
			if !os.IsNotExist(err) {
				s.log.Warn("remove episode still failed", "path", rel, "err", err)
			}
			continue
		}
		removed++
	}
	s.log.Info("episode stills cleaned", "files", removed, "candidates", len(paths))
	return removed, nil
}
