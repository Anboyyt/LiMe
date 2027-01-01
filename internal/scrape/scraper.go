// Package scrape 用 TMDB 补全条目元数据和海报。
// 只按目录名里的 TMDB ID 精确匹配，不做标题搜索，避免刮错片。
package scrape

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	randv2 "math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lime/internal/config"
	"lime/internal/nightly"
	"lime/internal/store"
	"lime/internal/tmdb"
)

type Status struct {
	Running      bool   `json:"Running"`
	Processed    int    `json:"Processed"`
	Total        int    `json:"Total"`
	LastFinished int64  `json:"LastFinished"`
	LastError    string `json:"LastError"`

	// Partial/LastNote 表示上次运行撞到了单次时长上限：已处理的条目都已落库，
	// 剩下的等下次继续。这不是错误，面板不应该标红。
	Partial  bool   `json:"Partial"`
	LastNote string `json:"LastNote"`
}

type Scraper struct {
	cfg    config.Config
	db     *store.DB
	client atomic.Pointer[tmdb.Client]
	log    *slog.Logger

	// ctx 是进程级上下文，排队等锁和后台请求都派生自它；进程退出时等待中的任务被取消。
	ctx context.Context

	mu           sync.Mutex
	running      bool
	cancel       context.CancelFunc // 当前整库刮削的取消函数；没在跑时为 nil
	stopped      bool               // 本次运行是否被用户手动停止
	quick        int                // 正在跑的新入库精准刮削数量
	processed    int
	total        int
	lastFinished int64
	lastError    string
	partial      bool
	lastNote     string
	failStreak   int // 连续失败条数，用于区分单个坏条目和 TMDB 整体不可用
	aborted      atomic.Bool

	workers      int
	paceInterval time.Duration
	timeout      time.Duration
	startAt      time.Time

	// 海报/背景图/剧照尺寸和单集封面策略都由面板设置，运行时生效。
	posterSize    string
	backdropSize  string
	stillSize     string
	episodeStills bool
	pacMu         sync.Mutex
	paceLast      time.Time

	// 背景图/海报回填是独立任务，不占用刮削的 running 标记。
	// 两者共用一把锁，避免同时对 TMDB 发两倍的图。
	backdropMu sync.Mutex
	backdrop   BackdropStatus
	poster     BackdropStatus
	still      BackdropStatus
	art        BackdropStatus
	collection BackdropStatus
	// 各任务拿到全局门之后才开始计时（task_runs 的 started_at），排队时间不算任务耗时。
	artRunStart        time.Time
	collectionRunStart time.Time
	// 各图片回填任务自己的取消函数，面板可以随时停止。
	backdropCancel   context.CancelFunc
	posterCancel     context.CancelFunc
	stillCancel      context.CancelFunc
	artCancel        context.CancelFunc
	collectionCancel context.CancelFunc

	// 失败条目一键重试是独立任务，和整库刮削/图片回填互不影响。
	retryMu     sync.Mutex
	retry       RetryStatus
	retryCancel context.CancelFunc

	// 图片目录统计要遍历文件并扫引用表，缓存 60 秒。
	storageMu         sync.Mutex
	storageCache      StorageStats
	storageCacheAt    time.Time
	storageRefreshing bool
}

func New(cfg config.Config, db *store.DB, log *slog.Logger) *Scraper {
	client := tmdb.New(cfg.TMDBAPIKeys, cfg.TMDBLanguage, cfg.TMDBBaseURL,
		cfg.TMDBImageBase, cfg.TMDBProxy, log)

	workers := 3
	if v := strings.TrimSpace(os.Getenv("LIME_SCRAPE_WORKERS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 8 {
			workers = n
		}
	}
	interval := 50 * time.Millisecond
	if v := strings.TrimSpace(os.Getenv("LIME_SCRAPE_RATE_MS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			interval = time.Duration(n) * time.Millisecond
		}
	}
	// 单次运行的时长预算。超过它只是「本次先停下，下次继续」，不是失败；
	// LIME_SCRAPE_TIMEOUT=0 表示不设上限。
	timeout := 6 * time.Hour
	if v := strings.TrimSpace(os.Getenv("LIME_SCRAPE_TIMEOUT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			timeout = d
		}
	}
	posterSize := tmdb.PosterSize
	if v, err := db.GetSetting(context.Background(), posterSizeKey); err == nil {
		if size, ok := normalizePosterSize(v); ok {
			posterSize = size
		}
	}
	backdropSize := tmdb.BackdropSize
	if v, err := db.GetSetting(context.Background(), backdropSizeKey); err == nil {
		if size, ok := normalizeBackdropSize(v); ok {
			backdropSize = size
		}
	}
	stillSize := tmdb.StillSize
	if v, err := db.GetSetting(context.Background(), stillSizeKey); err == nil {
		if size, ok := normalizeStillSize(v); ok {
			stillSize = size
		}
	}
	episodeStills := false
	if v, err := db.GetSetting(context.Background(), episodeStillsKey); err == nil {
		episodeStills = strings.TrimSpace(v) == "1" || strings.EqualFold(strings.TrimSpace(v), "true")
	}
	s := &Scraper{
		cfg: cfg, db: db, log: log.With("component", "scrape"),
		workers: workers, paceInterval: interval, timeout: timeout,
		posterSize: posterSize, backdropSize: backdropSize, stillSize: stillSize, episodeStills: episodeStills,
	}
	s.client.Store(client)
	// 面板里保存的时长上限优先于环境变量，单位是秒；0 表示不限。
	if v, err := db.GetSetting(context.Background(), scrapeTimeoutKey); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			s.timeout = time.Duration(n) * time.Second
		}
	}
	s.loadStatus()
	return s
}

const scrapeTimeoutKey = "scrape_timeout"

// SetContext 设置进程级上下文：后台任务排队等锁、发起请求都派生自它，
// 进程退出时等待中的任务会被取消。nil 视为 Background。
func (s *Scraper) SetContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
}

// baseCtx 返回进程级上下文；未设置时为 Background。
func (s *Scraper) baseCtx() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// SetTimeoutSeconds 把时长上限（秒）保存到 settings 并立即生效，
// 0 表示不限。保存后从下一次运行开始应用。
func (s *Scraper) SetTimeoutSeconds(n int) error {
	if n < 0 {
		n = 0
	}
	if err := s.db.SetSetting(s.baseCtx(), scrapeTimeoutKey, strconv.Itoa(n)); err != nil {
		return err
	}
	s.SetTimeout(time.Duration(n) * time.Second)
	return nil
}

// SetTimeout 更新单次运行时长上限，保存后从下一次运行开始生效。
func (s *Scraper) SetTimeout(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.mu.Lock()
	s.timeout = d
	s.mu.Unlock()
}

// Timeout 返回当前生效的单次运行时长上限，0 表示不限。
func (s *Scraper) Timeout() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timeout
}

const (
	posterSizeKey    = "poster_size"
	backdropSizeKey  = "backdrop_size"
	stillSizeKey     = "still_size"
	episodeStillsKey = "episode_stills"
)

// 海报尺寸取 TMDB 支持的标准档位；original 是原图，存量多时占空间明显。
var posterSizeChoices = map[string]bool{
	"w342":     true,
	"w500":     true,
	"w780":     true,
	"original": true,
}

func normalizePosterSize(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	return v, posterSizeChoices[v]
}

// 背景图 TMDB 只提供这三档（外加原图）。w780 省空间，w1280 约等于 720p/1080p
// 屏够用，original 原图最清晰但一张能到几 MB。
var backdropSizeChoices = map[string]bool{
	"w780":     true,
	"w1280":    true,
	"original": true,
}

func normalizeBackdropSize(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	return v, backdropSizeChoices[v]
}

// TMDB 的剧照只有这几档；w92 太小，只在想极限省空间时用。
var stillSizeChoices = map[string]bool{
	"w92":      true,
	"w185":     true,
	"w300":     true,
	"original": true,
}

func normalizeStillSize(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	return v, stillSizeChoices[v]
}

// PosterSize 返回当前海报下载尺寸。
func (s *Scraper) PosterSize() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.posterSize == "" {
		return tmdb.PosterSize
	}
	return s.posterSize
}

// SetPosterSize 保存海报尺寸，立即生效；之后的刮削和「重新下载海报」都会用它。
func (s *Scraper) SetPosterSize(size string) error {
	v, ok := normalizePosterSize(size)
	if !ok {
		return fmt.Errorf("unsupported poster size: %s", size)
	}
	if err := s.db.SetSetting(s.baseCtx(), posterSizeKey, v); err != nil {
		return err
	}
	s.mu.Lock()
	s.posterSize = v
	s.mu.Unlock()
	return nil
}

// BackdropSize 返回当前背景图下载尺寸。
func (s *Scraper) BackdropSize() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backdropSize == "" {
		return tmdb.BackdropSize
	}
	return s.backdropSize
}

// SetBackdropSize 保存背景图尺寸，之后的刮削和「重新下载背景图」都会用它。
func (s *Scraper) SetBackdropSize(size string) error {
	v, ok := normalizeBackdropSize(size)
	if !ok {
		return fmt.Errorf("unsupported backdrop size: %s", size)
	}
	if err := s.db.SetSetting(s.baseCtx(), backdropSizeKey, v); err != nil {
		return err
	}
	s.mu.Lock()
	s.backdropSize = v
	s.mu.Unlock()
	return nil
}

