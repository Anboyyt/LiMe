package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	old, ok := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func TestParseLibrariesMultiPath(t *testing.T) {
	specs := parseLibraries("媒体库|/strm,/media/a , /media/b|mixed")
	if len(specs) != 1 {
		t.Fatalf("got %d specs, want 1: %+v", len(specs), specs)
	}
	want := []string{
		filepath.Clean("/strm"),
		filepath.Clean("/media/a"),
		filepath.Clean("/media/b"),
	}
	if !reflect.DeepEqual(specs[0].Paths, want) {
		t.Fatalf("paths = %v, want %v", specs[0].Paths, want)
	}
	if specs[0].Path != want[0] {
		t.Fatalf("Path = %q, want %q", specs[0].Path, want[0])
	}
	if specs[0].Kind != "mixed" {
		t.Fatalf("kind = %q, want mixed", specs[0].Kind)
	}
}

func TestParseLibrariesCustomMountNames(t *testing.T) {
	// 容器内挂载点名字随意，中文也照常解析。
	specs := parseLibraries("媒体库|/strm,/资料库,/动画库|mixed")
	if len(specs) != 1 {
		t.Fatalf("got %d specs, want 1: %+v", len(specs), specs)
	}
	want := []string{
		filepath.Clean("/strm"),
		filepath.Clean("/资料库"),
		filepath.Clean("/动画库"),
	}
	if !reflect.DeepEqual(specs[0].Paths, want) {
		t.Fatalf("paths = %v, want %v", specs[0].Paths, want)
	}
}

func TestParseLibrariesLegacySinglePath(t *testing.T) {
	specs := parseLibraries("电影|/strm/Movies|movies;剧集|/strm/TV|tvshows")
	if len(specs) != 2 {
		t.Fatalf("got %d specs, want 2: %+v", len(specs), specs)
	}
	if specs[0].Name != "电影" || specs[0].Kind != "movies" || len(specs[0].Paths) != 1 {
		t.Fatalf("unexpected first spec: %+v", specs[0])
	}
	if specs[1].Name != "剧集" || specs[1].Kind != "tvshows" {
		t.Fatalf("unexpected second spec: %+v", specs[1])
	}
}

