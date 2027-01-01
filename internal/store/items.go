package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	randv2 "math/rand/v2"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"lime/internal/pinyin"
)

const (
	TypeMovie   = "Movie"
	TypeSeries  = "Series"
	TypeSeason  = "Season"
	TypeEpisode = "Episode"
)

// maxBackfillBatch 限制「缺失项回填」类查询一次读进内存的条目数。
// 新库首扫或老库升级时这些查询可能命中几十万行，每个 *Item 都带
// overview/people 等大字段，全量驻留会撑高 RSS。没读到的条目状态
// 不会被推进，下一轮 run 会继续处理。
// 50000 会在夜间刮削启动时把十几份完整 Item（含简介/演员 JSON）同时
// 驻留内存，29 万条大库容易冲到 GB 级。5000 一批对吞吐影响很小，
// 没处理到的条目下一轮 run 会继续。
const maxBackfillBatch = 5000

// scanItemsLimited 读取最多 max 条，避免整库结果集一次性进内存。
func scanItemsLimited(rows *sql.Rows, max int) ([]*Item, error) {
	defer rows.Close()
	out := make([]*Item, 0, 64)
	for rows.Next() {
		if len(out) >= max {
			break
		}
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

type Item struct {
	ID                string
	LibraryID         string
	ParentID          string
	Type              string
	Name              string
	OriginalTitle     string
	SortName          string
	SortKey           string // 拼音排序键；空时排序回退 SortName
	Pinyin            string // 拼音全拼，仅中文标题；用于拼音搜索
	PinyinAbbr        string // 拼音首字母，仅中文标题
	Overview          string
	ProductionYear    int
	IndexNumber       int
	ParentIndexNumber int
	SeriesID          string
	SeasonID          string
	TmdbID            string
	// SeriesStatus 是 TMDB 的剧集状态原文（Returning Series / Ended 等），
	// 响应时映射成 Jellyfin 的 Continuing / Ended。
	SeriesStatus    string
	RunTimeTicks    int64
	OfficialRating  string
	RatingScore     int
	CommunityRating float64
	PremiereDate    string
	ImagePath       string
	BackdropPath    string
	LogoPath        string // TMDB ClearLogo（透明 PNG），对应 ImageType.Logo
	// PosterLocked / BackdropLocked 表示封面/背景图是管理员手工上传的自定义图，
	// 刮削、本地海报重扫、回填任务不再覆盖；恢复默认时解锁。
	PosterLocked   bool
	BackdropLocked bool
	Genres         string // JSON 数组，如 ["动画","奇幻"]
	People         string // JSON 数组，如 [{"Name":"...","Role":"...","Type":"Actor"}]
	ScrapedAt      int64
	ProbedAt       int64 // 最近一次片源探测成功写入的时间，参与 DateModified 计算
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// ScanDir 是本次解析所在的目录（剧集为剧集根目录），只在 UpsertItem 里用：
	// 本地海报被删时据此清掉指向该目录的失效 local: 路径，不影响其它版本目录。
	ScanDir string
}

// execer 让同一段 SQL 既能在 *sql.DB 上执行，也能在事务里执行。
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (d *DB) UpsertItem(ctx context.Context, it *Item) error { return upsertItem(ctx, d, it) }

func upsertItem(ctx context.Context, e execer, it *Item) error {
	now := time.Now().Unix()
	if it.CreatedAt.IsZero() {
		it.CreatedAt = time.Unix(now, 0)
	}

	_, err := e.ExecContext(ctx, `
INSERT INTO items (
  id, library_id, parent_id, type, name, original_title, sort_name,
  sort_key, pinyin, pinyin_abbr, overview,
  production_year, index_number, parent_index_number, series_id, season_id, tmdb_id,
  series_status, run_time_ticks, official_rating, community_rating, premiere_date, image_path,
  backdrop_path, logo_path, genres, people, scraped_at, created_at, updated_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  library_id = excluded.library_id,
  parent_id = excluded.parent_id,
  type = excluded.type,
  -- 刮削过的单集保留 TMDB 剧集名，重扫时不回退成「第 N 集」
  name = CASE WHEN items.scraped_at > 0 AND items.type = 'Episode'
              THEN items.name ELSE excluded.name END,
  original_title = CASE WHEN excluded.original_title <> ''
                        THEN excluded.original_title ELSE items.original_title END,
  sort_name = excluded.sort_name,
  sort_key = CASE WHEN excluded.sort_key <> '' THEN excluded.sort_key ELSE items.sort_key END,
  pinyin = CASE WHEN excluded.pinyin <> '' THEN excluded.pinyin ELSE items.pinyin END,
  pinyin_abbr = CASE WHEN excluded.pinyin_abbr <> '' THEN excluded.pinyin_abbr ELSE items.pinyin_abbr END,
  overview = CASE WHEN excluded.overview <> '' THEN excluded.overview ELSE items.overview END,
  -- 刮削/本地 NFO 写过的年份以 TMDB 日期为准，重扫时不能被目录名年份覆盖
  production_year = CASE WHEN items.scraped_at > 0 AND items.premiere_date <> ''
                              AND items.production_year > 0
                         THEN items.production_year
                         WHEN excluded.production_year > 0
                         THEN excluded.production_year ELSE items.production_year END,
  index_number = excluded.index_number,
  parent_index_number = excluded.parent_index_number,
  series_id = excluded.series_id,
  season_id = excluded.season_id,
  -- 手动识别过的 ID 是用户确认过的，重扫时不能被目录名覆盖；
  -- 目录/本地 NFO 没提供 ID 时也不能把已有 ID 清空。
  tmdb_id = CASE
              WHEN items.tmdb_locked = 1 THEN items.tmdb_id
              WHEN excluded.tmdb_id <> '' THEN excluded.tmdb_id
              ELSE items.tmdb_id
            END,
  series_status = CASE WHEN excluded.series_status <> ''
                       THEN excluded.series_status ELSE items.series_status END,
  run_time_ticks = MAX(excluded.run_time_ticks, items.run_time_ticks),
  official_rating = CASE WHEN excluded.official_rating <> ''
                         THEN excluded.official_rating ELSE items.official_rating END,
  community_rating = CASE WHEN excluded.community_rating > 0
                          THEN excluded.community_rating ELSE items.community_rating END,
  premiere_date = CASE WHEN excluded.premiere_date <> ''
                       THEN excluded.premiere_date ELSE items.premiere_date END,
  -- 本地海报/背景图被删后，重解析拿不到新路径；旧值如果指向本次扫描的目录、
  -- 文件却已经不在了，必须清空，否则客户端会一直请求不存在的文件。
  -- 其它版本目录/剧集根目录的本地图不动，避免多版本互相覆盖。
  image_path = CASE
                 WHEN items.poster_locked = 1 THEN items.image_path
                 WHEN excluded.image_path <> '' THEN excluded.image_path
                 WHEN items.image_path LIKE 'local:%'
                      AND ? <> '' AND instr(substr(items.image_path, 7), ? || '/') = 1
                   THEN ''
                 ELSE items.image_path END,
  backdrop_path = CASE
                    WHEN items.backdrop_locked = 1 THEN items.backdrop_path
                    WHEN excluded.backdrop_path <> '' THEN excluded.backdrop_path
                    WHEN items.backdrop_path LIKE 'local:%'
                         AND ? <> '' AND instr(substr(items.backdrop_path, 7), ? || '/') = 1
                      THEN ''
                    ELSE items.backdrop_path END,
  genres = CASE WHEN excluded.genres <> '' THEN excluded.genres ELSE items.genres END,
  people = CASE WHEN excluded.people <> '' THEN excluded.people ELSE items.people END,
  scraped_at = MAX(excluded.scraped_at, items.scraped_at),
  updated_at = excluded.updated_at`,
		it.ID, it.LibraryID, it.ParentID, it.Type, it.Name, it.OriginalTitle, it.SortName,
		it.SortKey, it.Pinyin, it.PinyinAbbr, it.Overview,
		it.ProductionYear, it.IndexNumber, it.ParentIndexNumber, it.SeriesID, it.SeasonID, it.TmdbID,
		it.SeriesStatus, it.RunTimeTicks, it.OfficialRating, it.CommunityRating, it.PremiereDate, it.ImagePath,
		it.BackdropPath, it.LogoPath, it.Genres, it.People, it.ScrapedAt, it.CreatedAt.Unix(), now,
		it.ScanDir, it.ScanDir, it.ScanDir, it.ScanDir,
	)
	return err
}

// MarkTreeScraped 把季及其下属单集标记为已处理。
// 用于 TMDB 返回 404 的情况（例如第 0 季 / Specials 不存在），避免每天重试。
func (d *DB) MarkTreeScraped(ctx context.Context, seasonID string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET scraped_at = ? WHERE (id = ? OR parent_id = ?) AND scraped_at = 0`,
		time.Now().Unix(), seasonID, seasonID)
	return err
}

// SetItemImage 写入刮削下载的图片路径（Primary / Backdrop / Logo）。
// 手工上传锁定（poster_locked / backdrop_locked）的图不会被覆盖。
func (d *DB) SetItemImage(ctx context.Context, id, imageType, rel string) error {
	switch strings.ToLower(imageType) {
	case "primary":
		_, err := d.ExecContext(ctx, `UPDATE items SET image_path = ? WHERE id = ? AND poster_locked = 0`, rel, id)
		return err
	case "backdrop":
		_, err := d.ExecContext(ctx, `UPDATE items SET backdrop_path = ? WHERE id = ? AND backdrop_locked = 0`, rel, id)
		return err
	case "logo":
		_, err := d.ExecContext(ctx, `UPDATE items SET logo_path = ? WHERE id = ?`, rel, id)
		return err
	default:
		return ErrNotFound
	}
}

// artworkColumns 把图片类型映射到 items 的路径列和锁列。
func artworkColumns(kind string) (col, lockCol string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "primary", "poster", "image":
		return "image_path", "poster_locked", true
	case "backdrop":
		return "backdrop_path", "backdrop_locked", true
	}
	return "", "", false
}

// ReplaceArtwork 写回条目图片路径并设置/清除自定义锁，返回旧路径。
//   - newRel 非空、lock=true：手工上传的自定义图，加锁防刮削/回填覆盖；
//   - newRel 非空、lock=false：恢复默认（TMDB 图），解锁；
//   - newRel 为空：删除图片，解锁。
//
// 剧集（Series）换图时在同一事务里级联：季/单集里仍指向旧剧集图的继承图
// 一起改到新路径（或清空），否则 DTO / 图片端点按「和剧集海报不同」误判成
// 单集自有剧照，继续显示旧封面。子项自己的独立图不会被误伤。
func (d *DB) ReplaceArtwork(ctx context.Context, id, kind, newRel string, lock bool) (string, error) {
	col, lockCol, ok := artworkColumns(kind)
	if !ok {
		return "", ErrNotFound
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	var typ, old string
	err = tx.QueryRowContext(ctx, `SELECT type, COALESCE(`+col+`, '') FROM items WHERE id = ?`, id).Scan(&typ, &old)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	lockVal := 0
	if lock {
		lockVal = 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE items SET `+col+` = ?, `+lockCol+` = ? WHERE id = ?`, newRel, lockVal, id); err != nil {
		return "", err
	}
	if typ == TypeSeries && old != "" && old != newRel {
		// 海报：只改仍指向旧剧集海报的季/单集（单集自己的剧照不能误伤）。
		// 背景图：季/单集没有自己的背景图（本地 fanart 除外），父项被刮削/回填
		// 改过多次后子项可能还拿着更早的 TMDB 图，一并同步到新值。
		var err error
		if col == "image_path" {
			_, err = tx.ExecContext(ctx, `
UPDATE items SET image_path = ?
 WHERE ((type = ? AND parent_id = ?) OR (type = ? AND series_id = ?))
   AND poster_locked = 0
   AND image_path = ?`,
				newRel, TypeSeason, id, TypeEpisode, id, old)
		} else {
			// 只同步仍指向旧剧集背景图、或仍是 TMDB 下载图的子项：
			// 子项自己上传/本地 fanart 的背景图不能被误伤。
			tmdbJPG := "images/" + strings.Repeat("[0-9a-f]", 24) + ".jpg"
			tmdbPNG := "images/" + strings.Repeat("[0-9a-f]", 24) + ".png"
			_, err = tx.ExecContext(ctx, `
UPDATE items SET backdrop_path = ?
 WHERE ((type = ? AND parent_id = ?) OR (type = ? AND series_id = ?))
   AND backdrop_locked = 0
   AND (backdrop_path = ?
        OR backdrop_path GLOB ?
        OR backdrop_path GLOB ?)`,
				newRel, TypeSeason, id, TypeEpisode, id, old, tmdbJPG, tmdbPNG)
		}
		if err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return old, nil
}

// CustomArtworkItem 是已自定义封面/背景图的电影或剧集（面板「封面管理」列表用）。
type CustomArtworkItem struct {
	ID             string
	Type           string
	Name           string
	ProductionYear int
	ImagePath      string
	BackdropPath   string
	PosterLocked   bool
	BackdropLocked bool
}

// CustomArtworkItems 返回手工上传过封面或背景图的电影/剧集，最近更新的在前。
func (d *DB) CustomArtworkItems(ctx context.Context, limit int) ([]CustomArtworkItem, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := d.QueryContext(ctx, `
SELECT id, type, name, production_year, COALESCE(image_path, ''), COALESCE(backdrop_path, ''),
       poster_locked, backdrop_locked
  FROM items
 WHERE type IN (?, ?) AND (poster_locked = 1 OR backdrop_locked = 1)
 ORDER BY updated_at DESC, id LIMIT ?`, TypeMovie, TypeSeries, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CustomArtworkItem, 0, 32)
	for rows.Next() {
		var it CustomArtworkItem
		var pl, bl int
		if err := rows.Scan(&it.ID, &it.Type, &it.Name, &it.ProductionYear, &it.ImagePath, &it.BackdropPath, &pl, &bl); err != nil {
			return nil, err
		}
		it.PosterLocked = pl != 0
		it.BackdropLocked = bl != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

// MetadataUpdate 是刮削写回条目的字段。空值表示不覆盖已有内容。
type MetadataUpdate struct {
	Overview      string
	OriginalTitle string
	PremiereDate  string
	// ProductionYear 由 TMDB 首播/上映日期推出；0 表示不覆盖已有年份。
	ProductionYear  int
	CommunityRating float64
	RunTimeTicks    int64
	ImagePath       string
	BackdropPath    string
	LogoPath        string
	// LogoChecked 表示这次刮削已经尝试过 logo（含 TMDB 没有 logo 的情况）。
	LogoChecked bool
	// MetadataChecked 表示这次刮削已经尝试过类型/分级/时长，
	// 即使 TMDB 返回空值也算一次，避免补齐任务每天重复请求。
	MetadataChecked bool
	Genres          string
	People          string
	OfficialRating  string
	// SeriesStatus 是 TMDB 的剧集状态原文，只对 Series 有意义。
	SeriesStatus string
	// Incomplete 表示 TMDB 详情本身还没补全（资料为空，或新片缺少背景图/类型/
	// 评分/演职员）：本次把 scraped_at 归零，留给次日每日刮削自动重试；
	// 超过 MetadataIncompleteWindow 宽限期仍未补全才按现状收下。
	Incomplete bool
}

// MetadataIncompleteWindow 是资料不全条目暂缓盖章 scraped_at 的宽限期。
// 新剧资料一般几天内会补全；TMDB 本身永远空白的条目最多多试这些天，
// 不会无限期每天重刮。
const MetadataIncompleteWindow = 14 * 24 * time.Hour

// UpdateItemMetadata 写回电影/剧集/季的刮削结果，并打上 scraped_at。
// 注意不要动 updated_at：扫描器靠它判断条目是否还存在。
func (d *DB) UpdateItemMetadata(ctx context.Context, id string, m MetadataUpdate) error {
	score := RatingScore(m.OfficialRating)
	now := time.Now().Unix()
	// 资料不全时连 genres/rating/runtime 的检查时间也不推进，
	// 等真正补全后按完整结果记一轮。
	checked := m.MetadataChecked && !m.Incomplete
	incomplete := 0
	if m.Incomplete {
		incomplete = 1
	}
	windowStart := now - int64(MetadataIncompleteWindow/time.Second)
	_, err := d.ExecContext(ctx, `
UPDATE items SET
  overview         = CASE WHEN ? <> '' THEN ? ELSE overview END,
  original_title   = CASE WHEN ? <> '' THEN ? ELSE original_title END,
  premiere_date    = CASE WHEN ? <> '' THEN ? ELSE premiere_date END,
  production_year  = CASE WHEN ? > 0 THEN ? ELSE production_year END,
  community_rating = CASE WHEN ? > 0 THEN ? ELSE community_rating END,
  run_time_ticks   = CASE WHEN ? > 0 THEN ? ELSE run_time_ticks END,
  image_path       = CASE WHEN poster_locked = 1 THEN image_path WHEN ? <> '' THEN ? ELSE image_path END,
  backdrop_path    = CASE WHEN backdrop_locked = 1 THEN backdrop_path WHEN ? <> '' THEN ? ELSE backdrop_path END,
  logo_path        = CASE WHEN ? <> '' THEN ? ELSE logo_path END,
  logo_checked     = CASE WHEN ? THEN 1 ELSE logo_checked END,
  genres_checked_at  = CASE WHEN ? THEN ? ELSE genres_checked_at END,
  rating_checked_at  = CASE WHEN ? THEN ? ELSE rating_checked_at END,
  runtime_checked_at = CASE WHEN ? THEN ? ELSE runtime_checked_at END,
  genres           = CASE WHEN ? <> '' THEN ? ELSE genres END,
  people           = CASE WHEN ? <> '' THEN ? ELSE people END,
  official_rating  = CASE WHEN ? <> '' THEN ? ELSE official_rating END,
  series_status    = CASE WHEN ? <> '' THEN ? ELSE series_status END,
  rating_score     = CASE WHEN ? > 0 THEN ? ELSE rating_score END,
  metadata_pending_since = CASE
    WHEN ? = 1 THEN CASE WHEN metadata_pending_since = 0 THEN ? ELSE metadata_pending_since END
    ELSE 0 END,
  scraped_at       = CASE
    WHEN ? = 0 THEN ?
    WHEN metadata_pending_since > 0 AND metadata_pending_since <= ? THEN ?
    ELSE 0 END
WHERE id = ?`,
		m.Overview, m.Overview,
		m.OriginalTitle, m.OriginalTitle,
		m.PremiereDate, m.PremiereDate,
		m.ProductionYear, m.ProductionYear,
		m.CommunityRating, m.CommunityRating,
		m.RunTimeTicks, m.RunTimeTicks,
		m.ImagePath, m.ImagePath,
		m.BackdropPath, m.BackdropPath,
		m.LogoPath, m.LogoPath,
		m.LogoChecked,
		checked, now,
		checked, now,
		checked, now,
		m.Genres, m.Genres,
		m.People, m.People,
		m.OfficialRating, m.OfficialRating,
		m.SeriesStatus, m.SeriesStatus,
		score, score,
		incomplete, now,
		incomplete, now, windowStart, now,
		id,
	)
	return err
}

// EpisodeMetadataUpdate 是单集刮削结果的一条写入。
type EpisodeMetadataUpdate struct {
	ID             string
	Name           string
	Overview       string
	PremiereDate   string
	RunTimeTicks   int64
	ImagePath      string
	BackdropPath   string
	OfficialRating string
}

// UpdateEpisodeMetadata 写回单集的标题/简介/首播日期，并继承所属剧集的海报和分级。
func (d *DB) UpdateEpisodeMetadata(ctx context.Context, id, name, overview, premiereDate string, runTimeTicks int64, imagePath, backdropPath, officialRating string) error {
	return d.UpdateEpisodeMetadataMany(ctx, []EpisodeMetadataUpdate{{
		ID: id, Name: name, Overview: overview, PremiereDate: premiereDate,
		RunTimeTicks: runTimeTicks, ImagePath: imagePath, BackdropPath: backdropPath,
		OfficialRating: officialRating,
	}})
}

// UpdateEpisodeMetadataMany 在一个事务里写入一批单集元数据。
// 整季刮削原来每集单独提交：几十集会产生几十次写锁竞争，和播放进度写入
// 抢锁；合并成一个事务后只拿一次写锁，也减少 FTS 触发器的重复提交开销。
func (d *DB) UpdateEpisodeMetadataMany(ctx context.Context, updates []EpisodeMetadataUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `
UPDATE items SET
  name            = CASE WHEN ? <> '' THEN ? ELSE name END,
  overview        = CASE WHEN ? <> '' THEN ? ELSE overview END,
  premiere_date   = CASE WHEN ? <> '' THEN ? ELSE premiere_date END,
  run_time_ticks  = CASE WHEN ? > 0 THEN ? ELSE run_time_ticks END,
  image_path      = CASE WHEN poster_locked = 1 THEN image_path WHEN ? <> '' THEN ? ELSE image_path END,
  backdrop_path   = CASE WHEN backdrop_locked = 1 THEN backdrop_path WHEN ? <> '' THEN ? ELSE backdrop_path END,
  official_rating = CASE WHEN ? <> '' THEN ? ELSE official_rating END,
  rating_score    = CASE WHEN ? > 0 THEN ? ELSE rating_score END,
  scraped_at      = ?,
  episode_checked_at = 0
WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, u := range updates {
		score := RatingScore(u.OfficialRating)
		if _, err := stmt.ExecContext(ctx,
			u.Name, u.Name,
			u.Overview, u.Overview,
			u.PremiereDate, u.PremiereDate,
			u.RunTimeTicks, u.RunTimeTicks,
			u.ImagePath, u.ImagePath,
			u.BackdropPath, u.BackdropPath,
			u.OfficialRating, u.OfficialRating,
			score, score,
			now, u.ID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateItemRating 只补分级，不动其他元数据。
// 即使 rating 为空也记一次尝试时间：TMDB 没分级的条目不用每天重试。
func (d *DB) UpdateItemRating(ctx context.Context, id, rating string) error {
	now := time.Now().Unix()
	if rating == "" {
		_, err := d.ExecContext(ctx, `UPDATE items SET rating_checked_at = ? WHERE id = ?`, now, id)
		return err
	}
	_, err := d.ExecContext(ctx, `UPDATE items SET official_rating = ?, rating_score = ?, rating_checked_at = ? WHERE id = ?`,
		rating, RatingScore(rating), now, id)
	return err
}

// StampItemRatingCheck 记录「查过分级但 TMDB 没有」的检查时间。
// 调用方传入错峰后的时间戳（向前抖动），让大批缺分级条目在之后一段时间内
// 分散复查，而不是同一天集中重查。不修改 official_rating。
func (d *DB) StampItemRatingCheck(ctx context.Context, id string, checkedAt int64) error {
	if checkedAt <= 0 {
		checkedAt = time.Now().Unix()
	}
	_, err := d.ExecContext(ctx, `UPDATE items SET rating_checked_at = ? WHERE id = ?`, checkedAt, id)
	return err
}

// MarkEpisodesChecked 记录一批单集「已尝试从季详情补全、但 TMDB 没有对应集」。
// checkedAt 是下次允许复查的基准时间（调用方会按冷却期与抖动算好），
// 不修改 scraped_at，这些单集仍是未刮削状态，冷却到期后会重新进入候选。
func (d *DB) MarkEpisodesChecked(ctx context.Context, ids []string, checkedAt int64) error {
	if len(ids) == 0 {
		return nil
	}
	if checkedAt <= 0 {
		checkedAt = time.Now().Unix()
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE items SET episode_checked_at = ? WHERE id = ? AND scraped_at = 0`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, checkedAt, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EpisodeIDsBySeason 返回某一季下所有单集 ID（用于刮削后给未匹配的单集盖章）。
func (d *DB) EpisodeIDsBySeason(ctx context.Context, seasonID string) ([]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT id FROM items WHERE type = 'Episode' AND season_id = ? ORDER BY parent_index_number, index_number`, seasonID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ItemsMissingPeopleAvatars 返回已刮过、但演员数据还是旧格式（没有头像标记）的条目。
func (d *DB) ItemsMissingPeopleAvatars(ctx context.Context, typ string) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = ? AND tmdb_id <> '' AND scraped_at > 0 AND people <> ''
  AND people NOT LIKE '%"ImageTag"%'
ORDER BY sort_name`, typ)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, maxBackfillBatch)
}

// UpdateItemPeople 只更新演员 JSON。
func (d *DB) UpdateItemPeople(ctx context.Context, id, people string) error {
	if people == "" {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE items SET people = ? WHERE id = ?`, people, id)
	return err
}

// ItemsMissingLogo 返回已刮过、但还没尝试过 logo 的电影/剧集。
// 老库升级后靠它一次性补 ClearLogo；TMDB 没有 logo 的条目也会置 logo_checked，
// 不会每天重复请求。
func (d *DB) ItemsMissingLogo(ctx context.Context, typ string) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = ? AND tmdb_id <> '' AND scraped_at > 0 AND logo_checked = 0
ORDER BY sort_name`, typ)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, maxBackfillBatch)
}

// UpdateItemLogo 写回 logo 路径并标记已尝试；logoPath 为空表示 TMDB 没有 logo。
func (d *DB) UpdateItemLogo(ctx context.Context, id, logoPath string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET logo_path = ?, logo_checked = 1 WHERE id = ?`, logoPath, id)
	return err
}

// ItemsMissingOfficialRating 返回已刮过但分级仍为空、且距上次尝试已超过
// checkedBefore 的条目，用于老库补全。
func (d *DB) ItemsMissingOfficialRating(ctx context.Context, typ string, checkedBefore int64) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = ? AND tmdb_id <> '' AND scraped_at > 0 AND official_rating = ''
  AND rating_checked_at < ?
ORDER BY sort_name`, typ, checkedBefore)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, maxBackfillBatch)
}