// StillSize 返回当前单集剧照下载尺寸。
func (s *Scraper) StillSize() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stillSize == "" {
		return tmdb.StillSize
	}
	return s.stillSize
}

// SetStillSize 保存剧照尺寸，立即生效；之后下载和重新下载剧照都会用它。
func (s *Scraper) SetStillSize(size string) error {
	v, ok := normalizeStillSize(size)
	if !ok {
		return fmt.Errorf("unsupported still size: %s", size)
	}
	if err := s.db.SetSetting(s.baseCtx(), stillSizeKey, v); err != nil {
		return err
	}
	s.mu.Lock()
	s.stillSize = v
	s.mu.Unlock()
	return nil
}

// EpisodeStills 表示单集是否单独下载 TMDB 剧照；false 时封面继承剧集海报。
func (s *Scraper) EpisodeStills() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.episodeStills
}

// SetEpisodeStills 保存单集封面策略。切回「继承剧集海报」时顺手把存量
// 单集的旧剧照改成剧集海报；切换到剧照则等下一次刮削按季回填。
func (s *Scraper) SetEpisodeStills(on bool) error {
	value := "0"
	if on {
		value = "1"
	}
	if err := s.db.SetSetting(s.baseCtx(), episodeStillsKey, value); err != nil {
		return err
	}
	s.mu.Lock()
	s.episodeStills = on
	s.mu.Unlock()

	if !on {
		n, err := s.db.RepointEpisodeImagesToSeriesPoster(context.Background())
		if err != nil {
			return err
		}
		if n > 0 {
			s.log.Info("episode covers switched to series poster", "items", n)
		}
	}
	return nil
}

const scrapeStatusKey = "scrape_status"

// backfillPageSize 是回填类任务每次从数据库读取的条目数，避免大库一次性加载全部候选。
const backfillPageSize = 500

// recheckInterval 是「补缺任务」的重试间隔。TMDB 本身没有评分/类型/
// 时长的条目，每天重查没有意义；隔 30 天再试一次，也能覆盖
// TMDB 后来补数据的情况。
const recheckInterval = 30 * 24 * time.Hour

// loadStatus 恢复上次运行的进度摘要；Running 在进程重启后一律视为 false。
func (s *Scraper) loadStatus() {
	raw, err := s.db.GetSetting(s.baseCtx(), scrapeStatusKey)
	if err != nil || raw == "" {
		return
	}
	var st Status
	if json.Unmarshal([]byte(raw), &st) != nil {
		return
	}
	s.mu.Lock()
	s.processed = st.Processed
	s.total = st.Total
	s.lastFinished = st.LastFinished
	s.lastError = st.LastError
	s.partial = st.Partial
	s.lastNote = st.LastNote
	s.mu.Unlock()
}

// saveStatus 把当前进度写到 settings，重启后面板还能看到上次运行结果。
func (s *Scraper) saveStatus() {
	s.mu.Lock()
	st := Status{
		Processed:    s.processed,
		Total:        s.total,
		LastFinished: s.lastFinished,
		LastError:    s.lastError,
		Partial:      s.partial,
		LastNote:     s.lastNote,
	}
	s.mu.Unlock()

	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = s.db.SetSetting(s.baseCtx(), scrapeStatusKey, string(raw))
}

// tmdb 返回当前 TMDB 客户端。改 Key/代理时用原子替换，避免和正在跑的请求竞争。
func (s *Scraper) tmdb() *tmdb.Client {
	if s == nil {
		return nil
	}
	return s.client.Load()
}

func (s *Scraper) Enabled() bool {
	c := s.tmdb()
	return c != nil && c.Enabled()
}

// Cancel 请求停止当前整库刮削。没有任务在跑时返回 false。
func (s *Scraper) Cancel() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.cancel == nil {
		return false
	}
	s.stopped = true
	s.cancel()
	return true
}

func (s *Scraper) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{
		Running:      s.running,
		Processed:    s.processed,
		Total:        s.total,
		LastFinished: s.lastFinished,
		LastError:    s.lastError,
		Partial:      s.partial,
		LastNote:     s.lastNote,
	}
}

func (s *Scraper) setTotal(n int) {
	s.mu.Lock()
	s.total = n
	s.mu.Unlock()
}

func (s *Scraper) advance() {
	s.mu.Lock()
	s.processed++
	n, total, start := s.processed, s.total, s.startAt
	s.mu.Unlock()

	if n%200 != 0 {
		return
	}
	pct, rate := 0, 0.0
	if total > 0 {
		pct = n * 100 / total
	}
	if !start.IsZero() {
		if sec := time.Since(start).Seconds(); sec > 0 {
			rate = float64(n) / sec
		}
	}
	s.log.Info("scrape progress", "event", "scrape.progress", "done", n, "total", total, "pct", pct, "items_per_sec", rate)
	s.saveStatus()
}

// Run 刮削所有缺元数据、带 TMDB ID 的条目。同一时间只允许一个任务。
func (s *Scraper) Run() (int, error) {
	return s.runGuarded("scrape", s.run)
}

// RunAvatars 只补老条目的演员头像信息，不跑全量刮削。
func (s *Scraper) RunAvatars() (int, error) {
	return s.runGuarded("avatar backfill", s.runAvatars)
}

// ScrapeItemsAuto 自动入库路径：跳过关闭「自动刮削」的媒体库条目。
// 手动识别、失败重试仍直接调 ScrapeItems，不受单库开关限制。
func (s *Scraper) ScrapeItemsAuto(ids []string) (int, error) {
	if !s.Enabled() {
		return 0, errors.New("tmdb api key not configured")
	}
	keep := make([]string, 0, len(ids))
	for _, id := range ids {
		it, err := s.db.GetItem(s.baseCtx(), id)
		if err != nil {
			continue
		}
		if s.autoScrapeAllowed(s.effectiveLibraryID(it)) {
			keep = append(keep, id)
		}
	}
	return s.ScrapeItems(keep)
}

// effectiveLibraryID 返回条目的媒体库；单集/季缺 library_id 时沿父级向上找。
func (s *Scraper) effectiveLibraryID(it *store.Item) string {
	if it == nil {
		return ""
	}
	cur := it
	for depth := 0; depth < 3; depth++ {
		if cur.LibraryID != "" {
			return cur.LibraryID
		}
		if cur.ParentID == "" {
			break
		}
		parent, err := s.db.GetItem(s.baseCtx(), cur.ParentID)
		if err != nil {
			break
		}
		cur = parent
	}
	return ""
}

// ScrapeItems 只刮削指定条目，用于新入库插队。
// 不占用完整刮削的运行标记，可以和大批量刮削并行；TMDB 限速共用。
func (s *Scraper) ScrapeItems(ids []string) (int, error) {
	if !s.Enabled() {
		return 0, errors.New("tmdb api key not configured")
	}
	if len(ids) == 0 {
		return 0, nil
	}

	s.mu.Lock()
	s.quick++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.quick--
		s.mu.Unlock()
	}()

	ctx, cancel := s.newRunContext()
	defer cancel()

	movies := make(map[string]struct{})
	series := make(map[string]struct{})
	seasons := make(map[string]struct{})
	// 已刮过的季只补新增单集，避免每次入库重刷整季。
	seasonEpisodes := make(map[string]map[string]struct{})

	for _, id := range ids {
		it, err := s.db.GetItem(s.baseCtx(), id)
		if err != nil {
			continue
		}
		switch it.Type {
		case store.TypeMovie:
			movies[it.ID] = struct{}{}
		case store.TypeSeries:
			series[it.ID] = struct{}{}
		case store.TypeSeason:
			seasons[it.ID] = struct{}{}
		case store.TypeEpisode:
			if it.SeriesID != "" {
				if ser, err := s.db.GetItem(s.baseCtx(), it.SeriesID); err == nil && ser.ScrapedAt == 0 {
					series[ser.ID] = struct{}{}
				}
			}
			if it.SeasonID == "" {
				continue
			}
			season, err := s.db.GetItem(s.baseCtx(), it.SeasonID)
			if err != nil {
				continue
			}
			if season.ScrapedAt == 0 {
				// 新季：整季刮，顺便补齐这一季所有单集。
				seasons[season.ID] = struct{}{}
				continue
			}
			set := seasonEpisodes[season.ID]
			if set == nil {
				set = make(map[string]struct{})
				seasonEpisodes[season.ID] = set
			}
			set[it.ID] = struct{}{}
		}
	}

	count := 0
	for id := range series {
		if it, err := s.db.GetItem(s.baseCtx(), id); err == nil {
			if err := s.scrapeSeries(ctx, it); err == nil {
				count++
			}
		}
		s.pace()
	}
	for id := range seasons {
		if it, err := s.db.GetItem(s.baseCtx(), id); err == nil {
			if err := s.scrapeSeason(ctx, it); err == nil {
				count++
			}
		}
		s.pace()
	}
	for id, only := range seasonEpisodes {
		if it, err := s.db.GetItem(s.baseCtx(), id); err == nil {
			if err := s.scrapeSeasonEpisodes(ctx, it, only); err == nil {
				count++
			}
		}
		s.pace()
	}
	for id := range movies {
		if it, err := s.db.GetItem(s.baseCtx(), id); err == nil {
			if err := s.scrapeMovie(ctx, it); err == nil {
				count++
			}
		}
		s.pace()
	}

	s.log.Info("ingest scrape done", "items", len(ids), "scraped", count)
	return count, nil
}

