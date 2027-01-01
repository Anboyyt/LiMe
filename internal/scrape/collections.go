package scrape

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/nightly"
	"lime/internal/store"
	"lime/internal/tmdb"
)

// 合集回填任务：给存量电影补上「所属 TMDB 系列合集」的映射，并拉取合集详情与图片。
//
// 新刮削的电影在 scrapeMovie 里已经顺带写入映射（电影详情接口自带
// belongs_to_collection，不额外请求 TMDB），只有升级前已刮过的电影需要跑一次
// 这个任务。TMDB 没有批量「电影 → 合集」接口，只能逐部发一次轻量详情请求，
// 按现有刮削限速（默认 50ms/次）1 万部约 8–10 分钟；可随时停止，下次续跑。

// CollectionStatus 返回合集回填进度。
func (s *Scraper) CollectionStatus() BackfillStatus {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	return s.collection
}

// StartCollectionBackfill 启动后台合集回填；已有回填任务在跑时返回 false。
// 全局门被其它独占任务占用时立即返回 false（不排队）。
func (s *Scraper) StartCollectionBackfill() bool {
	return s.startCollectionBackfill(false)
}

// StartCollectionBackfillQueued 在后台排队等全局门，拿到锁后再跑合集回填。
// 每日定时任务与夜间链用：刮削/封面/缺图回填占着门时按 FIFO 排队，
// 不会像 TryLock 那样撞锁就当天放弃。
func (s *Scraper) StartCollectionBackfillQueued() bool {
	return s.startCollectionBackfill(true)
}

func (s *Scraper) startCollectionBackfill(queued bool) bool {
	s.backdropMu.Lock()
	if s.backdrop.Running || s.poster.Running || s.still.Running || s.art.Running || s.collection.Running {
		s.backdropMu.Unlock()
		return false
	}
	if !queued && !nightly.TryLock("collection") {
		s.backdropMu.Unlock()
		return false
	}
	// 排队等锁期间可被 StopCollectionBackfill 取消；单次时长上限拿到锁后才开始算。
	ctx, cancel := context.WithCancel(s.baseCtx())
	s.collection = BackfillStatus{Running: true}
	s.collectionCancel = cancel
	s.backdropMu.Unlock()
	go func() {
		defer cancel()
		if queued {
			if !nightly.Lock(ctx, "collection") {
				if s.log != nil {
					s.log.Info("collection backfill stopped while waiting")
				}
				s.finishCollection(nil)
				return
			}
		}
		s.backdropMu.Lock()
		s.collectionRunStart = time.Now()
		s.backdropMu.Unlock()
		runCtx := ctx
		if timeout := s.Timeout(); timeout > 0 {
			var timeoutCancel context.CancelFunc
			runCtx, timeoutCancel = context.WithTimeout(ctx, timeout)
			defer timeoutCancel()
		}
		s.runCollectionBackfill(runCtx)
	}()
	return true
}

// StopCollectionBackfill 停止合集回填，已处理的电影和合集保留。
func (s *Scraper) StopCollectionBackfill() bool {
	s.backdropMu.Lock()
	defer s.backdropMu.Unlock()
	if !s.collection.Running || s.collectionCancel == nil {
		return false
	}
	s.collectionCancel()
	return true
}

// RunCollectionBackfill 同步跑一次合集回填（每日定时/夜间链用）：排队等锁并阻塞
// 到回填结束，返回失败原因；已有其它图片回填在跑时返回 busy 错误。
func (s *Scraper) RunCollectionBackfill(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.StartCollectionBackfillQueued() {
		return errors.New("collection backfill busy")
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.StopCollectionBackfill()
			return ctx.Err()
		case <-ticker.C:
			st := s.CollectionStatus()
			if !st.Running {
				if st.LastError != "" {
					return errors.New(st.LastError)
				}
				return nil
			}
		}
	}
}

