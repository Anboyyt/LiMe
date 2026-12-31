package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"lime/internal/streamrank"
)

// 片源偏好作用域。device 先预留，当前只落 global/user。
const (
	SourcePreferenceGlobal = "global"
	SourcePreferenceUser   = "user"
	SourcePreferenceDevice = "device"
)

// SourceRangeTiers 是动态范围的默认顺序：画质优先。
var SourceRangeTiers = streamrank.DefaultOrder

// SourceRangeUnknown 是探测不到动态范围时的档位，始终排在已知档位后面。
const SourceRangeUnknown = streamrank.Unknown

// SourcePreference 是一个用户/全局的片源排序规则。
// RangeOrder 只影响动态范围；Resolution 决定分辨率和动态范围谁先比。
type SourcePreference struct {
	RangeOrder []string `json:"RangeOrder"`
	Resolution string   `json:"Resolution"` // first：先比分辨率；range：先比动态范围
	MaxHeight  int      `json:"MaxHeight"`  // 0 表示不限
}

// DefaultSourcePreference 保持旧版的画质优先行为。
func DefaultSourcePreference() SourcePreference {
	return SourcePreference{
		RangeOrder: append([]string(nil), SourceRangeTiers...),
		Resolution: "first",
		MaxHeight:  0,
	}
}

// NormalizeSourceRange 把文件名/探测里的各种写法统一成档位名。
func NormalizeSourceRange(v string) string {
	return streamrank.NormalizeRange(v)
}

// NormalizeSourcePreference 校验并补全顺序：未知档位报错，缺失档位按默认顺序补到最后。
func NormalizeSourcePreference(p SourcePreference) (SourcePreference, error) {
	out := SourcePreference{
		RangeOrder: make([]string, 0, len(SourceRangeTiers)+1),
		Resolution: strings.ToLower(strings.TrimSpace(p.Resolution)),
		MaxHeight:  p.MaxHeight,
	}
	if out.Resolution != "range" {
		out.Resolution = "first"
	}
	if out.MaxHeight < 0 {
		out.MaxHeight = 0
	}
	if out.MaxHeight > 4320 {
		out.MaxHeight = 4320
	}

	seen := make(map[string]struct{}, len(p.RangeOrder))
	for _, raw := range p.RangeOrder {
		tier := NormalizeSourceRange(raw)
		if tier == "" {
			return SourcePreference{}, fmt.Errorf("unknown source range %q", raw)
		}
		if tier == SourceRangeUnknown {
			continue
		}
		if _, ok := seen[tier]; ok {
			continue
		}
		seen[tier] = struct{}{}
		out.RangeOrder = append(out.RangeOrder, tier)
	}
	if len(out.RangeOrder) == 0 {
		out.RangeOrder = append(out.RangeOrder, SourceRangeTiers...)
		return out, nil
	}
	for _, tier := range SourceRangeTiers {
		if _, ok := seen[tier]; !ok {
			out.RangeOrder = append(out.RangeOrder, tier)
		}
	}
	return out, nil
}

// Signature 用于 PlaybackInfo 缓存 key，规则一变缓存自然失效。
func (p SourcePreference) Signature() string {
	order := p.RangeOrder
	if len(order) == 0 {
		order = SourceRangeTiers
	}
	return strings.Join(order, ",") + "|" + p.Resolution + "|" + strconv.Itoa(p.MaxHeight)
}

// GetSourcePreference 读取某个作用域的设置；不存在时返回 ok=false。
func (d *DB) GetSourcePreference(ctx context.Context, scope, scopeID string) (SourcePreference, bool, error) {
	var raw string
	err := d.QueryRowContext(ctx,
		`SELECT prefs FROM source_preferences WHERE scope = ? AND scope_id = ?`,
		scope, scopeID,
	).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SourcePreference{}, false, nil
		}
		return SourcePreference{}, false, err
	}
	var p SourcePreference
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return SourcePreference{}, false, err
	}
	norm, err := NormalizeSourcePreference(p)
	if err != nil {
		return SourcePreference{}, false, err
	}
	return norm, true, nil
}

// SetSourcePreference 写入并标准化设置。
func (d *DB) SetSourcePreference(ctx context.Context, scope, scopeID string, p SourcePreference) error {
	norm, err := NormalizeSourcePreference(p)
	if err != nil {
		return err
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `
INSERT INTO source_preferences (scope, scope_id, prefs, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(scope, scope_id) DO UPDATE SET
  prefs = excluded.prefs,
  updated_at = excluded.updated_at`,
		scope, scopeID, string(b), time.Now().Unix())
	return err
}

// DeleteSourcePreference 删除某个作用域的设置（用户恢复“继承全局”）。
func (d *DB) DeleteSourcePreference(ctx context.Context, scope, scopeID string) error {
	_, err := d.ExecContext(ctx,
		`DELETE FROM source_preferences WHERE scope = ? AND scope_id = ?`,
		scope, scopeID)
	return err
}

// EffectiveSourcePreference 按 user → global → 默认 的顺序取生效规则。
// 存储损坏时跳过该层，保证播放不受影响。
func (d *DB) EffectiveSourcePreference(ctx context.Context, userID string) SourcePreference {
	if userID != "" {
		if p, ok, err := d.GetSourcePreference(ctx, SourcePreferenceUser, userID); err == nil && ok {
			return p
		}
	}
	if p, ok, err := d.GetSourcePreference(ctx, SourcePreferenceGlobal, ""); err == nil && ok {
		return p
	}
	return DefaultSourcePreference()
}