// scrapeSeasonEpisodes 只更新指定单集，用于已刮过的季里新增的集数。
func (s *Scraper) scrapeSeasonEpisodes(ctx context.Context, it *store.Item, only map[string]struct{}) error {
	// 第 0 季是 TMDB 的 Specials，必须按 0 查；回退成第 1 季会拿错数据，
	// 而且 EpisodeByNumber 用 1 永远匹配不到第 0 季的单集。
	seasonNo := it.IndexNumber
	if seasonNo < 0 {
		seasonNo = 0
	}
	sd, err := s.tmdb().SeasonDetailLang(ctx, it.TmdbID, seasonNo, s.metadataLanguageFor(it.LibraryID))
	if err != nil {
		return err
	}
	stillsOn := s.episodeStillsFor(it.LibraryID)

	var poster, backdrop, rating string
	if parent, err := s.db.GetItem(ctx, it.ParentID); err == nil {
		poster = parent.ImagePath
		backdrop = parent.BackdropPath
		rating = parent.OfficialRating
	}

	updates := make([]store.EpisodeMetadataUpdate, 0, len(only))
	matched := make(map[string]struct{}, len(only))
	for _, ep := range sd.Episodes {
		item, err := s.db.EpisodeByNumber(ctx, it.ParentID, seasonNo, ep.EpisodeNumber)
		if err != nil {
			continue
		}
		if _, ok := only[item.ID]; !ok {
			continue
		}
		image := poster
		if stillsOn && ep.StillPath != "" {
			if still, err := s.tmdb().DownloadImage(ctx, ep.StillPath, s.StillSize(), s.cfg.DataDir); err == nil && still != "" {
				image = still
			} else if err != nil {
				s.log.Warn("download episode still failed", "item", item.ID, "err", err)
			}
		}
		matched[item.ID] = struct{}{}
		updates = append(updates, store.EpisodeMetadataUpdate{
			ID: item.ID, Name: ep.Name, Overview: ep.Overview, PremiereDate: ep.AirDate,
			RunTimeTicks: minutesToTicks(ep.Runtime), ImagePath: image,
			BackdropPath: backdrop, OfficialRating: rating,
		})
	}
	// 季详情里找不到的集记一次检查时间，避免每晚重复拉这一季；冷却到期后再试。
	all := make([]string, 0, len(only))
	for id := range only {
		all = append(all, id)
	}
	s.markUnmatchedEpisodes(it, all, matched)
	return s.db.UpdateEpisodeMetadataMany(ctx, updates)
}

func (s *Scraper) runGuarded(label string, fn func(context.Context) (int, error)) (int, error) {
	ctx, cancel := s.newRunContext()
	defer cancel()

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return 0, errors.New("scrape already running")
	}
	s.running = true
	s.cancel = cancel
	s.stopped = false
	s.processed = 0
	s.total = 0
	s.lastError = ""
	s.partial = false
	s.lastNote = ""
	s.failStreak = 0
	s.aborted.Store(false)
	s.mu.Unlock()
	s.saveStatus()

	// 和扫描/图片回填/重试/备份/封面等独占任务串行；等待期间可以取消。
	if !nightly.Lock(ctx, "scrape") {
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		s.lastFinished = time.Now().Unix()
		s.mu.Unlock()
		s.markPartial(0)
		s.saveStatus()
		s.log.Info(label+" stopped while waiting", "event", "scrape.cancel_wait")
		return 0, nil
	}
	defer nightly.Unlock("scrape")

	start := time.Now()
	processed, err := fn(ctx)

	// 超时或手动停止不是失败：已处理的条目都落库了，剩余的下次继续。
	// 统一在这里兜底，run/runAvatars 内部提前 return 的情况也能被覆盖。
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		s.markPartial(processed)
		err = nil
	}

	s.mu.Lock()
	s.running = false
	s.cancel = nil
	s.lastFinished = time.Now().Unix()
	if err != nil {
		s.lastError = err.Error()
	}
	note, partial := s.lastNote, s.partial
	s.mu.Unlock()
	s.saveStatus()

	kind := "scrape"
	if label == "avatar backfill" {
		kind = "avatar"
	}
	status := "ok"
	detail := fmt.Sprintf("%s：处理 %d 条", label, processed)
	if err != nil {
		status = "error"
		detail += "：" + err.Error()
	} else if partial {
		status = "partial"
		if note != "" {
			detail += "：" + note
		}
	}
	_ = s.db.RecordTaskRun(s.baseCtx(), kind, start.Unix(), time.Now().Unix(), status, detail)

	s.log.Info(label+" finished", "event", "scrape.finish", "items", processed, "dur", time.Since(start).String(),
		"err", err, "partial", partial, "note", note)
	return processed, err
}

// newBackfillContext 给图片回填任务创建带单次超时的 ctx，和整库刮削共用同一设置。
func (s *Scraper) newBackfillContext() (context.Context, context.CancelFunc) {
	timeout := s.Timeout()
	base := s.baseCtx()
	if timeout <= 0 {
		return context.WithCancel(base)
	}
	return context.WithTimeout(base, timeout)
}

// newRunContext 创建本次运行的 ctx。timeout<=0 表示不设时长上限。
func (s *Scraper) newRunContext() (context.Context, context.CancelFunc) {
	timeout := s.Timeout()
	base := s.baseCtx()
	if timeout <= 0 {
		return context.WithCancel(base)
	}
	return context.WithTimeout(base, timeout)
}

// markPartial 记录「撞到单次时长上限」的状态。它不进 LastError，
// 面板用中性提示展示，避免每天定时刮削都被标成一次失败。
func (s *Scraper) markPartial(processed int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.partial {
		return
	}
	s.partial = true
	s.lastError = ""
	switch {
	case s.stopped:
		s.lastNote = fmt.Sprintf("已手动停止，处理 %d 条，剩余条目下次继续", processed)
	case s.timeout > 0:
		s.lastNote = fmt.Sprintf("本次已达到单次运行上限 %s，处理 %d 条后暂停，剩余条目下次继续",
			s.timeout, processed)
	default:
		s.lastNote = fmt.Sprintf("本次运行已中止，处理 %d 条，剩余条目下次继续", processed)
	}
}

// noteFailure 统计连续失败。单个坏条目（404 已单独处理、偶发超时）只进
// failures 表，不把整个面板标红；只有连续失败很多才认为是 TMDB/代理不可用。
func (s *Scraper) noteFailure(err error) {
	s.mu.Lock()
	s.failStreak++
	if s.failStreak >= 20 && !s.aborted.Load() {
		s.lastError = fmt.Sprintf("TMDB 请求连续失败 %d 次，本轮提前中止。最后一次：%v", s.failStreak, err)
		s.aborted.Store(true)
	}
	s.mu.Unlock()
}

// noteTMDBError 区分「条目在 TMDB 不存在」和「TMDB/代理不可用」：
// 404 说明请求是通的，不能计入连续失败，否则一批坏 ID 会误触发熔断。
func (s *Scraper) noteTMDBError(err error) {
	var nf *tmdb.NotFoundError
	if errors.As(err, &nf) {
		s.noteSuccess()
		return
	}
	s.noteFailure(err)
}

// abortErr 返回熔断原因；没有熔断时返回 nil。
func (s *Scraper) abortErr() error {
	if !s.aborted.Load() {
		return nil
	}
	s.mu.Lock()
	msg := s.lastError
	s.mu.Unlock()
	if msg == "" {
		msg = "TMDB 连续失败，本轮提前中止"
	}
	return errors.New(msg)
}

func (s *Scraper) noteSuccess() {
	s.mu.Lock()
	s.failStreak = 0
	s.mu.Unlock()
}

// runAvatars 只处理已刮削但演员 JSON 还是旧格式的条目。
func (s *Scraper) runAvatars(ctx context.Context) (int, error) {
	if !s.Enabled() {
		return 0, errors.New("tmdb api key not configured")
	}

	s.mu.Lock()
	s.startAt = time.Now()
	s.mu.Unlock()

	movies, err := s.db.ItemsMissingPeopleAvatars(ctx, store.TypeMovie)
	if err != nil {
		return 0, err
	}
	series, err := s.db.ItemsMissingPeopleAvatars(ctx, store.TypeSeries)
	if err != nil {
		return 0, err
	}
	total := len(movies) + len(series)
	s.setTotal(total)
	if total == 0 {
		return 0, nil
	}
	s.log.Info("avatar backfill started", "event", "scrape.avatar_start", "movies", len(movies), "series", len(series))
	n := s.backfillAvatars(ctx, movies, series)
	if ctx.Err() != nil {
		s.markPartial(n)
	}
	return n, nil
}

