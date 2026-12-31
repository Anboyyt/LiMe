package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"lime/internal/store"
	"lime/internal/streamrank"
)

type sourcePreferenceResponse struct {
	Scope     string                  `json:"Scope"`
	Effective store.SourcePreference  `json:"Effective"`
	Global    *store.SourcePreference `json:"Global,omitempty"`
	User      *store.SourcePreference `json:"User,omitempty"`
	Default   store.SourcePreference  `json:"Default"`
}

type sourcePreferenceRequest struct {
	Scope      string                  `json:"Scope"`
	UserID     string                  `json:"UserId"`
	Preference *store.SourcePreference `json:"Preference"`
}

// webSourcePreference 读取/保存片源优先规则。
// GET  ?userId=  返回该用户生效规则、用户覆盖和全局默认。
// PUT  {Scope:"global"|"user", UserId, Preference:null}；Preference=null 表示恢复继承/默认。
func (h *Handler) webSourcePreference(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	if r.Method == http.MethodPut {
		h.saveSourcePreference(w, r)
		return
	}

	userID := strings.TrimSpace(queryAny(r, "userId", "UserId"))
	var resp sourcePreferenceResponse
	resp.Scope = store.SourcePreferenceGlobal
	resp.Default = store.DefaultSourcePreference()
	if p, ok, err := h.db.GetSourcePreference(r.Context(), store.SourcePreferenceGlobal, ""); err == nil && ok {
		cp := p
		resp.Global = &cp
	}
	if userID != "" {
		resp.Scope = store.SourcePreferenceUser
		if u, err := h.db.GetUserByID(r.Context(), userID); err != nil || u == nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		if p, ok, err := h.db.GetSourcePreference(r.Context(), store.SourcePreferenceUser, userID); err == nil && ok {
			cp := p
			resp.User = &cp
		}
	}
	switch {
	case userID != "" && resp.User != nil:
		resp.Effective = *resp.User
	case resp.Global != nil:
		resp.Effective = *resp.Global
	default:
		resp.Effective = resp.Default
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) saveSourcePreference(w http.ResponseWriter, r *http.Request) {
	var req sourcePreferenceRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = store.SourcePreferenceGlobal
	}
	switch scope {
	case store.SourcePreferenceGlobal:
		req.UserID = ""
	case store.SourcePreferenceUser:
		req.UserID = strings.TrimSpace(req.UserID)
		if req.UserID == "" {
			writeError(w, http.StatusBadRequest, "UserId is required")
			return
		}
		if u, err := h.db.GetUserByID(r.Context(), req.UserID); err != nil || u == nil {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported scope")
		return
	}

	if req.Preference == nil {
		if err := h.db.DeleteSourcePreference(r.Context(), scope, req.UserID); err != nil {
			h.log.Error("delete source preference", "scope", scope, "user", req.UserID, "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	} else {
		if err := h.db.SetSourcePreference(r.Context(), scope, req.UserID, *req.Preference); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	// 回读一次，返回标准化后的结果，前端不用猜缺省档位补到了哪里。
	r2 := r.Clone(r.Context())
	r2.Method = http.MethodGet
	q := r2.URL.Query()
	if scope == store.SourcePreferenceUser {
		q.Set("userId", req.UserID)
	} else {
		q.Del("userId")
	}
	r2.URL.RawQuery = q.Encode()
	h.webSourcePreference(w, r2)
}

// sourcePreferenceFor 取用户生效规则；读库失败也不影响播放。
func (h *Handler) sourcePreferenceFor(userID string) store.SourcePreference {
	return h.db.EffectiveSourcePreference(context.Background(), userID)
}

// orderSources 按用户/全局规则重排片源，优先用 ffprobe 探测出的真实
// 分辨率/动态范围；没有探测数据时从 VersionName 兜底。
func (h *Handler) orderSources(userID string, sources []*store.MediaSource, streamsBy map[string][]*store.MediaStream) []*store.MediaSource {
	if len(sources) < 2 {
		return sources
	}
	return h.orderSourcesWith(h.sourcePreferenceFor(userID), sources, streamsBy)
}

// orderSourcesWith 复用已经取好的规则，列表页不要为每个条目重复查库。
func (h *Handler) orderSourcesWith(pref store.SourcePreference, sources []*store.MediaSource, streamsBy map[string][]*store.MediaStream) []*store.MediaSource {
	if len(sources) < 2 {
		return sources
	}
	if streamsBy == nil {
		ids := make([]string, 0, len(sources))
		for _, s := range sources {
			ids = append(ids, s.ID)
		}
		if got, err := h.db.MediaStreamsBySources(context.Background(), ids); err == nil {
			streamsBy = got
		}
	}

	cands := make([]streamrank.Candidate, 0, len(sources))
	byID := make(map[string]*store.MediaSource, len(sources))
	for _, s := range sources {
		byID[s.ID] = s
		cands = append(cands, candidateForSource(s, streamsBy[s.ID]))
	}
	streamrank.Sort(cands, streamrank.Policy{
		RangeOrder: pref.RangeOrder,
		Resolution: pref.Resolution,
		MaxHeight:  pref.MaxHeight,
	})

	out := make([]*store.MediaSource, 0, len(cands))
	for _, c := range cands {
		if s := byID[c.ID]; s != nil {
			out = append(out, s)
		}
	}
	if len(out) != len(sources) {
		return sources
	}
	return out
}

var sourceHeightPattern = regexp.MustCompile(`(?i)(\d{3,4})p`)

func candidateForSource(s *store.MediaSource, streams []*store.MediaStream) streamrank.Candidate {
	c := streamrank.Candidate{ID: s.ID, Size: s.Size}
	for _, st := range streams {
		if st.Type != "Video" || isPictureStream(st) {
			continue
		}
		c.Height = st.Height
		c.VideoRange = st.VideoRange
		c.BitDepth = st.BitDepth
		c.BitRate = st.BitRate
		break
	}
	if c.Height == 0 {
		c.Height = heightFromText(s.VersionName)
	}
	if c.Height == 0 {
		c.Height = heightFromText(s.FileName)
	}
	if c.VideoRange == "" {
		c.VideoRange = rangeFromText(s.VersionName + " " + s.FileName)
	}
	return c
}

func heightFromText(text string) int {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "8k"):
		return 4320
	case strings.Contains(low, "4k"):
		return 2160
	}
	m := sourceHeightPattern.FindStringSubmatch(low)
	if len(m) != 2 {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func rangeFromText(text string) string {
	u := strings.ToUpper(text)
	switch {
	case strings.Contains(u, "DOVI") || strings.Contains(u, "DOLBY VISION") ||
		strings.Contains(u, " DV ") || strings.HasPrefix(u, "DV ") || strings.HasSuffix(u, " DV"):
		return "DoVi"
	case strings.Contains(u, "HDR10+"):
		return "HDR10+"
	case strings.Contains(u, "HDR10"):
		return "HDR10"
	case strings.Contains(u, "HLG"):
		return "HLG"
	case strings.Contains(u, "HDR"):
		return "HDR"
	case strings.Contains(u, "SDR"):
		return "SDR"
	default:
		return ""
	}
}