// PropagateSeriesRatings 把剧集分级继承给还没分级的季和单集。
func (d *DB) PropagateSeriesRatings(ctx context.Context) (int64, error) {
	res, err := d.ExecContext(ctx, `
UPDATE items SET
  official_rating = COALESCE((
    SELECT s.official_rating FROM items s
    WHERE s.id = items.series_id AND s.official_rating <> ''
  ), official_rating),
  rating_score = COALESCE((
    SELECT s.rating_score FROM items s
    WHERE s.id = items.series_id AND s.rating_score > 0
  ), rating_score)
WHERE type IN ('Season', 'Episode') AND official_rating = '' AND series_id <> ''`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BackfillRatingScores 给老库补齐 rating_score（迁移只加了列，没法在 SQL 里做映射）。
func (d *DB) BackfillRatingScores(ctx context.Context) error {
	// 显式指定部分索引 idx_items_rating_score_zero：ANALYZE 后优化器会误选
	// idx_items_rating_score(rating_score)，把 27 万条 rating_score=0 全扫一遍
	// （NAS 冷盘启动回填从 3ms 退化到 1m39s）。
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT official_rating FROM items INDEXED BY idx_items_rating_score_zero
 WHERE official_rating <> '' AND rating_score = 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ratings []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return err
		}
		ratings = append(ratings, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range ratings {
		score := RatingScore(r)
		if score == 0 {
			continue
		}
		if _, err := d.ExecContext(ctx, `UPDATE items SET rating_score = ? WHERE official_rating = ? AND rating_score = 0`, score, r); err != nil {
			return err
		}
	}
	return nil
}

// UpdateItemRuntime 只补时长，不动其他元数据。
// 即使 ticks 为 0 也记一次尝试时间，避免 TMDB 无时长时每天重试。
func (d *DB) UpdateItemRuntime(ctx context.Context, id string, ticks int64) error {
	now := time.Now().Unix()
	if ticks <= 0 {
		_, err := d.ExecContext(ctx, `UPDATE items SET runtime_checked_at = ? WHERE id = ?`, now, id)
		return err
	}
	_, err := d.ExecContext(ctx, `UPDATE items SET run_time_ticks = ?, runtime_checked_at = ? WHERE id = ?`,
		ticks, now, id)
	return err
}

// MarkSeasonStillsChecked 记录某一季的单集剧照已经补过一轮。
func (d *DB) MarkSeasonStillsChecked(ctx context.Context, seasonID string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET episode_stills_checked_at = ? WHERE id = ?`,
		time.Now().Unix(), seasonID)
	return err
}

// MarkSeasonRuntimeChecked 记录某一季的单集时长已经补过一轮。
func (d *DB) MarkSeasonRuntimeChecked(ctx context.Context, seasonID string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET episode_runtime_checked_at = ? WHERE id = ?`,
		time.Now().Unix(), seasonID)
	return err
}

// ItemsForScrape 返回还没刮削过、且带 TMDB ID 的条目。
// ScrapeItemsInLibrary 返回指定媒体库里带 TMDB ID 的电影、剧集和季，
// 用于「重新刮削本库」。不按 scraped_at 过滤：已刮过的条目也会重新取一次元数据。
// 用 id 游标分页由调用方循环取，避免一次读太多。
func (d *DB) ScrapeItemsInLibrary(ctx context.Context, libraryID, afterID string, limit int) ([]*Item, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE library_id = ? AND type IN ('Movie', 'Series', 'Season')
  AND tmdb_id <> '' AND tmdb_id IS NOT NULL AND id > ?
ORDER BY id LIMIT ?`, libraryID, afterID, limit)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, limit)
}

// ScrapeItemsWithGapsInLibrary 返回指定媒体库里元数据或图片有缺口的电影、剧集和季，
// 用于「补全本库缺失信息」：只处理缺简介/海报/背景图/类型/评分的条目，不动完整条目。
func (d *DB) ScrapeItemsWithGapsInLibrary(ctx context.Context, libraryID, afterID string, limit int) ([]*Item, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE library_id = ? AND type IN ('Movie', 'Series', 'Season')
  AND tmdb_id <> '' AND tmdb_id IS NOT NULL AND id > ?
  AND (
    (type = 'Season' AND (overview = '' OR image_path = ''))
    OR (type <> 'Season' AND (
      overview = '' OR image_path = '' OR backdrop_path = ''
      OR genres IN ('', '[]') OR community_rating <= 0 OR production_year = 0))
  )
ORDER BY id LIMIT ?`, libraryID, afterID, limit)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, limit)
}

