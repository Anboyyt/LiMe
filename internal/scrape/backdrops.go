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

// BackfillStatus 是图片回填任务（背景图 / 海报）的进度。
type BackfillStatus struct {
	Running      bool   `json:"Running"`
	Processed    int    `json:"Processed"`
	Total        int    `json:"Total"`
	LastFinished int64  `json:"LastFinished"`
	LastError    string `json:"LastError"`
}

// BackdropStatus 保留旧名字，接口和面板都用它。
type BackdropStatus = BackfillStatus

// BackdropStatus 返回当前进度快照。
func (s *Scraper) BackdropStatus() BackdropStatus {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	return s.backdrop
}

// StartBackdropBackfill 启动后台回填；已有任务（背景图或海报）在跑时返回 false。
func (s *Scraper) StartBackdropBackfill() bool {
	s.backdropMu.Lock()
	if s.backdrop.Running || s.poster.Running || s.still.Running || s.art.Running || s.collection.Running {
		s.backdropMu.Unlock()
		return false
	}
	if !nightly.TryLock("backdrop") {
		s.backdropMu.Unlock()
		return false
	}
	ctx, cancel := s.newBackfillContext()
	s.backdrop = BackdropStatus{Running: true}
	s.backdropCancel = cancel
	s.backdropMu.Unlock()
	go func() {
		defer cancel()
		s.runBackdropBackfill(ctx)
	}()
	return true
}

// StopBackdropBackfill 停止背景图回填，已处理的条目保留。
func (s *Scraper) StopBackdropBackfill() bool {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	if !s.backdrop.Running || s.backdropCancel == nil {
		return false
	}
	s.backdropCancel()
	return true
}

func (s *Scraper) runBackdropBackfill(ctx context.Context) {
	total, err := s.db.CountBackdropBackfillItems(ctx)
	if err != nil {
		s.finishBackdrop(err)
		return
	}
	s.backdropMu.Lock()
	s.backdrop.Total = total
	s.backdropMu.Unlock()
	if total == 0 {
		s.finishBackdrop(nil)
		return
	}

	// 下载原图是纯 I/O；并发太高会让 TMDB 代理更容易超时。
	workers := s.cfg.BackdropWorkers
	if workers <= 0 {
		workers = 5
	}
	if workers > 16 {
		workers = 16
	}
	jobs := make(chan store.BackdropItem)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if err := s.refreshBackdrop(ctx, it); err != nil {
					failed.Add(1)
					s.log.Warn("backdrop refresh failed",
						"item", it.ID, "tmdb", it.TmdbID, "err", err)
				}
				n := int(done.Add(1))
				s.backdropMu.Lock()
				s.backdrop.Processed = n
				s.backdropMu.Unlock()
			}
		}()
	}

	afterID := ""
	processedTotal := int64(0)
	var feedErr error
feed:
	for {
		items, qerr := s.db.BackdropBackfillItemsPage(ctx, afterID, backfillPageSize)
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
		s.finishBackdrop(nil)
		return
	}
	if feedErr != nil {
		s.log.Warn("backdrop candidate page failed", "err", feedErr)
	}
	if processedTotal > 0 && failed.Load() == processedTotal {
		s.finishBackdrop(errors.New("全部条目下载失败，检查 TMDB Key / 代理"))
		return
	}
	s.finishBackdrop(nil)
}

func (s *Scraper) finishBackdrop(err error) {
	s.backdropMu.Lock()
	s.backdrop.Running = false
	s.backdrop.LastFinished = time.Now().Unix()
	if err != nil {
		s.backdrop.LastError = err.Error()
	} else {
		s.backdrop.LastError = ""
	}
	s.backdropCancel = nil
	s.backdropMu.Unlock()
	nightly.Unlock("backdrop")
}

// refreshBackdrop 为一部电影/剧集挑分辨率最高的背景图，按 original 重新下载。
func (s *Scraper) refreshBackdrop(ctx context.Context, it store.BackdropItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var (
		set *tmdb.ImageSet
		err error
	)
	if it.Type == store.TypeMovie {
		set, err = s.tmdb().MovieImageSet(ctx, it.TmdbID)
	} else {
		set, err = s.tmdb().TVImageSet(ctx, it.TmdbID)
	}
	if err != nil {
		s.recordAPIError(it.ID, it.TmdbID, err)
		return err
	}
	_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureNotFound, store.FailureAPI)
	s.pace()

	path := tmdb.PickBackdrop(set.Backdrops)
	if path == "" {
		_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureBackdrop)
		return nil
	}
	rel, err := s.tmdb().DownloadImage(ctx, path, s.BackdropSize(), s.cfg.DataDir)
	if err != nil {
		_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailureBackdrop, err.Error())
		return err
	}
	_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureBackdrop)
	if rel == "" || rel == it.BackdropPath {
		return nil
	}
	if err := s.db.ReplaceBackdrop(ctx, it.ID, it.BackdropPath, rel); err != nil {
		return err
	}
	s.removeOldBackdrop(it.BackdropPath)
	return nil
}

// removeOldBackdrop 删掉已经没有任何条目引用的旧图。路径只允许 images/ 下的相对路径。
func (s *Scraper) removeOldBackdrop(rel string) {
	if !strings.HasPrefix(rel, "images/") || strings.Contains(rel, "..") {
		return
	}
	n, err := s.db.CountArtworkRefs(s.baseCtx(), "backdrop", rel)
	if err != nil || n > 0 {
		return
	}
	if err := os.Remove(filepath.Join(s.cfg.DataDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
		s.log.Warn("remove old backdrop failed", "path", rel, "err", err)
	}
}