func (s *Scraper) finishCollection(err error) {
	s.backdropMu.Lock()
	s.collectionCancel = nil
	processed, total := s.collection.Processed, s.collection.Total
	start := s.collectionRunStart
	s.collectionRunStart = time.Time{}
	s.backdropMu.Unlock()
	nightly.Unlock("collection")
	// 先写任务记录再置 Running=false：外部（面板/测试）看到任务结束时，
	// task_runs 里必然已有对应的那一条，不会出现「已结束但查不到记录」的竞态。
	if !start.IsZero() {
		status := "ok"
		detail := fmt.Sprintf("合集回填：处理 %d/%d 项", processed, total)
		if err != nil {
			status = "error"
			detail += "：" + err.Error()
		}
		_ = s.db.RecordTaskRun(s.baseCtx(), "collection", start.Unix(), time.Now().Unix(), status, detail)
	}
	s.backdropMu.Lock()
	s.collection.Running = false
	s.collection.LastFinished = time.Now().Unix()
	if err != nil {
		s.collection.LastError = err.Error()
	} else {
		s.collection.LastError = ""
	}
	s.backdropMu.Unlock()
}

func (s *Scraper) setCollectionProgress(processed, total int) {
	s.backdropMu.Lock()
	s.collection.Processed = processed
	s.collection.Total = total
	s.backdropMu.Unlock()
}

func (s *Scraper) bumpCollectionProcessed(processed int) {
	s.backdropMu.Lock()
	s.collection.Processed = processed
	s.backdropMu.Unlock()
}

func (s *Scraper) runCollectionBackfill(ctx context.Context) {
	if !s.Enabled() {
		s.finishCollection(errors.New("tmdb api key not configured"))
		return
	}
	moviesTotal, err := s.db.CountMoviesMissingCollectionCheck(ctx)
	if err != nil {
		s.finishCollection(err)
		return
	}
	detailsTotal, err := s.db.CountCollectionsNeedingDetails(ctx)
	if err != nil {
		s.finishCollection(err)
		return
	}
	s.setCollectionProgress(0, moviesTotal+detailsTotal)
	if moviesTotal+detailsTotal == 0 {
		s.finishCollection(nil)
		return
	}
	s.log.Info("collection backfill started", "event", "collection.backfill.start",
		"movies", moviesTotal, "collections", detailsTotal)

	var failed atomic.Int64
	done := 0
	if moviesTotal > 0 {
		n, berr := s.backfillMovieCollections(ctx, &failed)
		done += n
		if berr != nil && ctx.Err() == nil {
			s.finishCollection(berr)
			return
		}
	}
	if ctx.Err() != nil {
		s.finishCollection(nil)
		return
	}
	// 电影重新识别成独立影片或删除后，旧合集可能已经没有成员，顺手清理。
	if n, err := s.db.DeleteEmptyTMDBCollections(ctx); err != nil {
		s.log.Warn("cleanup empty collections failed", "err", err)
	} else if n > 0 {
		s.log.Info("removed empty collections", "count", n)
	}

	// 阶段一可能新建了合集，重新统计待拉详情的数量，进度条才准。
	remaining, err := s.db.CountCollectionsNeedingDetails(ctx)
	if err == nil {
		s.setCollectionProgress(done, done+remaining)
	}
	done += s.backfillCollectionDetails(ctx, done, &failed)
	if ctx.Err() != nil {
		s.finishCollection(nil)
		return
	}
	if done > 0 && failed.Load() == int64(done) {
		s.finishCollection(errors.New("全部合集请求失败，检查 TMDB Key / 代理"))
		return
	}
	s.finishCollection(nil)
}

