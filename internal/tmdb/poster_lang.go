package tmdb

import (
	"context"
	"net/url"
	"strings"
)

// DefaultPosterPref 是全局默认的海报语言偏好：中文优先、英文兜底。
// 与旧版写死的 include_image_language=zh,en,null 保持一致。
const DefaultPosterPref = "zh,en"

// PosterPref 是解析后的海报语言偏好。
// Mode: original（原语言）/ textless（无字优先）/ codes（按顺序指定的语言）。
type PosterPref struct {
	Mode  string
	Codes []string
}

// NormalizePosterPref 规范化用户输入的海报语言偏好：
//
//	""            → ""（跟随全局 / 未设置）
//	original      → 原语言
//	textless      → 无字优先
//	zh / zh,en    → 按顺序指定 1-3 个语言代码
//
// 返回 false 表示输入非法。
func NormalizePosterPref(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", true
	}
	switch s {
	case "original", "textless":
		return s, true
	}
	out := make([]string, 0, 3)
	seen := make(map[string]bool, 3)
	for _, part := range strings.Split(s, ",") {
		code := langBase(part)
		if !validPosterLangCode(code) {
			return "", false
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	if len(out) == 0 || len(out) > 3 {
		return "", false
	}
	return strings.Join(out, ","), true
}

// ParsePosterPref 把规范化值解析成结构；空值按默认偏好处理。
func ParsePosterPref(raw string) PosterPref {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "default" {
		s = DefaultPosterPref
	}
	switch s {
	case "original":
		return PosterPref{Mode: "original"}
	case "textless":
		return PosterPref{Mode: "textless"}
	}
	p := PosterPref{Mode: "codes"}
	for _, part := range strings.Split(s, ",") {
		code := langBase(part)
		if validPosterLangCode(code) {
			p.Codes = append(p.Codes, code)
		}
	}
	if len(p.Codes) == 0 {
		p.Codes = []string{"zh", "en"}
	}
	return p
}

// langBase 取语言代码的主语言部分：zh-CN → zh、pt-BR → pt。
func langBase(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if i := strings.IndexAny(v, "-_"); i > 0 {
		v = v[:i]
	}
	if v == "cn" {
		return "zh"
	}
	return v
}

func validPosterLangCode(code string) bool {
	if len(code) < 2 || len(code) > 3 {
		return false
	}
	for _, r := range code {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// DetailOptions 控制电影/剧集详情请求：元数据语言与图片过滤。
type DetailOptions struct {
	// Language 为空时用客户端默认语言（配置里的 LIME_TMDB_LANGUAGE）。
	Language string
	// AllImages 为 true 时不传 include_image_language，让 TMDB 返回全部语言的图片
	// （「原语言」「无字优先」需要先拿到全量海报再按 original_language 挑）。
	AllImages bool
	// ImageLanguages 是 include_image_language 的值；空时用默认 zh,en,null。
	ImageLanguages string
}

// PosterDetailOptions 按海报偏好生成详情请求选项：
// 原语言 / 无字优先请求全部语言图片；指定语言只请求目标语言 + 无字 + 英文。
func PosterDetailOptions(pref string) DetailOptions {
	p := ParsePosterPref(pref)
	if p.Mode == "original" || p.Mode == "textless" {
		return DetailOptions{AllImages: true}
	}
	langs := make([]string, 0, len(p.Codes)+2)
	seen := make(map[string]bool, len(p.Codes)+2)
	for _, c := range p.Codes {
		if !seen[c] {
			seen[c] = true
			langs = append(langs, c)
		}
	}
	for _, extra := range []string{"en", "null"} {
		if !seen[extra] {
			seen[extra] = true
			langs = append(langs, extra)
		}
	}
	return DetailOptions{ImageLanguages: strings.Join(langs, ",")}
}

// PickPoster 按海报偏好从 TMDB 海报列表里挑一张：
//
//	codes：指定语言（按顺序）→ 无字 → 原语言 → 英文 → 任意可用
//	original：原语言 → 无字 → 中文 → 英文 → 任意可用
//	textless：无字 → 原语言 → 中文 → 英文 → 任意可用
//
// 同一优先级内评分高者优先，评分相同取更宽的一张。
func PickPoster(images []Image, originalLanguage, pref string) string {
	if len(images) == 0 {
		return ""
	}
	p := ParsePosterPref(pref)
	orig := langBase(originalLanguage)
	wants := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(code string) {
		if seen[code] {
			return
		}
		seen[code] = true
		wants = append(wants, code)
	}
	switch p.Mode {
	case "original":
		add(orig)
		add("")
		add("zh")
		add("en")
	case "textless":
		add("")
		add(orig)
		add("zh")
		add("en")
	default:
		for _, c := range p.Codes {
			add(c)
		}
		add("")
		add(orig)
		add("en")
	}

	for _, want := range wants {
		best := ""
		bestVote, bestWidth := -1.0, -1
		for _, img := range images {
			if img.FilePath == "" {
				continue
			}
			if langBase(img.ISO6391) != want {
				continue
			}
			if img.VoteAverage > bestVote || (img.VoteAverage == bestVote && img.Width > bestWidth) {
				best = img.FilePath
				bestVote = img.VoteAverage
				bestWidth = img.Width
			}
		}
		if best != "" {
			return best
		}
	}
	// 任意可用：评分最高、分辨率最大的一张。
	best := ""
	bestVote, bestWidth := -1.0, -1
	for _, img := range images {
		if img.FilePath == "" {
			continue
		}
		if img.VoteAverage > bestVote || (img.VoteAverage == bestVote && img.Width > bestWidth) {
			best = img.FilePath
			bestVote = img.VoteAverage
			bestWidth = img.Width
		}
	}
	return best
}

// PosterInfo 是只带海报相关字段的轻量详情响应，供按库重下海报时使用。
type PosterInfo struct {
	PosterPath       string   `json:"poster_path"`
	OriginalLanguage string   `json:"original_language"`
	Images           ImageSet `json:"images"`
}

func (c *Client) MoviePosterInfo(ctx context.Context, id string, opt DetailOptions) (*PosterInfo, error) {
	return c.posterInfo(ctx, "/movie/"+url.PathEscape(id), opt)
}

func (c *Client) TVPosterInfo(ctx context.Context, id string, opt DetailOptions) (*PosterInfo, error) {
	return c.posterInfo(ctx, "/tv/"+url.PathEscape(id), opt)
}

func (c *Client) posterInfo(ctx context.Context, path string, opt DetailOptions) (*PosterInfo, error) {
	params := detailParams(url.Values{"append_to_response": {"images"}}, opt)
	var out PosterInfo
	if err := c.getLang(ctx, path, params, &out, c.detailLanguage(opt.Language)); err != nil {
		return nil, err
	}
	return &out, nil
}

// PickPosterFromInfo 用详情响应按偏好选海报；没有可用图片时退回详情自带 poster_path。
func PickPosterFromInfo(info *PosterInfo, pref string) string {
	if info == nil {
		return ""
	}
	if p := PickPoster(info.Images.Posters, info.OriginalLanguage, pref); p != "" {
		return p
	}
	return info.PosterPath
}
