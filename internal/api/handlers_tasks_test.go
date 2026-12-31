package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lime/internal/scrape"
	"lime/internal/store"
)

// TestWebTasksActive 校验概览页「后台任务」接口的返回结构。
func TestWebTasksActive(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "taskadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting(context.Background(), "scan_daily_at", "03:00"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting(context.Background(), "backup_daily_at", "off"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.RecordTaskRun(context.Background(), "backup", 100, 200, "ok", "自动备份 test.db"); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/web/api/tasks/active", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var out struct {
		Now     int64
		Running int
		Tasks   []struct {
			Key       string
			Title     string
			State     string
			Detail    string
			Schedule  string
			NextRunAt int64
			Processed int
			Total     int
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	if out.Now == 0 {
		t.Fatal("Now is zero")
	}

	byKey := map[string]int{}
	for i, task := range out.Tasks {
		byKey[task.Key] = i
	}
	i, ok := byKey["scan"]
	if !ok {
		t.Fatalf("scan task missing: %+v", out.Tasks)
	}
	if out.Tasks[i].Schedule != "每天 03:00" {
		t.Errorf("scan schedule = %q, want 每天 03:00", out.Tasks[i].Schedule)
	}
	if out.Tasks[i].NextRunAt <= out.Now {
		t.Errorf("scan next run = %d, want > now %d", out.Tasks[i].NextRunAt, out.Now)
	}

	b, ok := byKey["backup"]
	if !ok {
		t.Fatalf("backup task missing")
	}
	if out.Tasks[b].State != "off" {
		t.Errorf("backup state = %q, want off", out.Tasks[b].State)
	}
	if out.Tasks[b].Detail != "已关闭定时备份" {
		t.Errorf("backup detail = %q", out.Tasks[b].Detail)
	}
}

// 扫描任务要把新进度字段透传给面板：Walked/Queued/WalkDone/Mode，
// Total 是本轮候选数而不是整库片源数。
func TestWebTasksActiveScanProgressFields(t *testing.T) {
	env := newTestEnv(t)
	root := t.TempDir()
	p := filepath.Join(root, "电影", "a.strm")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("http://host/strm/1?drive_id=6&file_id=a&size=1&file_name=a.mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	lib, err := env.db.UpsertLibrary(context.Background(), "progress", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := env.api.scanner.ScanLibrary(lib.ID); err != nil || n != 1 {
		t.Fatalf("scan = %d, %v", n, err)
	}

	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "progressadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/web/api/tasks/active", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Tasks []struct {
			Key       string
			Mode      string
			Walked    int
			Queued    int
			Processed int
			Total     int
			WalkDone  bool
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}
	for _, task := range out.Tasks {
		if task.Key != "scan" {
			continue
		}
		if task.Mode != "full" || !task.WalkDone {
			t.Fatalf("scan mode/walkdone = %q/%v", task.Mode, task.WalkDone)
		}
		if task.Walked != 1 || task.Queued != 1 || task.Total != 1 || task.Processed != 1 {
			t.Fatalf("scan progress = %+v, want 1/1/1/1", task)
		}
		return
	}
	t.Fatal("scan task missing")
}

// TestWebTaskActionBackupToggle 校验任务行按钮的接口：关闭定时备份会记住
// 原时间，重新开启时恢复，不会把用户自定义的档期冲掉。
func TestWebTaskActionBackupToggle(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "taskctrl", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting(context.Background(), "backup_daily_at", "01:40"); err != nil {
		t.Fatal(err)
	}

	do := func(key, action string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"Key": key, "Action": action})
		req := httptest.NewRequest(http.MethodPost, "/web/api/tasks/action", bytes.NewReader(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	if rr := do("backup", "disable"); rr.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rr.Code, rr.Body.String())
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_daily_at"); v != "off" {
		t.Fatalf("backup_daily_at = %q, want off", v)
	}
	if v, _ := env.db.GetSetting(context.Background(), backupAtPrevKey); v != "01:40" {
		t.Fatalf("prev = %q, want 01:40", v)
	}

	if rr := do("backup", "enable"); rr.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rr.Code, rr.Body.String())
	}
	if v, _ := env.db.GetSetting(context.Background(), "backup_daily_at"); v != "01:40" {
		t.Fatalf("restored backup_daily_at = %q, want 01:40", v)
	}

	if rr := do("nope", "disable"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown task = %d, want 404", rr.Code)
	}
}