// backfillMovieCollections 逐部电影查 belongs_to_collection 并写入映射。
// 返回已处理数量和分页查询错误（单部电影失败只记日志并计入 failed，不中断整轮）。
// 并发与其他批量任务一致用 workers*2（上限 8）：单请求约 350ms，只开 3 个
// worker 跑不满 s.pace() 的 20 次/秒限速，1.5 万部要 30 多分钟。
func (s *Scraper) backfillMovieCollections(ctx context.Context, failed *atomic.Int64) (int, error) {
	workers := s.workers * 2
	if workers < 2 {
		workers = 2
	}
	if workers > 8 {
		workers = 8
	}
	jobs := make(chan store.MovieCollectionCandidate)
	var wg sync.WaitGroup
	var processed atomic.Int64
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				if ctx.Err() != nil {
					continue
				}
				ref, err := s.tmdb().MovieCollection(ctx, c.TmdbID)
				s.pace()
				if err != nil {
					if ctx.Err() == nil {
						var nf *tmdb.NotFoundError
						if errors.As(err, &nf) {
							// TMDB 上这个 ID 已经不存在：标记已检查并清掉旧映射，
							// 否则每次回填都会重查同一个死 ID、进度永远清不零。
							if lerr := s.applyMovieCollection(c.ID, nil); lerr != nil {
								failed.Add(1)
								s.log.Warn("collection link failed", "item", c.ID, "err", lerr)
							} else {
								s.recordAPIError(c.ID, c.TmdbID, err)
								s.log.Debug("collection backfill movie skipped (tmdb 404)",
									"event", "collection.movie_404", "item", c.ID, "tmdb", c.TmdbID)
							}
						} else {
							failed.Add(1)
							s.log.Warn("collection backfill movie failed",
								"item", c.ID, "tmdb", c.TmdbID, "err", err)
						}
					}
				} else if err := s.applyMovieCollection(c.ID, ref); err != nil {
					failed.Add(1)
					s.log.Warn("collection link failed", "item", c.ID, "err", err)
				}
				s.bumpCollectionProcessed(int(processed.Add(1)))
			}
		}()
	}

	afterID := ""
	var feedErr error
feed:
	for {
		page, err := s.db.MoviesMissingCollectionCheck(ctx, afterID, backfillPageSize)
		if err != nil {
			s.log.Warn("collection backfill candidates failed", "err", err)
			feedErr = err
			break
		}
		if len(page) == 0 {
			break
		}
		afterID = page[len(page)-1].ID
		for _, c := range page {
			select {
			case jobs <- c:
			case <-ctx.Done():
				break feed
			}
		}
	}
	close(jobs)
	wg.Wait()
	return int(processed.Load()), feedErr
}

// applyMovieCollection 把一部电影的合集归属写入映射；独立影片清掉旧的自动映射。
// 归属替换、建映射、标记已检查在同一个事务里完成（store.SetItemTMDBCollection）。
func (s *Scraper) applyMovieCollection(itemID string, ref *tmdb.CollectionRef) error {
	tmdbID, name := "", ""
	if ref != nil && ref.ID > 0 {
		tmdbID = strconv.Itoa(ref.ID)
		name = ref.Name
	}
	return s.db.SetItemTMDBCollection(s.baseCtx(), itemID, tmdbID, name)
}

// syncMovieCollection 是 scrapeMovie 的顺带写入：详情接口已经带回
// belongs_to_collection，这里只落库，不再请求 TMDB。
func (s *Scraper) syncMovieCollection(itemID string, ref *tmdb.CollectionRef) {
	if err := s.applyMovieCollection(itemID, ref); err != nil {
		s.log.Warn("sync movie collection failed", "item", itemID, "err", err)
	}
}

