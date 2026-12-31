package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 客户端长期复用 token 时不会重新登录；带 token 的请求要刷新最近活动，
// 面板才不会一直显示几个月前的登录日期。
func TestAuthedRequestTouchesActivity(t *testing.T) {
	env := newTestEnv(t)

	u, err := env.db.CreateUser(context.Background(), "alice", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertDevice(context.Background(), u.ID, "dev1", "SenPlayer", "客厅", "192.168.5.9", "1.0"); err != nil {
		t.Fatal(err)
	}
	token, err := env.db.CreateToken(context.Background(), u.ID, "dev1")
	if err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-30 * 24 * time.Hour).Unix()
	if _, err := env.db.Exec(
		`UPDATE users SET last_login_at = ?, last_active_at = ? WHERE id = ?`, old, old, u.ID,
	); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/Sessions", nil)
	req.Header.Set("X-Emby-Token", token)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("/Sessions status = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}

	users, err := env.db.UserSummaries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Fatalf("users = %d, want 1", len(users))
	}
	if users[0].LastActiveAt == nil {
		t.Fatal("LastActiveAt not set after authed request")
	}
	if d := time.Since(*users[0].LastActiveAt); d < 0 || d > time.Minute {
		t.Fatalf("LastActiveAt = %v, want now", *users[0].LastActiveAt)
	}
	// 活动不等于重新登录，登录时间要保持原样。
	if users[0].LastLoginAt == nil || users[0].LastLoginAt.Unix() != old {
		t.Fatalf("LastLoginAt = %v, want %d", users[0].LastLoginAt, old)
	}

	devices, err := env.db.ListDevices(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].LastSeenAt.IsZero() {
		t.Fatalf("devices = %+v, want one with LastSeenAt", devices)
	}
	if d := time.Since(devices[0].LastSeenAt); d < 0 || d > time.Minute {
		t.Fatalf("device LastSeenAt = %v, want now", devices[0].LastSeenAt)
	}
}

// 面板自己的请求不算用户活动，否则管理员一开面板就把自己刷成「刚刚」。
func TestWebAPIRequestDoesNotTouchActivity(t *testing.T) {
	env := newTestEnv(t)

	u, err := env.db.CreateUser(context.Background(), "admin2", "x", true)
	if err != nil {
		t.Fatal(err)
	}
	token, err := env.db.CreateToken(context.Background(), u.ID, "panel")
	if err != nil {
		t.Fatal(err)
	}

	// 面板轮询用到的接口都在 /web/api/ 下，包括会话列表。
	for _, path := range []string{"/web/api/users", "/web/api/sessions"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Emby-Token", token)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, rr.Code)
		}
	}

	users, err := env.db.UserSummaries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if users[0].LastActiveAt != nil {
		t.Fatalf("LastActiveAt = %v, want nil for panel-only request", users[0].LastActiveAt)
	}
}