// 片头片尾任务必须常驻概览「后台任务」，关闭时也能看到并直接开启。
func TestWebTasksSegmentVisibleAndToggle(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "segadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	type taskRow struct {
		Key     string
		State   string
		Detail  string
		Actions []struct {
			Key   string
			Label string
		}
	}
	getTask := func() (taskRow, bool) {
		req := httptest.NewRequest(http.MethodGet, "/web/api/tasks/active", nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
		}
		var out struct{ Tasks []taskRow }
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("json: %v", err)
		}
		for _, task := range out.Tasks {
			if task.Key == "segment" {
				return task, true
			}
		}
		return taskRow{}, false
	}
	action := func(act string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"Key": "segment", "Action": act})
		req := httptest.NewRequest(http.MethodPost, "/web/api/tasks/action", bytes.NewReader(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	task, ok := getTask()
	if !ok {
		t.Fatal("segment task missing when disabled")
	}
	if task.State != "off" || task.Detail == "" {
		t.Fatalf("disabled segment task = %+v, want off with detail", task)
	}
	if len(task.Actions) != 1 || task.Actions[0].Key != "enable" {
		t.Fatalf("disabled segment actions = %+v, want enable", task.Actions)
	}

	if rr := action("enable"); rr.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rr.Code, rr.Body.String())
	}
	if v, _ := env.db.GetSetting(context.Background(), "segment_extract"); v != "true" {
		t.Fatalf("segment_extract = %q, want true", v)
	}
	task, ok = getTask()
	if !ok {
		t.Fatal("segment task missing after enable")
	}
	if task.State == "off" {
		t.Fatalf("enabled segment task = %+v, should not be off", task)
	}
	hasDisable := false
	for _, a := range task.Actions {
		if a.Key == "disable" {
			hasDisable = true
		}
	}
	if !hasDisable {
		t.Fatalf("enabled segment actions = %+v, want disable", task.Actions)
	}

	if rr := action("disable"); rr.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rr.Code, rr.Body.String())
	}
	if v, _ := env.db.GetSetting(context.Background(), "segment_extract"); v != "false" {
		t.Fatalf("segment_extract = %q, want false", v)
	}
	task, _ = getTask()
	if task.State != "off" {
		t.Fatalf("disabled segment state = %q, want off", task.State)
	}

	if rr := action("bogus"); rr.Code != http.StatusBadRequest {
		t.Fatalf("bogus action = %d, want 400", rr.Code)
	}
}

