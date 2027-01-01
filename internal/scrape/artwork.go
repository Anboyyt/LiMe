package scrape

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/nightly"
	"lime/internal/store"
	"lime/internal/tmdb"
)

const (
	// TMDB 确实没有图的老条目一个月复查一次；接口/下载失败次日重试。
	artworkNoSourceCooldown = 30 * 24 * time.Hour
	artworkRetryCooldown    = 24 * time.Hour
	// artworkFreshWindow 内的新条目（近期入库或近期上映/首播）无图时也按
	// artworkRetryCooldown 复查：刚上映的片子背景图/海报常在几天后才上传。
	artworkFreshWindow = 30 * 24 * time.Hour
)

// ArtworkStatus 返回缺图回填进度。
func (s *Scraper) ArtworkStatus() BackfillStatus {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	return s.art
}

// StartArtworkBackfill 启动缺图回填；和其它图片回填任务互斥。
// 已有回填在跑、或全局锁正被其它独占任务占用时立即返回 false。
func (s *Scraper) StartArtworkBackfill() bool {
	return s.startArtworkBackfill(false)
}

// StartArtworkBackfillQueued 在后台排队等全局锁，拿到锁后再跑缺图回填。
// 每日刮削结束时用：此时每日封面任务可能已经排上队，立即 TryLock 会失败；
// 排队启动保证封面跑完后缺图回填一定会执行，不会被静默跳过。
func (s *Scraper) StartArtworkBackfillQueued() bool {
	return s.startArtworkBackfill(true)
}

func (s *Scraper) startArtworkBackfill(queued bool) bool {
	s.backdropMu.Lock()
	if s.backdrop.Running || s.poster.Running || s.still.Running || s.art.Running || s.collection.Running {
		s.backdropMu.Unlock()
		return false
	}
	if !queued && !nightly.TryLock("artwork") {
		s.backdropMu.Unlock()
		return false
	}
	// 先建可取消的 ctx，排队等锁期间也能被 StopArtworkBackfill 停掉；
	// 单次运行时长上限拿到锁之后才开始算，排队时间不计入。
	ctx, cancel := context.WithCancel(s.baseCtx())
	s.art = BackfillStatus{Running: true}
	s.artCancel = cancel
	s.backdropMu.Unlock()
	go func() {
		defer cancel()
		if queued {
			if !nightly.Lock(ctx, "artwork") {
				if s.log != nil {
					s.log.Info("artwork backfill stopped while waiting")
				}
				s.finishArtwork(nil)
				return
			}
		}
		s.backdropMu.Lock()
		s.artRunStart = time.Now()
		s.backdropMu.Unlock()
		runCtx := ctx
		if timeout := s.Timeout(); timeout > 0 {
			var timeoutCancel context.CancelFunc
			runCtx, timeoutCancel = context.WithTimeout(ctx, timeout)
			defer timeoutCancel()
		}
		s.runArtworkBackfill(runCtx)
	}()
	return true
}

// RunArtworkBackfillSync 排队启动缺图回填并等它跑完（夜间链式调度用）。
// 已有其他图片回填在跑时返回 busy；ctx 取消时停止等待并返回 ctx.Err()。
func (s *Scraper) RunArtworkBackfillSync(ctx context.Context) error {
	if !s.StartArtworkBackfillQueued() {
		return errors.New("artwork backfill busy")
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.StopArtworkBackfill()
			return ctx.Err()
		case <-ticker.C:
			st := s.ArtworkStatus()
			if !st.Running {
				if st.LastError != "" {
					return errors.New(st.LastError)
				}
				return nil
			}
		}
	}
}

// StopArtworkBackfill 停止缺图回填，已处理的条目保留。
func (s *Scraper) StopArtworkBackfill() bool {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	if !s.art.Running || s.artCancel == nil {
		return false
	}
	s.artCancel()
	return true
}

func (s *Scraper) runArtworkBackfill(ctx context.Context) {
	// 先清掉数据库里指向已删除缓存文件的引用，否则这些条目既不算缺图，
	// 也永远不会进入下面的候选列表。
	if _, err := s.ReconcileImageRefs(); err != nil {
		s.log.Warn("artwork reconcile image refs failed", "err", err)
	}
	now := time.Now()
	nowUnix := now.Unix()
	cooldown := store.ArtworkCooldown{
		NoSourceBefore: nowUnix - int64(artworkNoSourceCooldown/time.Second),
		RetryBefore:    nowUnix - int64(artworkRetryCooldown/time.Second),
		FreshSince:     nowUnix - int64(artworkFreshWindow/time.Second),
		FreshDate:      now.Add(-artworkFreshWindow).Format("2006-01-02"),
	}
	total, err := s.db.CountMissingArtworkCandidates(ctx, cooldown)
	if err != nil {
		s.finishArtwork(err)
		return
	}
	s.backdropMu.Lock()
	s.art.Total = total
	s.backdropMu.Unlock()
	if s.log != nil {
		s.log.Info("artwork backfill started", "event", "artwork.backfill.start", "total", total)
	}
	if total == 0 {
		s.finishArtwork(nil)
		return
	}

	workers := s.cfg.BackdropWorkers
	if workers <= 0 {
		workers = 5
	}
	if workers > 16 {
		workers = 16
	}

	jobs := make(chan store.MissingArtworkItem)
	var wg sync.WaitGroup
	var done, failed atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				noSource, err := s.refreshMissingArtwork(ctx, it)
				if err != nil {
					failed.Add(1)
					s.log.Warn("artwork refresh failed",
						"item", it.ID, "tmdb", it.TmdbID, "err", err)
				}
				// 接口/下载失败也要写检查时间，否则每轮都会重试同一批；
				// 失败走 24 小时冷却，确认无图才走 30 天冷却。
				// 手动停止时不写，让没处理完的条目下次直接重排。
				if ctx.Err() == nil {
					if markErr := s.db.MarkArtworkChecked(ctx, it.ID, noSource && err == nil); markErr != nil {
						s.log.Warn("mark artwork checked failed", "item", it.ID, "err", markErr)
					}
				}
				n := int(done.Add(1))
				s.backdropMu.Lock()
				s.art.Processed = n
				s.backdropMu.Unlock()
			}
		}()
	}

	afterID := ""
	processedTotal := int64(0)
	var feedErr error
