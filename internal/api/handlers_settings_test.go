package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"lime/internal/store"
)

type fakeRealtime struct {
	on bool
	db *store.DB
}

func (f *fakeRealtime) Enabled() bool  { return f.on }
func (f *fakeRealtime) WatchDirs() int { return 0 }
func (f *fakeRealtime) SetEnabled(v bool) error {
	f.on = v
	return f.db.SetSetting(context.Background(), "realtime_monitor", strconv.FormatBool(v))
}

func TestWebSettingsRealtimeMonitorToggle(t *testing.T) {
	m := &fakeRealtime{on: true}
	env := newTestEnvWithRealtime(t, nil, m)
	m.db = env.db

	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	get := func() map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/web/api/settings", nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET settings = %d: %s", rr.Code, rr.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if got := get()["RealtimeMonitor"]; got != true {
		t.Fatalf("initial RealtimeMonitor = %v, want true", got)
	}

	req := httptest.NewRequest(http.MethodPut, "/web/api/settings",
		bytes.NewBufferString(`{"RealtimeMonitor":false}`))
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("PUT settings = %d: %s", rr.Code, rr.Body.String())
	}
	if m.on {
		t.Fatal("monitor still enabled after toggle")
	}
	if v, err := env.db.GetSetting(context.Background(), "realtime_monitor"); err != nil || v != "false" {
		t.Fatalf("saved setting = %q, %v", v, err)
	}
	if got := get()["RealtimeMonitor"]; got != false {
		t.Fatalf("RealtimeMonitor after toggle = %v, want false", got)
	}
}

func TestWebSettingsProbeWarmup(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin2", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPut, "/web/api/settings",
		bytes.NewBufferString(`{"ProbeWarmup":true,"ProbeScope":"all","ProbeWindow":"01:00-07:00","ProbeMaxRun":"6h"}`))
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}

	for k, want := range map[string]string{
		"probe_scope":   "all",
		"probe_window":  "01:00-07:00",
		"probe_max_run": "6h0m0s",
		"probe_warmup":  "true",
	} {
		if got, _ := env.db.GetSetting(context.Background(), k); got != want {
			t.Fatalf("%s = %q, want %q", k, got, want)
		}
	}

	get := httptest.NewRequest(http.MethodGet, "/web/api/settings", nil)
	get.Header.Set("X-Emby-Token", tok)
	gr := httptest.NewRecorder()
	env.handler.ServeHTTP(gr, get)
	var out map[string]any
	if err := json.Unmarshal(gr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["ProbeScope"] != "all" || out["ProbeWindow"] != "01:00-07:00" || out["ProbeMaxRun"] != "6h" {
		t.Fatalf("GET probe fields = %v / %v / %v", out["ProbeScope"], out["ProbeWindow"], out["ProbeMaxRun"])
	}

	// 非法范围应拒绝
	bad := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(`{"ProbeScope":"everything"}`))
	bad.Header.Set("X-Emby-Token", tok)
	br := httptest.NewRecorder()
	env.handler.ServeHTTP(br, bad)
	if br.Code != http.StatusBadRequest {
		t.Fatalf("invalid scope status = %d", br.Code)
	}
}

