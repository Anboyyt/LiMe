package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// LibrarySegmentRule 是某个媒体库对片头片尾的覆盖规则。
// nil ExtractEnabled 表示跟随全局 segment_extract。
type LibrarySegmentRule struct {
	LibraryID string
	// ExtractEnabled: nil=跟随全局，false=不参与自动提取，true=参与。
	ExtractEnabled *bool

	IntroMode string // auto / fixed / off
	// 自动模式下的边界偏移，正数往后，负数往前。
	IntroStartOffsetSec int
	IntroEndOffsetSec   int
	// 固定模式：从第几秒到第几秒。
	IntroFixedStartSec int
	IntroFixedEndSec   int

	OutroMode string
	// 自动模式下的边界偏移。
	OutroStartOffsetSec int
	OutroEndOffsetSec   int
	// 固定模式：片尾最后多少秒。
	OutroFixedSec int
}

func DefaultLibrarySegmentRule(libraryID string) LibrarySegmentRule {
	return LibrarySegmentRule{
		LibraryID: libraryID,
		IntroMode: "auto",
		OutroMode: "auto",
	}
}

func (r LibrarySegmentRule) normalized() LibrarySegmentRule {
	if r.IntroMode == "" {
		r.IntroMode = "auto"
	}
	if r.OutroMode == "" {
		r.OutroMode = "auto"
	}
	return r
}

func (r LibrarySegmentRule) ExtractionEnabled() bool {
	return r.ExtractEnabled == nil || *r.ExtractEnabled
}

// NeedsAutoExtraction 表示这个库还需要章节/指纹分析。
// 全部固定或关闭、或者显式关闭自动提取时，可以直接跳过。
func (r LibrarySegmentRule) NeedsAutoExtraction() bool {
	if !r.ExtractionEnabled() {
		return false
	}
	return r.IntroMode == "auto" || r.OutroMode == "auto"
}

func (r LibrarySegmentRule) AutoIntro() bool { return r.IntroMode == "auto" }
func (r LibrarySegmentRule) AutoOutro() bool { return r.OutroMode == "auto" }

func boolPtr(v bool) *bool { return &v }

// ListLibrarySegmentRules 返回所有显式配置过的库。没有记录的库
// 由调用方使用 DefaultLibrarySegmentRule。
func (d *DB) ListLibrarySegmentRules(ctx context.Context) (map[string]LibrarySegmentRule, error) {
	rows, err := d.QueryContext(ctx, `
SELECT library_id, extract_enabled, intro_mode,
       intro_start_offset_sec, intro_end_offset_sec,
       intro_fixed_start_sec, intro_fixed_end_sec,
       outro_mode, outro_start_offset_sec, outro_end_offset_sec, outro_fixed_sec
FROM library_segment_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]LibrarySegmentRule)
	for rows.Next() {
		var (
			r       LibrarySegmentRule
			extract sql.NullInt64
		)
		if err := rows.Scan(
			&r.LibraryID, &extract, &r.IntroMode,
			&r.IntroStartOffsetSec, &r.IntroEndOffsetSec,
			&r.IntroFixedStartSec, &r.IntroFixedEndSec,
			&r.OutroMode, &r.OutroStartOffsetSec, &r.OutroEndOffsetSec, &r.OutroFixedSec,
		); err != nil {
			return nil, err
		}
		if extract.Valid {
			r.ExtractEnabled = boolPtr(extract.Int64 != 0)
		}
		out[r.LibraryID] = r.normalized()
	}
	return out, rows.Err()
}

func (d *DB) GetLibrarySegmentRule(ctx context.Context, libraryID string) (LibrarySegmentRule, error) {
	var (
		r       LibrarySegmentRule
		extract sql.NullInt64
	)
	err := d.QueryRowContext(ctx, `
SELECT library_id, extract_enabled, intro_mode,
       intro_start_offset_sec, intro_end_offset_sec,
       intro_fixed_start_sec, intro_fixed_end_sec,
       outro_mode, outro_start_offset_sec, outro_end_offset_sec, outro_fixed_sec
FROM library_segment_settings WHERE library_id = ?`, libraryID).Scan(
		&r.LibraryID, &extract, &r.IntroMode,
		&r.IntroStartOffsetSec, &r.IntroEndOffsetSec,
		&r.IntroFixedStartSec, &r.IntroFixedEndSec,
		&r.OutroMode, &r.OutroStartOffsetSec, &r.OutroEndOffsetSec, &r.OutroFixedSec,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultLibrarySegmentRule(libraryID), nil
	}
	if err != nil {
		return LibrarySegmentRule{}, err
	}
	if extract.Valid {
		r.ExtractEnabled = boolPtr(extract.Int64 != 0)
	}
	return r.normalized(), nil
}

func (d *DB) SaveLibrarySegmentRule(ctx context.Context, r LibrarySegmentRule) error {
	r = r.normalized()
	var extract any
	if r.ExtractEnabled != nil {
		if *r.ExtractEnabled {
			extract = 1
		} else {
			extract = 0
		}
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO library_segment_settings (
  library_id, extract_enabled, intro_mode,
  intro_start_offset_sec, intro_end_offset_sec,
  intro_fixed_start_sec, intro_fixed_end_sec,
  outro_mode, outro_start_offset_sec, outro_end_offset_sec, outro_fixed_sec,
  updated_at
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(library_id) DO UPDATE SET
  extract_enabled = excluded.extract_enabled,
  intro_mode = excluded.intro_mode,
  intro_start_offset_sec = excluded.intro_start_offset_sec,
  intro_end_offset_sec = excluded.intro_end_offset_sec,
  intro_fixed_start_sec = excluded.intro_fixed_start_sec,
  intro_fixed_end_sec = excluded.intro_fixed_end_sec,
  outro_mode = excluded.outro_mode,
  outro_start_offset_sec = excluded.outro_start_offset_sec,
  outro_end_offset_sec = excluded.outro_end_offset_sec,
  outro_fixed_sec = excluded.outro_fixed_sec,
  updated_at = excluded.updated_at`,
		r.LibraryID, extract, r.IntroMode,
		r.IntroStartOffsetSec, r.IntroEndOffsetSec,
		r.IntroFixedStartSec, r.IntroFixedEndSec,
		r.OutroMode, r.OutroStartOffsetSec, r.OutroEndOffsetSec, r.OutroFixedSec,
		time.Now().Unix())
	return err
}

func (d *DB) DeleteLibrarySegmentRule(ctx context.Context, libraryID string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM library_segment_settings WHERE library_id = ?`, libraryID)
	return err
}

// LibraryIDForSeries 返回剧集所属媒体库，供指纹分析检查库规则。
func (d *DB) LibraryIDForSeries(ctx context.Context, seriesID string) (string, error) {
	var id string
	err := d.QueryRowContext(ctx, `SELECT library_id FROM items WHERE id = ? AND type = 'Series'`, seriesID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// segmentLibraryAllowedSQL 过滤掉不参与自动提取的库。
// alias 是 items 表的别名（i 或 e）。没有配置行的库默认允许。
func segmentLibraryAllowedSQL(alias string) string {
	return ` AND NOT EXISTS (
  SELECT 1 FROM library_segment_settings ls
  WHERE ls.library_id = ` + alias + `.library_id
    AND (ls.extract_enabled = 0
         OR (ls.intro_mode <> 'auto' AND ls.outro_mode <> 'auto'))
)`
}