func (s *Scraper) run(ctx context.Context) (int, error) {
	if !s.Enabled() {
		return 0, errors.New("tmdb api key not configured")
	}

	s.mu.Lock()
	s.startAt = time.Now()
	s.mu.Unlock()

	checkedBefore := time.Now().Add(-recheckInterval).Unix()

	movies, err := s.db.ItemsForScrape(ctx, store.TypeMovie)
	if err != nil {
		return 0, err
	}
	series, err := s.db.ItemsForScrape(ctx, store.TypeSeries)
	if err != nil {
		return 0, err
	}
	seasons, err := s.db.ItemsForScrape(ctx, store.TypeSeason)
	if err != nil {
		return 0, err
	}

	// 已刮过但没时长的条目：老库升级后补一次。
	missingMovies, err := s.db.ItemsMissingRuntime(ctx, store.TypeMovie, checkedBefore)
	if err != nil {
		return 0, err
	}
	missingSeasons, err := s.db.SeriesSeasonsMissingEpisodeRuntime(ctx, checkedBefore)
	if err != nil {
		return 0, err
	}
	missingGenresMovies, err := s.db.ItemsMissingGenres(ctx, store.TypeMovie, checkedBefore)
	if err != nil {
		return 0, err
	}
	missingGenresSeries, err := s.db.ItemsMissingGenres(ctx, store.TypeSeries, checkedBefore)
	if err != nil {
		return 0, err
	}
	// 只有「单集封面=剧照」模式才补存量剧照；继承剧集海报时不需要这份查询。
	var missingStills []store.SeriesSeason
	if s.AnyEpisodeStills() {
		missingStills, err = s.db.SeriesSeasonsMissingEpisodeStill(ctx, checkedBefore)
		if err != nil {
			return 0, err
		}
	}
	missingRatingsMovies, err := s.db.ItemsMissingOfficialRating(ctx, store.TypeMovie, checkedBefore)
	if err != nil {
		return 0, err
	}
	missingRatingsSeries, err := s.db.ItemsMissingOfficialRating(ctx, store.TypeSeries, checkedBefore)
	if err != nil {
		return 0, err
	}
	missingAvatarsMovies, err := s.db.ItemsMissingPeopleAvatars(ctx, store.TypeMovie)
	if err != nil {
		return 0, err
	}
	missingAvatarsSeries, err := s.db.ItemsMissingPeopleAvatars(ctx, store.TypeSeries)
	if err != nil {
		return 0, err
	}
	// 老库升级后补 ClearLogo：每个电影/剧集只需再请求一次图片列表。
	missingLogosMovies, err := s.db.ItemsMissingLogo(ctx, store.TypeMovie)
	if err != nil {
		return 0, err
	}
	missingLogosSeries, err := s.db.ItemsMissingLogo(ctx, store.TypeSeries)
	if err != nil {
		return 0, err
	}

	// 季已刮过、但后来新增的单集不会被上面的查询覆盖，单独按季补。
	unscrapedEpisodes, err := s.db.SeasonsWithUnscrapedEpisodes(ctx)
	if err != nil {
		return 0, err
	}

	// 单库关闭「自动刮削」后，新入库/每日/全量自动刮削都跳过该库；
	// 单集封面策略也按库解析：只给开启剧照的库补存量剧照。
	movies = s.filterItemsAutoScrape(movies)
	series = s.filterItemsAutoScrape(series)
	seasons = s.filterItemsAutoScrape(seasons)
	missingMovies = s.filterItemsAutoScrape(missingMovies)
	missingGenresMovies = s.filterItemsAutoScrape(missingGenresMovies)
	missingGenresSeries = s.filterItemsAutoScrape(missingGenresSeries)
	missingRatingsMovies = s.filterItemsAutoScrape(missingRatingsMovies)
	missingRatingsSeries = s.filterItemsAutoScrape(missingRatingsSeries)
	missingAvatarsMovies = s.filterItemsAutoScrape(missingAvatarsMovies)
	missingAvatarsSeries = s.filterItemsAutoScrape(missingAvatarsSeries)
	missingLogosMovies = s.filterItemsAutoScrape(missingLogosMovies)
	missingLogosSeries = s.filterItemsAutoScrape(missingLogosSeries)
	unscrapedEpisodes = s.filterEpisodeGroupsAutoScrape(unscrapedEpisodes)
	missingSeasons = s.filterSeasonsAutoScrape(missingSeasons, func(ss store.SeriesSeason) bool {
		return s.autoScrapeAllowed(ss.LibraryID)
	})
	missingStills = s.filterSeasonsAutoScrape(missingStills, func(ss store.SeriesSeason) bool {
		return s.autoScrapeAllowed(ss.LibraryID) && s.episodeStillsFor(ss.LibraryID)
	})
	// 整季本来就没刮过的，交给上面的主任务；这里只补「季已刮过」的组。
	if len(seasons) > 0 {
		inMain := make(map[string]struct{}, len(seasons))
		for _, it := range seasons {
			inMain[it.ID] = struct{}{}
		}
		filtered := make([]store.SeasonEpisodes, 0, len(unscrapedEpisodes))
		for _, g := range unscrapedEpisodes {
			if _, ok := inMain[g.SeasonID]; !ok {
				filtered = append(filtered, g)
			}
		}
		unscrapedEpisodes = filtered
	}
	episodeCount := 0
	for _, g := range unscrapedEpisodes {
		episodeCount += len(g.EpisodeIDs)
	}

	total := len(movies) + len(series) + len(seasons) + len(missingMovies) +
		len(missingSeasons) + len(missingGenresMovies) + len(missingGenresSeries) +
		len(missingStills) + len(missingRatingsMovies) + len(missingRatingsSeries) +
		len(missingAvatarsMovies) + len(missingAvatarsSeries) + episodeCount +
		len(missingLogosMovies) + len(missingLogosSeries)
	s.setTotal(total)
	if total == 0 {
		return 0, nil
	}
	s.log.Info("scrape started", "event", "scrape.start", "movies", len(movies), "series", len(series),
		"seasons", len(seasons), "runtime_movies", len(missingMovies),
		"runtime_seasons", len(missingSeasons), "genres_movies", len(missingGenresMovies),
		"genres_series", len(missingGenresSeries), "stills_seasons", len(missingStills),
		"rating_movies", len(missingRatingsMovies), "rating_series", len(missingRatingsSeries),
		"avatar_movies", len(missingAvatarsMovies), "avatar_series", len(missingAvatarsSeries),
		"logo_movies", len(missingLogosMovies), "logo_series", len(missingLogosSeries),
		"episode_seasons", len(unscrapedEpisodes), "episodes", episodeCount,
		"workers", s.workers, "rate_ms", s.paceInterval.Milliseconds(),
		"timeout", s.timeout.String())

	// 老库的演员头像先补：请求量小，客户端的演员栏不用等主任务跑完。
	count := s.backfillAvatars(ctx, missingAvatarsMovies, missingAvatarsSeries)

	type job struct {
		kind int
		item *store.Item
	}
	jobs := make([]job, 0, len(movies)+len(series)+len(seasons)+len(missingLogosMovies)+len(missingLogosSeries))
	// 老库补 logo 排在最前：每个条目只多两次请求，先让客户端用上透明标题，
	// 也避免大库首轮刮削耗时过长时 logo 任务被 6 小时超时截掉。
	for _, it := range missingLogosMovies {
		jobs = append(jobs, job{3, it})
	}
	for _, it := range missingLogosSeries {
		jobs = append(jobs, job{3, it})
	}
	for _, it := range movies {
		jobs = append(jobs, job{0, it})
	}
	for _, it := range series {
		jobs = append(jobs, job{1, it})
	}
	for _, it := range seasons {
		jobs = append(jobs, job{2, it})
	}

	var (
		countMu sync.Mutex
		wg      sync.WaitGroup
	)
	ch := make(chan job)
	for i := 0; i < s.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				if ctx.Err() != nil || s.aborted.Load() {
					// 预算用完或连续失败熔断：剩下的条目这次不处理，
					// 也不推进进度，面板显示的 processed/total 才是真实的完成量。
					continue
				}
				var err error
				switch j.kind {
				case 0:
					err = s.scrapeMovie(ctx, j.item)
				case 1:
					err = s.scrapeSeries(ctx, j.item)
				case 2:
					err = s.scrapeSeason(ctx, j.item)
				default:
					err = s.scrapeLogoOnly(ctx, j.item)
				}
				if err != nil {
					var nf *tmdb.NotFoundError
					if errors.As(err, &nf) {
						// TMDB 上确实没有这个资源（错误 ID / 不存在的季），
						// 标记已处理避免每天重试，也不污染 LastError。
						_ = s.db.RecordScrapeFailure(ctx, j.item.ID, store.FailureNotFound,
							notFoundDetail(j.item.TmdbID))
						if j.kind == 2 {
							_ = s.db.MarkTreeScraped(ctx, j.item.ID)
						} else {
							// 404 也算尝试过，避免补齐队列每天重查同一批死 ID。
							_ = s.db.UpdateItemMetadata(ctx, j.item.ID, store.MetadataUpdate{MetadataChecked: true})
						}
						s.log.Debug("scrape skipped (tmdb 404)", "event", "scrape.item_404", "item", j.item.ID, "name", j.item.Name)
						// 404 说明 TMDB 是通的，重置连续失败计数。
						s.noteSuccess()
					} else if ctx.Err() != nil {
						// 预算用完后余下的请求会被立即取消，不算 TMDB 出错，
						// 也不写 failures 表，下次运行会重新处理。
					} else {
						_ = s.db.RecordScrapeFailure(ctx, j.item.ID, store.FailureAPI, err.Error())
						s.log.Warn("scrape failed", "event", "scrape.item_fail", "item", j.item.ID, "name", j.item.Name, "err", err)
						s.noteFailure(err)
					}
				} else {
					s.noteSuccess()
					countMu.Lock()
					count++
					countMu.Unlock()
				}
				s.advance()
				s.pace()
			}
		}()
	}
	for _, j := range jobs {
		if ctx.Err() != nil || s.aborted.Load() {
			break
		}
		ch <- j
	}
	close(ch)
	wg.Wait()
	if ctx.Err() != nil {
		// 时长预算用完：把手上的进度当结果返回，不计为失败。
		s.markPartial(count)
		return count, nil
	}
	if err := s.abortErr(); err != nil {
		return count, err
	}

	count += s.backfillEpisodes(ctx, unscrapedEpisodes)
	if ctx.Err() != nil {
		s.markPartial(count)
		return count, nil
	}
	if err := s.abortErr(); err != nil {
		return count, err
	}
	count += s.backfillRuntime(ctx, missingMovies, missingSeasons)
	if ctx.Err() != nil {
		s.markPartial(count)
		return count, nil
	}
	if err := s.abortErr(); err != nil {
		return count, err
	}
	count += s.backfillGenres(ctx, missingGenresMovies, missingGenresSeries)
	if ctx.Err() != nil {
		s.markPartial(count)
		return count, nil
	}
	if err := s.abortErr(); err != nil {
		return count, err
	}
	count += s.backfillStills(ctx, missingStills)
	if ctx.Err() != nil {
		s.markPartial(count)
		return count, nil
	}
	if err := s.abortErr(); err != nil {
		return count, err
	}
	count += s.backfillRatings(ctx, missingRatingsMovies, missingRatingsSeries)
	if ctx.Err() != nil {
		s.markPartial(count)
		return count, nil
	}
	if err := s.abortErr(); err != nil {
		return count, err
	}
	if n, err := s.db.PropagateSeriesRatings(ctx); err != nil {
		s.log.Warn("propagate series ratings failed", "err", err)
	} else {
		s.log.Info("series ratings propagated", "items", n)
	}
	return count, nil
}