func TestParseLibrariesGlob(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"disk1", "disk2"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 文件不应该被当成库路径，隐藏目录也跳过。
	if err := os.WriteFile(filepath.Join(root, "not-a-dir"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}

	specs := parseLibraries("媒体库|" + filepath.Join(root, "*") + "|mixed")
	if len(specs) != 1 {
		t.Fatalf("got %d specs, want 1: %+v", len(specs), specs)
	}
	want := []string{
		filepath.Join(root, "disk1"),
		filepath.Join(root, "disk2"),
	}
	if !reflect.DeepEqual(specs[0].Paths, want) {
		t.Fatalf("paths = %v, want %v", specs[0].Paths, want)
	}
}

func TestParseLibrariesGlobNoMatchDropped(t *testing.T) {
	if specs := parseLibraries("媒体库|" + filepath.Join(t.TempDir(), "nope", "*") + "|mixed"); len(specs) != 0 {
		t.Fatalf("want no spec, got %+v", specs)
	}
}

func TestGetboolAuto(t *testing.T) {
	cases := []struct {
		raw     string
		set     bool
		enabled bool
		auto    bool
	}{
		{set: false, enabled: true, auto: true},
		{raw: "", set: true, enabled: true, auto: true},
		{raw: "auto", set: true, enabled: true, auto: true},
		{raw: "true", set: true, enabled: true, auto: false},
		{raw: "1", set: true, enabled: true, auto: false},
		{raw: "yes", set: true, enabled: true, auto: false},
		{raw: "false", set: true, enabled: false, auto: false},
		{raw: "0", set: true, enabled: false, auto: false},
		{raw: "off", set: true, enabled: false, auto: false},
		{raw: "garbage", set: true, enabled: true, auto: true},
	}
	for _, c := range cases {
		if c.set {
			t.Setenv("LIME_TEST_AUTO", c.raw)
		} else {
			unsetEnv(t, "LIME_TEST_AUTO")
		}
		enabled, auto := getboolAuto("LIME_TEST_AUTO")
		if enabled != c.enabled || auto != c.auto {
			t.Fatalf("getboolAuto(%q) = %v,%v; want %v,%v", c.raw, enabled, auto, c.enabled, c.auto)
		}
	}
}

func TestLoadPlaybackDefaultsToAuto(t *testing.T) {
	unsetEnv(t, "LIME_RESOLVE_REDIRECT")
	unsetEnv(t, "LIME_PLAYBACK_DIRECT_URL")

	cfg := Load()
	if !cfg.ResolveRedirect || !cfg.ResolveRedirectAuto {
		t.Fatalf("resolve = %v auto=%v, want auto", cfg.ResolveRedirect, cfg.ResolveRedirectAuto)
	}
	if !cfg.PlaybackDirectURL || !cfg.PlaybackDirectURLAuto {
		t.Fatalf("direct = %v auto=%v, want auto", cfg.PlaybackDirectURL, cfg.PlaybackDirectURLAuto)
	}
}

func TestLoadDownloadMode(t *testing.T) {
	cases := []struct {
		raw  string
		set  bool
		want string
	}{
		{set: false, want: "redirect"},
		{raw: "", set: true, want: "redirect"},
		{raw: "redirect", set: true, want: "redirect"},
		{raw: "proxy", set: true, want: "proxy"},
		{raw: "relay", set: true, want: "proxy"},
		{raw: "off", set: true, want: "off"},
		{raw: "false", set: true, want: "off"},
		{raw: "garbage", set: true, want: "redirect"},
	}
	for _, c := range cases {
		if c.set {
			t.Setenv("LIME_DOWNLOAD_MODE", c.raw)
		} else {
			unsetEnv(t, "LIME_DOWNLOAD_MODE")
		}
		if got := Load().DownloadMode; got != c.want {
			t.Fatalf("DownloadMode(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestLoadSQLiteDefaults(t *testing.T) {
	unsetEnv(t, "LIME_SQLITE_CACHE_MB")
	unsetEnv(t, "LIME_SQLITE_MMAP_MB")

	cfg := Load()
	if cfg.SQLiteCacheMB != 32 {
		t.Fatalf("SQLiteCacheMB = %d, want 32", cfg.SQLiteCacheMB)
	}
	if cfg.SQLiteMmapMB != 256 {
		t.Fatalf("SQLiteMmapMB = %d, want 256", cfg.SQLiteMmapMB)
	}
}

func TestLoadSQLiteOverrides(t *testing.T) {
	t.Setenv("LIME_SQLITE_CACHE_MB", "16")
	t.Setenv("LIME_SQLITE_MMAP_MB", "64")

	cfg := Load()
	if cfg.SQLiteCacheMB != 16 || cfg.SQLiteMmapMB != 64 {
		t.Fatalf("sqlite = %d/%d, want 16/64", cfg.SQLiteCacheMB, cfg.SQLiteMmapMB)
	}
}

func TestLoadPlaybackExplicitValues(t *testing.T) {
	t.Setenv("LIME_RESOLVE_REDIRECT", "false")
	t.Setenv("LIME_PLAYBACK_DIRECT_URL", "true")

	cfg := Load()
	if cfg.ResolveRedirect || cfg.ResolveRedirectAuto {
		t.Fatalf("resolve = %v auto=%v, want off", cfg.ResolveRedirect, cfg.ResolveRedirectAuto)
	}
	if !cfg.PlaybackDirectURL || cfg.PlaybackDirectURLAuto {
		t.Fatalf("direct = %v auto=%v, want strict on", cfg.PlaybackDirectURL, cfg.PlaybackDirectURLAuto)
	}
}

func TestProbeOptimizedDefaultsAndAliases(t *testing.T) {
	for _, k := range []string{
		"LIME_PROBE_WORKERS", "LIME_PROBE_TIMEOUT",
		"LIME_PROBE_WARMUP", "LIME_PROBE_NIGHTLY_ENABLED",
		"LIME_PROBE_WARMUP_LIMIT", "LIME_PROBE_NIGHTLY_BATCH",
		"LIME_PROBE_SCOPE", "LIME_PROBE_NIGHTLY_SCOPE",
		"LIME_PROBE_WINDOW", "LIME_PROBE_NIGHTLY_WINDOW",
		"LIME_PROBE_MAX_RUN", "LIME_PROBE_NIGHTLY_MAX_RUN",
		"LIME_PROBE_INGEST_MAX", "LIME_PROBE_RECENT_DAYS",
	} {
		unsetEnv(t, k)
	}
	c := Load()
	if c.ProbeWorkers != 2 || c.ProbeWarmupLimit != 200 ||
		c.ProbeScope != "recent" || c.ProbeWindow != "03:00-09:00" ||
		c.ProbeMaxRun != 0 || c.ProbeIngestMax != 0 || c.ProbeRecentDays != 30 {
		t.Fatalf("probe defaults = workers %d batch %d scope %q window %q maxrun %v ingest %d recent %d",
			c.ProbeWorkers, c.ProbeWarmupLimit, c.ProbeScope, c.ProbeWindow,
			c.ProbeMaxRun, c.ProbeIngestMax, c.ProbeRecentDays)
	}

	t.Setenv("LIME_PROBE_WORKERS", "8")
	t.Setenv("LIME_PROBE_INGEST_MAX", "50")
	t.Setenv("LIME_PROBE_WARMUP_WINDOW", "02:00-08:00")
	t.Setenv("LIME_PROBE_NIGHTLY_WINDOW", "01:00-09:00")
	t.Setenv("LIME_PROBE_WARMUP_LIMIT", "50")
	t.Setenv("LIME_PROBE_NIGHTLY_BATCH", "300")
	c = Load()
	if c.ProbeWorkers != 8 || c.ProbeIngestMax != 50 ||
		c.ProbeWindow != "01:00-09:00" || c.ProbeWarmupLimit != 300 {
		t.Fatalf("probe overrides = workers %d ingest %d window %q batch %d",
			c.ProbeWorkers, c.ProbeIngestMax, c.ProbeWindow, c.ProbeWarmupLimit)
	}
}

// TestDefaultVersionFormat 守住给客户端看的伪装版本号：
// jellyfin-sdk-kotlin 的 ServerVersion.fromString 只接受 3/4 段纯数字，
// 且 Flow 0.10.4+ 把最低支持版本定在 12.0.0。
func TestDefaultVersionFormat(t *testing.T) {
	parts := strings.Split(DefaultVersion, ".")
	if len(parts) != 3 && len(parts) != 4 {
		t.Fatalf("DefaultVersion %q must have 3 or 4 numeric parts", DefaultVersion)
	}
	nums := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			t.Fatalf("DefaultVersion %q has non-numeric part %q", DefaultVersion, p)
		}
		nums[i] = n
	}
	if nums[0] < 12 {
		t.Fatalf("DefaultVersion %q is below Flow's minimum 12.0.0", DefaultVersion)
	}
}
