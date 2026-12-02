package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/store"
)

// TestWebTasksActive 校验概览页「后台任务」接口的返回结构。
func TestWebTasksActive(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser("taskadmin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := env.db.CreateToken(admin.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting("scan_daily_at", "03:00"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.SetSetting("backup_daily_at", "off"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.RecordTaskRun("backup", 100, 200, "ok", "自动备份 test.db"); err != nil {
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
