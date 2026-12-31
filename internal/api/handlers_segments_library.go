package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"lime/internal/store"
)

type segmentLibraryRuleDto struct {
	LibraryID string `json:"LibraryId"`
	Name      string `json:"Name"`

	// inherit / on / off
	Extract string `json:"Extract"`

	IntroMode           string `json:"IntroMode"`
	IntroStartOffsetSec int    `json:"IntroStartOffsetSec"`
	IntroEndOffsetSec   int    `json:"IntroEndOffsetSec"`
	IntroFixedStartSec  int    `json:"IntroFixedStartSec"`
	IntroFixedEndSec    int    `json:"IntroFixedEndSec"`

	OutroMode           string `json:"OutroMode"`
	OutroStartOffsetSec int    `json:"OutroStartOffsetSec"`
	OutroEndOffsetSec   int    `json:"OutroEndOffsetSec"`
	OutroFixedSec       int    `json:"OutroFixedSec"`
}

func segmentRuleToDto(lib *store.Library, rule store.LibrarySegmentRule) segmentLibraryRuleDto {
	extract := "inherit"
	if rule.ExtractEnabled != nil {
		if *rule.ExtractEnabled {
			extract = "on"
		} else {
			extract = "off"
		}
	}
	return segmentLibraryRuleDto{
		LibraryID: lib.ID, Name: lib.Name, Extract: extract,
		IntroMode:           rule.IntroMode,
		IntroStartOffsetSec: rule.IntroStartOffsetSec, IntroEndOffsetSec: rule.IntroEndOffsetSec,
		IntroFixedStartSec: rule.IntroFixedStartSec, IntroFixedEndSec: rule.IntroFixedEndSec,
		OutroMode:           rule.OutroMode,
		OutroStartOffsetSec: rule.OutroStartOffsetSec, OutroEndOffsetSec: rule.OutroEndOffsetSec,
		OutroFixedSec: rule.OutroFixedSec,
	}
}

// webSegmentLibraries 返回每个媒体库的片头片尾规则。
func (h *Handler) webSegmentLibraries(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	libs, err := h.db.ListLibraries(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	rules, err := h.db.ListLibrarySegmentRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]segmentLibraryRuleDto, 0, len(libs))
	for _, lib := range libs {
		rule, ok := rules[lib.ID]
		if !ok {
			rule = store.DefaultLibrarySegmentRule(lib.ID)
		}
		out = append(out, segmentRuleToDto(lib, rule))
	}
	writeJSON(w, http.StatusOK, map[string]any{"Libraries": out})
}

func (h *Handler) webSaveSegmentLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	libID := strings.TrimSpace(r.PathValue("libraryId"))
	lib, err := h.db.GetLibrary(r.Context(), libID)
	if err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	var p segmentLibraryRuleDto
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rule, msg := parseSegmentLibraryRule(libID, p)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if err := h.db.SaveLibrarySegmentRule(r.Context(), rule); err != nil {
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	h.loadSegmentRules()
	if h.prober != nil {
		h.prober.ReloadSegmentRules()
	}
	h.log.Info("library segment rule saved", "event", "segment.library_save",
		"library", lib.Name, "extract", p.Extract,
		"intro_mode", rule.IntroMode, "outro_mode", rule.OutroMode)
	writeJSON(w, http.StatusOK, segmentRuleToDto(lib, rule))
}

func (h *Handler) webDeleteSegmentLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	libID := strings.TrimSpace(r.PathValue("libraryId"))
	lib, err := h.db.GetLibrary(r.Context(), libID)
	if err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	if err := h.db.DeleteLibrarySegmentRule(r.Context(), libID); err != nil {
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	h.loadSegmentRules()
	if h.prober != nil {
		h.prober.ReloadSegmentRules()
	}
	h.log.Info("library segment rule reset", "event", "segment.library_reset", "library", lib.Name)
	writeJSON(w, http.StatusOK, segmentRuleToDto(lib, store.DefaultLibrarySegmentRule(libID)))
}

func parseSegmentLibraryRule(libID string, p segmentLibraryRuleDto) (store.LibrarySegmentRule, string) {
	mode := func(v string) (string, bool) {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "", "auto":
			return "auto", true
		case "fixed":
			return "fixed", true
		case "off":
			return "off", true
		}
		return "", false
	}
	introMode, ok := mode(p.IntroMode)
	if !ok {
		return store.LibrarySegmentRule{}, "片头模式只能是 auto / fixed / off"
	}
	outroMode, ok := mode(p.OutroMode)
	if !ok {
		return store.LibrarySegmentRule{}, "片尾模式只能是 auto / fixed / off"
	}
	offset := func(v int) bool { return v >= -600 && v <= 600 }
	if !offset(p.IntroStartOffsetSec) || !offset(p.IntroEndOffsetSec) ||
		!offset(p.OutroStartOffsetSec) || !offset(p.OutroEndOffsetSec) {
		return store.LibrarySegmentRule{}, "偏移量范围是 -600 到 600 秒"
	}
	if p.IntroFixedStartSec < 0 || p.IntroFixedStartSec > 6*3600 ||
		p.IntroFixedEndSec < 0 || p.IntroFixedEndSec > 6*3600 {
		return store.LibrarySegmentRule{}, "固定片头时间范围是 0 到 6 小时"
	}
	if introMode == "fixed" && p.IntroFixedEndSec <= p.IntroFixedStartSec {
		return store.LibrarySegmentRule{}, "固定片头的结束时间必须大于开始时间"
	}
	if p.OutroFixedSec < 0 || p.OutroFixedSec > 6*3600 {
		return store.LibrarySegmentRule{}, "固定片尾时长范围是 0 到 6 小时"
	}
	if outroMode == "fixed" && p.OutroFixedSec <= 0 {
		return store.LibrarySegmentRule{}, "固定片尾时长必须大于 0"
	}
	var extract *bool
	switch strings.ToLower(strings.TrimSpace(p.Extract)) {
	case "", "inherit":
	case "on", "true", "1":
		v := true
		extract = &v
	case "off", "false", "0":
		v := false
		extract = &v
	default:
		return store.LibrarySegmentRule{}, "自动提取只能是 inherit / on / off"
	}
	return store.LibrarySegmentRule{
		LibraryID: libID, ExtractEnabled: extract,
		IntroMode:           introMode,
		IntroStartOffsetSec: p.IntroStartOffsetSec, IntroEndOffsetSec: p.IntroEndOffsetSec,
		IntroFixedStartSec: p.IntroFixedStartSec, IntroFixedEndSec: p.IntroFixedEndSec,
		OutroMode:           outroMode,
		OutroStartOffsetSec: p.OutroStartOffsetSec, OutroEndOffsetSec: p.OutroEndOffsetSec,
		OutroFixedSec: p.OutroFixedSec,
	}, ""
}