func (d *DB) ItemsForScrape(ctx context.Context, typ string) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = ? AND tmdb_id <> '' AND scraped_at = 0
ORDER BY sort_name`, typ)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, maxBackfillBatch)
}

// ItemsMissingRuntime 返回已刮过但时长仍为空、且距上次尝试已超过
// checkedBefore 的条目（电影用）。
func (d *DB) ItemsMissingRuntime(ctx context.Context, typ string, checkedBefore int64) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = ? AND tmdb_id <> '' AND scraped_at > 0 AND run_time_ticks = 0
  AND runtime_checked_at < ?
ORDER BY sort_name`, typ, checkedBefore)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, maxBackfillBatch)
}

// LibraryPosterCandidates 返回库内最近的有海报条目，供自动生成库封面。
func (d *DB) LibraryPosterCandidates(ctx context.Context, libraryID string, limit int) ([]*Item, error) {
	if limit <= 0 {
		limit = 5
	}
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE library_id = ? AND image_path <> '' AND type IN ('Movie', 'Series')
ORDER BY created_at DESC LIMIT ?`, libraryID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*Item, 0, limit)
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ItemsMissingGenres 返回已刮削、但还没有类型/演员、且距上次尝试已超过
// checkedBefore 的条目。
func (d *DB) ItemsMissingGenres(ctx context.Context, typ string, checkedBefore int64) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = ? AND tmdb_id <> '' AND scraped_at > 0 AND genres = ''
  AND genres_checked_at < ?
ORDER BY sort_name`, typ, checkedBefore)
	if err != nil {
		return nil, err
	}
	return scanItemsLimited(rows, maxBackfillBatch)
}

// GenreNames 聚合全部库的类型名。
func (d *DB) GenreNames(ctx context.Context) ([]string, error) { return d.GenreNamesIn(ctx, nil) }

// GenreNamesIn 只聚合指定库的类型名；libraryIDs 为空表示全部。
func (d *DB) GenreNamesIn(ctx context.Context, libraryIDs []string) ([]string, error) {
	q := `SELECT DISTINCT ig.genre FROM item_genres ig`
	args := make([]any, 0, len(libraryIDs))
	if len(libraryIDs) > 0 {
		q += ` JOIN items i ON i.id = ig.item_id WHERE i.library_id IN (` + placeholders(len(libraryIDs)) + `)`
		for _, id := range libraryIDs {
			args = append(args, id)
		}
	}
	q += ` ORDER BY 1`

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, 32)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}

// OfficialRatingsIn 返回库内实际存在的分级，供客户端筛选面板使用。
func (d *DB) OfficialRatingsIn(ctx context.Context, libraryIDs []string) ([]string, error) {
	q := `SELECT DISTINCT official_rating FROM items WHERE official_rating <> ''`
	args := make([]any, 0, len(libraryIDs))
	if len(libraryIDs) > 0 {
		q += ` AND library_id IN (` + placeholders(len(libraryIDs)) + `)`
		for _, id := range libraryIDs {
			args = append(args, id)
		}
	}
	q += ` ORDER BY official_rating`

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, 8)
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SeriesSeason 标记某一季里还有单集缺时长。
type SeriesSeason struct {
	SeasonID  string
	SeriesID  string
	TmdbID    string
	Season    int
	LibraryID string // 所属媒体库，按库覆盖单集封面策略用
}

// SeriesSeasonsMissingEpisodeStill 找出封面仍是剧集海报的单集，
// 按季聚合后统一去 TMDB 拉剧照。只在「单集封面=剧照」模式下使用。
func (d *DB) SeriesSeasonsMissingEpisodeStill(ctx context.Context, checkedBefore int64) ([]SeriesSeason, error) {
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT se.id, e.series_id, s.tmdb_id, e.parent_index_number, s.library_id
FROM items e
JOIN items s ON s.id = e.series_id
JOIN items se ON se.id = e.season_id
WHERE e.type = 'Episode' AND e.scraped_at > 0 AND s.tmdb_id <> ''
  AND e.parent_index_number > 0
  AND (e.image_path = '' OR e.image_path = s.image_path)
  AND se.episode_stills_checked_at < ?
ORDER BY s.tmdb_id, e.parent_index_number
LIMIT ?`, checkedBefore, maxBackfillBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SeriesSeason, 0, 16)
	for rows.Next() {
		var ss SeriesSeason
		if err := rows.Scan(&ss.SeasonID, &ss.SeriesID, &ss.TmdbID, &ss.Season, &ss.LibraryID); err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// SeriesSeasonsForStills 返回所有已刮削、带 TMDB ID 的季，
// 用于按当前尺寸重新下载单集剧照。
func (d *DB) SeriesSeasonsForStills(ctx context.Context) ([]SeriesSeason, error) {
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT se.id, e.series_id, s.tmdb_id, e.parent_index_number, s.library_id
FROM items e
JOIN items s ON s.id = e.series_id
JOIN items se ON se.id = e.season_id
WHERE e.type = 'Episode' AND e.scraped_at > 0 AND s.tmdb_id <> ''
ORDER BY s.tmdb_id, e.parent_index_number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SeriesSeason, 0, 16)
	for rows.Next() {
		var ss SeriesSeason
		if err := rows.Scan(&ss.SeasonID, &ss.SeriesID, &ss.TmdbID, &ss.Season, &ss.LibraryID); err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// EpisodeStillPaths 返回单集当前引用的、不是剧集海报的刮削图片。
// 清理时先取这份清单，再把封面改回剧集海报，最后删掉没人再引用的文件。
func (d *DB) EpisodeStillPaths(ctx context.Context) ([]string, error) {
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT e.image_path
FROM items e
JOIN items s ON s.id = e.series_id
WHERE e.type = 'Episode'
  AND e.image_path LIKE 'images/%'
  AND e.image_path NOT LIKE '%' || e.id || '-primary-%'
  AND e.image_path <> s.image_path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, 16)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetItemTmdbID 修改条目的 TMDB ID，用于面板手动识别。
// 同时置 tmdb_locked，重扫时目录名里的旧 ID 不会再覆盖它。
func (d *DB) SetItemTmdbID(ctx context.Context, id, tmdbID string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET tmdb_id = ?, tmdb_locked = 1 WHERE id = ?`, tmdbID, id)
	if err == nil {
		// 换了 TMDB ID，旧的合集归属作废，让下一次合集回填重查。
		_ = d.ClearItemCollectionCheck(ctx, id)
	}
	return err
}

// SetSeriesTmdbID 修改剧集及其所有季、单集的 TMDB ID。
// 季/单集在扫描时各自存了一份剧集 ID，只改剧集本身会导致
// scrapeSeason 继续拿旧 ID 查季，手动识别看起来“只成功了一半”。
func (d *DB) SetSeriesTmdbID(ctx context.Context, seriesID, tmdbID string) error {
	_, err := d.ExecContext(ctx, `
UPDATE items SET tmdb_id = ?, tmdb_locked = 1
WHERE id = ?
   OR series_id = ?
   OR (type = 'Season' AND parent_id = ?)`,
		tmdbID, seriesID, seriesID, seriesID)
	return err
}

// ResetItemScrape 把单个条目标记为未刮削，让下一次刮削重新拉元数据。
func (d *DB) ResetItemScrape(ctx context.Context, id string) error {
	_, err := d.ExecContext(ctx, `UPDATE items SET scraped_at = 0, metadata_pending_since = 0 WHERE id = ?`, id)
	if err == nil {
		_ = d.ClearItemCollectionCheck(ctx, id)
	}
	return err
}

// ResetSeriesScrape 把剧集及其所有季、单集标记为未刮削。
func (d *DB) ResetSeriesScrape(ctx context.Context, seriesID string) error {
	_, err := d.ExecContext(ctx, `
UPDATE items SET scraped_at = 0, metadata_pending_since = 0
WHERE id = ? OR (type = 'Season' AND parent_id = ?) OR (type = 'Episode' AND series_id = ?)`,
		seriesID, seriesID, seriesID)
	return err
}

// SeasonIDsForSeries 返回一部剧下所有季的 ID。
func (d *DB) SeasonIDsForSeries(ctx context.Context, seriesID string) ([]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT id FROM items WHERE type = 'Season' AND parent_id = ? ORDER BY index_number`, seriesID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0, 8)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UpdateItemImage 只更新图片，不动其他元数据。
func (d *DB) UpdateItemImage(ctx context.Context, id, imagePath string) error {
	if imagePath == "" {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE items SET image_path = ? WHERE id = ? AND poster_locked = 0`, imagePath, id)
	return err
}