feed:
	for {
		items, qerr := s.db.MissingArtworkCandidatesPage(ctx, cooldown, afterID, backfillPageSize)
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
		s.finishArtwork(nil)
		return
	}
	if feedErr != nil {
		s.log.Warn("artwork candidate page failed", "err", feedErr)
	}
	if processedTotal > 0 && failed.Load() == processedTotal {
		s.finishArtwork(errors.New("全部条目处理失败，检查 TMDB Key / 代理"))
		return
	}
	s.finishArtwork(nil)
}

func (s *Scraper) finishArtwork(err error) {
	s.backdropMu.Lock()
	s.art.Running = false
	s.art.LastFinished = time.Now().Unix()
	if err != nil {
		s.art.LastError = err.Error()
	} else {
		s.art.LastError = ""
	}
	s.artCancel = nil
	processed, total := s.art.Processed, s.art.Total
	start := s.artRunStart
	s.artRunStart = time.Time{}
	s.backdropMu.Unlock()
	nightly.Unlock("artwork")
	if !start.IsZero() {
		status := "ok"
		detail := fmt.Sprintf("缺图回填：处理 %d/%d 张", processed, total)
		if err != nil {
			status = "error"
			detail += "：" + err.Error()
		}
		_ = s.db.RecordTaskRun(s.baseCtx(), "artwork", start.Unix(), time.Now().Unix(), status, detail)
	}
	if s.log == nil {
		return
	}
	if err != nil {
		s.log.Warn("artwork backfill finished with error", "event", "artwork.backfill.done",
			"processed", processed, "total", total, "err", err)
		return
	}
	s.log.Info("artwork backfill done", "event", "artwork.backfill.done",
		"processed", processed, "total", total)
}

// refreshMissingArtwork 只补当前缺失的海报/背景图。
// 返回值 noSource 表示 TMDB 图片列表里确实没有可用图（不是下载失败）。
func (s *Scraper) refreshMissingArtwork(ctx context.Context, it store.MissingArtworkItem) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	noSource := false

	if it.BackdropPath == "" {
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
			// TMDB ID 本身失效（404）时没有可补的图，按「无图」处理，
			// 避免每天重试同一个死 ID；失败记录仍留在刮削失败列表里。
			var nf *tmdb.NotFoundError
			if errors.As(err, &nf) {
				return true, nil
			}
			return false, err
		}
		s.pace()
		path := ""
		if set != nil {
			path = tmdb.PickBackdrop(set.Backdrops)
		}
		if path == "" {
			// TMDB 本身没有背景图，清掉历史失败记录，不需要再报错。
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureBackdrop)
			noSource = true
		} else {
			rel, err := s.tmdb().DownloadImage(ctx, path, s.BackdropSize(), s.cfg.DataDir)
			if err != nil {
				_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailureBackdrop, err.Error())
				return noSource, err
			}
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureBackdrop)
			if rel != "" && rel != it.BackdropPath {
				if err := s.db.ReplaceBackdrop(ctx, it.ID, it.BackdropPath, rel); err != nil {
					return noSource, err
				}
			}
		}
	}

	if it.ImagePath == "" {
		var (
			path string
			err  error
		)
		if it.Type == store.TypeMovie {
			path, err = s.tmdb().MoviePoster(ctx, it.TmdbID)
		} else {
			path, err = s.tmdb().TVPoster(ctx, it.TmdbID)
		}
		if err != nil {
			s.recordAPIError(it.ID, it.TmdbID, err)
			var nf *tmdb.NotFoundError
			if errors.As(err, &nf) {
				return true, nil
			}
			return noSource, err
		}
		s.pace()
		if path == "" {
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailurePoster)
			noSource = true
		} else {
			rel, err := s.tmdb().DownloadImage(ctx, path, s.PosterSize(), s.cfg.DataDir)
			if err != nil {
				_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailurePoster, err.Error())
				return noSource, err
			}
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailurePoster)
			if rel != "" && rel != it.ImagePath {
				if err := s.db.SetPoster(ctx, it.ID, rel); err != nil {
					return noSource, err
				}
			}
		}
	}

	return noSource, nil
}