// 片源探测暂停只影响探测任务，片头片尾分析仍是独立任务，不显示已暂停。
func TestWebTasksSegmentIgnoresProbePause(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "segpause", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting(context.Background(), "segment_extract", "true"); err != nil {
		t.Fatal(err)
	}
	env.api.prober.SetPaused(true)

	req := httptest.NewRequest(http.MethodGet, "/web/api/tasks/active", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Tasks []struct {
			Key    string
			State  string
			Detail string
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, task := range out.Tasks {
		if task.Key != "segment" {
			continue
		}
		if task.State == "paused" || strings.Contains(task.Detail, "探测已暂停") {
			t.Fatalf("segment task followed probe pause: %+v", task)
		}
		return
	}
	t.Fatal("segment task missing")
}

// 空闲时任务卡片也要给出「开始」类按钮，不能只在运行中才显示操作。
func TestWebTasksActiveIdleActions(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "taskadmin2", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/web/api/tasks/active", nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var out struct {
		Tasks []struct {
			Key     string
			Actions []struct {
				Key   string
				Label string
			}
		}
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("json: %v", err)
	}

	want := map[string]string{"scan": "start", "backup": "run", "covers": "run"}
	found := map[string]bool{}
	for _, task := range out.Tasks {
		for _, a := range task.Actions {
			if want[task.Key] == a.Key {
				found[task.Key] = true
			}
		}
	}
	for key, action := range want {
		if !found[key] {
			t.Errorf("%s task missing %q action: %+v", key, action, out.Tasks)
		}
	}
}

// 合集回填从未跑过时也要常驻任务列表，否则「合集管理」页没有「开始回填」按钮可点。
func TestCollectionBackfillTaskAlwaysVisible(t *testing.T) {
	env := newTestEnv(t)
	h := &Handler{
		cfg:     env.cfg,
		db:      env.db,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		scraper: scrape.New(env.cfg, env.db, slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
	tasks := h.appendBackfillTasks(nil, time.Now())
	var col *taskActivity
	for i := range tasks {
		if tasks[i].Key == "collection" {
			col = &tasks[i]
		}
	}
	if col == nil {
		t.Fatalf("collection backfill task missing: %+v", tasks)
	}
	if col.State != "idle" || !strings.Contains(col.Detail, "尚未运行") {
		t.Fatalf("collection task = %+v", col)
	}
	if col.Schedule != "每天 05:00" || col.NextRunAt == 0 {
		t.Fatalf("collection schedule = %q next=%d", col.Schedule, col.NextRunAt)
	}
	startFound, disableFound := false, false
	for _, a := range col.Actions {
		switch a.Key {
		case "start":
			startFound = true
		case "disable":
			disableFound = true
		}
	}
	if !startFound || !disableFound {
		t.Fatalf("collection task actions = %+v", col.Actions)
	}
}

func TestCollectionDailyScheduleSettings(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "coladmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(context.Background(), admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{
		cfg:     env.cfg,
		db:      env.db,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		scraper: scrape.New(env.cfg, env.db, slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
	put := func(body string) int {
		req := httptest.NewRequest(http.MethodPut, "/web/api/settings", bytes.NewBufferString(body))
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr.Code
	}
	getSetting := func() map[string]any {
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
	collectionTask := func() taskActivity {
		tasks := h.appendBackfillTasks(nil, time.Now())
		for _, tk := range tasks {
			if tk.Key == "collection" {
				return tk
			}
		}
		t.Fatalf("collection task missing: %+v", tasks)
		return taskActivity{}
	}
	action := func(act string) bool {
		rr := httptest.NewRecorder()
		return h.taskActionCollection(rr, "", act)
	}

	// 默认每天 05:00 自动回填。
	if got := getSetting()["CollectionDailyAt"]; got != DefaultCollectionDailyAt {
		t.Fatalf("default CollectionDailyAt = %v", got)
	}
	task := collectionTask()
	if task.Schedule != "每天 05:00" || task.NextRunAt == 0 {
		t.Fatalf("default collection schedule = %+v", task)
	}
	// 设置页改成自定义时间后，任务行跟着变。
	if code := put(`{"CollectionDailyAt":"04:15"}`); code != http.StatusNoContent {
		t.Fatalf("PUT collection time = %d", code)
	}
	if task = collectionTask(); task.Schedule != "每天 04:15" {
		t.Fatalf("custom collection schedule = %+v", task)
	}
	// 面板关闭定时：记住原时间，动作变成「开启定时」。
	if !action("disable") {
		t.Fatal("disable returned false")
	}
	if v, _ := env.db.GetSetting(context.Background(), "collection_daily_at"); v != "off" {
		t.Fatalf("collection_daily_at = %q, want off", v)
	}
	task = collectionTask()
	if task.Schedule != "" || task.NextRunAt != 0 {
		t.Fatalf("disabled schedule = %+v", task)
	}
	enableFound := false
	for _, a := range task.Actions {
		if a.Key == "enable" {
			enableFound = true
		}
	}
	if !enableFound {
		t.Fatalf("disabled actions = %+v", task.Actions)
	}
	// 重新开启恢复之前的 04:15。
	if !action("enable") {
		t.Fatal("enable returned false")
	}
	if v, _ := env.db.GetSetting(context.Background(), "collection_daily_at"); v != "04:15" {
		t.Fatalf("re-enabled collection_daily_at = %q, want 04:15", v)
	}
	// 设置页填 off 也能关闭，非法时间拒绝。
	if code := put(`{"CollectionDailyAt":"off"}`); code != http.StatusNoContent {
		t.Fatalf("PUT off = %d", code)
	}
	if got := getSetting()["CollectionDailyAt"]; got != "off" {
		t.Fatalf("CollectionDailyAt after off = %v", got)
	}
	if code := put(`{"CollectionDailyAt":"25:99"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid time status = %d", code)
	}
}
