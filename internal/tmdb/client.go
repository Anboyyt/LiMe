// Package tmdb 是 TMDB v3 API 的最小客户端，只做刮削需要的几个端点。
package tmdb

import (
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	PosterSize   = "w780"     // 卡片用不到这么大，但详情页/客户端按 maxWidth 请求，服务端会缩放并缓存
	BackdropSize = "original" // 详情页大图按原始分辨率取，w780 会被放大得发糊
	StillSize    = "w185"
	ProfileSize  = "w185"
	LogoSize     = "w500"
)

type Client struct {
	keys      []string
	keyMu     sync.Mutex
	keyIdx    int
	language  string
	fallback  []string
	baseURL   string
	imageBase string
	http      *http.Client
	// img 专门下载图片：HTTP/1.1 + 独立连接池，长跑后不会被 HTTP/2 连接卡死。
	img *http.Client
	log *slog.Logger
}

func New(apiKeys []string, language, baseURL, imageBase, proxy string, log *slog.Logger) *Client {
	var proxyURL *url.URL
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err == nil {
			proxyURL = u
		} else if log != nil {
			log.Warn("invalid tmdb proxy", "proxy", proxy, "err", err)
		}
	}
	tr := tmdbTransport(proxyURL)
	imgTr := tmdbTransport(proxyURL)
	imgTr.MaxIdleConnsPerHost = 16
	imgTr.IdleConnTimeout = 30 * time.Second

	return &Client{
		keys:      sanitizeKeys(apiKeys),
		language:  language,
		fallback:  fallbackLanguages(language),
		baseURL:   strings.TrimRight(baseURL, "/"),
		imageBase: strings.TrimRight(imageBase, "/"),
		http:      &http.Client{Timeout: 25 * time.Second, Transport: tr},
		img:       &http.Client{Timeout: 40 * time.Second, Transport: imgTr},
		log:       log,
	}
}

// fallbackLanguages 返回主语言加备用语言。TMDB 上 zh-CN 的条目经常缺简介
// 或标题，繁体通常有、英文则基本都有。只在这些字段为空时才发备用请求，
// 不会额外增加正常条目的请求数。
func fallbackLanguages(primary string) []string {
	primary = strings.TrimSpace(primary)
	if primary == "" {
		primary = "zh-CN"
	}
	out := []string{primary}
	for _, l := range []string{"zh-TW", "en-US"} {
		if !strings.EqualFold(l, primary) {
			out = append(out, l)
		}
	}
	return out
}

// tmdbTransport 显式构造一个不走 HTTP/2 的 Transport。
//
// 不能用 http.DefaultTransport.Clone()：Clone 会把已经初始化好的 TLSNextProto
// （h2 处理器）一起复制过来，之后再把 ForceAttemptHTTP2 设成 false 也不生效，
// 连接仍然会协商 h2。家里的 mihomo 走负载均衡节点时 h2 不稳，会把 HTTP/2 帧
// 直接回给 HTTP/1.1 客户端，报 "malformed HTTP response \x00\x00\x12\x04..."。
// 空 map（不是 nil）才会真正关掉 h2，nil 会让 Transport 用默认值重新打开。
func tmdbTransport(proxyURL *url.URL) *http.Transport {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	return tr
}

func sanitizeKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

func (c *Client) Enabled() bool { return c != nil && len(c.keys) > 0 }

// nextKey 轮询取下一个 key，调用方不需要关心数量。
func (c *Client) nextKey() string {
	c.keyMu.Lock()
	defer c.keyMu.Unlock()
	if len(c.keys) == 0 {
		return ""
	}
	key := c.keys[c.keyIdx%len(c.keys)]
	c.keyIdx++
	return key
}

// KeyCount 返回当前配置的 key 数量。
func (c *Client) KeyCount() int {
	if c == nil {
		return 0
	}
	c.keyMu.Lock()
	defer c.keyMu.Unlock()
	return len(c.keys)
}

type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Credit struct {
	Name        string `json:"name"`
	Character   string `json:"character"`
	Order       int    `json:"order"`
	ProfilePath string `json:"profile_path"`
}

