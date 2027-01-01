package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"lime/internal/library"
	"lime/internal/store"
	"lime/internal/tmdb"
)

const (
	// settingMetadataLanguage 是全局元数据语言（标题、简介、演员名、类型名）。
	settingMetadataLanguage = "tmdb_language"
	// settingPosterLanguage 是全局海报语言偏好（original / textless / zh,en）。
	settingPosterLanguage = "poster_language"
)

// metadataLanguageChoices 是面板可选元数据语言（带地区的 BCP 47 代码）。
// TMDB 的 language 参数取值，与前端下拉选项一一对应。
var metadataLanguageChoices = []string{
	"zh-CN", "zh-TW", "zh-HK", "en-US", "ja-JP", "ko-KR", "fr-FR", "de-DE",
	"es-ES", "it-IT", "ru-RU", "pt-BR", "th-TH", "ar-SA", "hi-IN", "id-ID",
	"tr-TR", "pl-PL", "nl-NL", "sv-SE", "vi-VN",
}

func normalizeMetadataLanguage(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", true
	}
	for _, choice := range metadataLanguageChoices {
		if strings.EqualFold(choice, v) {
			return choice, true
		}
	}
	return "", false
}

// normalizeOnOff 规范化单库的开关类设置："" 跟随全局，on / off 显式覆盖。
func normalizeOnOff(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "on", "true", "1":
		return "on", true
	case "off", "false", "0":
		return "off", true
	}
	return "", false
}

func normalizeCoverStyle(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "minimal":
		return "minimal"
	case "latest":
		return "latest"
	default:
		return "collage"
	}
}

// globalMetadataLanguage 返回全局元数据语言：设置页保存值 > 环境变量 > zh-CN。
func (h *Handler) globalMetadataLanguage() string {
	if v, err := h.db.GetSetting(context.Background(), settingMetadataLanguage); err == nil {
		if norm, ok := normalizeMetadataLanguage(v); ok && norm != "" {
			return norm
		}
	}
	if v := strings.TrimSpace(h.cfg.TMDBLanguage); v != "" {
		return v
	}
	return "zh-CN"
}

// globalPosterPref 返回全局海报语言偏好，未设置或非法时用默认（中文优先）。
func (h *Handler) globalPosterPref() string {
	if v, err := h.db.GetSetting(context.Background(), settingPosterLanguage); err == nil {
		if norm, ok := tmdb.NormalizePosterPref(v); ok && norm != "" {
			return norm
		}
	}
	return tmdb.DefaultPosterPref
}

// libraryEffective 是某个媒体库实际生效的设置（单库覆盖 > 全局默认）。
type libraryEffective struct {
	MetadataLanguage string `json:"MetadataLanguage"`
	PosterLanguage   string `json:"PosterLanguage"`
	AutoScrape       bool   `json:"AutoScrape"`
	EpisodeStills    bool   `json:"EpisodeStills"`
	CoverStyle       string `json:"CoverStyle"`
	RealtimeMonitor  bool   `json:"RealtimeMonitor"`
	CollectionsGroup bool   `json:"CollectionsGroup"`
	SeriesView       string `json:"SeriesView"`
}

func (h *Handler) libraryEffective(kv map[string]string) libraryEffective {
	eff := libraryEffective{
		MetadataLanguage: h.globalMetadataLanguage(),
		PosterLanguage:   h.globalPosterPref(),
		AutoScrape:       true,
		EpisodeStills:    h.scraper != nil && h.scraper.EpisodeStills(),
		CoverStyle:       h.libraryCoverStyle(),
		RealtimeMonitor:  h.realtime != nil && h.realtime.Enabled(),
		CollectionsGroup: h.collectionsGroupInLibrary(),
		SeriesView:       h.seriesViewValue(),
	}
	if v, ok := normalizeMetadataLanguage(kv[store.LibSettingMetadataLanguage]); ok && v != "" {
		eff.MetadataLanguage = v
	}
	if v := kv[store.LibSettingPosterLanguage]; v != "" {
		if norm, ok := tmdb.NormalizePosterPref(v); ok && norm != "" {
			eff.PosterLanguage = norm
		}
	}
	applyLibraryOverrides(&eff, kv)
	return eff
}

