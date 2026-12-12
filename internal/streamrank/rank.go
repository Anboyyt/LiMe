package streamrank

import (
	"sort"
	"strings"
)

// DefaultOrder 是默认的动态范围顺序：画质优先。
var DefaultOrder = []string{"dv", "hdr10+", "hdr10", "hlg", "hdr", "sdr"}

// Unknown 表示探测不到动态范围。
const Unknown = "unknown"

// NormalizeRange 把文件名/ffprobe 的各种写法统一成档位名。
func NormalizeRange(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	switch s {
	case "dv", "dovi", "dolbyvision":
		return "dv"
	case "hdr10+", "hdr10plus":
		return "hdr10+"
	case "hdr10":
		return "hdr10"
	case "hlg":
		return "hlg"
	case "hdr":
		return "hdr"
	case "sdr":
		return "sdr"
	case "", "unknown":
		return Unknown
	default:
		return ""
	}
}

// Candidate 是排序需要的片源信息。
type Candidate struct {
	ID         string
	Height     int
	VideoRange string
	BitDepth   int
	BitRate    int64
	Size       int64
}

// Policy 是一次排序的规则。
type Policy struct {
	RangeOrder []string // 自定义动态范围顺序，优到劣
	Resolution string   // first：先比分辨率；range：先比动态范围
	MaxHeight  int      // >0 时超过该高度的片源降权，但不隐藏
}

// Sort 按策略原地排序，最优的放第一位。排序是稳定的，同分用 ID 兜底。
func Sort(cands []Candidate, p Policy) {
	order := normalizedOrder(p.RangeOrder)
	idx := make(map[string]int, len(order)+1)
	for i, tier := range order {
		idx[tier] = i
	}
	rangeFirst := strings.EqualFold(strings.TrimSpace(p.Resolution), "range")

	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		aOver, bOver := overCap(a, p.MaxHeight), overCap(b, p.MaxHeight)
		if aOver != bOver {
			return aOver < bOver
		}
		aRes, bRes := resolutionScore(a.Height), resolutionScore(b.Height)
		aRange, bRange := orderIndex(a.VideoRange, idx, len(order)), orderIndex(b.VideoRange, idx, len(order))
		if rangeFirst {
			if aRange != bRange {
				return aRange < bRange
			}
			if aRes != bRes {
				return aRes > bRes
			}
		} else {
			if aRes != bRes {
				return aRes > bRes
			}
			if aRange != bRange {
				return aRange < bRange
			}
		}
		if a.BitRate != b.BitRate {
			return a.BitRate > b.BitRate
		}
		if a.Size != b.Size {
			return a.Size > b.Size
		}
		return a.ID < b.ID
	})
}

func normalizedOrder(order []string) []string {
	if len(order) == 0 {
		return DefaultOrder
	}
	out := make([]string, 0, len(order))
	seen := make(map[string]struct{}, len(order))
	for _, raw := range order {
		tier := NormalizeRange(raw)
		if tier == "" || tier == Unknown {
			continue
		}
		if _, ok := seen[tier]; ok {
			continue
		}
		seen[tier] = struct{}{}
		out = append(out, tier)
	}
	if len(out) == 0 {
		return DefaultOrder
	}
	return out
}

func orderIndex(v string, idx map[string]int, known int) int {
	tier := NormalizeRange(v)
	if i, ok := idx[tier]; ok {
		return i
	}
	return known + 1
}

func resolutionScore(height int) int {
	switch {
	case height >= 2000:
		return 4
	case height >= 1000:
		return 3
	case height >= 700:
		return 2
	case height > 0:
		return 1
	default:
		return 0
	}
}

func overCap(c Candidate, maxHeight int) int {
	if maxHeight <= 0 {
		return 0
	}
	// 分辨率未知时不能默认它没超限，否则会排到已知 4K 前面。
	if c.Height == 0 || c.Height > maxHeight {
		return 1
	}
	return 0
}
