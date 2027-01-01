package scrape

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"lime/internal/store"
)

// ScrapeLibrary 手动重新刮削指定媒体库里的电影、剧集和季。
// 不受单库「自动刮削」开关限制，重新取标题/简介/演员/海报等元数据；
// 管理员锁定的自定义封面（poster_locked）仍由 scrapeMovie/scrapeSeries 跳过。
func (s *Scraper) ScrapeLibrary(libraryID string) (int, error) {
	if !s.Enabled() {
		return 0, errors.New("tmdb api key not configured")
	}
	if libraryID == "" {
		return 0, errors.New("library id required")
	}
	return s.runGuarded("library scrape", func(ctx context.Context) (int, error) {
		return s.scrapeLibraryItems(ctx, libraryID, false)
	})
}

// ScrapeLibraryMissing 只补全指定媒体库里缺简介/海报/背景图/类型/评分的条目；
// 已经完整的条目不会重新请求 TMDB，适合大库快速补齐。
func (s *Scraper) ScrapeLibraryMissing(libraryID string) (int, error) {
	if !s.Enabled() {
		return 0, errors.New("tmdb api key not configured")
	}
	if libraryID == "" {
		return 0, errors.New("library id required")
	}
	return s.runGuarded("library scrape", func(ctx context.Context) (int, error) {
		return s.scrapeLibraryItems(ctx, libraryID, true)
	})
}

func (s *Scraper) scrapeLibraryItems(ctx context.Context, libraryID string, missingOnly bool) (int, error) {
	items, err := s.libraryItems(ctx, libraryID, missingOnly)
	if err != nil {
		return 0, err
	}
	s.setTotal(len(items))
	if len(items) == 0 {
		return 0, nil
	}

	workers := s.workers
	if workers <= 0 {
		workers = 1
	}
	jobs := make(chan *store.Item)
	var (
		wg    sync.WaitGroup
		count atomic.Int64
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				if ctx.Err() != nil || s.aborted.Load() {
					continue
				}
				if err := s.scrapeByType(ctx, it); err != nil {
					_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailureAPI, err.Error())
					s.log.Warn("library scrape failed", "event", "scrape.item_fail",
						"item", it.ID, "name", it.Name, "err", err)
					s.noteFailure(err)
				} else {
					s.noteSuccess()
					count.Add(1)
				}
				s.advance()
				s.pace()
			}
		}()
	}
	for _, it := range items {
		if ctx.Err() != nil || s.aborted.Load() {
			break
		}
		jobs <- it
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		s.markPartial(int(count.Load()))
		return int(count.Load()), nil
	}
	if err := s.abortErr(); err != nil {
		return int(count.Load()), err
	}
	return int(count.Load()), nil
}

func (s *Scraper) libraryItems(ctx context.Context, libraryID string, missingOnly bool) ([]*store.Item, error) {
	var out []*store.Item
	afterID := ""
	for {
		var (
			page []*store.Item
			err  error
		)
		if missingOnly {
			page, err = s.db.ScrapeItemsWithGapsInLibrary(ctx, libraryID, afterID, 500)
		} else {
			page, err = s.db.ScrapeItemsInLibrary(ctx, libraryID, afterID, 500)
		}
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		out = append(out, page...)
		afterID = page[len(page)-1].ID
	}
	return out, nil
}

func (s *Scraper) scrapeByType(ctx context.Context, it *store.Item) error {
	switch it.Type {
	case store.TypeMovie:
		return s.scrapeMovie(ctx, it)
	case store.TypeSeries:
		return s.scrapeSeries(ctx, it)
	case store.TypeSeason:
		return s.scrapeSeason(ctx, it)
	default:
		return nil
	}
}
