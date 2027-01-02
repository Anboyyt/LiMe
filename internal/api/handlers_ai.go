package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"lime/internal/store"
)

// AI 找片：调用用户自己配置的 OpenAI 兼容接口，把一句话需求解析成
// 结构化筛选条件，再复用本地已有的查询 / 搜索能力返回结果。
// 不配置就完全不可用，不影响其它功能，也不发任何内置 key。

const (
	aiMaxQueryRunes    = 300
	aiMaxKeywords      = 4
	aiMaxGenres        = 4
	aiSearchCandidates = 60
	aiPromptGenreLimit = 60
)

// 所有 AI 请求共用一个客户端，复用 TLS 连接；单次请求仍受 ctx 超时约束。
var aiHTTPClient = &http.Client{Timeout: 25 * time.Second}

type aiSearchConfig struct {
	Enabled bool
	BaseURL string
	APIKey  string
	Model   string
}

// aiSearchFilter 是让模型输出的结构化筛选条件。
type aiSearchFilter struct {
	Keywords  []string `json:"keywords"`
	Type      string   `json:"type"` // Movie / Series / 空
	Genres    []string `json:"genres"`
	YearFrom  int      `json:"year_from"`
	YearTo    int      `json:"year_to"`
	MinRating float64  `json:"min_rating"`
	Person    string   `json:"person"`
}

func (h *Handler) aiConfig() aiSearchConfig {
	ctx := context.Background()
	on, _ := h.db.GetSetting(ctx, "ai_search_enabled")
	base, _ := h.db.GetSetting(ctx, "ai_search_base_url")
	key, _ := h.db.GetSetting(ctx, "ai_search_api_key")
	model, _ := h.db.GetSetting(ctx, "ai_search_model")
	return aiSearchConfig{
		Enabled: on == "1" || strings.EqualFold(on, "true"),
		BaseURL: strings.TrimSpace(base),
		APIKey:  strings.TrimSpace(key),
		Model:   strings.TrimSpace(model),
	}
}

func (h *Handler) aiConfigReady() bool {
	c := h.aiConfig()
	return c.Enabled && c.BaseURL != "" && c.APIKey != "" && c.Model != ""
}

// fillAISettingsView 把 AI 找片的配置填进设置页响应（不返回明文 key）。
func (h *Handler) fillAISettingsView(out map[string]any) {
	c := h.aiConfig()
	out["AISearchEnabled"] = c.Enabled
	out["AISearchBaseURL"] = c.BaseURL
	out["AISearchModel"] = c.Model
	out["AISearchAPIKeySet"] = c.APIKey != ""
	out["AISearchAPIKeyHint"] = maskKey(c.APIKey)
}

// applyAISettings 保存设置页提交的 AI 找片配置。
func (h *Handler) applyAISettings(p *webSettingsPayload) error {
	if p.AISearchEnabled != nil {
		if err := h.saveSetting("ai_search_enabled", strconvBool(*p.AISearchEnabled)); err != nil {
			return err
		}
	}
	if p.AISearchBaseURL != nil {
		v := strings.TrimRight(strings.TrimSpace(*p.AISearchBaseURL), "/")
		if v != "" {
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return badSetting("AI 接口地址需形如 https://api.deepseek.com/v1")
			}
		}
		if err := h.saveSetting("ai_search_base_url", v); err != nil {
			return err
		}
	}
	if p.AISearchModel != nil {
		if err := h.saveSetting("ai_search_model", strings.TrimSpace(*p.AISearchModel)); err != nil {
			return err
		}
	}
	if p.AISearchAPIKey != nil {
		// 留空或回显的星号占位表示不修改。
		if v := strings.TrimSpace(*p.AISearchAPIKey); v != "" && v != maskedSecret {
			if err := h.saveSetting("ai_search_api_key", v); err != nil {
				return err
			}
		}
	}
	if p.ClearAISearchAPIKey != nil && *p.ClearAISearchAPIKey {
		if err := h.saveSetting("ai_search_api_key", ""); err != nil {
			return err
		}
	}
	return nil
}

