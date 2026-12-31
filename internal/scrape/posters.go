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
	"lime/internal/tmdb"
)

// PosterStatus 返回当前海报回填进度。
func (s *Scraper) PosterStatus() BackfillStatus {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	return s.poster
}

// StartPosterBackfill 启动全部媒体库的后台海报回填；
// 已有任务（背景图或海报）在跑时返回 false。
func (s *Scraper) StartPosterBackfill() bool {
	return s.StartPosterBackfillLibrary("")
}

// StartPosterBackfillLibrary 只重下指定媒体库的海报；libraryID 为空表示全部。
// 与其它图片任务互斥，后台执行不阻塞请求。
func (s *Scraper) StartPosterBackfillLibrary(libraryID string) bool {
	s.backdropMu.Lock()
	if s.backdrop.Running || s.poster.Running || s.still.Running || s.art.Running || s.collection.Running {
		s.backdropMu.Unlock()
		return false
	}
	if !nightly.TryLock("poster") {
		s.backdropMu.Unlock()
		return false
	}
	ctx, cancel := s.newBackfillContext()
	s.poster = BackfillStatus{Running: true}
	s.posterCancel = cancel
	s.backdropMu.Unlock()
	go func() {
		defer cancel()
		s.runPosterBackfill(ctx, libraryID)
	}()
	return true
}

// StopPosterBackfill 停止海报回填，已处理的条目保留。
func (s *Scraper) StopPosterBackfill() bool {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	if !s.poster.Running || s.posterCancel == nil {
		return false
	}
	s.posterCancel()
	return true
}

func (s *Scraper) runPosterBackfill(ctx context.Context, libraryID string) {
	count := s.db.CountPosterBackfillItems
	if libraryID != "" {
		count = func(ctx context.Context) (int, error) {
			return s.db.CountPosterBackfillItemsInLibrary(ctx, libraryID)
		}
	}
	total, err := count(ctx)
	if err != nil {
		s.finishPoster(err)
		return
	}
	s.backdropMu.Lock()
	s.poster.Total = total
	s.backdropMu.Unlock()
	if total == 0 {
		s.finishPoster(nil)
		return
	}

	workers := s.cfg.BackdropWorkers
	if workers <= 0 {
		workers = 5
	}
	if workers > 16 {
		workers = 16
	}
	jobs := make(chan store.PosterItem)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if err := s.refreshPoster(ctx, it); err != nil {
					failed.Add(1)
					s.log.Warn("poster refresh failed",
						"item", it.ID, "tmdb", it.TmdbID, "err", err)
				}
				n := int(done.Add(1))
				s.backdropMu.Lock()
				s.poster.Processed = n
				s.backdropMu.Unlock()
			}
		}()
	}

	afterID := ""
	processedTotal := int64(0)
	var feedErr error
feed:
	for {
		var (
			items []store.PosterItem
			qerr  error
		)
		if libraryID != "" {
			items, qerr = s.db.PosterBackfillItemsPageInLibrary(ctx, libraryID, afterID, backfillPageSize)
		} else {
			items, qerr = s.db.PosterBackfillItemsPage(ctx, afterID, backfillPageSize)
		}
		if qerr != nil {
			feedErr = qerr
			break
		}
		if len(items) == 0 {
			break
		}
		afterID = items[len(items)-1].ID
		processedTotal += int64(len(items))
		for _, it := range items {
			select {
			case jobs <- it:
			case <-ctx.Done():
				break feed
			}
		}
	}
	close(jobs)
	wg.Wait()

	if ctx.Err() != nil {
		s.finishPoster(nil)
		return
	}
	if feedErr != nil {
		s.log.Warn("poster candidate page failed", "err", feedErr)
	}
	if processedTotal > 0 && failed.Load() == processedTotal {
		s.finishPoster(errors.New("全部条目下载失败，检查 TMDB Key / 代理"))
		return
	}
	s.finishPoster(nil)
}

func (s *Scraper) finishPoster(err error) {
	s.backdropMu.Lock()
	s.poster.Running = false
	s.poster.LastFinished = time.Now().Unix()
	if err != nil {
		s.poster.LastError = err.Error()
	} else {
		s.poster.LastError = ""
	}
	s.posterCancel = nil
	s.backdropMu.Unlock()
	nightly.Unlock("poster")
}

// refreshPoster 按条目所属库当前的海报语言偏好重新挑一张海报，用面板选择的
// 尺寸下载并替换旧图。偏好没变时挑到的还是原来那张，只更新分辨率；
// 改了海报语言（如改成原语言 / 日文）后执行一次即可换图。
func (s *Scraper) refreshPoster(ctx context.Context, it store.PosterItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pref := s.posterPrefFor(it.LibraryID)
	opt := s.detailOptionsFor(it.LibraryID, pref)
	var (
		path string
		err  error
	)
	if it.Type == store.TypeMovie {
		var info *tmdb.PosterInfo
		info, err = s.tmdb().MoviePosterInfo(ctx, it.TmdbID, opt)
		if err == nil {
			path = tmdb.PickPosterFromInfo(info, pref)
		}
	} else {
		var info *tmdb.PosterInfo
		info, err = s.tmdb().TVPosterInfo(ctx, it.TmdbID, opt)
		if err == nil {
			path = tmdb.PickPosterFromInfo(info, pref)
		}
	}
	if err != nil {
		s.recordAPIError(it.ID, it.TmdbID, err)
		return err
	}
	_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureNotFound, store.FailureAPI)
	s.pace()
	if path == "" {
		_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailurePoster)
		return nil
	}
	rel, err := s.tmdb().DownloadImage(ctx, path, s.PosterSize(), s.cfg.DataDir)
	if err != nil {
		_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailurePoster, err.Error())
		return err
	}
	_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailurePoster)
	if rel == "" || rel == it.ImagePath {
		return nil
	}
	// 原本没有海报：只改这一条。走 ReplacePoster 的话空旧路径会命中所有空海报条目。
	if it.ImagePath == "" {
		return s.db.SetPoster(ctx, it.ID, rel)
	}
	if err := s.db.ReplacePoster(ctx, it.ImagePath, rel); err != nil {
		return err
	}
	s.removeOldPoster(it.ImagePath)
	return nil
}

// removeOldPoster 删掉已经没有任何条目引用的旧图。路径只允许 images/ 下的相对路径。
func (s *Scraper) removeOldPoster(rel string) {
	if !strings.HasPrefix(rel, "images/") || strings.Contains(rel, "..") {
		return
	}
	n, err := s.db.CountArtworkRefs(s.baseCtx(), "primary", rel)
	if err != nil || n > 0 {
		return
	}
	if err := os.Remove(filepath.Join(s.cfg.DataDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
		s.log.Warn("remove old poster failed", "path", rel, "err", err)
	}
}
