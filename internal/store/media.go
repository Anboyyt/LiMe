package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"lime/internal/dovi"
)

type MediaSource struct {
	ID            string
	ItemID        string
	StrmPath      string
	URL           string
	Cloud         string
	DriveID       string
	CloudFileID   string
	SHA1ETag      string
	Size          int64
	Container     string
	FileName      string
	VersionName   string
	SortRank      int
	DurationTicks int64
	ProbeStatus   string
	StrmMtime     int64
	StrmSize      int64
	// StrmCTime 是 .strm 的 inode change time（UnixNano）。
	// mtime 可以被同步工具保留，ctime 不能；用它兜住「同路径同大小替换」。
	StrmCTime int64
	MetaSig   string
	UpdatedAt time.Time
}

type MediaStream struct {
	SourceID       string
	Index          int
	Type           string
	Codec          string
	Width          int
	Height         int
	BitRate        int64
	BitDepth       int
	Channels       int
	FrameRate      float64
	Language       string
	Title          string
	VideoRange     string
	Profile        string
	Level          float64
	AspectRatio    string
	IsInterlaced   bool
	ColorPrimaries string
	ColorTransfer  string
	ColorSpace     string
	PixelFormat    string
	SampleRate     int
	ChannelLayout  string
	IsDefault      bool
	IsForced       bool
	// 杜比视界 / HDR10+ 元数据（ffprobe DOVI configuration record 等）。
	// DvProfile 0 表示旧探测记录（需要回填重探），-1 表示已探测但没有 DOVI 记录；
	// DvProfile > 0 且三个 PresentFlag 全为 0 表示没有 DOVI 记录、profile 来自文件名线索。
	DvVersionMajor            int
	DvVersionMinor            int
	DvProfile                 int
	DvLevel                   int
	RpuPresentFlag            int
	ElPresentFlag             int
	BlPresentFlag             int
	DvBlSignalCompatibilityID int
	Hdr10PlusPresent          bool
}

func (d *DB) UpsertMediaSource(ctx context.Context, src *MediaSource) error {
	return upsertMediaSource(ctx, d, src)
}

// ItemIDByCloudFile 查同一个云盘文件已经挂在哪个条目上。
//
// 同一部片经常在多个演员目录下各有一份 STRM，指向同一个
// (drive_id, cloud_file_id)。这些路径算出的条目 ID 可能不同（番号识别
// 不出来时按目录归并），upsertMediaSource 的去重会删掉其中一条片源，
// 另一个条目就变成「有卡片、有海报、没片源」的空壳。扫描时先按云盘
// 文件找已有条目，让两份 STRM 复用同一个条目 ID，就不会再互相顶掉。
func (d *DB) ItemIDByCloudFile(ctx context.Context, libraryID, driveID, fileID, itemType string) (string, error) {
	return itemIDByCloudFile(ctx, d, libraryID, driveID, fileID, itemType)
}