// RepointEpisodeImagesToSeriesPoster 把单集封面统一改成剧集海报。
// 只动刮削下载的图（images/ 下的 <hash>.jpg），面板上传的封面和
// local: 本地海报保持不变；剧集还没有海报的条目先跳过，等刮削补上。
func (d *DB) RepointEpisodeImagesToSeriesPoster(ctx context.Context) (int64, error) {
	res, err := d.ExecContext(ctx, `
UPDATE items
   SET image_path = (SELECT s.image_path FROM items s WHERE s.id = items.series_id)
 WHERE type = 'Episode'
   AND series_id <> ''
   AND poster_locked = 0
   AND image_path LIKE 'images/%'
   AND image_path NOT LIKE '%' || id || '-primary-%'
   AND EXISTS (
     SELECT 1 FROM items s
      WHERE s.id = items.series_id
        AND s.image_path <> ''
   )
   AND image_path <> (SELECT s.image_path FROM items s WHERE s.id = items.series_id)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SeriesSeasonsMissingEpisodeRuntime 按季聚合缺时长的单集，避免逐集请求 TMDB。
func (d *DB) SeriesSeasonsMissingEpisodeRuntime(ctx context.Context, checkedBefore int64) ([]SeriesSeason, error) {
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT COALESCE(se.id, ''), e.series_id, s.tmdb_id, e.parent_index_number, s.library_id
FROM items e
JOIN items s ON s.id = e.series_id
LEFT JOIN items se ON se.id = e.season_id
WHERE e.type = 'Episode' AND e.run_time_ticks = 0 AND e.scraped_at > 0
  AND s.tmdb_id <> '' AND e.parent_index_number > 0
  AND COALESCE(se.episode_runtime_checked_at, 0) < ?
ORDER BY s.tmdb_id, e.parent_index_number
LIMIT ?`, checkedBefore, maxBackfillBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SeriesSeason, 0, 16)
	for rows.Next() {
		var ss SeriesSeason
		if err := rows.Scan(&ss.SeasonID, &ss.SeriesID, &ss.TmdbID, &ss.Season, &ss.LibraryID); err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// EpisodeByNumber 按剧集 + 季 + 集号找单集。
func (d *DB) EpisodeByNumber(ctx context.Context, seriesID string, season, episode int) (*Item, error) {
	row := d.QueryRowContext(ctx, `
SELECT `+itemColumns+` FROM items
WHERE type = 'Episode' AND series_id = ? AND parent_index_number = ? AND index_number = ?
LIMIT 1`, seriesID, season, episode)
	it, err := scanItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return it, err
}

const itemColumns = `id, library_id, parent_id, type, name, original_title, sort_name,
  sort_key, pinyin, pinyin_abbr, overview,
  production_year, index_number, parent_index_number, COALESCE(series_id,''), COALESCE(season_id,''),
  COALESCE(tmdb_id,''), COALESCE(series_status,''), run_time_ticks, official_rating, rating_score, community_rating, premiere_date, image_path,
  backdrop_path, logo_path, genres, people, scraped_at, created_at, updated_at,
  poster_locked, backdrop_locked, probed_at`

// LatestSeries 返回某库中「最近有新单集」的剧集，按最新单集添加时间倒序。
// 首页「最新」横排要的是剧集卡片，而不是同一部剧的每一集。
//
// 走 (library_id, type, created_at DESC, series_id) 覆盖索引按入库时间
// 倒序扫描，同一部剧只取第一次出现，凑够 limit 就停；以前 GROUP BY 扫
// 整库单集，大库首页「加载更多」要几百毫秒。
func (d *DB) LatestSeries(ctx context.Context, libraryID string, limit int) ([]*Item, error) {
	if limit <= 0 {
		limit = 20
	}

	rows, err := d.QueryContext(ctx, `
SELECT series_id
FROM items INDEXED BY idx_items_lib_type_created
WHERE library_id = ? AND type = ? AND series_id <> ''
ORDER BY created_at DESC`, libraryID, TypeEpisode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
		if len(ids) >= limit {
			break
		}
	}
	err = rows.Err()
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []*Item{}, nil
	}

	// SQLite 单连接：必须先关掉 rows 再发下一条查询。
	byID, err := d.ItemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*Item, 0, len(ids))
	for _, id := range ids {
		if it, ok := byID[id]; ok {
			out = append(out, it)
		}
	}
	return out, nil
}

// GetItem 按 id 取条目，查询随 ctx 取消。
func (d *DB) GetItem(ctx context.Context, id string) (*Item, error) {
	return d.getItem(ctx, id)
}

func (d *DB) getItem(ctx context.Context, id string) (*Item, error) {
	row := d.QueryRowContext(ctx, `SELECT `+itemColumns+` FROM items WHERE id = ?`, id)
	it, err := scanItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return it, err
}

// ItemsByIDs 批量取条目，返回 id → Item 的映射，调用方按自己的顺序排列。
// GetItemImageInfo 只读图片接口需要的字段，避免每个海报/背景图请求都读取
// 整条条目（Overview/People 等大字段）。
func (d *DB) GetItemImageInfo(ctx context.Context, id string) (*Item, error) {
	var it Item
	err := d.QueryRowContext(ctx, `
SELECT id, library_id, COALESCE(image_path, ''), COALESCE(backdrop_path, ''),
       COALESCE(logo_path, ''), COALESCE(rating_score, 0),
       type, COALESCE(series_id, ''), COALESCE(parent_id, '')
FROM items WHERE id = ?`, id).
		Scan(&it.ID, &it.LibraryID, &it.ImagePath, &it.BackdropPath, &it.LogoPath, &it.RatingScore,
			&it.Type, &it.SeriesID, &it.ParentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (d *DB) ItemsByIDs(ctx context.Context, ids []string) (map[string]*Item, error) {
	return d.itemsByIDs(context.Background(), ids)
}

func (d *DB) itemsByIDs(ctx context.Context, ids []string) (map[string]*Item, error) {
	out := make(map[string]*Item, len(ids))
	if len(ids) == 0 {
		return out, nil
	}

	const chunk = 400
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]

		q := `SELECT ` + itemColumns + ` FROM items WHERE id IN (` + placeholders(len(part)) + `)`
		args := make([]any, 0, len(part))
		for _, id := range part {
			args = append(args, id)
		}

		rows, err := d.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			it, err := scanItem(rows)
			if err != nil {
				return nil, err
			}
			out[it.ID] = it
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

type ItemQuery struct {
	LibraryID  string
	LibraryIDs []string
	// IDs 对应客户端的 ?Ids=a,b,c，按 ID 批取时不能退化成整库。
	IDs            []string
	NameStartsWith string
	ParentID       string
	Recursive      bool
	Types          []string
	ExcludeTypes   []string
	Genres         []string
	// GenreIDs 是客户端 GenreIds 解析后的类型名。和 Genres 分开保存，
	// 两个参数同时出现时按 AND 处理，与 Jellyfin 的两组条件一致。
	GenreIDs []string
	// NoResults 用于客户端传了无法解析的筛选 ID：返回空，不能退化成整库。
	NoResults       bool
	Years           []int
	OfficialRatings []string
	MaxRating       int // >0 时只返回 rating_score 0（未分级）或不高于该值的条目
	SeasonID        string
	// SeriesID 对应 Emby 的 ?SeriesId=：返回该剧所有集，不要求 ParentId。
	SeriesID string
	// AnyProviderIDs 对应 Emby 的 ?AnyProviderIdEquals=tmdb.310818。
	// LiMe 只存 TMDB，其他 provider（imdb/tvdb）无法匹配。
	AnyProviderIDs []string
	ScrapeState    string   // none / unscraped / missing_poster / missing_backdrop
	Persons        []string // 演员名，多个之间 OR
	// ActorNames 用于搜索兜底：搜索词之外再按这些演员名匹配作品（OR）。
	// 与 Persons 分开，只有 Persons 是客户端显式筛选，ActorNames 是服务端补的。
	ActorNames []string
	// ActorOnly 为 true 时兜底只认演员署名，不把导演/编剧的作品带出来。
	ActorOnly bool
	// MatchOrder 决定搜索结果的先后：title（默认，片名优先）或 person（演员优先）。
	MatchOrder    string
	UserID        string
	FavoriteOnly  bool
	PlayedOnly    bool // 只看已看完
	UnplayedOnly  bool // 只看未看完（含看到一半）
	ResumableOnly bool // 只看有进度且没看完
	SearchTerm    string
	SortBy        []string
	Descending    bool
	StartIndex    int
	Limit         int
	// SkipTotal 对应客户端的 EnableTotalRecordCount=false，跳过 COUNT(*)。
	SkipTotal bool
}

// QueryItems 查询列表；SQL 全部带 ctx，客户端断开或请求超时时
// SQLite 查询被中断，不再继续占用读连接。
func (d *DB) QueryItems(ctx context.Context, q ItemQuery) ([]*Item, int, error) {
	where, args, rank := d.buildItemWhere(ctx, q)

	order, orderArgs := buildOrderBy(q)
	// 搜索先按命中来源排：片名完全相等 > 开头匹配 > 片名其他命中 >
	// 演员作品（默认）> 类型名。演员和片名的先后由 q.MatchOrder 控制。
	// 以前演员命中没有独立权重，会和片名包含挤在同一档，再被 DateCreated
	// 排到前面；2～3 字的演员名尤其明显。
	if rank != nil {
		order = rank.expr + ", " + order
		orderArgs = append(append([]any{}, rank.args...), orderArgs...)
	}

	// 随机排序要先知道总数才能算出随机窗口，必须提前 COUNT。
	// 普通分页的 COUNT 延后到取完本页：第一页不满时总数就是本页条数，
	// 省掉一次和查询条件完全相同的全表扫描（单字搜索时这一下最贵）。
	randomOrder := strings.Contains(order, "RANDOM()")
	countSQL := `SELECT COUNT(*) FROM items`
	if len(where) > 0 {
		countSQL += " WHERE " + strings.Join(where, " AND ")
	}
	counted := 0
	earlyCount := randomOrder && q.Limit > 0
	if earlyCount {
		if err := d.QueryRowContext(ctx, countSQL, args...).Scan(&counted); err != nil {
			return nil, 0, err
		}
	}

	from := "items"
	epOrderCover := false
	if useCreatedTypeIndex(q, rank) {
		from = "items INDEXED BY idx_items_created_type"
	} else if useLibrarySortCover(q, rank) {
		libID := q.LibraryID
		if libID == "" && q.ParentID != "" {
			if _, err := d.getLibrary(ctx, q.ParentID); err == nil {
				libID = q.ParentID
			}
		}
		if libID != "" {
			// 大库上优化器仍会误选 idx_items_library_type_year_premiere，
			// 每行回表读大字段；强制用覆盖两个排序键的索引，配合下面的
			// 先取 id 再回表，冷缓存不再扫全库大字段。
			// 排序键与部分表达式索引完全一致时优先用它，连整库扫描都省掉。
			if useLastContentCover(q, rank) {
				from = "items INDEXED BY idx_items_lib_last_content_sort"
			} else {
				from = "items INDEXED BY idx_items_lib_type_sort_cover"
			}
		}
	} else if d.useEpisodeOrderCover(ctx, q, rank) {
		// 默认单集排序同样按索引顺序先取一页 id，避免整行回表排序。
		from = "items INDEXED BY idx_items_lib_type_ep_order"
		epOrderCover = true
	}
	baseSQL := `SELECT ` + itemColumns + ` FROM ` + from
	if len(where) > 0 {
		baseSQL += " WHERE " + strings.Join(where, " AND ")
	}
	randomWindow := q.Limit > 0 && strings.Contains(order, "RANDOM()")
	items := make([]*Item, 0, 32)
	handled := false
	if page, ok, err := d.movieSeriesSortPage(ctx, q, rank); err != nil {
		return nil, 0, err
	} else if ok {
		items = page
		handled = true
	}
	if !handled && rank == nil && q.UserID != "" && q.Limit > 0 && q.Descending &&
		len(q.SortBy) == 1 && q.SortBy[0] == "DatePlayed" &&
		(q.LibraryID != "" || q.ParentID != "") {
		// DatePlayed 的默认相关子查询会对库内所有候选逐行查 playstates 再临时排序
		// （9.5 万集的国产剧要整库扫一遍）。有播放记录的条目只来自当前用户
		// 自己的 playstates（几千条），先取它们按时间倒序，再用未播放条目补齐。
		if len(q.Types) == 1 && simpleListFiltersEmpty(q) {
			if libID, scoped, ok := d.listScope(ctx, q); ok && scoped {
				page, err := d.queryItemsDatePlayedSimple(ctx, q, libID, q.Types[0])
				if err != nil {
					return nil, 0, err
				}
				items = page
				handled = true
			}
		}
		if !handled {
			page, err := d.queryItemsDatePlayedDesc(ctx, q, where, args)
			if err != nil {
				return nil, 0, err
			}
			items = page
			handled = true
		}
	}
	if handled {
		// 已由覆盖索引/日期快路径取到本页
	} else if randomWindow {
		// 大库上 ORDER BY RANDOM() 会全表排序。库级单类型随机排序改为从
		// 覆盖索引里取随机窗口的 id（只读索引，不读整行），再随机挑出
		// limit 条回表；结果仍是随机的，但不再扫几千行大字段。
		if page, ok, err := d.sampleLibraryRandom(ctx, q, rank, counted); err != nil {
			return nil, 0, err
		} else if ok {
			items = page
		} else {
			cand := q.Limit * 50
			if cand < 1000 {
				cand = 1000
			}
			if cand > 10000 {
				cand = 10000
			}
			offset := "0"
			if counted > cand {
				offset = fmt.Sprintf("(abs(random()) %% %d)", counted-cand)
			}
			inner := `SELECT ` + itemColumns + ` FROM items`
			if len(where) > 0 {
				inner += " WHERE " + strings.Join(where, " AND ")
			}
			inner += fmt.Sprintf(" ORDER BY rowid LIMIT %d OFFSET %s", cand, offset)
			sqlText := "SELECT * FROM (" + inner + ") ORDER BY RANDOM() LIMIT " + strconv.Itoa(q.Limit)
			rows, err := d.QueryContext(ctx, sqlText, args...)
			if err != nil {
				return nil, 0, err
			}
			defer rows.Close()
			for rows.Next() {
				it, err := scanItem(rows)
				if err != nil {
					return nil, 0, err
				}
				items = append(items, it)
			}
			err = rows.Err()
			if err != nil {
				return nil, 0, err
			}
		}
	} else if q.Limit > 0 && (deferOrderFetch(order) || epOrderCover) {
		// 排序键需要逐行计算 CASE/相关子查询时，SQLite 无法走索引顺序，
		// 会先把整库候选的完整 itemColumns（overview/people 等大字段）读进
		// 临时 B 树再排序。这里先只按排序表达式取一页 id，再按 id 回表取
		// 完整条目，冷缓存下避免成千上万次随机大字段读取。
		idFrom := from
		idOrder := order
		queryArgs := append([]any{}, args...)
		queryArgs = append(queryArgs, orderArgs...)
		idSQL := "SELECT id FROM " + idFrom
		if len(where) > 0 {
			idSQL += " WHERE " + strings.Join(where, " AND ")
		}
		idSQL += " ORDER BY " + idOrder + fmt.Sprintf(" LIMIT %d OFFSET %d", q.Limit, max0(q.StartIndex))
		idRows, err := d.QueryContext(ctx, idSQL, queryArgs...)
		if err != nil {
			return nil, 0, err
		}
		defer idRows.Close()
		ids := make([]string, 0, q.Limit)
		for idRows.Next() {
			var id string
			if err := idRows.Scan(&id); err != nil {
				return nil, 0, err
			}
			ids = append(ids, id)
		}
		if err := idRows.Err(); err != nil {
			return nil, 0, err
		}
		byID, err := d.itemsByIDs(ctx, ids)
		if err != nil {
			return nil, 0, err
		}
		for _, id := range ids {
			if it, ok := byID[id]; ok {
				items = append(items, it)
			}
		}
	} else {
		sqlText := baseSQL + " ORDER BY " + order
		if q.Limit > 0 {
			sqlText += fmt.Sprintf(" LIMIT %d OFFSET %d", q.Limit, max0(q.StartIndex))
		} else if q.StartIndex > 0 {
			sqlText += fmt.Sprintf(" LIMIT -1 OFFSET %d", q.StartIndex)
		}
		// ORDER BY 里可能带占位符（DatePlayed 的用户 ID），追加在 WHERE 参数之后。
		queryArgs := append([]any{}, args...)
		queryArgs = append(queryArgs, orderArgs...)
		rows, err := d.QueryContext(ctx, sqlText, queryArgs...)
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			it, err := scanItem(rows)
			if err != nil {
				return nil, 0, err
			}
			items = append(items, it)
		}
		err = rows.Err()
		if err != nil {
			return nil, 0, err
		}
	}

	total := counted
	if !q.SkipTotal {
		if !earlyCount {
			// 第一页没装满：总数就是本页条数，不用再扫一遍。
			if q.StartIndex <= 0 && q.Limit > 0 && len(items) < q.Limit {
				total = len(items)
			} else if err := d.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
				return nil, 0, err
			}
		}
	} else {
		// SkipTotal 的契约是「不返回总数」；随机窗口内部用的 COUNT 不暴露。
		total = 0
	}
	return items, total, nil
}