// backfillEpisodes 按季补齐「季已刮过、后来新增」的单集。
func (s *Scraper) backfillEpisodes(ctx context.Context, groups []store.SeasonEpisodes) int {
	count := 0
	for _, g := range groups {
		if ctx.Err() != nil || s.aborted.Load() {
			return count
		}
		it := &store.Item{
			ID:          g.SeasonID,
			ParentID:    g.SeriesID,
			Type:        store.TypeSeason,
			TmdbID:      g.TmdbID,
			IndexNumber: g.Season,
		}
		only := make(map[string]struct{}, len(g.EpisodeIDs))
		for _, id := range g.EpisodeIDs {
			only[id] = struct{}{}
		}
		if err := s.scrapeSeasonEpisodes(ctx, it, only); err != nil {
			var nf *tmdb.NotFoundError
			if errors.As(err, &nf) {
				_ = s.db.MarkTreeScraped(ctx, g.SeasonID)
				s.log.Info("episode backfill skipped (tmdb 404)", "season", g.SeasonID)
			} else {
				s.log.Warn("backfill episodes failed",
					"season", g.SeasonID, "episodes", len(g.EpisodeIDs), "err", err)
				s.noteFailure(err)
			}
		} else {
			s.noteSuccess()
			count += len(g.EpisodeIDs)
		}
		for range g.EpisodeIDs {
			s.advance()
		}
		s.pace()
	}
	return count
}

// ratingCheckStamp 返回「TMDB 没有分级」这次检查的时间戳，向前随机抖动，
// 让缺分级条目在之后 30 天内错峰复查（下次复查 = stamp + recheckInterval），
// 避免同一天集中重查几千条。
func ratingCheckStamp(now time.Time) int64 {
	window := int64(recheckInterval / time.Second)
	if window <= 0 {
		return now.Unix()
	}
	return now.Unix() - randv2.Int64N(window)
}

// episodeCheckStamp 计算未匹配单集的下次复查基准时间：按剧集新旧取冷却期
// （新剧 7 天、老剧 30 天），并向前随机抖动冷却期的一半，让同批季分散到期。
func episodeCheckStamp(seriesCreatedAt, now time.Time) int64 {
	cooldown := store.EpisodeRecheckOld
	if !seriesCreatedAt.IsZero() &&
		seriesCreatedAt.Unix() >= now.Unix()-int64(store.EpisodeNewSeriesWindow/time.Second) {
		cooldown = store.EpisodeRecheckNew
	}
	half := int64(cooldown/2) / int64(time.Second)
	var jitter int64
	if half > 0 {
		jitter = randv2.Int64N(half)
	}
	return now.Unix() - jitter
}

// markUnmatchedEpisodes 给「季详情成功返回、但 TMDB 这一季里没有对应集」的单集
// 记一次检查时间，避免每晚重复拉同一批季详情。scraped_at 保持 0，冷却到期后会重试。
func (s *Scraper) markUnmatchedEpisodes(season *store.Item, all []string, matched map[string]struct{}) {
	var ids []string
	for _, id := range all {
		if _, ok := matched[id]; !ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	var createdAt time.Time
	if season.ParentID != "" {
		if series, err := s.db.GetItem(s.baseCtx(), season.ParentID); err == nil {
			createdAt = series.CreatedAt
		}
	}
	if err := s.db.MarkEpisodesChecked(s.baseCtx(), ids, episodeCheckStamp(createdAt, time.Now())); err != nil {
		s.log.Warn("mark unmatched episodes failed", "season", season.ID, "episodes", len(ids), "err", err)
	}
}

// backfillRatings 给已刮过但没有分级的电影/剧集补一次。
func (s *Scraper) backfillRatings(ctx context.Context, movies, series []*store.Item) int {
	count := 0
	for _, it := range movies {
		if ctx.Err() != nil || s.aborted.Load() {
			return count
		}
		m, err := s.tmdb().Movie(ctx, it.TmdbID)
		if err != nil {
			s.log.Warn("rating movie failed", "item", it.ID, "err", err)
			s.noteTMDBError(err)
			var nf *tmdb.NotFoundError
			if errors.As(err, &nf) {
				// TMDB 上这个条目不存在：同样记一次检查时间，避免每晚重查死 ID。
				if serr := s.db.StampItemRatingCheck(ctx, it.ID, ratingCheckStamp(time.Now())); serr != nil {
					s.log.Warn("stamp movie rating check failed", "item", it.ID, "err", serr)
				}
			}
		} else if rating := m.Certification(); rating != "" {
			s.noteSuccess()
			if err := s.db.UpdateItemRating(ctx, it.ID, rating); err != nil {
				s.log.Warn("update movie rating failed", "item", it.ID, "err", err)
			} else {
				count++
			}
		} else {
			s.noteSuccess()
			// TMDB 没分级也要记一次检查时间（错峰），否则每晚重查同一批。
			if serr := s.db.StampItemRatingCheck(ctx, it.ID, ratingCheckStamp(time.Now())); serr != nil {
				s.log.Warn("stamp movie rating check failed", "item", it.ID, "err", serr)
			}
		}
		s.advance()
		s.pace()
	}

	for _, it := range series {
		if ctx.Err() != nil || s.aborted.Load() {
			return count
		}
		tv, err := s.tmdb().TVShow(ctx, it.TmdbID)
		if err != nil {
			s.log.Warn("rating series failed", "item", it.ID, "err", err)
			s.noteTMDBError(err)
			var nf *tmdb.NotFoundError
			if errors.As(err, &nf) {
				if serr := s.db.StampItemRatingCheck(ctx, it.ID, ratingCheckStamp(time.Now())); serr != nil {
					s.log.Warn("stamp series rating check failed", "item", it.ID, "err", serr)
				}
			}
		} else if rating := tv.ContentRating(); rating != "" {
			s.noteSuccess()
			if err := s.db.UpdateItemRating(ctx, it.ID, rating); err != nil {
				s.log.Warn("update series rating failed", "item", it.ID, "err", err)
			} else {
				count++
			}
		} else {
			s.noteSuccess()
			if serr := s.db.StampItemRatingCheck(ctx, it.ID, ratingCheckStamp(time.Now())); serr != nil {
				s.log.Warn("stamp series rating check failed", "item", it.ID, "err", serr)
			}
		}
		s.advance()
		s.pace()
	}
	return count
}

// backfillStills 给已经刮削过的单集补 TMDB 剧照（仅在「单集封面=剧照」模式）。
func (s *Scraper) backfillStills(ctx context.Context, seasons []store.SeriesSeason) int {
	count := 0
	for _, ss := range seasons {
		if ctx.Err() != nil {
			return count
		}
		if !s.episodeStillsFor(ss.LibraryID) {
			s.advance()
			continue
		}
		sd, err := s.tmdb().SeasonDetailLang(ctx, ss.TmdbID, ss.Season, s.metadataLanguageFor(ss.LibraryID))
		if err != nil {
			s.log.Warn("stills season failed", "series", ss.SeriesID, "season", ss.Season, "err", err)
			s.advance()
			s.pace()
			continue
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
				continue
			}
			still, err := s.tmdb().DownloadImage(ctx, ep.StillPath, s.StillSize(), s.cfg.DataDir)
			if err != nil {
				s.log.Warn("download episode still failed", "item", item.ID, "err", err)
				continue
			}
			if still == "" {
				continue
			}
			if err := s.db.UpdateItemImage(ctx, item.ID, still); err != nil {
				s.log.Warn("update episode still failed", "item", item.ID, "err", err)
				continue
			}
			count++
		}
		// 拿到季详情就算补过一轮；TMDB 这一季没有剧照也不会每天重拉。
		if ss.SeasonID != "" {
			_ = s.db.MarkSeasonStillsChecked(ctx, ss.SeasonID)
		}
		s.advance()
		s.pace()
	}
	return count
}

