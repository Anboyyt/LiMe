package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/store"
)

func doAt(h http.Handler, method, path string, body any, token, remote string) *httptest.ResponseRecorder {
	var req *http.Request
	if body != nil {
		raw, _ := json.Marshal(body)
		req = httptest.NewRequest(method, path, bytes.NewReader(raw))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.RemoteAddr = remote
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("X-Emby-Token", token)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func loginAt(h http.Handler, name, pw, remote string) *httptest.ResponseRecorder {
	return doAt(h, http.MethodPost, "/Users/AuthenticateByName",
		map[string]string{"Username": name, "Pw": pw}, "", remote)
}

func TestPasswordlessLoginOnlyIPv4LAN(t *testing.T) {
	f := newUserFixture(t)
	if err := f.env.db.SetPasswordless(context.Background(), f.bob.ID, true, ""); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		remote string
		want   int
	}{
		{"private 192.168", "192.168.5.42:1234", http.StatusOK},
		{"private 10", "10.1.2.3:1234", http.StatusOK},
		{"private 172.16", "172.16.0.9:1234", http.StatusOK},
		{"loopback", "127.0.0.1:1234", http.StatusOK},
		{"public", "8.8.8.8:1234", http.StatusUnauthorized},
		{"ipv6 global", "[2001:db8::1]:1234", http.StatusUnauthorized},
		{"ipv6 ula", "[fd00::1]:1234", http.StatusUnauthorized},
		{"ipv6 mapped public", "[::ffff:8.8.8.8]:1234", http.StatusUnauthorized},
	}
	for _, c := range cases {
		rr := loginAt(f.env.handler, f.bob.Name, "", c.remote)
		if rr.Code != c.want {
			t.Errorf("%s: status = %d, want %d (%s)", c.name, rr.Code, c.want, rr.Body.String())
		}
	}
}

func TestNormalUserEmptyPasswordRejected(t *testing.T) {
	f := newUserFixture(t)
	// 历史遗留的“空字符串 argon2 哈希”也不能再用空密码登录。
	emptyHash, _ := store.HashPassword("")
	if err := f.env.db.UpdatePassword(context.Background(), f.bob.ID, emptyHash); err != nil {
		t.Fatal(err)
	}
	if rr := loginAt(f.env.handler, f.bob.Name, "", "192.168.5.42:1234"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("empty password status = %d, want 401", rr.Code)
	}
	if rr := loginAt(f.env.handler, f.bob.Name, "bob-pw", "192.168.5.42:1234"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("old password after empty-hash status = %d, want 401", rr.Code)
	}
}

func TestPasswordlessTokenRestrictedToLAN(t *testing.T) {
	f := newUserFixture(t)
	if err := f.env.db.SetPasswordless(context.Background(), f.bob.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	rr := loginAt(f.env.handler, f.bob.Name, "", "192.168.5.42:1234")
	if rr.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rr.Code, rr.Body.String())
	}
	var auth struct {
		AccessToken string
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &auth); err != nil {
		t.Fatal(err)
	}
	if auth.AccessToken == "" {
		t.Fatal("missing access token")
	}

	if rr := doAt(f.env.handler, http.MethodGet, "/Users/Me", nil, auth.AccessToken, "192.168.5.42:1234"); rr.Code != http.StatusOK {
		t.Fatalf("LAN token = %d, want 200", rr.Code)
	}
	if rr := doAt(f.env.handler, http.MethodGet, "/Users/Me", nil, auth.AccessToken, "8.8.8.8:1234"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("public token = %d, want 401", rr.Code)
	}
	if rr := doAt(f.env.handler, http.MethodGet, "/Users/Me", nil, auth.AccessToken, "[2001:db8::1]:1234"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("IPv6 token = %d, want 401", rr.Code)
	}
}

func TestPasswordlessAdminRules(t *testing.T) {
	f := newUserFixture(t)

	// 管理员账号不能开启。
	rr := f.do(http.MethodPost, "/web/api/users/"+f.admin.ID+"/passwordless",
		map[string]any{"Enabled": true}, f.adminTok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("admin enable = %d, want 400", rr.Code)
	}

	// 开启无密码。
	rr = f.do(http.MethodPost, "/web/api/users/"+f.bob.ID+"/passwordless",
		map[string]any{"Enabled": true}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("enable = %d: %s", rr.Code, rr.Body.String())
	}
	u, err := f.env.db.GetUserByID(context.Background(), f.bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !u.Passwordless || u.PasswordHash != "" {
		t.Fatalf("user after enable = %+v", u)
	}

	// 无密码账号不能提升为管理员。
	rr = f.do(http.MethodPost, "/Users/"+f.bob.ID+"/Policy",
		map[string]any{"IsAdministrator": true}, f.adminTok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("promote passwordless = %d, want 400", rr.Code)
	}

	// 关闭必须带新密码。
	rr = f.do(http.MethodPost, "/web/api/users/"+f.bob.ID+"/passwordless",
		map[string]any{"Enabled": false}, f.adminTok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("disable without password = %d, want 400", rr.Code)
	}
	rr = f.do(http.MethodPost, "/web/api/users/"+f.bob.ID+"/passwordless",
		map[string]any{"Enabled": false, "Password": "new-bob-pw"}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("disable = %d: %s", rr.Code, rr.Body.String())
	}
	if rr := loginAt(f.env.handler, f.bob.Name, "", "192.168.5.42:1234"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("empty login after disable = %d, want 401", rr.Code)
	}
	if rr := loginAt(f.env.handler, f.bob.Name, "new-bob-pw", "192.168.5.42:1234"); rr.Code != http.StatusOK {
		t.Fatalf("new password login = %d, want 200", rr.Code)
	}
}