func TestWebSettingsIngestTelegram(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin-ingest", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	rr := put(`{"IngestTGEnabled":true,"IngestTGMode":"custom","IngestTGBotToken":"123:abc","IngestTGChatID":"-1001","IngestTGProxy":"http://127.0.0.1:7890","IngestTGDelay":"2m","IngestTGMaxWait":"10m","IngestTGBulkLimit":50}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}
	cfg := env.api.ingestTGConfig()
	if !cfg.Enabled || cfg.Token != "123:abc" || cfg.ChatID != "-1001" {
		t.Fatalf("custom config = %+v", cfg)
	}
	if got, _ := env.db.GetSetting(context.Background(), "ingest_tg_delay"); got != "2m" {
		t.Fatalf("delay = %q, want 2m", got)
	}
	if got, _ := env.db.GetSetting(context.Background(), "ingest_tg_bulk_limit"); got != "50" {
		t.Fatalf("bulk = %q, want 50", got)
	}

	// 切回复用播放 Bot：Token/Chat 应该跟着播放配置走。
	if err := env.db.SetSetting(context.Background(), "tg_bot_token", "999:play"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting(context.Background(), "tg_chat_id", "-2002"); err != nil {
		t.Fatal(err)
	}
	rr = put(`{"IngestTGMode":"playback"}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("PUT playback = %d: %s", rr.Code, rr.Body.String())
	}
	cfg = env.api.ingestTGConfig()
	if !cfg.Enabled || cfg.Token != "999:play" || cfg.ChatID != "-2002" {
		t.Fatalf("playback config = %+v", cfg)
	}

	// 非法延迟必须拒绝。
	if rr = put(`{"IngestTGDelay":"1s"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid delay = %d, want 400", rr.Code)
	}
}

// 面板回显的星号占位不能被当成新密钥写库，否则保存一次就把真 token 覆盖了。
func TestWebSettingsMaskedSecretsIgnored(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin-mask", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	for key, val := range map[string]string{
		"tg_bot_token":        "123:play",
		"ingest_tg_bot_token": "456:ingest",
		"webhook_secret":      "hook-secret",
	} {
		if err := env.db.SetSetting(context.Background(), key, val); err != nil {
			t.Fatal(err)
		}
	}

	body := `{"TGBotToken":"********","IngestTGBotToken":"********","WebhookSecret":"********"}`
	req := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(body))
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d: %s", rr.Code, rr.Body.String())
	}

	for key, want := range map[string]string{
		"tg_bot_token":        "123:play",
		"ingest_tg_bot_token": "456:ingest",
		"webhook_secret":      "hook-secret",
	} {
		if got, _ := env.db.GetSetting(context.Background(), key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}

	// 面板需要知道「已配置」并拿到掩码提示，输入框才能显示星号。
	req = httptest.NewRequest(http.MethodGet, "/web/api/settings", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"TGBotTokenSet", "IngestTGBotTokenSet", "WebhookSecretSet"} {
		if v, _ := out[field].(bool); !v {
			t.Fatalf("%s = %v, want true", field, out[field])
		}
	}
	for _, field := range []string{"TGBotTokenHint", "IngestTGBotTokenHint"} {
		if v, _ := out[field].(string); v == "" || !strings.Contains(v, "****") {
			t.Fatalf("%s = %q", field, v)
		}
	}
}

func TestWebBackupCreatesSnapshot(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin3", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/web/api/backup", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("backup = %d: %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	name, _ := out["File"].(string)
	if name == "" {
		t.Fatalf("no backup file in response: %s", rr.Body.String())
	}
	if _, err := os.Stat(filepath.Join(env.cfg.DataDir, name)); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}
}

func TestWebSettingsBackupSchedule(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin4", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	put := func(body string) int {
		req := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := put(`{"BackupDailyAt":"01:40","BackupKeep":5}`); code != http.StatusNoContent {
		t.Fatalf("PUT = %d", code)
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_daily_at"); v != "01:40" {
		t.Fatalf("backup_daily_at = %q", v)
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_keep"); v != "5" {
		t.Fatalf("backup_keep = %q", v)
	}
	if code := put(`{"BackupDailyAt":"25:99"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid time status = %d", code)
	}
	if code := put(`{"BackupKeep":0}`); code != http.StatusBadRequest {
		t.Fatalf("invalid keep status = %d", code)
	}
}

func TestWebSettingsBackupDir(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin5", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	put := func(body string) int {
		req := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr.Code
	}

	if code := put(`{"BackupDir":"relative/backups"}`); code != http.StatusBadRequest {
		t.Fatalf("relative dir status = %d, want 400", code)
	}

	dir := t.TempDir()
	if code := put(fmt.Sprintf(`{"BackupDir":%q}`, dir)); code != http.StatusNoContent {
		t.Fatalf("valid dir status = %d", code)
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_dir"); v != dir {
		t.Fatalf("backup_dir = %q, want %q", v, dir)
	}

	// 手动备份应落在新目录，并从新目录做保留份数清理。
	req := httptest.NewRequest(http.MethodPost, "/web/api/backup", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("backup = %d: %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if got, _ := out["Dir"].(string); got != dir {
		t.Fatalf("response Dir = %q, want %q", got, dir)
	}
	name, _ := out["File"].(string)
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		t.Fatalf("backup file missing in custom dir: %v", err)
	}

	// 清空 = 回到默认目录。
	if code := put(`{"BackupDir":""}`); code != http.StatusNoContent {
		t.Fatalf("clear dir status = %d", code)
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_dir"); v != "" {
		t.Fatalf("backup_dir after clear = %q", v)
	}
	if got := env.api.backupDir(); got != env.cfg.DataDir {
		t.Fatalf("effective dir = %q, want %q", got, env.cfg.DataDir)
	}
}