// backfillGenres 给已刮削但没有类型/演员的老条目补一轮。
func (s *Scraper) backfillGenres(ctx context.Context, movies, series []*store.Item) int {
	count := 0
	for _, it := range movies {
		if ctx.Err() != nil {
			return count
		}
		m, err := s.tmdb().Movie(ctx, it.TmdbID)
		if err != nil {
			s.log.Warn("genres movie failed", "item", it.ID, "err", err)
		} else {
			s.savePeople(m.Credits.Cast)
			if err := s.db.UpdateItemMetadata(ctx, it.ID, store.MetadataUpdate{
				MetadataChecked: true,
				Genres:          genresJSON(m.Genres),
				People:          peopleJSON(m.Credits.Cast),
			}); err != nil {
				s.log.Warn("update movie genres failed", "item", it.ID, "err", err)
			} else {
				count++
			}
		}
		s.advance()
		s.pace()
	}

	for _, it := range series {
		if ctx.Err() != nil {
			return count
		}
		tv, err := s.tmdb().TVShow(ctx, it.TmdbID)
		if err != nil {
			s.log.Warn("genres series failed", "item", it.ID, "err", err)
		} else {
			s.savePeople(tv.Credits.Cast)
			if err := s.db.UpdateItemMetadata(ctx, it.ID, store.MetadataUpdate{
				MetadataChecked: true,
				Genres:          genresJSON(tv.Genres),
				People:          peopleJSON(tv.Credits.Cast),
			}); err != nil {
				s.log.Warn("update series genres failed", "item", it.ID, "err", err)
			} else {
				count++
			}
		}
		s.advance()
		s.pace()
	}
	return count
}

func genresJSON(gs []tmdb.Genre) string {
	names := make([]string, 0, len(gs))
	for _, g := range gs {
		if g.Name != "" {
			names = append(names, g.Name)
		}
	}
	// TMDB 剧集会把类型合并成 "Sci-Fi & Fantasy"、"War & Politics"，
	// 与电影里的「科幻」「战争」分裂成两个筛选值；写入时统一成中文常用名。
	names = store.CanonicalGenres(names)
	if len(names) == 0 {
		return ""
	}
	b, _ := json.Marshal(names)
	return string(b)
}

type personJSON struct {
	Name     string `json:"Name"`
	Role     string `json:"Role,omitempty"`
	Type     string `json:"Type"`
	ImageTag string `json:"ImageTag"`
}

func peopleJSON(cast []tmdb.Credit) string {
	if len(cast) == 0 {
		return ""
	}
	if len(cast) > 15 {
		cast = cast[:15]
	}
	people := make([]personJSON, 0, len(cast))
	for _, c := range cast {
		if c.Name == "" {
			continue
		}
		people = append(people, personJSON{
			Name: c.Name, Role: c.Character, Type: "Actor",
			ImageTag: imageTag(c.ProfilePath),
		})
	}
	if len(people) == 0 {
		return ""
	}
	b, _ := json.Marshal(people)
	return string(b)
}

// imageTag 给头像生成稳定的缓存标记；路径为空表示没有头像。
func imageTag(profilePath string) string {
	if profilePath == "" {
		return ""
	}
	sum := sha1.Sum([]byte("profile:" + profilePath))
	return hex.EncodeToString(sum[:])[:12]
}

// savePeople 把所有演员写进 persons 索引（没有头像也写），供 /Persons 和
// PersonIds 反查使用；头像地址真正下载留到客户端请求时。
func (s *Scraper) savePeople(cast []tmdb.Credit) {
	if len(cast) > 15 {
		cast = cast[:15]
	}
	people := make([]store.PersonImage, 0, len(cast))
	for _, c := range cast {
		if c.Name == "" {
			continue
		}
		imageURL := ""
		if c.ProfilePath != "" {
			imageURL = s.cfg.TMDBImageBase + "/" + tmdb.ProfileSize + c.ProfilePath
		}
		people = append(people, store.PersonImage{
			ID:       store.PersonID(c.Name),
			Name:     c.Name,
			ImageURL: imageURL,
		})
	}
	if err := s.db.UpsertPersons(s.baseCtx(), people); err != nil {
		s.log.Warn("save people failed", "err", err)
	}
}

// backfillAvatars 给老条目重写演员 JSON（补头像标记）并记录头像地址。
// 1.6 万条全串行要跑十几个小时，这里按并发 worker 处理，限速仍共用 s.pace()。
func (s *Scraper) backfillAvatars(ctx context.Context, movies, series []*store.Item) int {
	type job struct {
		item   *store.Item
		series bool
	}

	workers := s.workers * 2
	if workers < 2 {
		workers = 2
	}
	if workers > 8 {
		workers = 8
	}

	var (
		mu    sync.Mutex
		count int
		wg    sync.WaitGroup
	)
	jobs := make(chan job)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					s.advance()
					continue
				}
				ok := false
				if j.series {
					tv, err := s.tmdb().TVShow(ctx, j.item.TmdbID)
					if err != nil {
						s.log.Warn("avatar series failed", "item", j.item.ID, "err", err)
					} else {
						s.savePeople(tv.Credits.Cast)
						if err := s.db.UpdateItemPeople(ctx, j.item.ID, peopleJSON(tv.Credits.Cast)); err != nil {
							s.log.Warn("update series people failed", "item", j.item.ID, "err", err)
						} else {
							ok = true
						}
					}
				} else {
					m, err := s.tmdb().Movie(ctx, j.item.TmdbID)
					if err != nil {
						s.log.Warn("avatar movie failed", "item", j.item.ID, "err", err)
					} else {
						s.savePeople(m.Credits.Cast)
						if err := s.db.UpdateItemPeople(ctx, j.item.ID, peopleJSON(m.Credits.Cast)); err != nil {
							s.log.Warn("update movie people failed", "item", j.item.ID, "err", err)
						} else {
							ok = true
						}
					}
				}
				if ok {
					mu.Lock()
					count++
					mu.Unlock()
				}
				s.advance()
				s.pace()
			}
		}()
	}

	for _, it := range movies {
		jobs <- job{item: it}
	}
	for _, it := range series {
		jobs <- job{item: it, series: true}
	}
	close(jobs)
	wg.Wait()
	return count
}

// backfillRuntime 给已经刮过、但时长仍为 0 的电影和单集补 RunTimeTicks。
func (s *Scraper) backfillRuntime(ctx context.Context, movies []*store.Item, seasons []store.SeriesSeason) int {
	count := 0

	for _, it := range movies {
		if ctx.Err() != nil || s.aborted.Load() {
			return count
		}
		m, err := s.tmdb().Movie(ctx, it.TmdbID)
		if err != nil {
			s.log.Warn("runtime movie failed", "item", it.ID, "err", err)
			s.noteTMDBError(err)
		} else if ticks := minutesToTicks(m.Runtime); ticks > 0 {
			s.noteSuccess()
			if err := s.db.UpdateItemRuntime(ctx, it.ID, ticks); err != nil {
				s.log.Warn("update movie runtime failed", "item", it.ID, "err", err)
			} else {
				count++
			}
		} else {
			s.noteSuccess()
		}
		s.advance()
		s.pace()
	}

	tvRuntime := map[string]int{}
	for _, ss := range seasons {
		if ctx.Err() != nil || s.aborted.Load() {
			return count
		}
		fallback, ok := tvRuntime[ss.TmdbID]
		if !ok {
			if tv, err := s.tmdb().TVShow(ctx, ss.TmdbID); err == nil && len(tv.EpisodeRunTime) > 0 {
				fallback = tv.EpisodeRunTime[0]
			}
			tvRuntime[ss.TmdbID] = fallback
			s.pace()
		}

		sd, err := s.tmdb().SeasonDetail(ctx, ss.TmdbID, ss.Season)
		if err != nil {
			s.log.Warn("runtime season failed", "series", ss.SeriesID, "season", ss.Season, "err", err)
			s.noteTMDBError(err)
			s.advance()
			s.pace()
			continue
		}
		s.noteSuccess()
		for _, ep := range sd.Episodes {
			runtime := ep.Runtime
			if runtime <= 0 {
				runtime = fallback
			}
			ticks := minutesToTicks(runtime)
			if ticks <= 0 {
				continue
			}
			item, err := s.db.EpisodeByNumber(ctx, ss.SeriesID, ss.Season, ep.EpisodeNumber)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				s.log.Warn("runtime episode lookup failed", "series", ss.SeriesID,
					"season", ss.Season, "episode", ep.EpisodeNumber, "err", err)
				continue
			}
			if err := s.db.UpdateItemRuntime(ctx, item.ID, ticks); err != nil {
				s.log.Warn("update episode runtime failed", "item", item.ID, "err", err)
				continue
			}
			count++
		}
		// 拿到季详情就算补过一轮；TMDB 没有单集时长也不会每天重拉整季。
		if ss.SeasonID != "" {
			_ = s.db.MarkSeasonRuntimeChecked(ctx, ss.SeasonID)
		}
		s.advance()
		s.pace()
	}
	return count
}