type Credits struct {
	Cast []Credit `json:"cast"`
}

// 分级优先按这些地区取：大陆/港台 > 美国 > 英国 > 日本 > 韩国。
// TMDB 上多数影片没有 CN 分级，最终通常落到 US 的 MPAA/TV 分级。
var RatingRegions = []string{"CN", "HK", "TW", "US", "GB", "JP", "KR"}

type CountryRating struct {
	ISO3166 string `json:"iso_3166_1"`
	Rating  string `json:"rating"`
}

type RatingList struct {
	Results []CountryRating `json:"results"`
}

type ReleaseDate struct {
	Certification string `json:"certification"`
}

type CountryRelease struct {
	ISO3166      string        `json:"iso_3166_1"`
	ReleaseDates []ReleaseDate `json:"release_dates"`
}

type ReleaseDateList struct {
	Results []CountryRelease `json:"results"`
}

type Movie struct {
	ID            int     `json:"id"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"original_title"`
	Overview      string  `json:"overview"`
	ReleaseDate   string  `json:"release_date"`
	VoteAverage   float64 `json:"vote_average"`
	PosterPath    string  `json:"poster_path"`
	BackdropPath  string  `json:"backdrop_path"`
	// OriginalLanguage 是影片原语言（如 ja / ko / zh / en），原语言海报按它匹配。
	OriginalLanguage string          `json:"original_language"`
	Runtime          int             `json:"runtime"`
	Genres           []Genre         `json:"genres"`
	Credits          Credits         `json:"credits"`
	ReleaseDates     ReleaseDateList `json:"release_dates"`
	Images           ImageSet        `json:"images"`
	// BelongsToCollection 是电影所属的 TMDB 系列合集；独立影片为 null。
	// 电影详情接口默认就带这个字段，刮削时不需要额外请求。
	BelongsToCollection *CollectionRef `json:"belongs_to_collection"`
}

// CollectionRef 是电影详情里的 belongs_to_collection 字段。
type CollectionRef struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	PosterPath   string `json:"poster_path"`
	BackdropPath string `json:"backdrop_path"`
}

// Collection 是 GET /collection/{id} 的响应：合集简介、图片与全部 parts。
type Collection struct {
	ID           int              `json:"id"`
	Name         string           `json:"name"`
	Overview     string           `json:"overview"`
	PosterPath   string           `json:"poster_path"`
	BackdropPath string           `json:"backdrop_path"`
	Parts        []CollectionPart `json:"parts"`
}

// CollectionPart 是合集里的一部影片（可能尚未入库）。
type CollectionPart struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date"`
	PosterPath  string `json:"poster_path"`
}

type TV struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	OriginalName string  `json:"original_name"`
	Overview     string  `json:"overview"`
	FirstAirDate string  `json:"first_air_date"`
	Status       string  `json:"status"`
	VoteAverage  float64 `json:"vote_average"`
	PosterPath   string  `json:"poster_path"`
	BackdropPath string  `json:"backdrop_path"`
	// OriginalLanguage 是剧集原语言，原语言海报按它匹配。
	OriginalLanguage string     `json:"original_language"`
	EpisodeRunTime   []int      `json:"episode_run_time"`
	Genres           []Genre    `json:"genres"`
	Credits          Credits    `json:"credits"`
	ContentRatings   RatingList `json:"content_ratings"`
	Images           ImageSet   `json:"images"`
	// NextEpisodeToAir / LastEpisodeToAir 是剧集详情自带的相邻两集，
	// 追剧日历靠它们算「下次更新」和「已到货」。
	NextEpisodeToAir *EpisodeAir `json:"next_episode_to_air"`
	LastEpisodeToAir *EpisodeAir `json:"last_episode_to_air"`
}

// EpisodeAir 是 next_episode_to_air / last_episode_to_air 的字段子集。
type EpisodeAir struct {
	AirDate       string `json:"air_date"`
	EpisodeNumber int    `json:"episode_number"`
	SeasonNumber  int    `json:"season_number"`
	Name          string `json:"name"`
	Overview      string `json:"overview"`
	StillPath     string `json:"still_path"`
}

