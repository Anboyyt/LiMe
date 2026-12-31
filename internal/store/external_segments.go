package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// 外部片头片尾数据源。source 字段写入 media_segments，方便和章节/指纹区分。
const (
	SegmentSourceTheIntroDB = "theintrodb"

	ExternalStatusFound = "found"
	ExternalStatusNone  = "none"
	ExternalStatusError = "error"
)

// ExternalCheck 记录某个条目在某外部数据源上的查询结果与过期时间。
type ExternalCheck struct {
	ItemID    string
	Provider  string
	Status    string
	CheckedAt int64
	ExpiresAt int64
}

func (d *DB) GetExternalCheck(ctx context.Context, itemID, provider string) (*ExternalCheck, error) {
	if itemID == "" || provider == "" {
		return nil, nil
	}
	var c ExternalCheck
	err := d.QueryRowContext(ctx, `
SELECT item_id, provider, status, checked_at, expires_at
FROM segment_external_checks WHERE item_id = ? AND provider = ?`, itemID, provider).
		Scan(&c.ItemID, &c.Provider, &c.Status, &c.CheckedAt, &c.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (d *DB) SetExternalCheck(ctx context.Context, c ExternalCheck) error {
	if c.ItemID == "" || c.Provider == "" || c.Status == "" {
		return nil
	}
	if c.CheckedAt == 0 {
		c.CheckedAt = time.Now().Unix()
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO segment_external_checks (item_id, provider, status, checked_at, expires_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(item_id, provider) DO UPDATE SET
  status = excluded.status,
  checked_at = excluded.checked_at,
  expires_at = excluded.expires_at`,
		c.ItemID, c.Provider, c.Status, c.CheckedAt, c.ExpiresAt)
	return err
}

// ApplyExternalSegments 写入外部数据源的片段，保留手动标记；已有其他来源
// （章节/指纹/其他外部源）时不覆盖，返回 false 让调用方保持原结果。
// 同一来源再次写入时先替换旧的外部片段。
func (d *DB) ApplyExternalSegments(ctx context.Context, itemID string, segs []MediaSegment, provider, note string) (bool, error) {
	if itemID == "" || provider == "" {
		return false, nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `SELECT source, type FROM media_segments WHERE item_id = ?`, itemID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	manualTypes := make(map[string]bool, 2)
	for rows.Next() {
		var src, typ string
		if err := rows.Scan(&src, &typ); err != nil {
			return false, err
		}
		if src == "manual" {
			manualTypes[typ] = true
			continue
		}
		if src != provider {
			// 已有章节/指纹结果，外部数据不覆盖，避免把更贴近本文件的标记换掉。
			return false, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM media_segments WHERE item_id = ? AND source = ?`, itemID, provider); err != nil {
		return false, err
	}
	now := time.Now().Unix()
	for i := range segs {
		s := segs[i]
		if s.Type == "" || s.StartTicks < 0 || s.EndTicks <= s.StartTicks {
			continue
		}
		if manualTypes[s.Type] {
			continue
		}
		conf := s.Confidence
		if conf <= 0 {
			conf = 0.9
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO media_segments (id, item_id, type, start_ticks, end_ticks, source, confidence, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			segmentID(itemID, s.Type, s.StartTicks), itemID, s.Type,
			s.StartTicks, s.EndTicks, provider, conf, now, now); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO segment_analysis (item_id, status, method, note, updated_at)
VALUES (?, 'done', ?, ?, ?)
ON CONFLICT(item_id) DO UPDATE SET status = 'done', method = excluded.method,
  note = excluded.note, updated_at = excluded.updated_at`,
		itemID, provider, note, now); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SeasonEpisodesNeedingExternal 返回某季里还值得查外部库的集（按中心集附近优先）。
// 已有非该来源片段、或外部查询记录还在有效期内、或没有片源的集都会跳过，
// 放在一条 SQL 里避免每次预取都逐条查三张表。
func (d *DB) SeasonEpisodesNeedingExternal(ctx context.Context, seriesID string, season int, provider string, now int64, center int, limit int) ([]string, error) {
	if seriesID == "" || season < 0 || provider == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 40
	}
	if limit > 60 {
		limit = 60
	}
	rows, err := d.QueryContext(ctx, `
SELECT e.id
FROM items e
WHERE e.type = 'Episode' AND e.series_id = ? AND e.parent_index_number = ?
  AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = e.id AND ms.url <> '')
  AND NOT EXISTS (
    SELECT 1 FROM media_segments m
    WHERE m.item_id = e.id AND m.source <> ?
  )
  AND NOT EXISTS (
    SELECT 1 FROM segment_external_checks c
    WHERE c.item_id = e.id AND c.provider = ?
      AND (c.expires_at = 0 OR c.expires_at > ?)
  )
ORDER BY ABS(e.index_number - ?), e.index_number
LIMIT ?`, seriesID, season, provider, provider, now, center, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SeasonSegmentCoverage 返回一季可播放集总数，以及已经有 Intro/Outro 的集数。
func (d *DB) SeasonSegmentCoverage(ctx context.Context, seriesID string, season int) (total, covered int, err error) {
	err = d.QueryRowContext(ctx, `
SELECT COUNT(*),
       COALESCE(SUM(CASE WHEN EXISTS (
         SELECT 1 FROM media_segments m
         WHERE m.item_id = e.id AND m.type IN ('Intro', 'Outro')
       ) THEN 1 ELSE 0 END), 0)
FROM items e
WHERE e.type = 'Episode' AND e.series_id = ? AND e.parent_index_number = ?
  AND EXISTS (SELECT 1 FROM media_sources ms WHERE ms.item_id = e.id AND ms.url <> '')`,
		seriesID, season).Scan(&total, &covered)
	return total, covered, err
}