// backfillCollectionDetails 拉取合集详情（简介、海报、背景图）。
// 按 (created_at, id) 游标前进，单个合集失败不会卡住后面的合集，下次运行重试。
func (s *Scraper) backfillCollectionDetails(ctx context.Context, base int, failed *atomic.Int64) int {
	processed := 0
	var afterCreated int64
	afterID := ""
	for ctx.Err() == nil {
		cols, err := s.db.CollectionsNeedingDetails(ctx, afterCreated, afterID, 20)
		if err != nil {
			s.log.Warn("collection details candidates failed", "err", err)
			break
		}
		if len(cols) == 0 {
			break
		}
		for _, col := range cols {
			if ctx.Err() != nil {
				break
			}
			if err := s.refreshCollectionDetails(ctx, col); err != nil {
				var nf *tmdb.NotFoundError
				if errors.As(err, &nf) {
					// TMDB 已删除这个合集：标记已同步，避免每次重跑都再拉一次 404。
					if merr := s.db.MarkCollectionDetailsChecked(ctx, col.ID); merr != nil {
						failed.Add(1)
						s.log.Warn("mark collection checked failed", "collection", col.ID, "err", merr)
					} else {
						s.log.Debug("collection details skipped (tmdb 404)",
							"event", "collection.details_404", "collection", col.ID, "tmdb", col.TmdbID)
					}
				} else {
					failed.Add(1)
					s.log.Warn("collection details failed", "collection", col.ID, "tmdb", col.TmdbID, "err", err)
				}
			}
			processed++
			s.bumpCollectionProcessed(base + processed)
		}
		last := cols[len(cols)-1]
		afterCreated = last.CreatedAt.Unix()
		afterID = last.ID
	}
	return processed
}

// refreshCollectionDetails 拉取一个自动合集的详情并下载海报/背景图。
// 先落文字元数据（名称、简介并标记已同步），再选图/下载图片：图片下载失败只记
// 日志，不会因为个别图挂掉让整个合集反复卡在未同步。海报和背景图按中文优先选：
// /collection/{id}/images 的图片带语言标记，中文 → 无字 → 英文 → 详情默认图
// （TMDB 图片只标 zh / en / null，不区分简繁）。
func (s *Scraper) refreshCollectionDetails(ctx context.Context, col *store.Collection) error {
	detail, err := s.tmdb().Collection(ctx, col.TmdbID)
	s.pace()
	if err != nil {
		return err
	}
	name := detail.Name
	if name == "" {
		name = col.Name
	}
	if err := s.db.UpdateCollectionDetails(ctx, col.ID, name, detail.Overview, "", ""); err != nil {
		return err
	}
	posterPath, backdropPath := detail.PosterPath, detail.BackdropPath
	if set, ierr := s.tmdb().CollectionImageSet(ctx, col.TmdbID); ierr == nil {
		lang := s.cfg.TMDBLanguage
		if p := tmdb.PickLanguageImage(set.Posters, lang); p != "" {
			posterPath = p
		}
		if b := tmdb.PickLanguageImage(set.Backdrops, lang); b != "" {
			backdropPath = b
		}
	} else if ctx.Err() == nil {
		s.log.Debug("collection images fallback to detail defaults", "collection", col.ID, "err", ierr)
	}
	poster, backdrop := "", ""
	if !col.PosterLocked {
		if rel, derr := s.tmdb().DownloadImage(ctx, posterPath, s.PosterSize(), s.cfg.DataDir); derr != nil {
			if ctx.Err() == nil {
				s.log.Warn("collection poster download failed", "collection", col.ID, "err", derr)
			}
		} else {
			poster = rel
		}
	}
	if !col.BackdropLocked {
		if rel, derr := s.tmdb().DownloadImage(ctx, backdropPath, s.BackdropSize(), s.cfg.DataDir); derr != nil {
			if ctx.Err() == nil {
				s.log.Warn("collection backdrop download failed", "collection", col.ID, "err", derr)
			}
		} else {
			backdrop = rel
		}
	}
	if poster != "" || backdrop != "" {
		if uerr := s.db.UpdateCollectionArtwork(ctx, col.ID, poster, backdrop); uerr != nil {
			s.log.Warn("collection artwork save failed", "collection", col.ID, "err", uerr)
		}
	}
	return nil
}