func minutesToTicks(minutes int) int64 {
	if minutes <= 0 {
		return 0
	}
	return int64(minutes) * 60 * 10_000_000
}

// yearFromDate 从 TMDB 的 YYYY-MM-DD 日期取年份。
// 日期为空或格式不对时返回 0，调用方保持目录名年份不变。
func yearFromDate(date string) int {
	if len(date) < 4 {
		return 0
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil || year < 1800 || year > 2200 {
		return 0
	}
	return year
}

// downloadLogo 挑一张 ClearLogo 并下载。第二个返回值表示「已尝试」：
// TMDB 没有 logo 也算尝试成功，下载失败则留待下次重试。
func (s *Scraper) downloadLogo(ctx context.Context, logos []tmdb.Image, itemID, language string) (string, bool) {
	path := tmdb.PickLogo(logos, language)
	if path == "" {
		_ = s.db.ClearScrapeFailure(ctx, itemID, store.FailureLogo)
		return "", true
	}
	rel, err := s.tmdb().DownloadImage(ctx, path, tmdb.LogoSize, s.cfg.DataDir)
	if err != nil {
		s.log.Warn("download logo failed", "item", itemID, "err", err)
		_ = s.db.RecordScrapeFailure(ctx, itemID, store.FailureLogo, err.Error())
		return "", false
	}
	_ = s.db.ClearScrapeFailure(ctx, itemID, store.FailureLogo)
	return rel, true
}

// newReleaseWindow 是「新片」的判定窗口：上映/首播在这么久以内（含尚未上映）
// 的条目，TMDB 词条往往刚建好、资料还在陆续补，需要每天复查而不是等一个月。
const newReleaseWindow = 60 * 24 * time.Hour

// isFreshRelease 判断上映/首播日期（YYYY-MM-DD）是否还在新片窗口内。
// 未来日期（未上映）也算新片。
func isFreshRelease(date string, now time.Time) bool {
	if len(date) < 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", date[:10])
	if err != nil {
		return false
	}
	return !t.Before(now.Add(-newReleaseWindow))
}

// movieMetadataIncomplete 判断电影是否需要暂缓盖章、次日重试：
//   - TMDB 刚建条目，简介和海报都还没有；
//   - 上映不久的新片，还缺背景图/海报/简介/评分/时长/类型/演员。
//
// 老片不参与第二条，避免 TMDB 本身资料不全的存量条目被反复重刮。
func movieMetadataIncomplete(m *tmdb.Movie, now time.Time) bool {
	if m.Overview == "" && m.PosterPath == "" {
		return true
	}
	if !isFreshRelease(m.ReleaseDate, now) {
		return false
	}
	return m.BackdropPath == "" || m.PosterPath == "" || m.Overview == "" ||
		m.VoteAverage <= 0 || m.Runtime <= 0 || len(m.Genres) == 0 || len(m.Credits.Cast) == 0
}

// tvMetadataIncomplete 与 movieMetadataIncomplete 同口径，用于刚开播的新剧。
func tvMetadataIncomplete(tv *tmdb.TV, now time.Time) bool {
	if tv.Overview == "" && tv.PosterPath == "" {
		return true
	}
	if !isFreshRelease(tv.FirstAirDate, now) {
		return false
	}
	return tv.BackdropPath == "" || tv.PosterPath == "" || tv.Overview == "" ||
		tv.VoteAverage <= 0 || len(tv.Genres) == 0 || len(tv.Credits.Cast) == 0
}

func (s *Scraper) scrapeMovie(ctx context.Context, it *store.Item) error {
	lang := s.metadataLanguageFor(it.LibraryID)
	pref := s.posterPrefFor(it.LibraryID)
	opt := s.detailOptionsFor(it.LibraryID, pref)
	m, err := s.tmdb().MovieWith(ctx, it.TmdbID, opt)
	if err != nil {
		return err
	}
	s.savePeople(m.Credits.Cast)
	// 电影详情自带 belongs_to_collection：顺带维护合集映射，不额外请求 TMDB。
	s.syncMovieCollection(it.ID, m.BelongsToCollection)

	// 管理员上传的自定义封面已锁定：跳过 TMDB 下载（SQL 层也会保留原图）。
	var poster string
	if !it.PosterLocked {
		posterPath := tmdb.PickPosterFromInfo(&tmdb.PosterInfo{
			PosterPath: m.PosterPath, OriginalLanguage: m.OriginalLanguage, Images: m.Images,
		}, pref)
		poster, err = s.tmdb().DownloadImage(ctx, posterPath, s.PosterSize(), s.cfg.DataDir)
		if err != nil {
			s.log.Warn("download poster failed", "item", it.ID, "err", err)
			_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailurePoster, err.Error())
		} else {
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailurePoster)
		}
	}

	incomplete := movieMetadataIncomplete(m, time.Now())
	emptyEntry := m.Overview == "" && m.PosterPath == ""

	// 详情接口成功了，之前记下的 404 / 接口错误可以清掉。
	_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureNotFound, store.FailureAPI)

	// 先写标题/简介/海报：背景图（默认 original，可能几 MB）和 logo
	// 之后再补。否则背景图一慢，客户端连简介和海报都看不到。
	if err := s.db.UpdateItemMetadata(ctx, it.ID, store.MetadataUpdate{
		Overview:        m.Overview,
		OriginalTitle:   m.OriginalTitle,
		PremiereDate:    m.ReleaseDate,
		ProductionYear:  yearFromDate(m.ReleaseDate),
		CommunityRating: m.VoteAverage,
		RunTimeTicks:    minutesToTicks(m.Runtime),
		ImagePath:       poster,
		MetadataChecked: true,
		Genres:          genresJSON(m.Genres),
		People:          peopleJSON(m.Credits.Cast),
		OfficialRating:  m.Certification(),
		Incomplete:      incomplete,
	}); err != nil {
		return err
	}
	if incomplete {
		// 新条目 TMDB 资料还没补全：这次把 scraped_at 归零，次日每日刮削会自动
		// 重试。完全空的条目连背景图/logo 也等资料完整后再一起补；只是部分字段
		// 缺失的新片仍把已有的图补上，别让用户对着空背景干等。
		s.log.Info("scrape deferred: tmdb metadata incomplete", "event", "scrape.deferred",
			"item", it.ID, "tmdb", it.TmdbID, "name", it.Name, "empty_entry", emptyEntry)
		if emptyEntry {
			return nil
		}
	}

	if !it.BackdropLocked {
		backdrop, err := s.tmdb().DownloadImage(ctx, m.BackdropPath, s.BackdropSize(), s.cfg.DataDir)
		if err != nil {
			s.log.Warn("download backdrop failed", "item", it.ID, "err", err)
			_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailureBackdrop, err.Error())
		} else {
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureBackdrop)
			_ = s.db.SetItemImage(ctx, it.ID, "Backdrop", backdrop)
		}
	}
	logo, logoChecked := s.downloadLogo(ctx, m.Images.Logos, it.ID, lang)
	if logoChecked {
		_ = s.db.UpdateItemLogo(ctx, it.ID, logo)
	}
	return nil
}

// scrapeLogoOnly 给已刮过的老条目补 logo：只拉图片列表，不重复取 credits。
func (s *Scraper) scrapeLogoOnly(ctx context.Context, it *store.Item) error {
	var (
		logos []tmdb.Image
		err   error
	)
	if it.Type == store.TypeMovie {
		logos, err = s.tmdb().MovieImages(ctx, it.TmdbID)
	} else {
		logos, err = s.tmdb().TVImages(ctx, it.TmdbID)
	}
	if err != nil {
		return err
	}
	logo, ok := s.downloadLogo(ctx, logos, it.ID, s.metadataLanguageFor(it.LibraryID))
	if !ok {
		return errors.New("download logo failed")
	}
	return s.db.UpdateItemLogo(ctx, it.ID, logo)
}

