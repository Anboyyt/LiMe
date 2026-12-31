package scrape

import (
	"context"
	"strings"

	"lime/internal/store"
	"lime/internal/tmdb"
)

const (
	// settingMetadataLanguage 是全局元数据语言（标题、简介、演员名、类型名）。
	// 没设置时退回环境变量 LIME_TMDB_LANGUAGE，再退回 zh-CN。
	settingMetadataLanguage = "tmdb_language"
	// settingPosterLanguage 是全局海报语言偏好（original / textless / zh,en）。
	settingPosterLanguage = "poster_language"
)

// GlobalMetadataLanguage 返回全局元数据语言。
func (s *Scraper) GlobalMetadataLanguage() string {
	if v, err := s.db.GetSetting(context.Background(), settingMetadataLanguage); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(s.cfg.TMDBLanguage); v != "" {
		return v
	}
	return "zh-CN"
}

// GlobalPosterPref 返回全局海报语言偏好，非法值按默认偏好处理。
func (s *Scraper) GlobalPosterPref() string {
	if v, err := s.db.GetSetting(context.Background(), settingPosterLanguage); err == nil {
		if norm, ok := tmdb.NormalizePosterPref(v); ok && norm != "" {
			return norm
		}
	}
	return tmdb.DefaultPosterPref
}

// metadataLanguageFor 返回条目所属库生效的元数据语言（单库覆盖优先）。
func (s *Scraper) metadataLanguageFor(libraryID string) string {
	if libraryID != "" {
		if v := strings.TrimSpace(s.db.LibrarySetting(context.Background(), libraryID, store.LibSettingMetadataLanguage)); v != "" {
			return v
		}
	}
	return s.GlobalMetadataLanguage()
}

// posterPrefFor 返回条目所属库生效的海报语言偏好（单库覆盖优先）。
func (s *Scraper) posterPrefFor(libraryID string) string {
	if libraryID != "" {
		if v := s.db.LibrarySetting(context.Background(), libraryID, store.LibSettingPosterLanguage); v != "" {
			if norm, ok := tmdb.NormalizePosterPref(v); ok && norm != "" {
				return norm
			}
		}
	}
	return s.GlobalPosterPref()
}

// detailOptionsFor 返回按库解析好的详情请求选项（元数据语言 + 海报图片过滤）。
func (s *Scraper) detailOptionsFor(libraryID string, pref string) tmdb.DetailOptions {
	opt := tmdb.PosterDetailOptions(pref)
	opt.Language = s.metadataLanguageFor(libraryID)
	return opt
}

// autoScrapeAllowed 表示这个库是否参与自动刮削（新入库 / 每日 / 全量）。
// 单库设为 off 后，手动「重新刮削本库」与手动识别仍可用。
func (s *Scraper) autoScrapeAllowed(libraryID string) bool {
	return !strings.EqualFold(
		strings.TrimSpace(s.db.LibrarySetting(context.Background(), libraryID, store.LibSettingAutoScrape)), "off")
}

// episodeStillsFor 返回条目所属库生效的单集封面策略（单库覆盖优先）。
func (s *Scraper) episodeStillsFor(libraryID string) bool {
	if libraryID != "" {
		switch strings.ToLower(strings.TrimSpace(
			s.db.LibrarySetting(context.Background(), libraryID, store.LibSettingEpisodeStills))) {
		case "on":
			return true
		case "off":
			return false
		}
	}
	return s.EpisodeStills()
}

// AnyEpisodeStills 表示全局或任一媒体库开启了「单集封面=剧照」。
func (s *Scraper) AnyEpisodeStills() bool {
	if s.EpisodeStills() {
		return true
	}
	all, err := s.db.AllLibrarySettings(context.Background())
	if err != nil {
		return false
	}
	for _, kv := range all {
		if strings.EqualFold(strings.TrimSpace(kv[store.LibSettingEpisodeStills]), "on") {
			return true
		}
	}
	return false
}

// filterItemsAutoScrape 过滤掉关闭自动刮削的媒体库条目。
func (s *Scraper) filterItemsAutoScrape(items []*store.Item) []*store.Item {
	out := items[:0]
	for _, it := range items {
		if s.autoScrapeAllowed(it.LibraryID) {
			out = append(out, it)
		}
	}
	return out
}

// filterSeasonsAutoScrape 过滤掉关闭自动刮削的媒体库的季。
func (s *Scraper) filterSeasonsAutoScrape(items []store.SeriesSeason, keep func(store.SeriesSeason) bool) []store.SeriesSeason {
	out := items[:0]
	for _, ss := range items {
		if keep(ss) {
			out = append(out, ss)
		}
	}
	return out
}

// filterEpisodeGroupsAutoScrape 过滤掉关闭自动刮削的媒体库的单集组。
func (s *Scraper) filterEpisodeGroupsAutoScrape(groups []store.SeasonEpisodes) []store.SeasonEpisodes {
	out := groups[:0]
	for _, g := range groups {
		if s.autoScrapeAllowed(g.LibraryID) {
			out = append(out, g)
		}
	}
	return out
}
