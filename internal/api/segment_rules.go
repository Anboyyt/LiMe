package api

import (
	"context"
	"fmt"
	"sort"

	"lime/internal/store"
)

const segmentTicksPerSecond = int64(10_000_000)

func (h *Handler) loadSegmentRules() {
	rules, err := h.db.ListLibrarySegmentRules(context.Background())
	if err != nil {
		h.log.Warn("load library segment rules", "err", err)
		return
	}
	h.segmentRules.Store(&rules)
}

func (h *Handler) segmentRule(libraryID string) store.LibrarySegmentRule {
	if p := h.segmentRules.Load(); p != nil {
		if r, ok := (*p)[libraryID]; ok {
			return r
		}
	}
	return store.DefaultLibrarySegmentRule(libraryID)
}

// applySegmentRule 在返回给客户端时应用库级规则，不修改数据库。
// 优先级：手动 > fixed/off > auto + 偏移。
func applySegmentRule(itemID string, segs []store.MediaSegment, rule store.LibrarySegmentRule, runtimeTicks int64) []store.MediaSegment {
	if len(segs) == 0 && rule.IntroMode != "fixed" && rule.OutroMode != "fixed" {
		return segs
	}

	manual := make(map[string]bool, 2)
	for _, s := range segs {
		if s.Source == "manual" {
			manual[s.Type] = true
		}
	}

	out := make([]store.MediaSegment, 0, len(segs)+2)
	for _, s := range segs {
		if s.Source == "manual" {
			out = append(out, s)
			continue
		}
		if manual[s.Type] {
			continue // 同一类型已有手动标记，自动结果让位
		}
		switch s.Type {
		case store.SegmentIntro:
			switch rule.IntroMode {
			case "off":
				continue
			case "fixed":
				continue // 后面统一生成固定片段
			}
			start := s.StartTicks + int64(rule.IntroStartOffsetSec)*segmentTicksPerSecond
			end := s.EndTicks + int64(rule.IntroEndOffsetSec)*segmentTicksPerSecond
			if s2, ok := clampSegment(s, start, end, runtimeTicks); ok {
				out = append(out, s2)
			}
		case store.SegmentOutro:
			switch rule.OutroMode {
			case "off":
				continue
			case "fixed":
				// 没有总时长就无法算「最后 N 秒」，回退到自动结果，
				// 避免把本来能用的片尾直接丢掉。
				if runtimeTicks > 0 {
					continue
				}
			}
			start := s.StartTicks + int64(rule.OutroStartOffsetSec)*segmentTicksPerSecond
			end := s.EndTicks + int64(rule.OutroEndOffsetSec)*segmentTicksPerSecond
			if s2, ok := clampSegment(s, start, end, runtimeTicks); ok {
				out = append(out, s2)
			}
		default:
			out = append(out, s)
		}
	}

	if !manual[store.SegmentIntro] && rule.IntroMode == "fixed" {
		start := int64(rule.IntroFixedStartSec) * segmentTicksPerSecond
		end := int64(rule.IntroFixedEndSec) * segmentTicksPerSecond
		if s, ok := clampSegment(store.MediaSegment{
			Type: store.SegmentIntro, Source: "library-fixed", Confidence: 1,
		}, start, end, runtimeTicks); ok {
			s.ItemID = itemID
			s.ID = fmt.Sprintf("%s-intro-fixed-%d", itemID, s.StartTicks)
			out = append(out, s)
		}
	}
	if !manual[store.SegmentOutro] && rule.OutroMode == "fixed" && runtimeTicks > 0 {
		dur := int64(rule.OutroFixedSec) * segmentTicksPerSecond
		start := runtimeTicks - dur
		if s, ok := clampSegment(store.MediaSegment{
			Type: store.SegmentOutro, Source: "library-fixed", Confidence: 1,
		}, start, runtimeTicks, runtimeTicks); ok {
			s.ItemID = itemID
			s.ID = fmt.Sprintf("%s-outro-fixed-%d", itemID, s.StartTicks)
			out = append(out, s)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].StartTicks < out[j].StartTicks })
	return out
}

func clampSegment(s store.MediaSegment, start, end, runtimeTicks int64) (store.MediaSegment, bool) {
	if start < 0 {
		start = 0
	}
	if runtimeTicks > 0 && end > runtimeTicks {
		end = runtimeTicks
	}
	if end <= start {
		return store.MediaSegment{}, false
	}
	s.StartTicks = start
	s.EndTicks = end
	return s, true
}