// simpleListFiltersEmpty 判断查询除库/类型范围外没有其它筛选条件。
// 这些条件会参与 where 拼接，快速路径只覆盖「整库或单库某类型」的简单列表。
func simpleListFiltersEmpty(q ItemQuery) bool {
	return !q.NoResults && len(q.IDs) == 0 && q.NameStartsWith == "" &&
		len(q.LibraryIDs) == 0 && len(q.ExcludeTypes) == 0 &&
		len(q.Genres) == 0 && len(q.GenreIDs) == 0 && len(q.Years) == 0 &&
		len(q.OfficialRatings) == 0 && q.MaxRating == 0 &&
		len(q.AnyProviderIDs) == 0 && q.ScrapeState == "" &&
		len(q.Persons) == 0 && len(q.ActorNames) == 0 && q.SearchTerm == "" &&
		!q.FavoriteOnly && !q.PlayedOnly && !q.UnplayedOnly && !q.ResumableOnly &&
		q.SeriesID == "" && q.SeasonID == ""
}

// listScope 解析简单列表查询的库范围：ParentId 只有指向媒体库且
// Recursive=true 时才等价于 library_id = ?；否则交给普通查询。
// 返回 ok=false 表示范围形状不受快速路径支持。
func (d *DB) listScope(ctx context.Context, q ItemQuery) (libID string, scoped bool, ok bool) {
	if q.LibraryID != "" {
		if q.ParentID != "" {
			return "", false, false
		}
		return q.LibraryID, true, true
	}
	if q.ParentID != "" {
		if !q.Recursive {
			return "", false, false
		}
		lib, err := d.getLibrary(ctx, q.ParentID)
		if err != nil {
			return "", false, false
		}
		return lib.ID, true, true
	}
	return "", false, true
}