// Image 是 TMDB images 接口返回的图片条目，目前只用到透明标题图（logo）。
type Image struct {
	FilePath    string  `json:"file_path"`
	ISO6391     string  `json:"iso_639_1"`
	VoteAverage float64 `json:"vote_average"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
}

type ImageSet struct {
	Posters   []Image `json:"posters"`
	Logos     []Image `json:"logos"`
	Backdrops []Image `json:"backdrops"`
}

// PickBackdrop 选分辨率最高的一张背景图（并列时看评分）。
// 背景图回填要的是清晰度，不按语言挑。
func PickBackdrop(images []Image) string {
	best := ""
	bestW, bestVote := -1, -1.0
	for _, img := range images {
		if img.FilePath == "" {
			continue
		}
		if img.Width > bestW || (img.Width == bestW && img.VoteAverage > bestVote) {
			best = img.FilePath
			bestW = img.Width
			bestVote = img.VoteAverage
		}
	}
	return best
}

// PickLogo 从 TMDB 的 logo 列表里挑一张：优先当前刮削语言（中文），
// 其次英文，再次无语言版本，最后退回任意一张。TMDB 按评分倒序返回。
func PickLogo(logos []Image, language string) string {
	if len(logos) == 0 {
		return ""
	}
	primary := strings.ToLower(language)
	if i := strings.IndexByte(primary, '-'); i > 0 {
		primary = primary[:i]
	}
	wants := make([]string, 0, 3)
	if primary != "" {
		wants = append(wants, primary)
	}
	wants = append(wants, "en", "")

	for _, want := range wants {
		for _, img := range logos {
			if img.FilePath == "" {
				continue
			}
			if strings.ToLower(img.ISO6391) == want {
				return img.FilePath
			}
		}
	}
	for _, img := range logos {
		if img.FilePath != "" {
			return img.FilePath
		}
	}
	return ""
}

// PickLanguageImage 按语言优先级从 TMDB 图片列表里挑一张：当前语言（中文）
// → 无字图（iso_639_1 为空）→ 英文 → 任意可用。同一优先级内按评分高者优先，
// 评分相同取分辨率更宽的。TMDB 的图片语言只标 zh / en / null，不区分简繁。
func PickLanguageImage(images []Image, language string) string {
	if len(images) == 0 {
		return ""
	}
	primary := strings.ToLower(strings.TrimSpace(language))
	if i := strings.IndexByte(primary, '-'); i > 0 {
		primary = primary[:i]
	}
	wants := make([]string, 0, 3)
	if primary != "" {
		wants = append(wants, primary)
	}
	wants = append(wants, "", "en")

	for _, want := range wants {
		best := ""
		bestVote, bestWidth := -1.0, -1
		for _, img := range images {
			if img.FilePath == "" || strings.ToLower(img.ISO6391) != want {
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
	for _, img := range images {
		if img.FilePath != "" {
			return img.FilePath
		}
	}
	return ""
}

// Certification 返回电影分级，按 RatingRegions 优先级挑第一个非空值。
func (m *Movie) Certification() string {
	for _, want := range RatingRegions {
		for _, c := range m.ReleaseDates.Results {
			if c.ISO3166 != want {
				continue
			}
			for _, rd := range c.ReleaseDates {
				if v := strings.TrimSpace(rd.Certification); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// ContentRating 返回剧集分级，逻辑同电影。
func (t *TV) ContentRating() string {
	for _, want := range RatingRegions {
		for _, r := range t.ContentRatings.Results {
			if r.ISO3166 == want {
				if v := strings.TrimSpace(r.Rating); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

type Season struct {
	SeasonNumber int       `json:"season_number"`
	Name         string    `json:"name"`
	Overview     string    `json:"overview"`
	PosterPath   string    `json:"poster_path"`
	AirDate      string    `json:"air_date"`
	Episodes     []Episode `json:"episodes"`
}

type Episode struct {
	EpisodeNumber int    `json:"episode_number"`
	Name          string `json:"name"`
	Overview      string `json:"overview"`
	AirDate       string `json:"air_date"`
	StillPath     string `json:"still_path"`
	Runtime       int    `json:"runtime"`
}

func (c *Client) Movie(ctx context.Context, id string) (*Movie, error) {
	return c.MovieWith(ctx, id, DetailOptions{})
}

// MovieWith 按详情选项拉电影详情：可指定元数据语言与海报图片过滤。
func (c *Client) MovieWith(ctx context.Context, id string, opt DetailOptions) (*Movie, error) {
	var out Movie
	lang := c.detailLanguage(opt.Language)
	params := detailParams(movieBaseParams, opt)
	if err := c.getLang(ctx, "/movie/"+url.PathEscape(id), params, &out, lang); err != nil {
		return nil, err
	}
	c.fillMovieFor(ctx, id, &out, lang)
	return &out, nil
}

func (c *Client) TVShow(ctx context.Context, id string) (*TV, error) {
	return c.TVWith(ctx, id, DetailOptions{})
}

// TVWith 按详情选项拉剧集详情：可指定元数据语言与海报图片过滤。
func (c *Client) TVWith(ctx context.Context, id string, opt DetailOptions) (*TV, error) {
	var out TV
	lang := c.detailLanguage(opt.Language)
	params := detailParams(tvBaseParams, opt)
	if err := c.getLang(ctx, "/tv/"+url.PathEscape(id), params, &out, lang); err != nil {
		return nil, err
	}
	c.fillTVFor(ctx, id, &out, lang)
	return &out, nil
}

// detailLanguage 返回本次详情请求使用的元数据语言；空时用客户端默认语言。
func (c *Client) detailLanguage(lang string) string {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return c.language
	}
	return lang
}

// TVEpisodeAir 只拉剧集详情的播出状态与相邻两集，不追加 credits/images，
// 比 TVShow 轻，供追剧日历刷新已关注剧集用。
func (c *Client) TVEpisodeAir(ctx context.Context, id string) (*TV, error) {
	var out TV
	if err := c.get(ctx, "/tv/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchResult 是 TMDB 标题搜索结果，电影和剧集的字段略有不同。
type SearchResult struct {
	ID            int     `json:"id"`
	Title         string  `json:"title"`
	Name          string  `json:"name"`
	OriginalTitle string  `json:"original_title"`
	OriginalName  string  `json:"original_name"`
	ReleaseDate   string  `json:"release_date"`
	FirstAirDate  string  `json:"first_air_date"`
	Overview      string  `json:"overview"`
	PosterPath    string  `json:"poster_path"`
	VoteAverage   float64 `json:"vote_average"`
}

type searchResponse struct {
	Results []SearchResult `json:"results"`
}

// Search 按标题搜索电影或剧集，kind 取 movie / tv。year 非空时按年份过滤。
func (c *Client) Search(ctx context.Context, kind, query, year string) ([]SearchResult, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "movie" && kind != "tv" {
		return nil, fmt.Errorf("unsupported search kind: %s", kind)
	}
	params := url.Values{}
	params.Set("query", query)
	if y := strings.TrimSpace(year); y != "" {
		if kind == "tv" {
			params.Set("first_air_date_year", y)
		} else {
			params.Set("year", y)
		}
	}
	var out searchResponse
	if err := c.get(ctx, "/search/"+kind, params, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// ImageURL 拼出 TMDB 图片地址，供面板展示搜索结果缩略图。
func (c *Client) ImageURL(path, size string) string {
	if path == "" {
		return ""
	}
	return c.imageBase + "/" + size + path
}

// fillMovieFor 用备用语言补空标题和空简介。主语言字段齐全时直接返回，
// 不产生额外请求。备用请求不带 append_to_response，响应更小。
func (c *Client) fillMovieFor(ctx context.Context, id string, m *Movie, language string) {
	if m.Title != "" && m.Overview != "" {
		return
	}
	path := "/movie/" + url.PathEscape(id)
	for _, lang := range fallbackLanguages(language)[1:] {
		var alt Movie
		if err := c.getLang(ctx, path, nil, &alt, lang); err != nil {
			continue
		}
		if m.Title == "" && alt.Title != "" {
			m.Title = alt.Title
		}
		if m.Overview == "" && alt.Overview != "" {
			m.Overview = alt.Overview
		}
		if m.Title != "" && m.Overview != "" {
			return
		}
	}
}

// fillTVFor 同 fillMovieFor，字段名是 Name。
func (c *Client) fillTVFor(ctx context.Context, id string, t *TV, language string) {
	if t.Name != "" && t.Overview != "" {
		return
	}
	path := "/tv/" + url.PathEscape(id)
	for _, lang := range fallbackLanguages(language)[1:] {
		var alt TV
		if err := c.getLang(ctx, path, nil, &alt, lang); err != nil {
			continue
		}
		if t.Name == "" && alt.Name != "" {
			t.Name = alt.Name
		}
		if t.Overview == "" && alt.Overview != "" {
			t.Overview = alt.Overview
		}
		if t.Name != "" && t.Overview != "" {
			return
		}
	}
}

// fillSeasonFor 补季名、季简介和缺失的单集名。单集名在 TMDB 上常常是
// "第 N 集" 的空壳，备用语言里有时能拿到真正的小标题。
func (c *Client) fillSeasonFor(ctx context.Context, tvID string, season int, s *Season, language string) {
	if s.Name != "" && s.Overview != "" {
		return
	}
	path := fmt.Sprintf("/tv/%s/season/%d", url.PathEscape(tvID), season)
	for _, lang := range fallbackLanguages(language)[1:] {
		var alt Season
		if err := c.getLang(ctx, path, nil, &alt, lang); err != nil {
			continue
		}
		if s.Name == "" && alt.Name != "" {
			s.Name = alt.Name
		}
		if s.Overview == "" && alt.Overview != "" {
			s.Overview = alt.Overview
		}
		if s.Name != "" && s.Overview != "" {
			return
		}
	}
}

var (
	movieBaseParams = url.Values{
		"append_to_response": {"credits,release_dates,images"},
	}
	tvBaseParams = url.Values{
		"append_to_response": {"credits,content_ratings,images"},
	}
	imageParams = url.Values{"include_image_language": {"zh,en,null"}}
)

// detailParams 在基础参数上按图片策略设置 include_image_language；
// AllImages 时留空，让 TMDB 返回全部语言的图片。
func detailParams(base url.Values, opt DetailOptions) url.Values {
	out := url.Values{}
	for k, vs := range base {
		for _, v := range vs {
			out.Add(k, v)
		}
	}
	if opt.AllImages {
		return out
	}
	langs := strings.TrimSpace(opt.ImageLanguages)
	if langs == "" {
		langs = "zh,en,null"
	}
	out.Set("include_image_language", langs)
	return out
}

// MovieImages/TVImages 只拉图片列表，给老条目补 logo 时用，避免重复取 credits。
func (c *Client) MovieImages(ctx context.Context, id string) ([]Image, error) {
	set, err := c.MovieImageSet(ctx, id)
	if err != nil {
		return nil, err
	}
	return set.Logos, nil
}

func (c *Client) TVImages(ctx context.Context, id string) ([]Image, error) {
	set, err := c.TVImageSet(ctx, id)
	if err != nil {
		return nil, err
	}
	return set.Logos, nil
}

// MovieImageSet/TVImageSet 返回完整图片集（logo + backdrop），背景图回填用。
func (c *Client) MovieImageSet(ctx context.Context, id string) (*ImageSet, error) {
	var out ImageSet
	if err := c.get(ctx, "/movie/"+url.PathEscape(id)+"/images", imageParams, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) TVImageSet(ctx context.Context, id string) (*ImageSet, error) {
	var out ImageSet
	if err := c.get(ctx, "/tv/"+url.PathEscape(id)+"/images", imageParams, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CollectionImageSet 拉取合集图片列表（海报与背景图都带语言标记），
// 给合集详情刷新按中文优先选图用。合集详情里的 poster_path/backdrop_path
// 是 TMDB 默认图，与 language 参数无关。
func (c *Client) CollectionImageSet(ctx context.Context, id string) (*ImageSet, error) {
	var out ImageSet
	if err := c.get(ctx, "/collection/"+url.PathEscape(id)+"/images", imageParams, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MoviePoster/TVPoster 只取详情里的 poster_path，用来把老海报按当前语言
// 重新下一张大图。不带 append_to_response，响应只有几 KB。
func (c *Client) MoviePoster(ctx context.Context, id string) (string, error) {
	var out struct {
		PosterPath string `json:"poster_path"`
	}
	if err := c.get(ctx, "/movie/"+url.PathEscape(id), nil, &out); err != nil {
		return "", err
	}
	return out.PosterPath, nil
}

func (c *Client) TVPoster(ctx context.Context, id string) (string, error) {
	var out struct {
		PosterPath string `json:"poster_path"`
	}
	if err := c.get(ctx, "/tv/"+url.PathEscape(id), nil, &out); err != nil {
		return "", err
	}
	return out.PosterPath, nil
}

// Collection 拉取 TMDB 合集详情：名称、简介、海报/背景图路径和全部 parts。
// 主语言缺名称/简介时用备用语言补齐，和电影/剧集同一套回退逻辑。
func (c *Client) Collection(ctx context.Context, id string) (*Collection, error) {
	var out Collection
	path := "/collection/" + url.PathEscape(id)
	if err := c.get(ctx, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Name != "" && out.Overview != "" {
		return &out, nil
	}
	for _, lang := range c.fallback[1:] {
		var alt Collection
		if err := c.getLang(ctx, path, nil, &alt, lang); err != nil {
			continue
		}
		if out.Name == "" && alt.Name != "" {
			out.Name = alt.Name
		}
		if out.Overview == "" && alt.Overview != "" {
			out.Overview = alt.Overview
		}
		if out.Name != "" && out.Overview != "" {
			break
		}
	}
	return &out, nil
}

// MovieCollection 只取电影的 belongs_to_collection（不带 append_to_response，
// 响应只有几 KB），给存量电影的合集归属回填用。独立影片返回 nil, nil。
func (c *Client) MovieCollection(ctx context.Context, id string) (*CollectionRef, error) {
	var out struct {
		BelongsToCollection *CollectionRef `json:"belongs_to_collection"`
	}
	if err := c.get(ctx, "/movie/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return out.BelongsToCollection, nil
}

func (c *Client) SeasonDetail(ctx context.Context, tvID string, season int) (*Season, error) {
	return c.SeasonDetailLang(ctx, tvID, season, "")
}

// SeasonDetailLang 用指定元数据语言拉季详情（季名/单集名随语言）；lang 为空用默认语言。
func (c *Client) SeasonDetailLang(ctx context.Context, tvID string, season int, lang string) (*Season, error) {
	var out Season
	path := fmt.Sprintf("/tv/%s/season/%d", url.PathEscape(tvID), season)
	use := c.detailLanguage(lang)
	if err := c.getLang(ctx, path, nil, &out, use); err != nil {
		return nil, err
	}
	c.fillSeasonFor(ctx, tvID, season, &out, use)
	return &out, nil
}

func (c *Client) get(ctx context.Context, path string, params url.Values, out any) error {
	return c.getLang(ctx, path, params, out, c.language)
}

// getLang 用指定语言请求。备用语言只补空字段，正常路径始终走 c.language。
func (c *Client) getLang(ctx context.Context, path string, params url.Values, out any, language string) error {
	if !c.Enabled() {
		return errors.New("tmdb api key not configured")
	}

	var lastErr error
	keyCount := c.KeyCount()
	if keyCount < 1 {
		keyCount = 1
	}
	// 轮询 key；429/401 换 key。网络错误和 5xx 用指数退避重试，
	// 以前一次抖动就直接让整条刮削失败，连续 20 次还会提前中止整轮。
	maxAttempts := keyCount * 3
	for attempt := 0; attempt < maxAttempts; attempt++ {
		q := url.Values{}
		for k, vs := range params {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		q.Set("api_key", c.nextKey())
		q.Set("language", language)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			c.baseURL+path+"?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")

		resp, err := c.http.Do(req)
		if err != nil {
			// url.Error 会带完整请求 URL，里面有 api_key；错误会被日志和面板
			// 导出，必须先脱敏再返回。
			lastErr = redactAPIKey(err)
			if ctx.Err() != nil || !sleepBackoff(ctx, attempt) {
				return lastErr
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			return json.Unmarshal(body, out)
		}

		if resp.StatusCode == http.StatusNotFound {
			return &NotFoundError{Status: resp.Status, Body: strings.TrimSpace(firstN(string(body), 512))}
		}
		lastErr = fmt.Errorf("tmdb %s: %s", resp.Status, strings.TrimSpace(firstN(string(body), 512)))
		switch {
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusUnauthorized:
			if c.log != nil {
				c.log.Warn("tmdb key rejected, trying next", "status", resp.StatusCode)
			}
			// 429 带 Retry-After 时按提示等，但最多 2 秒，避免拖住整批。
			if ra := retryAfter(resp); ra > 0 && ctx.Err() == nil {
				t := time.NewTimer(ra)
				select {
				case <-ctx.Done():
					t.Stop()
					return redactAPIKey(ctx.Err())
				case <-t.C:
				}
			}
		case resp.StatusCode >= 500:
			if !sleepBackoff(ctx, attempt) {
				return lastErr
			}
		default:
			return lastErr
		}
	}
	return lastErr
}

// sleepBackoff 在重试之间做 400ms / 800ms 的退避；ctx 取消时返回 false。
func sleepBackoff(ctx context.Context, attempt int) bool {
	d := time.Duration(1<<attempt) * 400 * time.Millisecond
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// retryAfter 读取 429 的 Retry-After（秒），上限 2 秒。
func retryAfter(resp *http.Response) time.Duration {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0
	}
	d := time.Duration(n) * time.Second
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	return d
}

// NotFoundError 表示 TMDB 返回 404：这个 ID / 季在 TMDB 上不存在。
// 刮削遇到它应该跳过并停止重试，而不是每天记录一条错误。
type NotFoundError struct {
	Status string
	Body   string
}

func (e *NotFoundError) Error() string { return "tmdb " + e.Status + ": " + e.Body }

var apiKeyPattern = regexp.MustCompile(`api_key=[^&\s"]+`)

// redactAPIKey 把网络错误里的 api_key 参数替换掉。Go 的 url.Error 会带
// 完整请求 URL，直接写日志会把 TMDB Key 暴露到 docker logs 和面板导出。
func redactAPIKey(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.Contains(msg, "api_key=") {
		return err
	}
	return errors.New(apiKeyPattern.ReplaceAllString(msg, "api_key=***"))
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// DownloadImage 下载图片到 dir，返回相对路径（形如 images/xxx.jpg）。
// 同一张图已存在时直接复用。
func (c *Client) DownloadImage(ctx context.Context, imagePath, size, dir string) (string, error) {
	if imagePath == "" {
		return "", nil
	}

	name := imageName(size+imagePath, imageExt(imagePath))
	rel := filepath.ToSlash(filepath.Join("images", name))
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if st, err := os.Stat(full); err == nil && st.Size() > 0 {
		return rel, nil
	}

	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}

	u := c.imageBase + "/" + size + imagePath
	// 长跑后偶发连接卡死：图片单独用 HTTP/1.1 客户端，失败时丢连接重试。
	var resp *http.Response
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if ctx.Err() != nil {
				break
			}
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if rerr != nil {
			return "", rerr
		}
		resp, err = c.img.Do(req)
		if err == nil {
			break
		}
		c.img.CloseIdleConnections()
	}
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("tmdb image %s", resp.Status)
	}

	tmp, err := os.CreateTemp(dir, ".img-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := io.Copy(tmp, io.LimitReader(resp.Body, 20<<20)); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, full); err != nil {
		return "", err
	}
	return rel, nil
}

// imageExt 保留 PNG/SVG 后缀：logo 依赖透明通道，不能存成 .jpg
// （http.ServeFile 按后缀给 Content-Type，JPEG 也会丢 alpha）。
func imageExt(imagePath string) string {
	switch strings.ToLower(filepath.Ext(imagePath)) {
	case ".png":
		return ".png"
	case ".svg":
		return ".svg"
	}
	return ".jpg"
}

func imageName(key, ext string) string {
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])[:24] + ext
}
