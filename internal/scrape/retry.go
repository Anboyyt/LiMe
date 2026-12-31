package scrape

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/nightly"
	"lime/internal/store"
)

// RetryStatus 是「刮削失败条目一键重试」的进度。
type RetryStatus struct {
	Running      bool   `json:"Running"`
	Total        int    `json:"Total"`
	Processed    int    `json:"Processed"`
	Succeeded    int    `json:"Succeeded"`
	Failed       int    `json:"Failed"`
	Stopped      bool   `json:"Stopped"`
	LastFinished int64  `json:"LastFinished"`
	LastError    string `json:"LastError"`
}

// RetryFailedStatus 返回失败重试任务快照。
func (s *Scraper) RetryFailedStatus() RetryStatus {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	return s.retry
}

// StartFailedRetry 启动失败条目重试；整库刮削或重试任务进行中时返回 false。
func (s *Scraper) StartFailedRetry() bool {
	if s == nil || !s.Enabled() {
		return false
	}
	s.retryMu.Lock()
	if s.retry.Running {
		s.retryMu.Unlock()
		return false
	}
	if !nightly.TryLock("scrape-retry") {
		s.retryMu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.retry = RetryStatus{Running: true}
	s.retryCancel = cancel
	s.retryMu.Unlock()

	go s.runFailedRetry(ctx)
	return true
}

// StopFailedRetry 停止失败重试，已处理的条目保留结果。
func (s *Scraper) StopFailedRetry() bool {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if !s.retry.Running || s.retryCancel == nil {
		return false
	}
	s.retryCancel()
	return true
}

func (s *Scraper) runFailedRetry(ctx context.Context) {
	total, err := s.db.CountFailedScrapeItems(ctx)
	if err != nil {
		s.finishRetry(err, false)
		return
	}

	s.retryMu.Lock()
	s.retry.Total = total
	s.retryMu.Unlock()
	if total == 0 {
		s.finishRetry(nil, false)
		return
	}

	workers := s.workers
	if workers < 2 {
		workers = 2
	}
	if workers > 8 {
		workers = 8
	}

	jobs := make(chan store.FailedScrapeItem)
	var wg sync.WaitGroup
	var done, okN, failN atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if ctx.Err() != nil {
					continue
				}
				ok := true
				if err := s.retryOne(ctx, it); err != nil {
					ok = false
					// 每个条目单独记录，带 ID 和提示，用户能看出还是 ID 的问题。
					s.recordAPIError(it.ID, it.TmdbID, err)
					s.log.Warn("failed retry still failing",
						"item", it.ID, "name", it.Name, "tmdb", it.TmdbID, "err", err)
				} else if still, ferr := s.db.HasScrapeFailure(ctx, it.ID); ferr != nil {
					ok = false
					s.log.Warn("check retry failure rows failed", "item", it.ID, "err", ferr)
				} else if still {
					// 元数据成功了，但海报/背景图/logo 仍下载失败：
					// 失败记录已经由 scrapeMovie/scrapeSeries 写好，别重复记。
					ok = false
				}
				if ok {
					okN.Add(1)
				} else {
					failN.Add(1)
				}
				n := int(done.Add(1))
				s.retryMu.Lock()
				s.retry.Processed = n
				s.retry.Succeeded = int(okN.Load())
				s.retry.Failed = int(failN.Load())
				s.retryMu.Unlock()
			}
		}()
	}

	afterID := ""
	processedTotal := int64(0)
	var feedErr error
feed:
	for {
		items, qerr := s.db.FailedScrapeItemsPage(ctx, afterID, backfillPageSize)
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

	stopped := ctx.Err() != nil
	if feedErr != nil {
		s.log.Warn("failed retry page query failed", "err", feedErr)
	}
	if !stopped && processedTotal > 0 && failN.Load() == processedTotal {
		s.finishRetry(errors.New("全部条目重试仍失败，多为 TMDB ID 失效，请手动识别"), false)
		return
	}
	s.finishRetry(nil, stopped)
}

// retryOne 按条目类型重新刮削一次。成功时清掉 404/接口错误；
// 图片下载失败由 scrapeMovie/scrapeSeries 自己记录，不在这里误清。
func (s *Scraper) retryOne(ctx context.Context, it store.FailedScrapeItem) error {
	item, err := s.db.GetItem(ctx, it.ID)
	if err != nil {
		return err
	}
	// 失败重试也是 TMDB 请求，必须和主刮削共用同一把限速，
	// 否则 8 个重试 worker 会瞬间把 429 打出来。
	s.pace()
	switch item.Type {
	case store.TypeMovie:
		err = s.scrapeMovie(ctx, item)
	case store.TypeSeries:
		err = s.scrapeSeries(ctx, item)
	case store.TypeSeason:
		err = s.scrapeSeason(ctx, item)
	case store.TypeEpisode:
		seasonID := item.SeasonID
		if seasonID == "" {
			seasonID = item.ParentID
		}
		season, gerr := s.db.GetItem(ctx, seasonID)
		if gerr != nil {
			return gerr
		}
		if season == nil {
			return errors.New("找不到单集所属的季")
		}
		only := map[string]struct{}{item.ID: {}}
		err = s.scrapeSeasonEpisodes(ctx, season, only)
	default:
		return nil
	}
	if err == nil {
		_ = s.db.ClearScrapeFailure(ctx, item.ID, store.FailureNotFound, store.FailureAPI)
	}
	return err
}

func (s *Scraper) finishRetry(err error, stopped bool) {
	s.retryMu.Lock()
	s.retry.Running = false
	s.retry.Stopped = stopped
	s.retry.LastFinished = time.Now().Unix()
	if err != nil {
		s.retry.LastError = err.Error()
	} else {
		s.retry.LastError = ""
	}
	s.retryCancel = nil
	s.retryMu.Unlock()
	nightly.Unlock("scrape-retry")
}