func (b *Batch) ItemIDByCloudFile(ctx context.Context, libraryID, driveID, fileID, itemType string) (string, error) {
	return itemIDByCloudFile(ctx, b.tx, libraryID, driveID, fileID, itemType)
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func itemIDByCloudFile(ctx context.Context, q rowQuerier, libraryID, driveID, fileID, itemType string) (string, error) {
	if fileID == "" {
		return "", nil
	}
	var id string
	// `cloud_file_id <> ''` 不能省：部分索引 idx_media_sources_cloud 要求查询
	// 显式带这个条件，否则会退化成扫本库该类型全部条目逐条探查。
	err := q.QueryRowContext(ctx, `
SELECT ms.item_id FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ? AND i.type = ? AND ms.drive_id = ? AND ms.cloud_file_id = ? AND ms.cloud_file_id <> ''
LIMIT 1`, libraryID, itemType, driveID, fileID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func upsertMediaSource(ctx context.Context, e execer, src *MediaSource) error {
	now := time.Now().Unix()

	// 重入库可能给同一路径算出新的 source ID（条目 ID 变化、目录改名等）。
	// 旧行随后会被 DELETE 再 INSERT，如果直接把 ingested_at 写成 now，
	// 同一个文件会再次进入入库通知队列——容器每次重启都会重发一批。
	// 先按路径（其次云盘文件 ID）取旧值，跨 ID 保留。
	ingestedAt, notifiedAt := now, int64(0)
	if prev, ok := previousNotifyState(ctx, e, src); ok {
		ingestedAt, notifiedAt = prev[0], prev[1]
	}

	// 被下面两处去重顶掉的旧片源所属条目。删掉旧片源后，这些条目可能已经
	// 没有任何片源，变成界面上点不开的空壳（合集/继续观看里也是死卡片），
	// 新片源写完后要顺手清掉它们。
	var replaced []string
	collectReplaced := func(query string, args ...any) {
		var agg sql.NullString
		if err := e.QueryRowContext(ctx, query, args...).Scan(&agg); err != nil || !agg.Valid {
			return
		}
		for _, id := range strings.Split(agg.String, ",") {
			if id != "" && id != src.ItemID {
				replaced = append(replaced, id)
			}
		}
	}

	// 同一路径最多只能有一条片源：STRM 被重新生成（file_id 变化）时，
	// 旧行必须先删掉，否则客户端会看到重复/失效的版本。
	if src.StrmPath != "" {
		collectReplaced(`SELECT group_concat(DISTINCT item_id) FROM media_sources WHERE strm_path = ? AND id <> ?`,
			src.StrmPath, src.ID)
		if _, err := e.ExecContext(ctx,
			`DELETE FROM media_sources WHERE strm_path = ? AND id <> ?`,
			src.StrmPath, src.ID,
		); err != nil {
			return err
		}
	}
	// 条目 ID 变化（目录改名、NFO 标题变化）会让 source ID 跟着变，
	// 但 (drive_id, cloud_file_id) 唯一索引仍指向旧行。先清掉旧行，
	// 否则 INSERT 会报 UNIQUE constraint failed，条目变成「有卡片没片源」。
	//
	// `cloud_file_id <> ''` 不能省：idx_media_sources_cloud 是部分索引，
	// 少了这个条件 SQLite 用不上它，每条片源都要全表扫 29 万行，全量扫描会退化成 O(n²)。
	if src.CloudFileID != "" {
		collectReplaced(`SELECT group_concat(DISTINCT item_id) FROM media_sources
WHERE drive_id = ? AND cloud_file_id = ? AND cloud_file_id <> '' AND id <> ?`,
			src.DriveID, src.CloudFileID, src.ID)
		if _, err := e.ExecContext(ctx,
			`DELETE FROM media_sources
WHERE drive_id = ? AND cloud_file_id = ? AND cloud_file_id <> '' AND id <> ?`,
			src.DriveID, src.CloudFileID, src.ID,
		); err != nil {
			return err
		}
	}

	_, err := e.ExecContext(ctx, `
INSERT INTO media_sources (
  id, item_id, strm_path, url, cloud, drive_id, cloud_file_id, sha1_etag,
  size, container, file_name, version_name, sort_rank,
  duration_ticks, probe_status, strm_mtime, strm_size, strm_ctime, meta_sig,
  ingested_at, notified_at, updated_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
  item_id = excluded.item_id,
  strm_path = excluded.strm_path,
  url = excluded.url,
  cloud = excluded.cloud,
  drive_id = excluded.drive_id,
  cloud_file_id = excluded.cloud_file_id,
  sha1_etag = excluded.sha1_etag,
  size = excluded.size,
  container = excluded.container,
  file_name = excluded.file_name,
  version_name = excluded.version_name,
  sort_rank = excluded.sort_rank,
  duration_ticks = MAX(excluded.duration_ticks, media_sources.duration_ticks),
  -- 探测结果只由 prober 更新，扫描不能把 done 重置成 none
  probe_status = CASE WHEN media_sources.probe_status = 'done'
                      THEN media_sources.probe_status ELSE excluded.probe_status END,
  strm_mtime = excluded.strm_mtime,
  strm_size = excluded.strm_size,
  strm_ctime = excluded.strm_ctime,
  meta_sig = excluded.meta_sig,
  -- ingested_at / notified_at 保留原值：重扫旧文件不能再次触发入库通知
  updated_at = excluded.updated_at`,
		src.ID, src.ItemID, src.StrmPath, src.URL, src.Cloud, src.DriveID, src.CloudFileID, src.SHA1ETag,
		src.Size, src.Container, src.FileName, src.VersionName, src.SortRank,
		src.DurationTicks, src.ProbeStatus, src.StrmMtime, src.StrmSize, src.StrmCTime, src.MetaSig,
		ingestedAt, notifiedAt, now,
	)
	if err != nil {
		return err
	}
	// 新片源已经落库，再清被顶掉的旧条目：还有别的片源（多版本）的留在原位；
	// 已经没有片源的空壳迁走播放进度后删除，避免界面残留点不开的死卡片。
	for _, id := range replaced {
		dropSourceReplacedItem(ctx, e, id, src.ItemID)
	}
	return nil
}

// dropSourceReplacedItem 清理片源被同路径/同云盘文件去重顶掉的旧条目。
// 仅当旧条目已无任何片源且类型是电影/单集时才删除；删前按「同类型、同剧集」
// 把旧条目的播放进度/收藏并到新条目（文件名重新解析、条目归并后进度不丢）。
// 空的季/剧交给扫描收尾与启动兜底清理，避免扫描中途删掉还没写到的季。
func dropSourceReplacedItem(ctx context.Context, e execer, oldID, newID string) {
	if oldID == "" || oldID == newID {
		return
	}
	var left int
	if err := e.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_sources WHERE item_id = ?`, oldID).Scan(&left); err != nil || left > 0 {
		return
	}
	var oldType, oldSeries string
	if err := e.QueryRowContext(ctx,
		`SELECT type, COALESCE(series_id, '') FROM items WHERE id = ?`, oldID).Scan(&oldType, &oldSeries); err != nil {
		return
	}
	if oldType != TypeMovie && oldType != TypeEpisode {
		return
	}
	if newID != "" {
		var newType, newSeries string
		if err := e.QueryRowContext(ctx,
			`SELECT type, COALESCE(series_id, '') FROM items WHERE id = ?`, newID).Scan(&newType, &newSeries); err == nil &&
			newType == oldType && (oldType != TypeEpisode || newSeries == oldSeries) {
			if err := movePlaystatesWith(ctx, e, oldID, newID); err != nil {
				return
			}
		}
	}
	_, _ = e.ExecContext(ctx, `DELETE FROM items WHERE id = ?`, oldID)
}

// previousNotifyState 在覆盖/删除旧片源前，按路径或云盘文件 ID 找到
// 同一文件的历史入库/通知状态。找不到返回 ok=false。
func previousNotifyState(ctx context.Context, e execer, src *MediaSource) ([2]int64, bool) {
	var ingested, notified int64
	if src.StrmPath != "" {
		err := e.QueryRowContext(ctx, `
SELECT ingested_at, notified_at FROM media_sources
WHERE strm_path = ? AND id <> ? LIMIT 1`, src.StrmPath, src.ID).Scan(&ingested, &notified)
		if err == nil {
			return [2]int64{ingested, notified}, true
		}
	}
	if src.CloudFileID != "" {
		err := e.QueryRowContext(ctx, `
SELECT ingested_at, notified_at FROM media_sources
WHERE drive_id = ? AND cloud_file_id = ? AND cloud_file_id <> '' AND id <> ? LIMIT 1`,
			src.DriveID, src.CloudFileID, src.ID).Scan(&ingested, &notified)
		if err == nil {
			return [2]int64{ingested, notified}, true
		}
	}
	return [2]int64{}, false
}

func (d *DB) ReplaceMediaStreams(ctx context.Context, sourceID string, streams []MediaStream) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := replaceMediaStreams(ctx, tx, sourceID, streams); err != nil {
		return err
	}
	return tx.Commit()
}

// SetProbeResult 记录探测状态和真实时长。
func (d *DB) SetProbeResult(ctx context.Context, sourceID, status string, durationTicks int64) error {
	return retryBusy(func() error {
		_, err := d.ExecContext(ctx, `
UPDATE media_sources SET probe_status = ?,
  duration_ticks = CASE WHEN ? > 0 THEN ? ELSE duration_ticks END,
  updated_at = ?
WHERE id = ?`, status, durationTicks, durationTicks, time.Now().Unix(), sourceID)
		return err
	})
}

// FillItemRuntimeFromSources 用已探测到的片源时长回填条目时长。
// items.run_time_ticks 是客户端画进度条、以及 95% 完成判定用的；
// 只补空值，不覆盖刮削出来的值，避免和 TMDB 数据来回打架。
// 多版本（1080p/2160p）取最大值，保证先后探测不会让时长来回跳。
func (d *DB) FillItemRuntimeFromSources(ctx context.Context, itemID string) error {
	return fillItemRuntimeFromSources(ctx, d, itemID)
}

func fillItemRuntimeFromSources(ctx context.Context, e execer, itemID string) error {
	_, err := e.ExecContext(ctx, `
UPDATE items SET run_time_ticks = (
  SELECT MAX(ms.duration_ticks) FROM media_sources ms
  WHERE ms.item_id = items.id AND ms.probe_status = 'done' AND ms.duration_ticks > 0
)
WHERE id = ? AND run_time_ticks = 0
  AND EXISTS (
    SELECT 1 FROM media_sources ms
    WHERE ms.item_id = items.id AND ms.probe_status = 'done' AND ms.duration_ticks > 0
  )`, itemID)
	return err
}

// SaveProbeSuccess 把一次成功探测的轨道、状态和条目时长放在同一个事务里写。
// 8 个探测 worker 并发时，分开提交会频繁争 SQLite 写锁。
func (d *DB) SaveProbeSuccess(ctx context.Context, sourceID, itemID string, streams []MediaStream, durationTicks int64) error {
	return retryBusy(func() error {
		return d.saveProbeSuccess(ctx, sourceID, itemID, streams, durationTicks)
	})
}

func (d *DB) saveProbeSuccess(ctx context.Context, sourceID, itemID string, streams []MediaStream, durationTicks int64) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceMediaStreams(ctx, tx, sourceID, streams); err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `
UPDATE media_sources SET probe_status = 'done',
  duration_ticks = CASE WHEN ? > 0 THEN ? ELSE duration_ticks END,
  updated_at = ?
WHERE id = ?`, durationTicks, durationTicks, now, sourceID); err != nil {
		return err
	}
	// 轨道/时长有更新时刷新条目探测时间，让 DateModified 变化，
	// 客户端（SenPlayer 等）缓存失效后重新拉取完整媒体信息。
	if _, err := tx.ExecContext(ctx, `UPDATE items SET probed_at = ? WHERE id = ?`, now, itemID); err != nil {
		return err
	}
	if durationTicks > 0 {
		if err := fillItemRuntimeFromSources(ctx, tx, itemID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func replaceMediaStreams(ctx context.Context, e execer, sourceID string, streams []MediaStream) error {
	if _, err := e.ExecContext(ctx, `DELETE FROM media_streams WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	for _, s := range streams {
		if _, err := e.ExecContext(ctx, `
INSERT INTO media_streams (
  source_id, stream_index, type, codec, width, height, bit_rate, bit_depth, channels,
  frame_rate, language, title, video_range, profile, level, aspect_ratio, is_interlaced,
  color_primaries, color_transfer, color_space, pixel_format, sample_rate, channel_layout,
  is_default, is_forced,
  dv_version_major, dv_version_minor, dv_profile, dv_level, rpu_present_flag,
  el_present_flag, bl_present_flag, dv_bl_signal_compatibility_id, hdr10_plus_present
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			sourceID, s.Index, s.Type, s.Codec, s.Width, s.Height, s.BitRate, s.BitDepth, s.Channels,
			s.FrameRate, s.Language, s.Title, s.VideoRange, s.Profile, s.Level, s.AspectRatio,
			boolToInt(s.IsInterlaced), s.ColorPrimaries, s.ColorTransfer, s.ColorSpace,
			s.PixelFormat, s.SampleRate, s.ChannelLayout, boolToInt(s.IsDefault), boolToInt(s.IsForced),
			s.DvVersionMajor, s.DvVersionMinor, s.DvProfile, s.DvLevel, s.RpuPresentFlag,
			s.ElPresentFlag, s.BlPresentFlag, s.DvBlSignalCompatibilityID, boolToInt(s.Hdr10PlusPresent),
		); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) MediaSourcesByItem(ctx context.Context, itemID string) ([]*MediaSource, error) {
	rows, err := d.QueryContext(ctx, `
SELECT id, item_id, strm_path, url, cloud, drive_id, cloud_file_id, sha1_etag,
       size, container, file_name, version_name, sort_rank,
       duration_ticks, probe_status, strm_mtime, strm_size, strm_ctime, meta_sig, updated_at
FROM media_sources WHERE item_id = ? ORDER BY sort_rank, size DESC, id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaSource, 0, 2)
	for rows.Next() {
		var (
			s   MediaSource
			upd int64
		)
		if err := rows.Scan(
			&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
			&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
			&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
		); err != nil {
			return nil, err
		}
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}

// MediaSourcesByItems 批量查询片源，按 item_id 分组，用于列表接口
// 一次性补齐 MediaSources / MediaSourceCount。
func (d *DB) MediaSourcesByItems(ctx context.Context, itemIDs []string) (map[string][]*MediaSource, error) {
	out := make(map[string][]*MediaSource, len(itemIDs))
	if len(itemIDs) == 0 {
		return out, nil
	}

	// 列表一次可能传上千个 ID，按 400 一批避免 SQLite 变量数上限。
	const chunk = 400
	for start := 0; start < len(itemIDs); start += chunk {
		end := start + chunk
		if end > len(itemIDs) {
			end = len(itemIDs)
		}
		part := itemIDs[start:end]
		args := make([]any, 0, len(part))
		for _, id := range part {
			args = append(args, id)
		}
		rows, err := d.QueryContext(ctx, `
SELECT id, item_id, strm_path, url, cloud, drive_id, cloud_file_id, sha1_etag,
       size, container, file_name, version_name, sort_rank,
       duration_ticks, probe_status, strm_mtime, strm_size, strm_ctime, meta_sig, updated_at
FROM media_sources WHERE item_id IN (`+placeholders(len(part))+`)
ORDER BY item_id, sort_rank, size DESC, id`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				s   MediaSource
				upd int64
			)
			if err := rows.Scan(
				&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
				&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
				&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
			); err != nil {
				return nil, err
			}
			s.UpdatedAt = time.Unix(upd, 0)
			out[s.ItemID] = append(out[s.ItemID], &s)
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (d *DB) GetMediaSource(ctx context.Context, id string) (*MediaSource, error) {
	var (
		s   MediaSource
		upd int64
	)
	err := d.QueryRowContext(ctx, `
SELECT id, item_id, strm_path, url, cloud, drive_id, cloud_file_id, sha1_etag,
       size, container, file_name, version_name, sort_rank,
       duration_ticks, probe_status, strm_mtime, strm_size, strm_ctime, meta_sig, updated_at
FROM media_sources WHERE id = ?`, id).Scan(
		&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
		&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
		&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.UpdatedAt = time.Unix(upd, 0)
	return &s, nil
}

func (d *DB) MediaStreamsBySource(ctx context.Context, sourceID string) ([]*MediaStream, error) {
	rows, err := d.QueryContext(ctx, `
SELECT source_id, stream_index, type, codec, width, height, bit_rate, bit_depth, channels,
       frame_rate, language, title, video_range, profile, level, aspect_ratio, is_interlaced,
       color_primaries, color_transfer, color_space, pixel_format, sample_rate, channel_layout,
       is_default, is_forced,
       dv_version_major, dv_version_minor, dv_profile, dv_level, rpu_present_flag,
       el_present_flag, bl_present_flag, dv_bl_signal_compatibility_id, hdr10_plus_present
FROM media_streams WHERE source_id = ? ORDER BY stream_index`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaStream, 0, 4)
	for rows.Next() {
		s, err := scanMediaStream(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MediaStreamsBySources 批量取多个片源的轨道，按 source_id 分组。
// 列表响应靠它一次查出全部轨道，避免逐条片源各发一条 SQL。
func (d *DB) MediaStreamsBySources(ctx context.Context, sourceIDs []string) (map[string][]*MediaStream, error) {
	out := make(map[string][]*MediaStream, len(sourceIDs))
	const chunk = 400 // 分块，避免一条 SQL 里绑上千个变量
	for start := 0; start < len(sourceIDs); start += chunk {
		end := start + chunk
		if end > len(sourceIDs) {
			end = len(sourceIDs)
		}
		part := sourceIDs[start:end]
		marks := make([]string, len(part))
		args := make([]any, len(part))
		for i, id := range part {
			marks[i] = "?"
			args[i] = id
		}
		rows, err := d.QueryContext(ctx, `
SELECT source_id, stream_index, type, codec, width, height, bit_rate, bit_depth, channels,
       frame_rate, language, title, video_range, profile, level, aspect_ratio, is_interlaced,
       color_primaries, color_transfer, color_space, pixel_format, sample_rate, channel_layout,
       is_default, is_forced,
       dv_version_major, dv_version_minor, dv_profile, dv_level, rpu_present_flag,
       el_present_flag, bl_present_flag, dv_bl_signal_compatibility_id, hdr10_plus_present
FROM media_streams WHERE source_id IN (`+strings.Join(marks, ",")+`)
ORDER BY source_id, stream_index`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanMediaStream(rows)
			if err != nil {
				return nil, err
			}
			out[s.SourceID] = append(out[s.SourceID], s)
		}
		err = rows.Err()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// scanMediaStream 读一行 media_streams；列顺序与上面的 SELECT 保持一致。
func scanMediaStream(rows *sql.Rows) (*MediaStream, error) {
	var (
		s                                  MediaStream
		interlaced, def, forced, hdr10Plus int
	)
	if err := rows.Scan(
		&s.SourceID, &s.Index, &s.Type, &s.Codec, &s.Width, &s.Height, &s.BitRate,
		&s.BitDepth, &s.Channels, &s.FrameRate, &s.Language, &s.Title, &s.VideoRange,
		&s.Profile, &s.Level, &s.AspectRatio, &interlaced, &s.ColorPrimaries,
		&s.ColorTransfer, &s.ColorSpace, &s.PixelFormat, &s.SampleRate, &s.ChannelLayout,
		&def, &forced,
		&s.DvVersionMajor, &s.DvVersionMinor, &s.DvProfile, &s.DvLevel, &s.RpuPresentFlag,
		&s.ElPresentFlag, &s.BlPresentFlag, &s.DvBlSignalCompatibilityID, &hdr10Plus,
	); err != nil {
		return nil, err
	}
	s.IsInterlaced = interlaced != 0
	s.IsDefault = def != 0
	s.IsForced = forced != 0
	s.Hdr10PlusPresent = hdr10Plus != 0
	return &s, nil
}

// SourceStub 是快速扫描用的片源摘要：只保留判断文件是否变化所需的字段。
type SourceStub struct {
	MTime   int64
	Size    int64
	CTime   int64
	MetaSig string
}

// SourceSnapshot 返回某库已有片源的 strm_path -> mtime/size。
// 快速扫描用它跳过未变化的 .strm，避免重新解析和写库。
func (d *DB) SourceSnapshot(ctx context.Context, libraryID string) (map[string]SourceStub, error) {
	rows, err := d.QueryContext(ctx, `
SELECT ms.strm_path, ms.strm_mtime, ms.strm_size, COALESCE(ms.strm_ctime, 0), COALESCE(ms.meta_sig, '')
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ?`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]SourceStub, 4096)
	for rows.Next() {
		var path string
		var stub SourceStub
		if err := rows.Scan(&path, &stub.MTime, &stub.Size, &stub.CTime, &stub.MetaSig); err != nil {
			return nil, err
		}
		out[path] = stub
	}
	return out, rows.Err()
}

// PathHash 把 STRM 路径压成 64 位哈希，供快速扫描的快照 map 使用。
// FNV-1a 足够快；100 万条路径的碰撞概率可以忽略。
func PathHash(s string) uint64 {
	const (
		offset = 1469598103934665603
		prime  = 1099511628211
	)
	h := uint64(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime
	}
	return h
}

// SourceSnapshotHashed 和 SourceSnapshot 一样，但 key 是路径哈希。
// 100 万条时字符串 map 约 100–200MB，哈希 map 约 40–50MB。
func (d *DB) SourceSnapshotHashed(ctx context.Context, libraryID string) (map[uint64]SourceStub, error) {
	rows, err := d.QueryContext(ctx, `
SELECT ms.strm_path, ms.strm_mtime, ms.strm_size, COALESCE(ms.strm_ctime, 0), COALESCE(ms.meta_sig, '')
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ?`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[uint64]SourceStub, 4096)
	for rows.Next() {
		var path string
		var stub SourceStub
		if err := rows.Scan(&path, &stub.MTime, &stub.Size, &stub.CTime, &stub.MetaSig); err != nil {
			return nil, err
		}
		out[PathHash(path)] = stub
	}
	return out, rows.Err()
}

// SourceCTime 是一次 ctime 回填项。
type SourceCTime struct {
	Path  string
	CTime int64
}

// BackfillSourceCTimes 把旧库里 strm_ctime = 0 的片源补上当前 ctime。
// 只更新仍为 0 的行，正常扫描写过的片源不会被覆盖。
// 分块提交，避免 29 万条旧片源一次性持有写锁。
func (d *DB) BackfillSourceCTimes(ctx context.Context, pairs []SourceCTime) (int64, error) {
	const chunk = 2000
	var total int64
	for start := 0; start < len(pairs); start += chunk {
		end := start + chunk
		if end > len(pairs) {
			end = len(pairs)
		}
		n, err := d.backfillSourceCTimeChunk(ctx, pairs[start:end])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// backfillSourceCTimeChunk 更新单批片源的 ctime，事务与语句都在本函数内关闭。
func (d *DB) backfillSourceCTimeChunk(ctx context.Context, pairs []SourceCTime) (int64, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE media_sources SET strm_ctime = ? WHERE strm_path = ? AND strm_ctime = 0`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	var n int64
	for _, p := range pairs {
		res, err := stmt.ExecContext(ctx, p.CTime, p.Path)
		if err != nil {
			return 0, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n += k
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// ForEachSourcePath 流式遍历某个库的片源路径，避免一次性加载全部路径。
func (d *DB) ForEachSourcePath(ctx context.Context, libraryID string, fn func(string) error) error {
	rows, err := d.QueryContext(ctx, `
SELECT ms.strm_path
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.library_id = ?`, libraryID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		if err := fn(path); err != nil {
			return err
		}
	}
	return rows.Err()
}

// SourcesForProbeWarmup 返回需要后台预热探测的片源。
//
//   - favoriteOnly=true：收藏的电影/单集，以及收藏剧集下的单集（最可能点开的内容）
//   - favoriteOnly=false 且 since>0：最近新增或有观看进度的片源
//   - favoriteOnly=false 且 since<=0：全库未探测片源（用于整库提取）
//
// 只挑 probe_status='none' 的，探测过的不会重复。
// mode: favorites（收藏）/ watching（收藏+在追）/ watching_recent（收藏+在追+最近入库，since 有效）/ recent（最近新增）/ all（全库）。
// MediaStreamLanguages 聚合库内出现过的音轨/字幕语言，供 /Items/Filters2。
// libraryIDs 为空表示全部库。
func (d *DB) MediaStreamLanguages(ctx context.Context, libraryIDs []string) (audio, subtitle []string, err error) {
	join := `FROM media_streams ms
JOIN media_sources src ON src.id = ms.source_id
JOIN items i ON i.id = src.item_id`
	var args []any
	where := ` WHERE ms.language <> ''`
	if len(libraryIDs) > 0 {
		where += ` AND i.library_id IN (` + placeholders(len(libraryIDs)) + `)`
		args = toAnyArgs(libraryIDs)
	}
	for _, typ := range []string{"Audio", "Subtitle"} {
		out, qerr := d.mediaStreamLanguagesForType(ctx, join, where, args, typ)
		if qerr != nil {
			return nil, nil, qerr
		}
		if typ == "Audio" {
			audio = out
		} else {
			subtitle = out
		}
	}
	return audio, subtitle, nil
}

// mediaStreamLanguagesForType 查询单种轨道类型出现过的语言。
func (d *DB) mediaStreamLanguagesForType(ctx context.Context, join, where string, args []any, typ string) ([]string, error) {
	queryArgs := append(append([]any{}, args...), typ)
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT lower(ms.language) AS lang `+join+where+
		` AND ms.type = ? ORDER BY lang`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, 8)
	for rows.Next() {
		var lang string
		if err := rows.Scan(&lang); err != nil {
			return nil, err
		}
		out = append(out, lang)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SourcesMissingRuntime 取「条目没有时长、片源还没探测成功」的片源，
// 供后台低速补齐用。冷门老剧从来没人点开，warmup 的 scope 覆盖不到，
// 它们的时长会一直是 0，已看判定和进度条都受影响。
func (d *DB) SourcesMissingRuntime(ctx context.Context, limit int) ([]*MediaSource, error) {
	if limit <= 0 {
		limit = 5
	}
	q := `
SELECT ms.id, ms.item_id, ms.strm_path, ms.url, ms.cloud, ms.drive_id, ms.cloud_file_id, ms.sha1_etag,
       ms.size, ms.container, ms.file_name, ms.version_name, ms.sort_rank,
       ms.duration_ticks, ms.probe_status, ms.strm_mtime, ms.strm_size, ms.strm_ctime, ms.meta_sig, ms.updated_at
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE (i.run_time_ticks IS NULL OR i.run_time_ticks = 0)
  AND ms.url <> ''
  AND (ms.probe_status <> 'done'
       -- 探测成功但没有时长（HLS/TS 等）：7 天后重探一次，不能永远卡在 done
       OR (ms.duration_ticks = 0 AND ms.updated_at < strftime('%s','now') - 7*86400))
ORDER BY i.created_at DESC
LIMIT ?`
	rows, err := d.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaSource, 0, limit)
	for rows.Next() {
		var (
			s   MediaSource
			upd int64
		)
		if err := rows.Scan(
			&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
			&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
			&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
		); err != nil {
			return nil, err
		}
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}

// probeRetryableSQL 是后台探测/预热可选的片源条件：从未探测过的，以及
// 失败超过 24 小时可以再试一次的（失败时间记在 updated_at）。
const probeRetryableSQL = `((ms.probe_status = 'none' OR (ms.probe_status = 'failed' AND ms.updated_at < strftime('%s','now') - 86400)) AND ms.url <> '')`

func (d *DB) SourcesForProbeWarmup(ctx context.Context, since int64, limit int, mode string) ([]*MediaSource, error) {
	if limit <= 0 {
		limit = 50
	}

	where := probeRetryableSQL
	args := make([]any, 0, 2)
	switch strings.ToLower(mode) {
	case "all":
		// 全库，不加过滤
	case "recent":
		if since > 0 {
			where += ` AND (i.created_at >= ?
      OR EXISTS (SELECT 1 FROM playstates p
                 WHERE p.item_id = i.id AND p.position_ticks > 0))`
			args = append(args, since)
		}
	default: // favorites / watching / watching_recent
		union, unionArgs := d.probeScopeUnion(ctx, mode, since)
		if union == "" {
			return []*MediaSource{}, nil
		}
		where += " AND ms.id IN (" + union + ")"
		args = append(args, unionArgs...)
	}

	q := `
SELECT ms.id, ms.item_id, ms.strm_path, ms.url, ms.cloud, ms.drive_id, ms.cloud_file_id, ms.sha1_etag,
       ms.size, ms.container, ms.file_name, ms.version_name, ms.sort_rank,
       ms.duration_ticks, ms.probe_status, ms.strm_mtime, ms.strm_size, ms.strm_ctime, ms.meta_sig, ms.updated_at
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE ` + where + `
ORDER BY i.created_at DESC
LIMIT ?`
	args = append(args, limit)

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaSource, 0, limit)
	for rows.Next() {
		var (
			s   MediaSource
			upd int64
		)
		if err := rows.Scan(
			&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
			&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
			&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
		); err != nil {
			return nil, err
		}
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}

// SourcesDoViReprobe 取「已经探测过、但杜比视界元数据还是旧格式 / 被误判」的片源，
// 供后台低速重探一次，拿到 DOVI 配置记录里的 profile/flag，
// 这样 VideoRangeType / VideoDoViTitle 才能按 Jellyfin 的细分类型返回。
//
// 候选分两类：
//  1. video_range 还是 DoVi 但 dv_profile = 0（旧格式探测记录）；
//  2. 早年 ffprobe 没给 DOVI 记录时被误判成 HDR10/HLG/SDR 的 DV 片源
//     （dv_profile 仍为 0，文件名带 DoVi / DV / P5 等线索）。
//
// SQL 只做粗筛，最终交给 dovi.ParseNameHint 精确判断，避免 %DV% 误伤 DVDRip。
func (d *DB) SourcesDoViReprobe(ctx context.Context, limit int) ([]*MediaSource, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := d.QueryContext(ctx, `
SELECT ms.id, ms.item_id, ms.strm_path, ms.url, ms.cloud, ms.drive_id, ms.cloud_file_id, ms.sha1_etag,
       ms.size, ms.container, ms.file_name, ms.version_name, ms.sort_rank,
       ms.duration_ticks, ms.probe_status, ms.strm_mtime, ms.strm_size, ms.strm_ctime, ms.meta_sig, ms.updated_at,
       EXISTS (
         SELECT 1 FROM media_streams st2
         WHERE st2.source_id = ms.id AND st2.type = 'Video'
           AND upper(st2.video_range) LIKE '%DOVI%' AND st2.dv_profile = 0
       ) AS legacy
FROM media_sources ms
WHERE ms.probe_status = 'done' AND ms.url <> ''
  AND EXISTS (
    SELECT 1 FROM media_streams st
    WHERE st.source_id = ms.id AND st.type = 'Video'
      AND st.dv_profile = 0
      AND ( upper(st.video_range) LIKE '%DOVI%'
            OR upper(st.video_range) IN ('HDR','HDR10','HDR10+','HDR10PLUS','HLG','SDR','') )
  )
  AND (
    EXISTS (
      SELECT 1 FROM media_streams st2
      WHERE st2.source_id = ms.id AND st2.type = 'Video'
        AND upper(st2.video_range) LIKE '%DOVI%' AND st2.dv_profile = 0
    )
    OR ms.file_name LIKE '%DOVI%' OR ms.version_name LIKE '%DOVI%'
    OR ms.file_name LIKE '%DOLBY%VISION%' OR ms.version_name LIKE '%DOLBY%VISION%'
    OR ms.file_name LIKE '%.DV.%' OR ms.version_name LIKE '%.DV.%'
    OR ms.file_name LIKE '%.DV %' OR ms.version_name LIKE '%.DV %'
    OR ms.file_name LIKE '% DV %' OR ms.version_name LIKE '% DV %'
    OR ms.file_name LIKE '%[DV]%' OR ms.version_name LIKE '%[DV]%'
    OR ms.file_name LIKE '%杜比视界%' OR ms.version_name LIKE '%杜比视界%'
  )
ORDER BY ms.updated_at ASC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaSource, 0, limit)
	for rows.Next() {
		var (
			s      MediaSource
			upd    int64
			legacy int
		)
		if err := rows.Scan(
			&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
			&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
			&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
			&legacy,
		); err != nil {
			return nil, err
		}
		if legacy == 0 && !dovi.ParseNameHint(s.FileName, s.VersionName).DoVi {
			continue
		}
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}

// ProbePendingTotal 只统计待探测片源总数。
// 全量探测进度轮询/完成判断只需要总数，不再顺带跑收藏/在追的聚合查询。
func (d *DB) ProbePendingTotal(ctx context.Context) int {
	var total int
	_ = d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM media_sources WHERE probe_status = 'none' AND url <> ''`,
	).Scan(&total)
	return total
}

// ProbePendingCounts 返回待探测片源总数，以及收藏、收藏+在追、收藏+在追+最近入库范围的数量。
// since 是「最近入库」的起始时间；<=0 时该范围退化为收藏+在追。
func (d *DB) ProbePendingCounts(ctx context.Context, since int64) (total, favorites, watching, watchingRecent int) {
	_ = d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM media_sources WHERE probe_status = 'none' AND url <> ''`,
	).Scan(&total)

	if u, args := d.probeScopeUnion(ctx, "favorites", 0); u != "" {
		_ = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+u+`)`, args...).Scan(&favorites)
	}
	if u, args := d.probeScopeUnion(ctx, "watching", 0); u != "" {
		_ = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+u+`)`, args...).Scan(&watching)
	}
	if u, args := d.probeScopeUnion(ctx, "watching_recent", since); u != "" {
		_ = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+u+`)`, args...).Scan(&watchingRecent)
	}
	return total, favorites, watching, watchingRecent
}

// favoriteIDs 返回收藏的条目 ID 和收藏的剧集 ID（收藏数据量很小）。
func (d *DB) favoriteIDs(ctx context.Context) (items, series []string, err error) {
	rows, err := d.QueryContext(ctx, `
SELECT p.item_id, i.type FROM playstates p
JOIN items i ON i.id = p.item_id
WHERE p.is_favorite = 1`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, typ string
		if err := rows.Scan(&id, &typ); err != nil {
			return nil, nil, err
		}
		if typ == TypeSeries {
			series = append(series, id)
		} else {
			items = append(items, id)
		}
	}
	return items, series, rows.Err()
}

// activeSeriesIDs 返回最近在看的剧集：任一单集有未看完进度且最近更新过。
// 「一直在看一个剧」就把整部剧的剩余单集都加入预热。
func (d *DB) activeSeriesIDs(ctx context.Context, since int64) ([]string, error) {
	return d.activeSeriesIDsSince(ctx, since, 0)
}

// activeSeriesIDsSince 只返回最近看到指定进度的剧。
// 片头片尾回填用它实现「老剧先看 10 分钟才提取」。
func (d *DB) activeSeriesIDsSince(ctx context.Context, since, minPositionTicks int64) ([]string, error) {
	rows, err := d.QueryContext(ctx, `
SELECT DISTINCT e.series_id FROM playstates p
JOIN items e ON e.id = p.item_id
WHERE e.type = 'Episode' AND e.series_id <> ''
  AND p.position_ticks >= ? AND p.updated_at >= ?`, minPositionTicks, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// probeScopeUnion 生成「预热范围」的片源 ID UNION 子查询。
// 所有分支都从很小的收藏/在追/最近入库集合出发走索引，避免扫描 29 万片源。
// mode: favorites / watching / watching_recent；since 用于 watching_recent 的
// 最近入库时间下限。
func (d *DB) probeScopeUnion(ctx context.Context, mode string, since int64) (string, []any) {
	items, series, err := d.favoriteIDs(ctx)
	var parts []string
	var args []any
	if err == nil {
		if len(items) > 0 {
			parts = append(parts, `SELECT ms.id FROM media_sources ms
WHERE `+probeRetryableSQL+`
  AND ms.item_id IN (`+placeholders(len(items))+`)`)
			for _, id := range items {
				args = append(args, id)
			}
		}
		if len(series) > 0 {
			parts = append(parts, `SELECT ms.id FROM media_sources ms
JOIN items e ON e.id = ms.item_id
WHERE `+probeRetryableSQL+`
  AND e.type = 'Episode' AND e.series_id IN (`+placeholders(len(series))+`)`)
			for _, id := range series {
				args = append(args, id)
			}
		}
	}

	if strings.EqualFold(mode, "watching") || strings.EqualFold(mode, "watching_recent") {
		active, aerr := d.activeSeriesIDs(ctx, time.Now().Add(-14*24*time.Hour).Unix())
		if aerr == nil && len(active) > 0 {
			parts = append(parts, `SELECT ms.id FROM media_sources ms
JOIN items e ON e.id = ms.item_id
WHERE `+probeRetryableSQL+`
  AND e.type = 'Episode' AND e.series_id IN (`+placeholders(len(active))+`)`)
			for _, id := range active {
				args = append(args, id)
			}
		}
	}

	// 最近入库分支只取 probe_status='none'，命中部分索引 idx_media_sources_ingested_pending；
	// 刚失败的不急着重试（24 小时后走别的分支重试）。
	if strings.EqualFold(mode, "watching_recent") && since > 0 {
		parts = append(parts, `SELECT ms.id FROM media_sources ms INDEXED BY idx_media_sources_ingested_pending
WHERE ms.probe_status = 'none' AND ms.ingested_at > 0 AND ms.ingested_at >= ? AND ms.url <> ''`)
		args = append(args, since)
	}

	return strings.Join(parts, " UNION "), args
}

// SourcesRecentIngest 取最近入库且还没探测过的片源，供入库探测兜底扫描。
// 只取 probe_status='none'，走部分索引 idx_media_sources_ingested_pending。
func (d *DB) SourcesRecentIngest(ctx context.Context, since int64, limit int) ([]*MediaSource, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := d.QueryContext(ctx, `
SELECT ms.id, ms.item_id, ms.url, ms.duration_ticks, ms.probe_status, ms.updated_at
FROM media_sources ms INDEXED BY idx_media_sources_ingested_pending
WHERE ms.probe_status = 'none' AND ms.ingested_at > 0 AND ms.ingested_at >= ? AND ms.url <> ''
ORDER BY ms.ingested_at DESC
LIMIT ?`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaSource, 0, 32)
	for rows.Next() {
		var (
			s   MediaSource
			upd int64
		)
		if err := rows.Scan(&s.ID, &s.ItemID, &s.URL, &s.DurationTicks, &s.ProbeStatus, &upd); err != nil {
			return nil, err
		}
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}

// MediaSourcesForItemTree 返回条目本身及其子树（季/单集）的片源。
// 刷新剧集或季时，片源实际挂在单集上，需要一次性取回来。
func (d *DB) MediaSourcesForItemTree(ctx context.Context, itemID string) ([]*MediaSource, error) {
	rows, err := d.QueryContext(ctx, `
SELECT ms.id, ms.item_id, ms.strm_path, ms.url, ms.cloud, ms.drive_id, ms.cloud_file_id, ms.sha1_etag,
       ms.size, ms.container, ms.file_name, ms.version_name, ms.sort_rank,
       ms.duration_ticks, ms.probe_status, ms.strm_mtime, ms.strm_size, ms.strm_ctime, ms.meta_sig, ms.updated_at
FROM media_sources ms
JOIN items i ON i.id = ms.item_id
WHERE i.id = ? OR i.series_id = ? OR i.parent_id = ?
ORDER BY ms.sort_rank, ms.size DESC, ms.id`, itemID, itemID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]*MediaSource, 0, 4)
	for rows.Next() {
		var (
			s   MediaSource
			upd int64
		)
		if err := rows.Scan(
			&s.ID, &s.ItemID, &s.StrmPath, &s.URL, &s.Cloud, &s.DriveID, &s.CloudFileID,
			&s.SHA1ETag, &s.Size, &s.Container, &s.FileName, &s.VersionName, &s.SortRank,
			&s.DurationTicks, &s.ProbeStatus, &s.StrmMtime, &s.StrmSize, &s.StrmCTime, &s.MetaSig, &upd,
		); err != nil {
			return nil, err
		}
		s.UpdatedAt = time.Unix(upd, 0)
		out = append(out, &s)
	}
	return out, rows.Err()
}
