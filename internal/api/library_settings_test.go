package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"lime/internal/config"
)

func TestLibrarySettingsAndMaintenanceAPI(t *testing.T) {
	dir := t.TempDir()
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = []string{dir}
	})

	// 建一个电影库。
	rr := f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "动画", "Path": dir, "Kind": "movies",
	}, f.adminTok)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create library = %d: %s", rr.Code, rr.Body.String())
	}
	var lib struct{ ID string }
	if err := json.Unmarshal(rr.Body.Bytes(), &lib); err != nil {
		t.Fatal(err)
	}
	if lib.ID == "" {
		t.Fatal("library id empty")
	}
	base := "/web/api/libraries/" + lib.ID

	// 全局语言设置：默认 zh-CN / zh,en，保存后更新；非法值 400。
	if rr := f.do(http.MethodPut, "/web/api/settings", map[string]any{
		"MetadataLanguage": "en-US",
		"PosterLanguage":   "zh,ja",
	}, f.adminTok); rr.Code != http.StatusNoContent {
		t.Fatalf("save global language = %d: %s", rr.Code, rr.Body.String())
	}
	rr = f.do(http.MethodGet, "/web/api/settings", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("get settings = %d: %s", rr.Code, rr.Body.String())
	}
	var settings map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if settings["MetadataLanguage"] != "en-US" || settings["PosterLanguage"] != "zh,ja" {
		t.Fatalf("global language = %v / %v", settings["MetadataLanguage"], settings["PosterLanguage"])
	}
	if rr := f.do(http.MethodPut, "/web/api/settings", map[string]any{
		"MetadataLanguage": "xx-YY",
	}, f.adminTok); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad metadata language = %d, want 400", rr.Code)
	}
	if rr := f.do(http.MethodPut, "/web/api/settings", map[string]any{
		"PosterLanguage": "zh,ja,ko,fr",
	}, f.adminTok); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad poster language = %d, want 400", rr.Code)
	}

	// 单库覆盖：空串跟随全局，非空覆盖；返回 Settings 与 Effective。
	rr = f.do(http.MethodPut, base+"/settings", map[string]string{
		"MetadataLanguage": "ja-JP",
		"PosterLanguage":   "original",
		"AutoScrape":       "off",
		"EpisodeStills":    "on",
		"CoverStyle":       "minimal",
		"RealtimeMonitor":  "off",
		"CollectionsGroup": "off",
		"SeriesView":       "episodes",
	}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("save library settings = %d: %s", rr.Code, rr.Body.String())
	}
	var saved struct {
		Settings  map[string]string
		Effective struct {
			MetadataLanguage string
			PosterLanguage   string
			AutoScrape       bool
			EpisodeStills    bool
			CoverStyle       string
			RealtimeMonitor  bool
			CollectionsGroup bool
			SeriesView       string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Settings["metadata_language"] != "ja-JP" || saved.Settings["poster_language"] != "original" {
		t.Fatalf("saved settings = %+v", saved.Settings)
	}
	eff := saved.Effective
	if eff.MetadataLanguage != "ja-JP" || eff.PosterLanguage != "original" ||
		eff.AutoScrape || !eff.EpisodeStills || eff.CoverStyle != "minimal" ||
		eff.RealtimeMonitor || eff.CollectionsGroup || eff.SeriesView != "episodes" {
		t.Fatalf("effective = %+v", eff)
	}

	// 列表接口每库带上 Settings / Effective，供面板展示摘要。
	rr = f.do(http.MethodGet, "/web/api/libraries", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("list libraries = %d: %s", rr.Code, rr.Body.String())
	}
	var libs []struct {
		ID        string
		Settings  map[string]string
		Effective struct {
			MetadataLanguage string
			PosterLanguage   string
			AutoScrape       bool
			SeriesView       string
			CollectionsGroup bool
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &libs); err != nil {
		t.Fatal(err)
	}
	if len(libs) != 1 || libs[0].ID != lib.ID {
		t.Fatalf("libraries = %+v", libs)
	}
	if libs[0].Effective.PosterLanguage != "original" || libs[0].Effective.SeriesView != "episodes" ||
		libs[0].Settings["metadata_language"] != "ja-JP" {
		t.Fatalf("library view = %+v", libs[0])
	}

	// 非法单库值被拒绝，不落库。
	for _, body := range []map[string]string{
		{"MetadataLanguage": "klingon"},
		{"PosterLanguage": "zh,ja,ko,fr"},
		{"AutoScrape": "maybe"},
		{"CoverStyle": "fancy"},
		{"SeriesView": "grid"},
	} {
		if rr := f.do(http.MethodPut, base+"/settings", body, f.adminTok); rr.Code != http.StatusBadRequest {
			t.Fatalf("bad library setting %v = %d, want 400", body, rr.Code)
		}
	}
	if rr := f.do(http.MethodPut, base+"/settings", map[string]string{
		"PosterLanguage": "zh",
	}, f.bobTok); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin save = %d, want 403", rr.Code)
	}

	// 合集折叠与剧集视图按库生效，未覆盖的库跟随全局。
	if f.env.api.collectionsGroupForLibrary(lib.ID) {
		t.Fatal("collections group should be off for library")
	}
	if got := f.env.api.collectionsGroupInLibrary(); !got {
		t.Fatal("global collections group should remain on")
	}
	if got := f.env.api.seriesViewForLibrary(lib.ID); got != "episodes" {
		t.Fatalf("series view for library = %q", got)
	}
	if got := f.env.api.seriesViewValue(); got != "seasons" {
		t.Fatalf("global series view = %q, want seasons", got)
	}
	rr = f.do(http.MethodGet, "/web/api/ui-config?libraryId="+lib.ID, nil, f.bobTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("ui-config = %d: %s", rr.Code, rr.Body.String())
	}
	var cfg struct{ SeriesView string }
	if err := json.Unmarshal(rr.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.SeriesView != "episodes" {
		t.Fatalf("ui-config library view = %q", cfg.SeriesView)
	}
	rr = f.do(http.MethodGet, "/web/api/ui-config", nil, f.bobTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("ui-config global = %d: %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.SeriesView != "seasons" {
		t.Fatalf("ui-config global view = %q", cfg.SeriesView)
	}

	// 清空覆盖（空串）后恢复跟随全局。
	rr = f.do(http.MethodPut, base+"/settings", map[string]string{
		"MetadataLanguage": "",
		"PosterLanguage":   "",
		"CoverStyle":       "",
		"SeriesView":       "",
		"CollectionsGroup": "",
	}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("clear settings = %d: %s", rr.Code, rr.Body.String())
	}
	saved.Settings = nil // 复用 map 时 Unmarshal 不会清掉旧键
	if err := json.Unmarshal(rr.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Settings) != 3 { // AutoScrape / EpisodeStills / RealtimeMonitor 仍保留
		t.Fatalf("settings after clear = %+v", saved.Settings)
	}
	eff = saved.Effective
	if eff.MetadataLanguage != "en-US" || eff.PosterLanguage != "zh,ja" ||
		eff.CoverStyle != "collage" || eff.SeriesView != "seasons" || !eff.CollectionsGroup {
		t.Fatalf("effective after clear = %+v", eff)
	}

	// 维护动作：没配 TMDB Key 时给出 400；未登录 401；普通用户 403。
	if rr := f.do(http.MethodPost, base+"/posters/refresh", nil, f.adminTok); rr.Code != http.StatusBadRequest {
		t.Fatalf("poster refresh without key = %d: %s", rr.Code, rr.Body.String())
	}
	if rr := f.do(http.MethodPost, base+"/scrape", nil, f.adminTok); rr.Code != http.StatusBadRequest {
		t.Fatalf("rescrape without key = %d: %s", rr.Code, rr.Body.String())
	}
	if rr := f.do(http.MethodPost, base+"/scrape", nil, ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("rescrape anonymous = %d, want 401", rr.Code)
	}
	if rr := f.do(http.MethodPost, base+"/posters/refresh", nil, f.bobTok); rr.Code != http.StatusForbidden {
		t.Fatalf("poster refresh non-admin = %d, want 403", rr.Code)
	}
}

type fakeRealtimeMonitor struct{ on bool }

func (f *fakeRealtimeMonitor) Enabled() bool           { return f.on }
func (f *fakeRealtimeMonitor) SetEnabled(b bool) error { f.on = b; return nil }
func (f *fakeRealtimeMonitor) WatchDirs() int          { return 0 }

func TestLibrarySettingChanged(t *testing.T) {
	old := map[string]string{"realtime_monitor": "off", "cover_style": ""}
	// 未提交的 key 不算变化
	if librarySettingChanged(old, map[string]string{}, "realtime_monitor") {
		t.Fatal("omitted key should not count as changed")
	}
	// 提交相同值不算变化
	if librarySettingChanged(old, map[string]string{"realtime_monitor": "OFF"}, "realtime_monitor") {
		t.Fatal("same value should not count as changed")
	}
	// 真正变化才算
	if !librarySettingChanged(old, map[string]string{"realtime_monitor": ""}, "realtime_monitor") {
		t.Fatal("clearing override should count as changed")
	}
	if !librarySettingChanged(old, map[string]string{"cover_style": "minimal"}, "cover_style") {
		t.Fatal("setting cover style should count as changed")
	}
}

// 全局实时监控是总开关：全局关闭时单库设「开启」也不生效，只有「关闭」能关掉。
func TestLibraryRealtimeFollowsGlobalSwitch(t *testing.T) {
	rt := &fakeRealtimeMonitor{on: false}
	env := newTestEnvWithRealtime(t, nil, rt)
	h := env.api
	on := map[string]string{"realtime_monitor": "on"}
	off := map[string]string{"realtime_monitor": "off"}
	if h.libraryEffective(on).RealtimeMonitor {
		t.Fatal("library realtime should stay off when global is off")
	}
	rt.on = true
	if !h.libraryEffective(map[string]string{}).RealtimeMonitor {
		t.Fatal("library should follow global realtime on")
	}
	if !h.libraryEffective(on).RealtimeMonitor {
		t.Fatal("library on should be effective when global is on")
	}
	if h.libraryEffective(off).RealtimeMonitor {
		t.Fatal("library off should override global on")
	}
}