func applyLibraryOverrides(eff *libraryEffective, kv map[string]string) {
	if strings.EqualFold(kv[store.LibSettingAutoScrape], "off") {
		eff.AutoScrape = false
	}
	switch strings.ToLower(strings.TrimSpace(kv[store.LibSettingEpisodeStills])) {
	case "on":
		eff.EpisodeStills = true
	case "off":
		eff.EpisodeStills = false
	}
	if v := kv[store.LibSettingCoverStyle]; v != "" {
		eff.CoverStyle = normalizeCoverStyle(v)
	}
	// 全局实时监控是总开关：全局关闭时单库设「开启」也不会启动监听；
	// 单库「关闭」始终能关闭该库的监听。
	if strings.EqualFold(strings.TrimSpace(kv[store.LibSettingRealtimeMonitor]), "off") {
		eff.RealtimeMonitor = false
	}
	switch strings.ToLower(strings.TrimSpace(kv[store.LibSettingCollectionsGroup])) {
	case "on":
		eff.CollectionsGroup = true
	case "off":
		eff.CollectionsGroup = false
	}
	if v := strings.ToLower(strings.TrimSpace(kv[store.LibSettingSeriesView])); v != "" {
		eff.SeriesView = normalizeSeriesView(v)
	}
}

// libraryWebView 是面板媒体库列表的返回项：库基本信息 + 单库覆盖值 + 生效值。
type libraryWebView struct {
	store.LibraryStat
	Settings      map[string]string      `json:"Settings"`
	Effective     libraryEffective       `json:"Effective"`
	Scanning      bool                   `json:"Scanning"`
	ScanBusy      bool                   `json:"ScanBusy"`
	LastScan      *library.LibScanStatus `json:"LastScan"`
	ScrapeRunning bool                   `json:"ScrapeRunning"`
	PosterRunning bool                   `json:"PosterRunning"`
}

func (h *Handler) libraryWebViews(r *http.Request, libs []store.LibraryStat) []libraryWebView {
	all, err := h.db.AllLibrarySettings(r.Context())
	if err != nil {
		all = nil
	}
	var scanSt library.Status
	if h.scanner != nil {
		scanSt = h.scanner.Status()
	}
	scrapeRunning := h.scraper != nil && h.scraper.Status().Running
	posterRunning := h.scraper != nil && h.scraper.PosterStatus().Running
	out := make([]libraryWebView, 0, len(libs))
	for _, lib := range libs {
		kv := all[lib.ID]
		if kv == nil {
			kv = map[string]string{}
		}
		view := libraryWebView{
			LibraryStat:   lib,
			Settings:      kv,
			Effective:     h.libraryEffective(kv),
			Scanning:      scanSt.Running && scanSt.LibraryID == lib.ID,
			ScanBusy:      scanSt.Running,
			ScrapeRunning: scrapeRunning,
			PosterRunning: posterRunning,
		}
		if h.scanner != nil {
			if ls, ok := h.scanner.LibScanStatus(lib.ID); ok {
				st := ls
				view.LastScan = &st
			}
		}
		out = append(out, view)
	}
	return out
}

// librarySettingChanged 判断单库持久化的某个 key 在本次保存里是否真的变化。
// 只有覆盖值真正变化时才重启实时监控或重新预生成封面，避免改个库名也触发重活。
func librarySettingChanged(oldKV, newKV map[string]string, key string) bool {
	nv, ok := newKV[key]
	if !ok {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(oldKV[key]), strings.TrimSpace(nv))
}

type librarySettingsPayload struct {
	MetadataLanguage *string `json:"MetadataLanguage"`
	PosterLanguage   *string `json:"PosterLanguage"`
	AutoScrape       *string `json:"AutoScrape"`
	EpisodeStills    *string `json:"EpisodeStills"`
	CoverStyle       *string `json:"CoverStyle"`
	RealtimeMonitor  *string `json:"RealtimeMonitor"`
	CollectionsGroup *string `json:"CollectionsGroup"`
	SeriesView       *string `json:"SeriesView"`
}

// collectLibrarySettings 校验面板提交的单库设置；空串表示删除覆盖、跟随全局。
func collectLibrarySettings(p *librarySettingsPayload) (map[string]string, error) {
	kv := make(map[string]string, 8)
	if p.MetadataLanguage != nil {
		v, ok := normalizeMetadataLanguage(*p.MetadataLanguage)
		if !ok {
			return nil, badSetting("不支持的元数据语言")
		}
		kv[store.LibSettingMetadataLanguage] = v
	}
	if p.PosterLanguage != nil {
		v, ok := tmdb.NormalizePosterPref(*p.PosterLanguage)
		if !ok {
			return nil, badSetting("海报语言格式应为 original / textless / zh,ja 这样的语言列表")
		}
		kv[store.LibSettingPosterLanguage] = v
	}
	onOff := []struct {
		raw *string
		key string
		msg string
	}{
		{p.AutoScrape, store.LibSettingAutoScrape, "自动刮削只能是 on / off"},
		{p.EpisodeStills, store.LibSettingEpisodeStills, "单集封面策略只能是 on / off"},
		{p.RealtimeMonitor, store.LibSettingRealtimeMonitor, "实时监控只能是 on / off"},
		{p.CollectionsGroup, store.LibSettingCollectionsGroup, "合集折叠只能是 on / off"},
	}
	for _, item := range onOff {
		if item.raw == nil {
			continue
		}
		v, ok := normalizeOnOff(*item.raw)
		if !ok {
			return nil, badSetting(item.msg)
		}
		kv[item.key] = v
	}
	if p.CoverStyle != nil {
		v := strings.ToLower(strings.TrimSpace(*p.CoverStyle))
		switch v {
		case "", "collage", "minimal", "latest":
			kv[store.LibSettingCoverStyle] = v
		default:
			return nil, badSetting("封面样式只能是 collage / minimal / latest")
		}
	}
	if p.SeriesView != nil {
		v := strings.ToLower(strings.TrimSpace(*p.SeriesView))
		switch v {
		case "":
			kv[store.LibSettingSeriesView] = ""
		case "seasons", "episodes":
			kv[store.LibSettingSeriesView] = v
		default:
			return nil, badSetting("默认剧集视图只能是 seasons / episodes")
		}
	}
	return kv, nil
}