// movieSeriesSortPage 处理全库范围（不带 ParentId/LibraryId）的 Movie/Series
// 按名称排序列表：原来要读 22k 条整行（含 overview/people 大字段）再临时排序，
// 并发时单条几十毫秒。这里只从排序覆盖索引取一页 id 再按 id 回表。
func (d *DB) movieSeriesSortPage(ctx context.Context, q ItemQuery, rank *searchRank) ([]*Item, bool, error) {
	if rank != nil || q.Limit <= 0 || !simpleListFiltersEmpty(q) {
		return nil, false, nil
	}
	if len(q.Types) == 0 || len(q.Types) > 2 {
		return nil, false, nil
	}
	hasMovie, hasSeries := false, false
	for _, t := range q.Types {
		switch t {
		case TypeMovie:
			hasMovie = true
		case TypeSeries:
			hasSeries = true
		default:
			return nil, false, nil
		}
	}
	if q.LibraryID != "" || q.ParentID != "" || len(q.LibraryIDs) > 0 {
		return nil, false, nil
	}
	dir := "ASC"
	if q.Descending {
		dir = "DESC"
	}
	order := sortKeyExpr + " " + dir
	withName := false
	switch {
	case len(q.SortBy) == 0:
		order += ", name " + dir
		withName = true
	case len(q.SortBy) == 1 && q.SortBy[0] == "SortName":
	default:
		return nil, false, nil
	}
	var ids []string
	var err error
	if hasMovie && hasSeries {
		// 两种类型混排时 SQLite 对 IN 无法利用单一有序范围：分别按索引顺序
		// 各取前 start+limit 条再在外层合并（只排序这一小批），避免把 22k
		// 条整行拉进临时 B 树。
		need := max0(q.StartIndex) + q.Limit
		orderOuter := "_sk " + dir
		if withName {
			orderOuter += ", _nm " + dir
		}
		arm := func(typ string) string {
			return `SELECT * FROM (SELECT id, ` + sortKeyExpr + ` AS _sk, name AS _nm FROM items INDEXED BY idx_items_movie_series_sort
WHERE type IN ('Movie', 'Series') AND type = '` + typ + `' ORDER BY ` + order + ` LIMIT ?)`
		}
		sqlText := `SELECT id FROM (` + arm(TypeMovie) + ` UNION ALL ` + arm(TypeSeries) +
			`) ORDER BY ` + orderOuter + ` LIMIT ? OFFSET ?`
		ids, err = d.queryItemIDs(ctx, sqlText, need, need, q.Limit, max0(q.StartIndex))
	} else {
		typ := TypeSeries
		if hasMovie {
			typ = TypeMovie
		}
		cond := "type IN ('Movie', 'Series') AND type = '" + typ + "'"
		sqlText := `SELECT id FROM items INDEXED BY idx_items_movie_series_sort WHERE ` + cond +
			` ORDER BY ` + order + fmt.Sprintf(" LIMIT %d OFFSET %d", q.Limit, max0(q.StartIndex))
		ids, err = d.queryItemIDs(ctx, sqlText)
	}
	if err != nil {
		return nil, false, err
	}
	items, err := d.itemsByIDsOrdered(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	return items, true, nil
}

// sampleLibraryRandom 是单库单类型随机排序的快速路径：从覆盖索引里读一段
// 随机窗口的 id（不读整行），再随机挑 limit 条回表。原实现按 rowid 扫整行，
// 一个 24 条的请求要读 1200 条完整条目，库越大越慢。
func (d *DB) sampleLibraryRandom(ctx context.Context, q ItemQuery, rank *searchRank, counted int) ([]*Item, bool, error) {
	if rank != nil || q.Limit <= 0 || len(q.Types) != 1 || !simpleListFiltersEmpty(q) {
		return nil, false, nil
	}
	libID, scoped, ok := d.listScope(ctx, q)
	if !ok || !scoped {
		return nil, false, nil
	}
	if counted <= 0 {
		return []*Item{}, true, nil
	}
	cand := q.Limit * 50
	if cand < 1000 {
		cand = 1000
	}
	if cand > 10000 {
		cand = 10000
	}
	if cand > counted {
		cand = counted
	}
	offset := 0
	if counted > cand {
		offset = randv2.IntN(counted - cand + 1)
	}
	rows, err := d.QueryContext(ctx, `SELECT id FROM items INDEXED BY idx_items_lib_type_sort_cover
WHERE library_id = ? AND type = ? LIMIT ? OFFSET ?`, libID, q.Types[0], cand, offset)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	ids := make([]string, 0, cand)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, false, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	if err != nil {
		return nil, false, err
	}
	randv2.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	if len(ids) > q.Limit {
		ids = ids[:q.Limit]
	}
	items, err := d.itemsByIDsOrdered(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	return items, true, nil
}

// queryItemsDatePlayedDesc 处理按 DatePlayed 倒序的库/父级列表。
// 有播放记录的候选只来自当前用户的 playstates（通常几千条），先按
// playstates(user_id, updated_at) 取出并 join items 过滤；一页取满就直接返回。
// 不够时再用「无播放记录」的条目按默认名称顺序补齐（它们在倒序里排最后）。
func (d *DB) queryItemsDatePlayedDesc(ctx context.Context, q ItemQuery, where []string, args []any) ([]*Item, error) {
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	// playstates 主键是 (user_id, item_id)，每个用户对每个条目最多一条记录。
	// 走 idx_playstates_user_updated 只扫该用户自己的记录，避免原相关子查询
	// 对库内全部候选逐行查 playstates。
	playedFrom := `items JOIN (SELECT p.item_id AS item_id, p.updated_at AS last_at
FROM playstates p INDEXED BY idx_playstates_user_updated WHERE p.user_id = ?) pd ON pd.item_id = items.id`

	pageArgs := make([]any, 0, len(args)+3)
	pageArgs = append(pageArgs, q.UserID)
	pageArgs = append(pageArgs, args...)
	pageArgs = append(pageArgs, q.Limit, max0(q.StartIndex))
	ids, err := d.queryItemIDs(ctx, `SELECT items.id FROM `+playedFrom+whereSQL+
		` ORDER BY pd.last_at DESC, items.id ASC LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return nil, err
	}
	if len(ids) == q.Limit {
		return d.itemsByIDsOrdered(ctx, ids)
	}

	// 第一页不满时 offset 固定为 0；跨页才需要知道有播放记录的匹配总数。
	off := 0
	if q.StartIndex > 0 {
		countArgs := make([]any, 0, len(args)+1)
		countArgs = append(countArgs, q.UserID)
		countArgs = append(countArgs, args...)
		var playedTotal int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+playedFrom+whereSQL, countArgs...).Scan(&playedTotal); err != nil {
			return nil, err
		}
		off = q.StartIndex - playedTotal
		if off < 0 {
			off = 0
		}
	}
	if need := q.Limit - len(ids); need > 0 {
		cond := `NOT EXISTS (SELECT 1 FROM playstates p2 WHERE p2.user_id = ? AND p2.item_id = items.id)`
		unplayedWhere := " WHERE " + cond
		if len(where) > 0 {
			unplayedWhere = whereSQL + " AND " + cond
		}
		unplayedArgs := make([]any, 0, len(args)+3)
		unplayedArgs = append(unplayedArgs, args...)
		unplayedArgs = append(unplayedArgs, q.UserID, need, off)
		extra, err := d.queryItemIDs(ctx, `SELECT items.id FROM items`+unplayedWhere+
			` ORDER BY COALESCE(NULLIF(items.sort_key, ''), items.sort_name) ASC, items.name ASC LIMIT ? OFFSET ?`,
			unplayedArgs...)
		if err != nil {
			return nil, err
		}
		ids = append(ids, extra...)
	}
	return d.itemsByIDsOrdered(ctx, ids)
}

// queryItemsDatePlayedSimple 是「单库单类型 DatePlayed 倒序」的快速路径：
// 有播放记录的候选完全来自 playstates 冗余列（library_id/item_type），
// 不再 join items 回表 2600+ 次（冷缓存约 1.3s）。
func (d *DB) queryItemsDatePlayedSimple(ctx context.Context, q ItemQuery, libID, typ string) ([]*Item, error) {
	pageArgs := []any{q.UserID, libID, typ, q.Limit, max0(q.StartIndex)}
	ids, err := d.queryItemIDs(ctx, `SELECT p.item_id FROM playstates p INDEXED BY idx_playstates_user_updated
WHERE p.user_id = ? AND p.library_id = ? AND p.item_type = ?
ORDER BY p.updated_at DESC, p.item_id ASC LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return nil, err
	}
	if len(ids) == q.Limit {
		return d.itemsByIDsOrdered(ctx, ids)
	}
	off := 0
	if q.StartIndex > 0 {
		var playedTotal int
		if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM playstates p INDEXED BY idx_playstates_user_updated
WHERE p.user_id = ? AND p.library_id = ? AND p.item_type = ?`, q.UserID, libID, typ).Scan(&playedTotal); err != nil {
			return nil, err
		}
		off = q.StartIndex - playedTotal
		if off < 0 {
			off = 0
		}
	}
	if need := q.Limit - len(ids); need > 0 {
		extra, err := d.queryItemIDs(ctx, `SELECT items.id FROM items
WHERE library_id = ? AND type = ?
  AND NOT EXISTS (SELECT 1 FROM playstates p2 WHERE p2.user_id = ? AND p2.item_id = items.id)
ORDER BY COALESCE(NULLIF(items.sort_key, ''), items.sort_name) ASC, items.name ASC
LIMIT ? OFFSET ?`, libID, typ, q.UserID, need, off)
		if err != nil {
			return nil, err
		}
		ids = append(ids, extra...)
	}
	return d.itemsByIDsOrdered(ctx, ids)
}

func (d *DB) queryItemIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, 16)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// QueryItemIDs 按查询条件与排序返回全部匹配条目的 ID（不分页）。
// 供 /Items 的「分组显示合集」（GroupItemsIntoCollections / collapseBoxSetItems）
// 先拿到完整顺序，再把合集成员折叠为合集条目后重新分页；复用同一套 WHERE
// 与 ORDER BY，不重复实现筛选规则。
// QueryItemIDs 查询列表 id，查询随 ctx 取消。
func (d *DB) QueryItemIDs(ctx context.Context, q ItemQuery) ([]string, error) {
	where, args, rank := d.buildItemWhere(ctx, q)
	order, orderArgs := buildOrderBy(q)
	if rank != nil {
		order = rank.expr + ", " + order
		orderArgs = append(append([]any{}, rank.args...), orderArgs...)
	}
	sqlText := `SELECT id FROM items`
	if len(where) > 0 {
		sqlText += ` WHERE ` + strings.Join(where, " AND ")
	}
	// 追加 id 作为相同排序键下的稳定次序，折叠后翻页才不会重复或漏条目。
	sqlText += ` ORDER BY ` + order + `, id`
	return d.queryItemIDs(ctx, sqlText, append(args, orderArgs...)...)
}

func (d *DB) itemsByIDsOrdered(ctx context.Context, ids []string) ([]*Item, error) {
	if len(ids) == 0 {
		return []*Item{}, nil
	}
	byID, err := d.itemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*Item, 0, len(ids))
	for _, id := range ids {
		if it, ok := byID[id]; ok {
			out = append(out, it)
		}
	}
	return out, nil
}

func (d *DB) genreExists(ctx context.Context, name string) bool {
	var one int
	err := d.QueryRowContext(ctx, `SELECT 1 FROM item_genres WHERE genre = ? LIMIT 1`, name).Scan(&one)
	return err == nil
}

// genreSearchNames 返回搜索词能命中的类型名。
// 除了原词，还试一次归一化映射，输入「纪录」也能搜到「纪录片」。
func (d *DB) genreSearchNames(ctx context.Context, term string) []string {
	candidates := []string{term}
	for _, name := range CanonicalGenres([]string{term}) {
		if name != term {
			candidates = append(candidates, name)
		}
	}
	out := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, name := range candidates {
		if seen[name] || !d.genreExists(ctx, name) {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// searchRank 是搜索结果的命中来源排序表达式，和它自己的参数。
type searchRank struct {
	expr string
	args []any
}

// useCreatedTypeIndex 判断是否强制走 (created_at DESC, type) 覆盖索引。
// 多类型 + 只按入库时间排序且没有其他筛选时，SQLite 会误选
// idx_items_missing_art 过滤类型再临时排序并整段回表（大库冷缓存 4–7 秒）。
// 按时间倒序扫 idx_items_created_type 时直接从索引判断类型，LIMIT 很小
// 只需要回表最终命中的几条。
func useCreatedTypeIndex(q ItemQuery, rank *searchRank) bool {
	if rank != nil || len(q.Types) < 2 || len(q.SortBy) != 1 || q.SortBy[0] != "DateCreated" {
		return false
	}
	if q.NoResults || len(q.IDs) > 0 || q.NameStartsWith != "" ||
		q.LibraryID != "" || len(q.LibraryIDs) > 0 || q.ParentID != "" ||
		q.SeriesID != "" || q.SeasonID != "" || len(q.ExcludeTypes) > 0 ||
		len(q.Genres) > 0 || len(q.GenreIDs) > 0 || len(q.Years) > 0 ||
		len(q.OfficialRatings) > 0 || q.MaxRating > 0 || len(q.AnyProviderIDs) > 0 ||
		q.ScrapeState != "" || len(q.Persons) > 0 || len(q.ActorNames) > 0 ||
		q.SearchTerm != "" || q.FavoriteOnly || q.PlayedOnly || q.UnplayedOnly ||
		q.ResumableOnly {
		return false
	}
	return true
}

// deferOrderFetch 表示排序键里有 CASE/子查询等表达式，无法直接按索引顺序
// 取一页；先只取 id 排序再回表取完整字段，避免把全库大字段都参与临时排序。
func deferOrderFetch(order string) bool {
	return strings.Contains(order, "CASE ") || strings.Contains(order, "SELECT ")
}

func containsType(types []string, typ string) bool {
	for _, t := range types {
		if t == typ {
			return true
		}
	}
	return false
}

// useLastContentCover 判断「最近添加内容」排序键是否与部分表达式索引
// idx_items_lib_last_content_sort 的列顺序完全一致；一致时强制走该索引，
// 按索引顺序直接取一页，避免整库回表 + 临时排序（冷缓存下几十秒）。
// 索引不含单集，所以只在类型筛选明确排除单集时适用。
func useLastContentCover(q ItemQuery, rank *searchRank) bool {
	if rank != nil || len(q.SortBy) == 0 || len(q.LibraryIDs) > 0 || len(q.Types) == 0 {
		return false
	}
	for _, t := range q.Types {
		if t == TypeEpisode {
			return false
		}
	}
	first := q.SortBy[0]
	if first != "DateLastContentAdded" && first != "DateLastMediaAdded" {
		return false
	}
	switch len(q.SortBy) {
	case 1:
		return true
	case 2:
		return q.SortBy[1] == "DateCreated"
	case 3:
		return q.SortBy[1] == "DateCreated" && q.SortBy[2] == "SortName"
	default:
		return false
	}
}

// useLibrarySortCover 判断库列表按「最近添加内容」排序的场景：
// 强制走 idx_items_lib_type_sort_cover，内层只读覆盖列取 id，外层只回表一页。
func useLibrarySortCover(q ItemQuery, rank *searchRank) bool {
	if rank != nil || len(q.SortBy) == 0 {
		return false
	}
	s := q.SortBy[0]
	if s != "DateLastContentAdded" && s != "DateLastMediaAdded" {
		return false
	}
	if q.LibraryID == "" && q.ParentID == "" {
		return false
	}
	if q.NoResults || len(q.IDs) > 0 || q.NameStartsWith != "" ||
		q.SeriesID != "" || q.SeasonID != "" || len(q.ExcludeTypes) > 0 ||
		len(q.Genres) > 0 || len(q.GenreIDs) > 0 || len(q.Years) > 0 ||
		len(q.OfficialRatings) > 0 || q.MaxRating > 0 || len(q.AnyProviderIDs) > 0 ||
		q.ScrapeState != "" || len(q.Persons) > 0 || len(q.ActorNames) > 0 ||
		q.SearchTerm != "" || q.FavoriteOnly || q.PlayedOnly || q.UnplayedOnly ||
		q.ResumableOnly {
		return false
	}
	return true
}

// useEpisodeOrderCover 判断「无 SortBy、含 Episode 的库级列表」的默认排序：
// parent_index_number, index_number, sort_key。原先按 (library_id, type, created_at)
// 取候选再整行回表做临时排序，大库冷盘 8–28 秒；改走覆盖排序键的
// idx_items_lib_type_ep_order 索引，先只取一页 id 再回表。
func (d *DB) useEpisodeOrderCover(ctx context.Context, q ItemQuery, rank *searchRank) bool {
	if rank != nil || len(q.SortBy) != 0 || q.NoResults || q.SeriesID != "" || q.SeasonID != "" {
		return false
	}
	hasEpisode := false
	for _, t := range q.Types {
		if t == TypeEpisode {
			hasEpisode = true
			continue
		}
		// idx_items_lib_type_ep_order 是 WHERE type IN ('Movie','Episode') 的部分索引，
		// 只有查询类型完全落在该集合内时才能强制使用。
		if t != TypeMovie {
			return false
		}
	}
	if !hasEpisode {
		return false
	}
	if q.LibraryID != "" {
		return true
	}
	if q.ParentID != "" {
		if _, err := d.getLibrary(ctx, q.ParentID); err == nil {
			return true
		}
	}
	return false
}

// buildItemWhere 返回 WHERE 条件、参数和搜索命中来源排序。
// rank 为 nil 表示本次不是搜索请求。
func (d *DB) buildItemWhere(ctx context.Context, q ItemQuery) ([]string, []any, *searchRank) {
	var where []string
	var args []any
	var rank *searchRank

	if q.NoResults {
		where = append(where, "1 = 0")
	}

	if len(q.IDs) > 0 {
		where = append(where, "id IN ("+placeholders(len(q.IDs))+")")
		for _, id := range q.IDs {
			args = append(args, id)
		}
	}
	if q.NameStartsWith != "" {
		where = append(where, "name LIKE ?")
		args = append(args, q.NameStartsWith+"%")
	}
	if q.LibraryID != "" {
		where = append(where, "library_id = ?")
		args = append(args, q.LibraryID)
	}
	if len(q.LibraryIDs) > 0 {
		where = append(where, "library_id IN ("+placeholders(len(q.LibraryIDs))+")")
		for _, id := range q.LibraryIDs {
			args = append(args, id)
		}
	}

	if q.ParentID != "" {
		if parent, err := d.GetItem(ctx, q.ParentID); err == nil {
			switch parent.Type {
			case TypeSeries:
				if q.Recursive {
					where = append(where, "series_id = ?")
				} else {
					where = append(where, "parent_id = ?")
				}
			case TypeSeason:
				where = append(where, "parent_id = ?")
			default:
				if q.Recursive {
					where = append(where, "library_id = ?")
				} else {
					where = append(where, "parent_id = ?")
				}
			}
			args = append(args, parent.ID)
		} else if _, err := d.GetLibrary(ctx, q.ParentID); err == nil {
			if q.Recursive {
				where = append(where, "library_id = ?")
			} else {
				where = append(where, "parent_id = ?")
			}
			args = append(args, q.ParentID)
		} else {
			where = append(where, "parent_id = ?")
			args = append(args, q.ParentID)
		}
	}

	if len(q.Types) > 0 {
		// 单个 type 用 = 而不是 IN：SQLite 遇到 IN(...) 时不会用
		// (type, production_year, premiere_date) 索引满足 ORDER BY，
		// 会退化成临时 B-Tree 排序（大库上几百毫秒）。
		// Movie/Episode 默认排序走部分索引 idx_items_lib_type_ep_order，
		// 部分索引要求 WHERE 里有字面量类型条件（参数占位符无法证明命中）。
		isEpisode := len(q.Types) == 1 && q.Types[0] == TypeEpisode
		isMovieEpisode := len(q.Types) == 2 &&
			((q.Types[0] == TypeMovie && q.Types[1] == TypeEpisode) ||
				(q.Types[0] == TypeEpisode && q.Types[1] == TypeMovie))
		switch {
		case isEpisode:
			// SQLite 不会从 type='Episode' 推导出部分索引的 IN 条件，并排写上让规划器能命中。
			where = append(where, "type = 'Episode' AND type IN ('Movie','Episode')")
		case isMovieEpisode:
			where = append(where, "type IN ('Movie','Episode')")
		default:
			if len(q.Types) == 1 {
				where = append(where, "type = ?")
			} else {
				where = append(where, "type IN ("+placeholders(len(q.Types))+")")
			}
			for _, t := range q.Types {
				args = append(args, t)
			}
		}
		// 类型筛选明确不含单集时补一句冗余条件：SQLite 不会从 IN(...) 推导出
		// 部分索引 idx_items_lib_last_content_sort 的 WHERE 条件，写上才能命中。
		if !containsType(q.Types, TypeEpisode) {
			where = append(where, "type <> 'Episode'")
		}
	}
	if len(q.ExcludeTypes) > 0 {
		where = append(where, "type NOT IN ("+placeholders(len(q.ExcludeTypes))+")")
		for _, t := range q.ExcludeTypes {
			args = append(args, t)
		}
	}
	if q.SeasonID != "" {
		where = append(where, "season_id = ?")
		args = append(args, q.SeasonID)
	}
	if q.SeriesID != "" {
		where = append(where, "series_id = ?")
		args = append(args, q.SeriesID)
	}
	if len(q.AnyProviderIDs) > 0 {
		// Emby 的写法是 provider.id（tmdb.310818）。LiMe 只存 TMDB，
		// 其他 provider 不会命中；一个都不认识时返回空，不能退化成整库。
		tmdbIDs := make([]string, 0, len(q.AnyProviderIDs))
		for _, raw := range q.AnyProviderIDs {
			parts := strings.SplitN(strings.TrimSpace(raw), ".", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "tmdb") && parts[1] != "" {
				tmdbIDs = append(tmdbIDs, parts[1])
			}
		}
		if len(tmdbIDs) == 0 {
			where = append(where, "1 = 0")
		} else {
			where = append(where, "tmdb_id IN ("+placeholders(len(tmdbIDs))+")")
			for _, id := range tmdbIDs {
				args = append(args, id)
			}
		}
	}
	switch q.ScrapeState {
	case "none":
		where = append(where, "(tmdb_id IS NULL OR tmdb_id = '')")
	case "unscraped":
		where = append(where, "tmdb_id <> '' AND scraped_at = 0")
	case "missing_poster":
		where = append(where, "(image_path IS NULL OR image_path = '')")
	case "missing_backdrop":
		where = append(where, "(backdrop_path IS NULL OR backdrop_path = '')")
	}
	if q.FavoriteOnly {
		// 用 IN 子查询而不是相关 EXISTS：EXISTS 会按 items 的排序索引逐行回查
		// playstates，27 万条目的库上收藏页要扫全表再临时排序（冷盘 3s）。
		// IN 让 SQLite 先取当前用户的收藏 ID（几十到几千行）再回表，实测 1ms。
		where = append(where,
			`items.id IN (SELECT ps.item_id FROM playstates ps WHERE ps.user_id = ? AND ps.is_favorite = 1)`)
		args = append(args, q.UserID)
	}
	if q.PlayedOnly {
		where = append(where,
			`items.id IN (SELECT ps.item_id FROM playstates ps WHERE ps.user_id = ? AND ps.played = 1)`)
		args = append(args, q.UserID)
	}
	if q.UnplayedOnly {
		where = append(where,
			`items.id NOT IN (SELECT ps.item_id FROM playstates ps WHERE ps.user_id = ? AND ps.played = 1)`)
		args = append(args, q.UserID)
	}
	if q.ResumableOnly {
		where = append(where,
			`items.id IN (SELECT ps.item_id FROM playstates ps
			  WHERE ps.user_id = ? AND ps.played = 0 AND ps.position_ticks > 0)`)
		args = append(args, q.UserID)
	}
	if len(q.Persons) > 0 {
		// 走 item_persons 关联表；名字大小写不敏感。
		names := lowerPersonNames(q.Persons)
		if len(names) == 0 {
			where = append(where, "1 = 0")
		} else {
			where = append(where,
				`items.id IN (SELECT ip.item_id FROM item_persons ip
				 WHERE ip.name_lower IN (`+placeholders(len(names))+`))`)
			args = append(args, names...)
		}
	}
	if term := strings.TrimSpace(q.SearchTerm); term != "" {
		titleCond, titleArgs := d.searchTitleCond(ctx, term)
		conds := []string{titleCond}
		condArgs := append([]any{}, titleArgs...)

		// 纯字母输入额外匹配拼音全拼和首字母前缀：st / santi 都能搜到「三体」。
		// 用范围查询而不是 LIKE，保证命中 pinyin / pinyin_abbr 的 B-tree 索引。
		pinyinCond, pinyinArgs := pinyinSearchCond(term)
		if pinyinCond != "" {
			conds = append(conds, pinyinCond)
			condArgs = append(condArgs, pinyinArgs...)
		}
		// 演员名兜底：搜索词命中某演员名时，把他的作品也带出来。
		// 匹配强度由调用方按面板设置决定；ActorOnly 控制只认演员署名。
		actorCond, actorArgs := actorSearchCond(q.ActorNames, q.ActorOnly)
		if actorCond != "" {
			conds = append(conds, actorCond)
			condArgs = append(condArgs, actorArgs...)
		}
		// 搜索词正好是某个类型名时，把该类型的片子也带出来。只做精确
		// 匹配：类型只有几十个，精确匹配能走 item_genres(genre, item_id)
		// 索引，也不会把「战」这种单字误当类型前缀污染结果。
		genreCond, genreArgs := d.genreSearchCond(ctx, term)
		if genreCond != "" {
			conds = append(conds, genreCond)
			condArgs = append(condArgs, genreArgs...)
		}
		where = append(where, "("+strings.Join(conds, " OR ")+")")
		args = append(args, condArgs...)

		rank = buildSearchRank(q.MatchOrder, term,
			titleCond, titleArgs, actorCond, actorArgs, genreCond, genreArgs)
	}
	if len(q.Genres) > 0 {
		// 走 item_genres 关联表，避免每行展开 genres JSON。
		where = append(where,
			"items.id IN (SELECT ig.item_id FROM item_genres ig WHERE ig.genre IN ("+
				placeholders(len(q.Genres))+"))")
		for _, g := range q.Genres {
			args = append(args, g)
		}
	}
	if len(q.GenreIDs) > 0 {
		// GenreIds 是客户端从 /Genres 拿到的 ID，已还原成类型名。
		// 和 Genres 分开成两个条件，同时传时取交集。
		where = append(where,
			"items.id IN (SELECT ig.item_id FROM item_genres ig WHERE ig.genre IN ("+
				placeholders(len(q.GenreIDs))+"))")
		for _, g := range q.GenreIDs {
			args = append(args, g)
		}
	}
	if len(q.Years) > 0 {
		where = append(where, "production_year IN ("+placeholders(len(q.Years))+")")
		for _, y := range q.Years {
			args = append(args, y)
		}
	}
	if len(q.OfficialRatings) > 0 {
		where = append(where, "official_rating IN ("+placeholders(len(q.OfficialRatings))+")")
		for _, r := range q.OfficialRatings {
			args = append(args, r)
		}
	}
	if q.MaxRating > 0 {
		// rating_score = 0 是未分级/未知，默认放行。
		where = append(where, "(rating_score = 0 OR rating_score <= ?)")
		args = append(args, q.MaxRating)
	}

	return where, args, rank
}

// searchTitleCond 按搜索词长度选择索引，返回标题/原名的匹配条件。
func (d *DB) searchTitleCond(ctx context.Context, term string) (string, []any) {
	// 3 个字符以上走 FTS5 trigram；两字走 bigram；单字走 unigram。
	// 索引不可用（重建失败）时才退回全表 LIKE。
	n := utf8.RuneCountInString(term)
	ready := d.searchReady.Load()
	switch {
	case ready && n >= 3:
		return "items.rowid IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?)",
			[]any{ftsPhrase(term)}
	case ready && n == 2:
		return "items.rowid IN (SELECT rowid FROM items_bigram WHERE items_bigram MATCH ?)",
			[]any{ftsPhrase(term)}
	case ready && n == 1:
		return "items.rowid IN (SELECT rowid FROM items_unigram WHERE items_unigram MATCH ?)",
			[]any{ftsPhrase(term)}
	default:
		like := "%" + term + "%"
		return "(name LIKE ? OR original_title LIKE ? OR sort_name LIKE ?)",
			[]any{like, like, like}
	}
}

// pinyinSearchCond 返回拼音全拼/首字母前缀条件；非纯字母输入返回空。
func pinyinSearchCond(term string) (string, []any) {
	lo, hi := pinyin.PrefixRange(term)
	if !isASCIILetters(lo) {
		return "", nil
	}
	return "(pinyin >= ? AND pinyin < ?) OR (pinyin_abbr >= ? AND pinyin_abbr < ?)",
		[]any{lo, hi, lo, hi}
}

// actorSearchCond 生成演员作品子查询；ActorOnly 时只认演员署名。
func actorSearchCond(names []string, actorOnly bool) (string, []any) {
	lowered := lowerPersonNames(names)
	if len(lowered) == 0 {
		return "", nil
	}
	cond := "items.id IN (SELECT ip.item_id FROM item_persons ip WHERE ip.name_lower IN (" +
		placeholders(len(lowered)) + ")"
	if actorOnly {
		cond += " AND ip.is_actor = 1"
	}
	cond += ")"
	return cond, lowered
}

// genreSearchCond 生成类型名精确匹配条件；搜索词不是已知类型时返回空。
func (d *DB) genreSearchCond(ctx context.Context, term string) (string, []any) {
	names := d.genreSearchNames(ctx, term)
	if len(names) == 0 {
		return "", nil
	}
	return "items.id IN (SELECT ig.item_id FROM item_genres ig WHERE ig.genre IN (" +
		placeholders(len(names)) + "))", toAnyArgs(names)
}

// buildSearchRank 生成命中来源排序：
//
//	title 模式：片名完全相等 0 > 开头匹配 1 > 片名/拼音其他命中 2 > 演员作品 3 > 类型 4
//	person 模式：演员作品 0 > 片名完全相等 1 > 开头匹配 2 > 片名其他命中 3 > 类型 4
//
// 「片名/拼音其他命中」用 ELSE 兜底，不在 ORDER BY 里重复跑一次 FTS；
// 只有搜索词恰好是类型名时才显式判断标题，否则纯类型结果会被标题包含挤到后面。
// 代价是：演员名恰好也是某片名子串时，该片算演员档；用户要的是演员作品
// 不要抢在片名前面，这个取舍偏向性能。
func buildSearchRank(matchOrder, term string,
	titleCond string, titleArgs []any,
	actorCond string, actorArgs []any,
	genreCond string, genreArgs []any) *searchRank {
	exactCond := `(items.name COLLATE NOCASE = ? OR items.original_title COLLATE NOCASE = ? OR items.sort_name COLLATE NOCASE = ?)`
	exactArgs := []any{term, term, term}
	prefixCond := `(items.name LIKE ? OR items.original_title LIKE ? OR items.sort_name LIKE ?)`
	prefix := term + "%"
	prefixArgs := []any{prefix, prefix, prefix}

	var parts []string
	var rankArgs []any
	add := func(cond string, condArgs []any, n int) {
		parts = append(parts, fmt.Sprintf("WHEN %s THEN %d", cond, n))
		rankArgs = append(rankArgs, condArgs...)
	}

	personFirst := strings.EqualFold(matchOrder, "person") && actorCond != ""
	titleElse := 2
	if personFirst {
		titleElse = 3
		add(actorCond, actorArgs, 0)
		add(exactCond, exactArgs, 1)
		add(prefixCond, prefixArgs, 2)
		if genreCond != "" {
			add(titleCond, titleArgs, 3)
		}
	} else {
		add(exactCond, exactArgs, 0)
		add(prefixCond, prefixArgs, 1)
		if genreCond != "" {
			add(titleCond, titleArgs, 2)
		}
		if actorCond != "" {
			add(actorCond, actorArgs, 3)
		}
	}
	if genreCond != "" {
		add(genreCond, genreArgs, 4)
	}
	return &searchRank{
		expr: fmt.Sprintf("CASE %s ELSE %d END", strings.Join(parts, " "), titleElse),
		args: rankArgs,
	}
}

// sortKeyExpr 与迁移 0020 里的表达式索引必须逐字一致，否则索引不生效。
const sortKeyExpr = `COALESCE(NULLIF(sort_key, ''), sort_name)`

var sortColumns = map[string]string{
	"SortName":          sortKeyExpr,
	"Name":              "name",
	"DateCreated":       "created_at",
	"PremiereDate":      "premiere_date",
	"CommunityRating":   "community_rating",
	"IndexNumber":       "index_number",
	"ParentIndexNumber": "parent_index_number",
	"Random":            "RANDOM()",
}

// 「年份」排序：先按年份，同一年内再严格按开播/上映日期。
// 只按 production_year 排时，同一年条目的顺序由索引扫描顺序决定，
// 客户端看到的就不是「从新到旧」。日期为空（未刮削/NFO 没写）的条目
// 降序时排在同年最后，升序时排在最前。
// 直接用 premiere_date 列，和迁移 0029 的复合索引保持一致，避免索引失效。

// lastContentAddedOrder 「最近添加内容」排序：剧集取最新一集的入库时间，
// 其他类型取自身入库时间。
// Emby 系客户端（SenPlayer 等）首页横排用 SortBy=DateLastContentAdded，
// 之前不认识这个字段会退化成按剧集自身 created_at —— 整库扫描时所有剧集
// created_at 集中在同一秒，横排顺序就成了扫描顺序。
// Series 行的 last_episode_at 由 EnsureItemLastContentAdded 触发器维护，
// 查询直接读列，不再每次按库聚合一整库 Episode（国产剧 9.5 万集约 20ms）。
const lastContentAddedOrder = `CASE WHEN items.type = 'Series'
  THEN COALESCE(NULLIF(items.last_episode_at, 0), items.created_at)
  ELSE items.created_at END`

// latestEpisodeOrder 剧集库按「最新一集」排序：优先看该剧最新一集的播出日期，
// 取「按集数索引的最后一集」的播出日期；日期为空或晚于今天（TMDB 的
// 预定播出表，剧其实早就入库了）时，退回最新一集的入库时间，再退回剧集
// 自身的创建时间。不用 MAX(premiere_date)：TMDB 日期会倒挂，未来日期
// 还会把没播的剧顶到最前面。
const latestEpisodeOrder = `COALESCE(
  (SELECT CASE
     WHEN e.premiere_date <> '' AND e.premiere_date <= date('now', 'localtime')
     THEN e.premiere_date END
   FROM items e
   WHERE e.type = 'Episode' AND e.series_id = items.id
   ORDER BY e.parent_index_number DESC, e.index_number DESC
   LIMIT 1),
  -- 全部转成 YYYY-MM-DD 文本再比较：created_at 是整数时间戳，
  -- 和日期字符串混在 COALESCE 里排序会按类型分家，结果不可靠。
  (SELECT date(MAX(e.created_at), 'unixepoch', 'localtime') FROM items e
   WHERE e.type = 'Episode' AND e.series_id = items.id),
  date(items.created_at, 'unixepoch', 'localtime'))`

func buildOrderBy(q ItemQuery) (string, []any) {
	dir := "ASC"
	if q.Descending {
		dir = "DESC"
	}

	if len(q.SortBy) == 0 {
		for _, t := range q.Types {
			if t == TypeEpisode {
				return "parent_index_number ASC, index_number ASC, " + sortKeyExpr + " ASC", nil
			}
		}
		return sortKeyExpr + " " + dir + ", name " + dir, nil
	}

	var orderArgs []any
	var parts []string
	for _, s := range q.SortBy {
		if s == "DatePlayed" {
			// 当前用户最后一次播放的时间。没有播放记录的条目在降序时
			// 自然排到最后（MAX 返回 NULL），符合「最近看的在前」。
			if q.UserID == "" {
				continue
			}
			parts = append(parts, `(SELECT MAX(p.updated_at) FROM playstates p
  WHERE p.item_id = items.id AND p.user_id = ?) `+dir)
			orderArgs = append(orderArgs, q.UserID)
			continue
		}
		if s == "LatestEpisode" {
			// 「最新一集」天然是倒序，不受 SortOrder 影响
			parts = append(parts, latestEpisodeOrder+" DESC")
			continue
		}
		if s == "LastContentPremiereDate" {
			// 「最后一集发行日期」：SenPlayer 实测发这个字段。
			// 取单集 premiere_date 的 MAX，没有日期时回退入库时间。
			parts = append(parts, latestEpisodeOrder+" "+dir)
			continue
		}
		if s == "DateLastContentAdded" || s == "DateLastMediaAdded" {
			// Emby 与 Jellyfin 两种叫法都接受
			parts = append(parts, lastContentAddedOrder+" "+dir)
			continue
		}
		if s == "ProductionYear" {
			// 年份相同时按首播日期排；两个字段都要带方向，不能写成
			// "production_year, premiere_date DESC"（那只对后一列生效）。
			parts = append(parts, "production_year "+dir, "premiere_date "+dir)
			continue
		}
		col, ok := sortColumns[s]
		if !ok {
			continue
		}
		if col == "RANDOM()" {
			parts = append(parts, "RANDOM()")
			continue
		}
		parts = append(parts, col+" "+dir)
	}
	if len(parts) == 0 {
		return sortKeyExpr + " ASC", orderArgs
	}
	return strings.Join(parts, ", "), orderArgs
}

// isASCIILetters 判断是否纯英文字母，决定要不要追加拼音检索条件。
// 数字、空格、标点都不算，避免「1917」这类查询误走拼音索引。
func isASCIILetters(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// ItemChildren 统计剧集/季的子项数量，用于补 Jellyfin 的 ChildCount
// 和 RecursiveItemCount。seasonCounts 是季的集数，seriesSeasons 是
// 剧的季数，seriesEpisodes 是剧的总集数。
func (d *DB) ItemChildren(ctx context.Context, seriesIDs, seasonIDs []string) (map[string]int, map[string]int, map[string]int, error) {
	seasonCounts := make(map[string]int, len(seasonIDs))
	seriesSeasons := make(map[string]int, len(seriesIDs))
	seriesEpisodes := make(map[string]int, len(seriesIDs))

	if len(seasonIDs) > 0 {
		args := make([]any, 0, len(seasonIDs))
		for _, id := range seasonIDs {
			args = append(args, id)
		}
		rows, err := d.QueryContext(ctx, `SELECT season_id, COUNT(*) FROM items
WHERE type = 'Episode' AND season_id IN (`+placeholders(len(seasonIDs))+`)
GROUP BY season_id`, args...)
		if err != nil {
			return nil, nil, nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return nil, nil, nil, err
			}
			seasonCounts[id] = n
		}
		err = rows.Err()
		if err != nil {
			return nil, nil, nil, err
		}
	}

	if len(seriesIDs) > 0 {
		args := make([]any, 0, len(seriesIDs))
		for _, id := range seriesIDs {
			args = append(args, id)
		}
		rows, err := d.QueryContext(ctx, `SELECT series_id, type, COUNT(*) FROM items INDEXED BY idx_items_series_type
WHERE series_id <> '' AND series_id IN (`+placeholders(len(seriesIDs))+`) AND type IN ('Episode', 'Season')
GROUP BY series_id, type`, args...)
		if err != nil {
			return nil, nil, nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, typ string
			var n int
			if err := rows.Scan(&id, &typ, &n); err != nil {
				return nil, nil, nil, err
			}
			if typ == TypeSeason {
				seriesSeasons[id] = n
			} else {
				seriesEpisodes[id] = n
			}
		}
		err = rows.Err()
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return seasonCounts, seriesSeasons, seriesEpisodes, nil
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func max0(v int) int {
	if v > 0 {
		return v
	}
	return 0
}

// DeleteItemsNotUpdated 删除本轮扫描没有碰到的条目（文件已被移走的）。
func (d *DB) DeleteItemsNotUpdated(ctx context.Context, libraryID string, since int64) (int64, error) {
	res, err := d.ExecContext(ctx,
		`DELETE FROM items WHERE library_id = ? AND updated_at < ?`, libraryID, since,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanItem(row interface {
	Scan(dest ...any) error
}) (*Item, error) {
	var (
		it             Item
		createdAt      int64
		updatedAt      int64
		posterLocked   int
		backdropLocked int
	)
	err := row.Scan(
		&it.ID, &it.LibraryID, &it.ParentID, &it.Type, &it.Name, &it.OriginalTitle,
		&it.SortName, &it.SortKey, &it.Pinyin, &it.PinyinAbbr,
		&it.Overview, &it.ProductionYear, &it.IndexNumber, &it.ParentIndexNumber,
		&it.SeriesID, &it.SeasonID, &it.TmdbID, &it.SeriesStatus, &it.RunTimeTicks, &it.OfficialRating,
		&it.RatingScore, &it.CommunityRating,
		&it.PremiereDate, &it.ImagePath, &it.BackdropPath, &it.LogoPath, &it.Genres, &it.People,
		&it.ScrapedAt, &createdAt, &updatedAt, &posterLocked, &backdropLocked, &it.ProbedAt,
	)
	if err != nil {
		return nil, err
	}
	it.PosterLocked = posterLocked != 0
	it.BackdropLocked = backdropLocked != 0
	it.CreatedAt = time.Unix(createdAt, 0)
	it.UpdatedAt = time.Unix(updatedAt, 0)
	return &it, nil
}

// 相似推荐的打分权重：类型交集是主信号，同演员与评分次之，年份只做轻微修正。
const (
	similarGenreWeight  = 3.0
	similarPeopleWeight = 2.0
	similarRatingWeight = 0.3
	similarYearPenalty  = 0.2
	similarYearCap      = 10 // 年份差最多扣 similarYearCap*similarYearPenalty
)

const similarCacheTTL = 60 * time.Second

type similarCacheEntry struct {
	items []*Item
	exp   time.Time
}

// SimilarItems 返回与条目相似的条目（排除自己），电影只推电影、剧集只推剧集。
// 单集/季按所属剧集计算。结果按条目 60 秒进程内缓存：详情页反复打开时
// 不必每次都对几千个候选回表打分（冷盘时一次要读几十 MB 随机页）。
func (d *DB) SimilarItems(ctx context.Context, itemID string, limit int) ([]*Item, error) {
	if limit <= 0 {
		limit = 12
	}
	key := itemID + "|" + strconv.Itoa(limit)
	now := time.Now()
	d.similarMu.Lock()
	if e, ok := d.similarCache[key]; ok && now.Before(e.exp) {
		out := append([]*Item(nil), e.items...)
		d.similarMu.Unlock()
		return out, nil
	}
	d.similarMu.Unlock()

	items, err := d.similarItems(ctx, itemID, limit)
	if err != nil {
		return nil, err
	}
	d.similarMu.Lock()
	if d.similarCache == nil {
		d.similarCache = make(map[string]similarCacheEntry, 32)
	}
	if len(d.similarCache) >= 256 {
		for k, e := range d.similarCache {
			if !now.Before(e.exp) {
				delete(d.similarCache, k)
			}
		}
		if len(d.similarCache) >= 256 {
			d.similarCache = make(map[string]similarCacheEntry, 32)
		}
	}
	d.similarCache[key] = similarCacheEntry{
		items: append([]*Item(nil), items...),
		exp:   now.Add(similarCacheTTL),
	}
	d.similarMu.Unlock()
	return items, nil
}

// similarItems 是 SimilarItems 的实际查询；不缓存，供上面包一层。
//
// 打分 = 类型交集×3 + 同演员数×2 + 评分×0.3 - 年份差×0.2 + 有海报/简介的小加分。
// 早先只按 created_at 倒序，结果其实是「最近入库的同类片」，和相似度无关。
func (d *DB) similarItems(ctx context.Context, itemID string, limit int) ([]*Item, error) {
	it, err := d.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	target := it
	if (it.Type == TypeEpisode || it.Type == TypeSeason) && it.SeriesID != "" {
		if series, err := d.GetItem(ctx, it.SeriesID); err == nil {
			target = series
		}
	}
	if target.Type != TypeMovie && target.Type != TypeSeries {
		return []*Item{}, nil
	}
	if limit <= 0 {
		limit = 12
	}

	var genres []string
	if target.Genres != "" {
		_ = json.Unmarshal([]byte(target.Genres), &genres)
	}
	// 没有类型标签就失去可信的相似信号，退回「最近入库的同类型」，
	// 总比详情页缺一块推荐好。
	if len(genres) == 0 {
		return d.recentSameType(ctx, target.Type, target.ID, limit)
	}

	var people []string
	if target.People != "" {
		var ps []struct {
			Name string `json:"Name"`
		}
		if json.Unmarshal([]byte(target.People), &ps) == nil {
			for _, p := range ps {
				if p.Name != "" {
					people = append(people, p.Name)
				}
			}
		}
	}

	// 候选集的类型/演员匹配数用两个聚合 CTE 一次算完，而不是对每个候选行
	// 跑相关子查询（一部剧 3 个常见类型能筛出 5000+ 候选，每行再查 15 个演员
	// 就是 7 万多次索引探查，冷缓存下 0.4s；线上并发写入时会被放大）。
	ctes := []string{
		`g AS (
			SELECT item_id, COUNT(*) AS c FROM item_genres
			WHERE genre IN (` + placeholders(len(genres)) + `)
			GROUP BY item_id
		)`,
	}
	args := append([]any{}, toAnyArgs(genres)...)
	peopleJoin := ""
	peopleExpr := "0"
	if len(people) > 0 {
		ctes = append(ctes, `p AS (
			SELECT item_id, COUNT(*) AS c FROM item_persons
			WHERE name_lower IN (`+placeholders(len(people))+`)
			GROUP BY item_id
		)`)
		args = append(args, lowerPersonNames(people)...)
		peopleJoin = "LEFT JOIN p ON p.item_id = i.id"
		peopleExpr = "COALESCE(p.c, 0)"
	}

	// 打分字段全部落在 idx_items_sim_cover 里：sim_has_image / sim_has_overview
	// 由触发器维护，避免回主表读 image_path/overview 大字段。
	score := fmt.Sprintf(`%g*g.c + %g*%s
		+ %g*COALESCE(i.community_rating, 0)
		+ i.sim_has_image + 0.5*i.sim_has_overview
		- CASE WHEN ? > 0 AND i.production_year > 0
		       THEN %g * MIN(ABS(i.production_year - ?), %d) ELSE 0 END`,
		similarGenreWeight, similarPeopleWeight, peopleExpr,
		similarRatingWeight, similarYearPenalty, similarYearCap)

	// 占位符按 SQL 文本里出现的顺序排：CTE genres → CTE people
	// → WHERE 的类型/排除自身 → ORDER BY 的年份 → LIMIT。
	args = append(args, target.Type, target.ID)
	args = append(args, target.ProductionYear, target.ProductionYear, limit)

	// 两阶段：先只按打分取一页 id，再按 id 回表取完整条目。
	// 直接 SELECT itemColumns 会把所有候选的 overview/people/genres 都搬出来，
	// 冷缓存下候选行数一多就慢。先取 id 后只回表最终 limit 条。
	rows, err := d.QueryContext(ctx, `WITH `+strings.Join(ctes, ",\n")+`
		SELECT i.id FROM g
		CROSS JOIN items i INDEXED BY idx_items_sim_cover ON i.id = g.item_id
		`+peopleJoin+`
		WHERE i.type IN ('Movie', 'Series') AND i.type = ? AND i.id <> ?
		ORDER BY (`+score+`) DESC, i.community_rating DESC, i.created_at DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []*Item{}, nil
	}
	byID, err := d.ItemsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*Item, 0, len(ids))
	for _, id := range ids {
		if item, ok := byID[id]; ok {
			out = append(out, item)
		}
	}
	return out, nil
}

// recentSameType 是相似推荐的兜底：条目没有类型标签时按最近入库取同类型。
func (d *DB) recentSameType(ctx context.Context, itemType, excludeID string, limit int) ([]*Item, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+itemColumns+` FROM items
		WHERE type = ? AND id <> ?
		ORDER BY created_at DESC LIMIT ?`, itemType, excludeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*Item, 0, limit)
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func toAnyArgs(vals []string) []any {
	if len(vals) == 0 {
		return nil
	}
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

// SeriesSeasonsForStillsPage 按季 id 游标分页取已刮削、带 TMDB ID 的季。
func (d *DB) SeriesSeasonsForStillsPage(ctx context.Context, afterID string, limit int) ([]SeriesSeason, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT se.id, e.series_id, s.tmdb_id, e.parent_index_number, s.library_id
FROM items e
JOIN items s ON s.id = e.series_id
JOIN items se ON se.id = e.season_id
WHERE e.type = 'Episode' AND e.scraped_at > 0 AND s.tmdb_id <> ''
  AND se.id > ?
ORDER BY se.id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]SeriesSeason, 0, limit)
	for rows.Next() {
		var ss SeriesSeason
		if err := rows.Scan(&ss.SeasonID, &ss.SeriesID, &ss.TmdbID, &ss.Season, &ss.LibraryID); err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// CountSeriesSeasonsForStills 返回需要重下剧照的季总数。
func (d *DB) CountSeriesSeasonsForStills(ctx context.Context) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `
SELECT COUNT(*) FROM (
  SELECT DISTINCT se.id
  FROM items e
  JOIN items s ON s.id = e.series_id
  JOIN items se ON se.id = e.season_id
  WHERE e.type = 'Episode' AND e.scraped_at > 0 AND s.tmdb_id <> ''
)`).Scan(&n)
	return n, err
}