func strconvBool(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// webAISearch 是 POST /web/api/ai/search：一句话找片。
func (h *Handler) webAISearch(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	cfg := h.aiConfig()
	if !cfg.Enabled || cfg.BaseURL == "" || cfg.APIKey == "" || cfg.Model == "" {
		writeError(w, http.StatusBadRequest, "AI 找片还没配置，请到运维面板「设置 → AI 找片」填写接口地址、Key 与模型")
		return
	}
	var body struct {
		Query string `json:"Query"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	query := strings.TrimSpace(body.Query)
	if query == "" || len([]rune(query)) > aiMaxQueryRunes {
		writeError(w, http.StatusBadRequest, "请输入 1-300 字的找片描述")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	libIDs, all, err := h.allowedLibraries(ctx, user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load library access failed")
		return
	}
	// 把用户可访问片库里真实存在的类型名交给模型对齐，避免它写出库里没有的
	// 写法（例如「Science Fiction」对中文库）而导致精确匹配零结果。
	var genres []string
	if all {
		genres, _ = h.db.GenreNames(ctx)
	} else {
		genres, _ = h.db.GenreNamesIn(ctx, libIDs)
	}
	filter, err := h.aiExtractFilter(ctx, cfg, query, genres)
	if err != nil {
		h.log.Warn("ai search failed", "err", err)
		writeError(w, http.StatusBadGateway, "AI 解析失败，请稍后再试或检查 Key / 模型配置")
		return
	}
	items, err := h.aiSearchItems(r, user, filter, libIDs, all)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "search failed")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"Query":  query,
		"Filter": filter,
		"Items":  h.itemsToDto(r, user, items),
	})
}

// aiExtractFilter 调模型把自然语言变成 JSON 筛选条件。模型输出可能有
// 多余文字或代码围栏，这里只取第一个 { 到最后一个 } 之间的内容再校验。
func (h *Handler) aiExtractFilter(ctx context.Context, cfg aiSearchConfig, query string, realGenres []string) (*aiSearchFilter, error) {
	system := `你是媒体库搜索助手。根据用户的一句话需求，输出一个 JSON 对象，字段固定为：
keywords(字符串数组，用于按片名/原名模糊匹配的中文或原文关键词，最多4个，没有就给空数组),
type("Movie" 或 "Series"，不确定给空字符串),
genres(字符串数组，优先用中文类型名：动作、喜剧、爱情、科幻、动画、悬疑、惊悚、犯罪、恐怖、奇幻、冒险、剧情、战争、历史、音乐、家庭、纪录、古装、武侠、灾难、西部、歌舞、短片，最多4个),
year_from(整数，没提给0), year_to(整数，没提给0),
min_rating(0-10 的数字，没提给0),
person(演员或导演姓名，没有给空字符串)。
只输出 JSON，不要解释。用户没有限定任何条件时，把关键词拆成片名里可能出现的词。`
	if len(realGenres) > 0 {
		names := realGenres
		if len(names) > aiPromptGenreLimit {
			names = names[:aiPromptGenreLimit]
		}
		system += "\n片库里实际存在的类型名只有这些，genres 必须从里面原样挑选，不要自造或翻译：" + strings.Join(names, "、") + "。"
	}
	payload := map[string]any{
		"model":       cfg.Model,
		"temperature": 0,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": query},
		},
		"response_format": map[string]string{"type": "json_object"},
	}
	raw, err := h.aiChat(ctx, cfg, payload)
	if err != nil {
		return nil, err
	}
	// 模型偶尔会回一段纯文本（「抱歉，我不明白」）或被截断的半截 JSON。
	// 这时必须报错：当成「没有条件」会把整个库按评分最高的片子返回，
	// 用户还以为 AI 找片给的这些就是匹配结果。
	if _, ok := extractAIJSON(raw); !ok {
		return nil, fmt.Errorf("ai response has no json object: %s", truncateText(strings.TrimSpace(raw), 120))
	}
	f := parseAIFilter(raw)
	sanitizeAIGenres(f, realGenres)
	return f, nil
}

// sanitizeAIGenres 把模型给出的类型名对齐到片库真实存在的写法：
// 大小写不同时换成库里的写法，库里没有的丢掉——留着只会让精确匹配必然查空。
func sanitizeAIGenres(f *aiSearchFilter, real []string) {
	if f == nil || len(f.Genres) == 0 || len(real) == 0 {
		return
	}
	exact := make(map[string]string, len(real))
	for _, g := range real {
		exact[strings.ToLower(g)] = g
	}
	out := make([]string, 0, len(f.Genres))
	seen := make(map[string]bool, len(f.Genres))
	for _, g := range f.Genres {
		key := strings.ToLower(strings.TrimSpace(g))
		actual, ok := exact[key]
		if !ok {
			// 「科幻片」对「科幻」、「Sci-Fi」对「Science Fiction」这类近似写法取包含关系。
			for _, candidate := range real {
				lc := strings.ToLower(candidate)
				if len(key) >= 2 && len(lc) >= 2 && (strings.Contains(lc, key) || strings.Contains(key, lc)) {
					actual, ok = candidate, true
					break
				}
			}
		}
		if !ok || seen[actual] {
			continue
		}
		seen[actual] = true
		out = append(out, actual)
	}
	f.Genres = out
}

// aiChat 发一次 chat/completions 请求，返回 assistant 消息正文。
func (h *Handler) aiChat(ctx context.Context, cfg aiSearchConfig, payload map[string]any) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)

	resp, err := aiHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("ai endpoint status %d: %s", resp.StatusCode, truncateText(string(raw), 200))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("ai response not json: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("ai response has no choices")
	}
	return out.Choices[0].Message.Content, nil
}

// extractAIJSON 从模型回复里截出第一个 { 到最后一个 } 之间的内容，
// 并确认它是一个合法的 JSON 对象；模型输出可能带解释文字或代码围栏。
func extractAIJSON(content string) (json.RawMessage, bool) {
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	raw := json.RawMessage(content[start : end+1])
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, false
	}
	return raw, true
}

// parseAIFilter 从模型回复里截出 JSON 对象并清洗各字段；解析失败返回空筛选。
func parseAIFilter(content string) *aiSearchFilter {
	f := &aiSearchFilter{}
	obj, ok := extractAIJSON(content)
	if !ok {
		return f
	}
	var raw struct {
		Keywords  []string `json:"keywords"`
		Type      string   `json:"type"`
		Genres    []string `json:"genres"`
		YearFrom  int      `json:"year_from"`
		YearTo    int      `json:"year_to"`
		MinRating float64  `json:"min_rating"`
		Person    string   `json:"person"`
	}
	if err := json.Unmarshal(obj, &raw); err != nil {
		return f
	}
	f.Keywords = cleanAIStrings(raw.Keywords, aiMaxKeywords, 30)
	f.Genres = cleanAIStrings(raw.Genres, aiMaxGenres, 12)
	switch strings.ToLower(strings.TrimSpace(raw.Type)) {
	case "movie", "film", "电影":
		f.Type = store.TypeMovie
	case "series", "tv", "show", "剧集", "电视剧":
		f.Type = store.TypeSeries
	}
	if raw.YearFrom > 0 {
		f.YearFrom = clampInt(raw.YearFrom, 1900, 2100)
	}
	if raw.YearTo > 0 {
		f.YearTo = clampInt(raw.YearTo, 1900, 2100)
	}
	if f.YearFrom > 0 && f.YearTo > 0 && f.YearFrom > f.YearTo {
		f.YearFrom, f.YearTo = f.YearTo, f.YearFrom
	}
	if raw.MinRating > 0 {
		f.MinRating = raw.MinRating
		if f.MinRating > 10 {
			f.MinRating = 10
		}
	}
	f.Person = truncateText(strings.TrimSpace(raw.Person), 30)
	return f
}

func cleanAIStrings(in []string, maxN, maxRunes int) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		v = truncateText(strings.TrimSpace(v), maxRunes)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if len(out) >= maxN {
			break
		}
	}
	return out
}

func truncateText(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes])
}

// aiSearchItems 把筛选条件落到本地库：关键词逐个搜索后合并，再按
// 年份区间、最低评分、库权限与分级过滤，按评分和年份排序返回。
// libIDs / all 由调用方传入（同一请求里已经查过一次库权限）。
func (h *Handler) aiSearchItems(r *http.Request, user *store.User, f *aiSearchFilter, libIDs []string, all bool) ([]*store.Item, error) {
	ctx := r.Context()
	var types []string
	if f.Type != "" {
		types = []string{f.Type}
	} else {
		types = []string{store.TypeMovie, store.TypeSeries}
	}
	base := store.ItemQuery{
		Types:      types,
		Genres:     f.Genres,
		LibraryIDs: nil,
		SortBy:     []string{"CommunityRating"},
		Descending: true,
		Limit:      aiSearchCandidates,
	}
	if !all {
		base.LibraryIDs = libIDs
	}
	if f.Person != "" {
		base.Persons = []string{f.Person}
	}

	seen := make(map[string]*store.Item, aiSearchCandidates)
	if len(f.Keywords) == 0 {
		items, _, err := h.db.QueryItems(ctx, base)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			seen[it.ID] = it
		}
	} else {
		for _, kw := range f.Keywords {
			q := base
			q.SearchTerm = kw
			items, _, err := h.db.QueryItems(ctx, q)
			if err != nil {
				return nil, err
			}
			for _, it := range items {
				seen[it.ID] = it
			}
		}
	}

	out := make([]*store.Item, 0, len(seen))
	for _, it := range seen {
		if f.YearFrom > 0 && it.ProductionYear < f.YearFrom {
			continue
		}
		if f.YearTo > 0 && it.ProductionYear > f.YearTo {
			continue
		}
		if f.MinRating > 0 && it.CommunityRating < f.MinRating {
			continue
		}
		if !ratingAllowed(user, it) {
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CommunityRating != out[j].CommunityRating {
			return out[i].CommunityRating > out[j].CommunityRating
		}
		return out[i].ProductionYear > out[j].ProductionYear
	})
	if len(out) > 36 {
		out = out[:36]
	}
	return out, nil
}