func (s *Scraper) scrapeSeries(ctx context.Context, it *store.Item) error {
	lang := s.metadataLanguageFor(it.LibraryID)
	pref := s.posterPrefFor(it.LibraryID)
	opt := s.detailOptionsFor(it.LibraryID, pref)
	tv, err := s.tmdb().TVWith(ctx, it.TmdbID, opt)
	if err != nil {
		return err
	}
	s.savePeople(tv.Credits.Cast)

	// 同电影：自定义封面已锁定时跳过 TMDB 下载。
	var poster string
	if !it.PosterLocked {
		posterPath := tmdb.PickPosterFromInfo(&tmdb.PosterInfo{
			PosterPath: tv.PosterPath, OriginalLanguage: tv.OriginalLanguage, Images: tv.Images,
		}, pref)
		poster, err = s.tmdb().DownloadImage(ctx, posterPath, s.PosterSize(), s.cfg.DataDir)
		if err != nil {
			s.log.Warn("download poster failed", "item", it.ID, "err", err)
			_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailurePoster, err.Error())
		} else {
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailurePoster)
		}
	}

	incomplete := tvMetadataIncomplete(tv, time.Now())
	emptyEntry := tv.Overview == "" && tv.PosterPath == ""

	// 详情接口成功了，之前记下的 404 / 接口错误可以清掉。
	_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureNotFound, store.FailureAPI)

	// 和电影一样：先把标题/简介/海报落库，背景图和 logo 随后补。
	if err := s.db.UpdateItemMetadata(ctx, it.ID, store.MetadataUpdate{
		Overview:        tv.Overview,
		OriginalTitle:   tv.OriginalName,
		PremiereDate:    tv.FirstAirDate,
		ProductionYear:  yearFromDate(tv.FirstAirDate),
		CommunityRating: tv.VoteAverage,
		ImagePath:       poster,
		MetadataChecked: true,
		Genres:          genresJSON(tv.Genres),
		People:          peopleJSON(tv.Credits.Cast),
		OfficialRating:  tv.ContentRating(),
		SeriesStatus:    tv.Status,
		Incomplete:      incomplete,
	}); err != nil {
		return err
	}
	// 播出信息（下一集 / 最新一集）是追剧日历的数据源，未补全的条目也照常写。
	s.saveSeriesAir(ctx, it.ID, tv)
	if incomplete {
		// 同电影：TMDB 新剧资料未补全时归零 scraped_at，留到次日自动重刮。
		s.log.Info("scrape deferred: tmdb metadata incomplete", "event", "scrape.deferred",
			"item", it.ID, "tmdb", it.TmdbID, "name", it.Name, "empty_entry", emptyEntry)
		if emptyEntry {
			return nil
		}
	}

	if !it.BackdropLocked {
		backdrop, err := s.tmdb().DownloadImage(ctx, tv.BackdropPath, s.BackdropSize(), s.cfg.DataDir)
		if err != nil {
			s.log.Warn("download backdrop failed", "item", it.ID, "err", err)
			_ = s.db.RecordScrapeFailure(ctx, it.ID, store.FailureBackdrop, err.Error())
		} else {
			_ = s.db.ClearScrapeFailure(ctx, it.ID, store.FailureBackdrop)
			_ = s.db.SetItemImage(ctx, it.ID, "Backdrop", backdrop)
		}
	}
	logo, logoChecked := s.downloadLogo(ctx, tv.Images.Logos, it.ID, lang)
	if logoChecked {
		_ = s.db.UpdateItemLogo(ctx, it.ID, logo)
	}
	return nil
}

// scrapeSeason 拿整季的分集信息，顺便把剧集海报继承给单集。
func (s *Scraper) scrapeSeason(ctx context.Context, it *store.Item) error {
	// 第 0 季是 TMDB 的 Specials，必须按 0 查；回退成第 1 季会拿错数据，
	// 而且 EpisodeByNumber 用 1 永远匹配不到第 0 季的单集。
	seasonNo := it.IndexNumber
	if seasonNo < 0 {
		seasonNo = 0
	}

	sd, err := s.tmdb().SeasonDetailLang(ctx, it.TmdbID, seasonNo, s.metadataLanguageFor(it.LibraryID))
	if err != nil {
		return err
	}
	stillsOn := s.episodeStillsFor(it.LibraryID)

	poster, err := s.tmdb().DownloadImage(ctx, sd.PosterPath, s.PosterSize(), s.cfg.DataDir)
	if err != nil {
		s.log.Warn("download season poster failed", "item", it.ID, "err", err)
	}

	// 季没海报时用剧集海报，分级和 logo 也继承剧集
	var backdrop, rating, logo, seriesPoster string
	if parent, err := s.db.GetItem(ctx, it.ParentID); err == nil {
		seriesPoster = parent.ImagePath
		if poster == "" {
			poster = parent.ImagePath
		}
		backdrop = parent.BackdropPath
		logo = parent.LogoPath
		rating = parent.OfficialRating
	}

	// 季本身没简介、没海报、一集都没有：通常是 TMDB 刚建条目还没人补全，
	// 和电影/剧集一样暂缓盖章 scraped_at，留给次日重试。
	incomplete := sd.Overview == "" && sd.PosterPath == "" && len(sd.Episodes) == 0
	if err := s.db.UpdateItemMetadata(ctx, it.ID, store.MetadataUpdate{
		Overview:       sd.Overview,
		PremiereDate:   sd.AirDate,
		ImagePath:      poster,
		BackdropPath:   backdrop,
		LogoPath:       logo,
		LogoChecked:    true,
		OfficialRating: rating,
		Incomplete:     incomplete,
	}); err != nil {
		return err
	}
	if incomplete {
		s.log.Info("scrape deferred: tmdb season metadata incomplete", "event", "scrape.deferred",
			"item", it.ID, "tmdb", it.TmdbID, "season", seasonNo)
		return nil
	}

	updates := make([]store.EpisodeMetadataUpdate, 0, len(sd.Episodes))
	matched := make(map[string]struct{}, len(sd.Episodes))
	for _, ep := range sd.Episodes {
		item, err := s.db.EpisodeByNumber(ctx, it.ParentID, seasonNo, ep.EpisodeNumber)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		// 默认继承剧集大海报；剧集还没海报时退回季海报。
		// 只有面板里开启「单集封面=剧照」才额外下载 16:9 剧照。
		image := seriesPoster
		if image == "" {
			image = poster
		}
		if stillsOn && ep.StillPath != "" {
			if still, err := s.tmdb().DownloadImage(ctx, ep.StillPath, s.StillSize(), s.cfg.DataDir); err != nil {
				s.log.Warn("download episode still failed", "item", item.ID, "err", err)
			} else if still != "" {
				image = still
			}
		}
		matched[item.ID] = struct{}{}
		updates = append(updates, store.EpisodeMetadataUpdate{
			ID: item.ID, Name: ep.Name, Overview: ep.Overview, PremiereDate: ep.AirDate,
			RunTimeTicks: minutesToTicks(ep.Runtime), ImagePath: image,
			BackdropPath: backdrop, OfficialRating: rating,
		})
	}
	// 本地有、TMDB 这一季没有的单集也记一次检查时间，否则会永远留在未刮削候选里。
	if all, aerr := s.db.EpisodeIDsBySeason(ctx, it.ID); aerr == nil {
		s.markUnmatchedEpisodes(it, all, matched)
	} else {
		s.log.Warn("list season episodes failed", "season", it.ID, "err", aerr)
	}
	return s.db.UpdateEpisodeMetadataMany(ctx, updates)
}

// notFoundDetail 给 404 失败带上当前 TMDB ID，方便用户去 TMDB 对照。
func notFoundDetail(tmdbID string) string {
	if tmdbID == "" {
		return "TMDB 404，ID 可能已失效"
	}
	return "TMDB 404，ID 可能已失效：" + tmdbID +
		"（可能来自 TVDB/豆瓣或误用了电影 ID，请手动识别）"
}

// recordAPIError 把 TMDB 接口错误分到失败报告：404 单独一类，其余算接口错误。
func (s *Scraper) recordAPIError(itemID, tmdbID string, err error) {
	var nf *tmdb.NotFoundError
	if errors.As(err, &nf) {
		_ = s.db.RecordScrapeFailure(s.baseCtx(), itemID, store.FailureNotFound, notFoundDetail(tmdbID))
		return
	}
	_ = s.db.RecordScrapeFailure(s.baseCtx(), itemID, store.FailureAPI, err.Error())
}

// pace 控制请求频率，别把 TMDB 打挂。
func (s *Scraper) pace() {
	s.pacMu.Lock()
	defer s.pacMu.Unlock()
	if wait := s.paceInterval - time.Since(s.paceLast); wait > 0 {
		time.Sleep(wait)
	}
	s.paceLast = time.Now()
}

// SetCredentials 运行时更新 TMDB Key/代理（面板修改后立即生效）。
func (s *Scraper) SetCredentials(keys []string, proxy string) error {
	if s.maintenanceBusy() || nightly.ExclusiveBusy() {
		return errors.New("后台任务进行中，稍后再修改")
	}
	client := tmdb.New(keys, s.cfg.TMDBLanguage, s.cfg.TMDBBaseURL,
		s.cfg.TMDBImageBase, proxy, s.log)
	s.client.Store(client)
	return nil
}