// webLibrarySettings 保存单个媒体库的覆盖设置（PUT /web/api/libraries/{id}/settings）。
func (h *Handler) webLibrarySettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := h.db.GetLibrary(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	var p librarySettingsPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	oldKV, _ := h.db.LibrarySettings(r.Context(), id)
	kv, err := collectLibrarySettings(&p)
	if err != nil {
		writeSettingsError(w, err)
		return
	}
	if err := h.db.SetLibrarySettings(r.Context(), id, kv); err != nil {
		writeError(w, http.StatusInternalServerError, "save library settings failed")
		return
	}
	if librarySettingChanged(oldKV, kv, store.LibSettingRealtimeMonitor) {
		go h.reloadRealtime()
	}
	if librarySettingChanged(oldKV, kv, store.LibSettingCoverStyle) {
		go h.PreGenerateCovers()
	}
	saved, _ := h.db.LibrarySettings(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{
		"Settings":  saved,
		"Effective": h.libraryEffective(saved),
	})
}

// reloadRealtime 让实时监控按新的按库开关重建目录监听（仅支持 Reload 的实现）。
func (h *Handler) reloadRealtime() {
	if h.realtime == nil {
		return
	}
	if r, ok := h.realtime.(interface{ Reload() }); ok {
		r.Reload()
	}
}

// webLibraryPosterRefresh 只重下指定媒体库的海报（跳过 poster_locked 的手动封面）。
func (h *Handler) webLibraryPosterRefresh(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := h.db.GetLibrary(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	if h.scraper == nil || !h.scraper.Enabled() {
		writeError(w, http.StatusBadRequest, "未配置 TMDB Key，无法下载海报")
		return
	}
	if !h.scraper.StartPosterBackfillLibrary(id) {
		writeError(w, http.StatusConflict, "图片回填正在进行")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"Started": true})
}

// webLibraryRescrape 手动重新刮削指定媒体库（不受单库自动刮削开关限制）。
func (h *Handler) webLibraryRescrape(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	lib, err := h.db.GetLibrary(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	if h.scraper == nil || !h.scraper.Enabled() {
		writeError(w, http.StatusBadRequest, "未配置 TMDB Key，无法重新刮削")
		return
	}
	if h.scraper.Status().Running {
		writeError(w, http.StatusConflict, "刮削进行中")
		return
	}
	missing := r.URL.Query().Get("missing") == "1"
	go func(libID, name string, missingOnly bool) {
		var (
			n   int
			err error
		)
		if missingOnly {
			n, err = h.scraper.ScrapeLibraryMissing(libID)
		} else {
			n, err = h.scraper.ScrapeLibrary(libID)
		}
		if err != nil {
			h.log.Error("library rescrape failed", "library", name, "missing", missingOnly, "err", err)
			return
		}
		h.log.Info("library rescrape done", "library", name, "missing", missingOnly, "items", n)
	}(id, lib.Name, missing)
	writeJSON(w, http.StatusAccepted, map[string]any{"Started": true, "Missing": missing})
}

// applyLanguageSettings 保存全局元数据语言与默认海报语言。
func (h *Handler) applyLanguageSettings(p *webSettingsPayload) error {
	if p.MetadataLanguage != nil {
		v, ok := normalizeMetadataLanguage(*p.MetadataLanguage)
		if !ok {
			return badSetting("不支持的元数据语言")
		}
		if err := h.saveSetting(settingMetadataLanguage, v); err != nil {
			return err
		}
	}
	if p.PosterLanguage != nil {
		v, ok := tmdb.NormalizePosterPref(*p.PosterLanguage)
		if !ok {
			return badSetting("海报语言格式应为 original / textless / zh,ja 这样的语言列表")
		}
		if err := h.saveSetting(settingPosterLanguage, v); err != nil {
			return err
		}
	}
	return nil
}
