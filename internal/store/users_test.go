package store

import (
	"errors"
	"testing"
	"time"
)

func TestUserPasswordAndDisable(t *testing.T) {
	db := newTestDB(t)

	hash, err := HashPassword("old-pass")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.CreateUser("alice", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(u.PasswordHash, "old-pass") {
		t.Fatal("password hash does not verify")
	}

	token, err := db.CreateToken(u.ID, "dev1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.UserByToken(token); err != nil || got.ID != u.ID {
		t.Fatalf("token lookup: %v %v", got, err)
	}

	newHash, err := HashPassword("new-pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpdatePassword(u.ID, newHash); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetUserByID(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(got.PasswordHash, "new-pass") || VerifyPassword(got.PasswordHash, "old-pass") {
		t.Fatal("password was not updated")
	}

	// 禁用后旧 token 立即失效
	if err := db.SetUserDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByToken(token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled user token err = %v, want ErrNotFound", err)
	}
	got, _ = db.GetUserByID(u.ID)
	if !got.IsDisabled {
		t.Fatal("user should be disabled")
	}

	if err := db.SetUserDisabled(u.ID, false); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetUserByID(u.ID)
	if got.IsDisabled {
		t.Fatal("user should be enabled")
	}
}

// token 鉴权有 15s 短缓存，但用户/令牌变更必须立即失效。
func TestUserByTokenCacheInvalidatedOnChanges(t *testing.T) {
	db := newTestDB(t)
	u, err := db.CreateUser("bob", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	token, err := db.CreateToken(u.ID, "dev1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := db.UserByToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if got.IsAdmin {
		t.Fatal("new user should not be admin")
	}
	if err := db.SetUserAdmin(u.ID, true); err != nil {
		t.Fatal(err)
	}
	got, err = db.UserByToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsAdmin {
		t.Fatal("cached user did not reflect admin change")
	}
	if err := db.DeleteToken(token); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByToken(token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted token err = %v, want ErrNotFound", err)
	}
}

func TestUserAdminAndDelete(t *testing.T) {
	db := newTestDB(t)

	admin, err := db.CreateUser("admin", "x", true)
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser("bob", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountAdmins(); err != nil || n != 1 {
		t.Fatalf("admins = %d, %v", n, err)
	}

	if err := db.SetUserAdmin(user.ID, true); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.CountAdmins(); n != 2 {
		t.Fatalf("admins = %d, want 2", n)
	}
	if err := db.SetUserAdmin(user.ID, false); err != nil {
		t.Fatal(err)
	}

	token, err := db.CreateToken(user.ID, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteUser(user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetUserByID(user.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted user still exists: %v", err)
	}
	if _, err := db.UserByToken(token); !errors.Is(err, ErrNotFound) {
		t.Fatal("tokens should be deleted with the user")
	}
	if _, err := db.GetUserByID(admin.ID); err != nil {
		t.Fatal("admin should still exist")
	}
}

// 面板用户列表：管理员置顶，其次正常用户，禁用用户沉底。
func TestAPITokenExpiryAndDeleteGuard(t *testing.T) {
	db := newTestDB(t)

	u, err := db.CreateUser("alice", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	login, err := db.CreateToken(u.ID, "dev1")
	if err != nil {
		t.Fatal(err)
	}

	expired := time.Now().Add(-time.Minute)
	key, err := db.CreateAPIToken(u.ID, "temp", &expired)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByToken(key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired key err = %v, want ErrNotFound", err)
	}

	keys, err := db.ListAPITokens()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].ExpiresAt == nil {
		t.Fatalf("keys = %+v, want one with expiry", keys)
	}

	// /Auth/Keys 的删除只能作用于 API Key，不能误删登录 token。
	if err := db.DeleteAPIToken(login); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete login token err = %v, want ErrNotFound", err)
	}
	if _, err := db.UserByToken(login); err != nil {
		t.Fatal("login token should survive")
	}
	if err := db.DeleteAPIToken(key); err != nil {
		t.Fatal(err)
	}
}

func TestUserSummariesPinsAdmins(t *testing.T) {
	db := newTestDB(t)

	if _, err := db.CreateUser("z-admin", "x", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser("aaa", "x", false); err != nil {
		t.Fatal(err)
	}
	disabled, err := db.CreateUser("bbb", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetUserDisabled(disabled.ID, true); err != nil {
		t.Fatal(err)
	}

	users, err := db.UserSummaries()
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 3 {
		t.Fatalf("users = %d, want 3", len(users))
	}
	want := []string{"z-admin", "aaa", "bbb"}
	for i, name := range want {
		if users[i].Name != name {
			t.Fatalf("users[%d] = %s, want %s", i, users[i].Name, name)
		}
	}
}

// 播放不重新登录，最近活动要单独记录，面板才不会一直显示旧的登录日期。
func TestTouchActiveAndDeviceSeen(t *testing.T) {
	db := newTestDB(t)

	u, err := db.CreateUser("alice", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertDevice(u.ID, "dev1", "SenPlayer", "客厅", "192.168.5.9", "1.0"); err != nil {
		t.Fatal(err)
	}

	users, err := db.UserSummaries()
	if err != nil {
		t.Fatal(err)
	}
	if users[0].LastActiveAt != nil {
		t.Fatalf("LastActiveAt = %v, want nil before any touch", users[0].LastActiveAt)
	}

	if err := db.TouchActive(u.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.TouchDeviceSeen(u.ID, "dev1"); err != nil {
		t.Fatal(err)
	}

	users, err = db.UserSummaries()
	if err != nil {
		t.Fatal(err)
	}
	if users[0].LastActiveAt == nil {
		t.Fatal("LastActiveAt not set after TouchActive")
	}
	if d := time.Since(*users[0].LastActiveAt); d < 0 || d > time.Minute {
		t.Fatalf("LastActiveAt = %v, want now", *users[0].LastActiveAt)
	}

	devices, err := db.ListDevices(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].LastSeenAt.IsZero() {
		t.Fatalf("devices = %+v, want one with LastSeenAt", devices)
	}
}

// 重新登录同时也是一次活动。
func TestTouchLoginSetsActive(t *testing.T) {
	db := newTestDB(t)

	u, err := db.CreateUser("bob", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	db.TouchLogin(u.ID)

	users, err := db.UserSummaries()
	if err != nil {
		t.Fatal(err)
	}
	if users[0].LastLoginAt == nil || users[0].LastActiveAt == nil {
		t.Fatalf("summary = %+v, want both login and active set", users[0])
	}
}

func TestAPITokens(t *testing.T) {
	db := newTestDB(t)

	u, err := db.CreateUser("alice", "x", true)
	if err != nil {
		t.Fatal(err)
	}

	// 登录 token 不出现在 API Key 列表里
	if _, err := db.CreateToken(u.ID, "dev1"); err != nil {
		t.Fatal(err)
	}
	if keys, err := db.ListAPITokens(); err != nil || len(keys) != 0 {
		t.Fatalf("keys = %v, %v; want empty", keys, err)
	}

	key, err := db.CreateAPIToken(u.ID, "Infuse", nil)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := db.ListAPITokens()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].Name != "Infuse" || keys[0].UserName != "alice" || keys[0].Token != key {
		t.Fatalf("unexpected keys: %+v", keys)
	}
	if _, err := db.UserByToken(key); err != nil {
		t.Fatal("api key should authenticate")
	}

	// 改密码只保留当前 token
	if err := db.DeleteTokensForUserExcept(u.ID, key); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByToken(key); err != nil {
		t.Fatal("kept token should still work")
	}
	if keys, _ := db.ListAPITokens(); len(keys) != 1 {
		t.Fatal("api key should have been kept")
	}

	if err := db.DeleteToken(key); err != nil {
		t.Fatal(err)
	}
	if keys, _ := db.ListAPITokens(); len(keys) != 0 {
		t.Fatal("api key should be deleted")
	}
}

func TestPasswordlessPersistenceAndBootstrapHint(t *testing.T) {
	db := newTestDB(t)

	if err := db.EnsureAdmin("Lime", DefaultAdminPassword); err != nil {
		t.Fatal(err)
	}
	name, ok := db.BootstrapDefaultAdmin()
	if !ok || name != "Lime" {
		t.Fatalf("bootstrap hint = %q, %v", name, ok)
	}

	admin, err := db.GetUserByName("Lime")
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := HashPassword("new-pass")
	if err := db.UpdatePassword(admin.ID, hash); err != nil {
		t.Fatal(err)
	}
	if name, ok := db.BootstrapDefaultAdmin(); ok {
		t.Fatalf("bootstrap hint still present for %q", name)
	}

	u, err := db.CreateUser("tv", "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetPasswordless(u.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetUserByID(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Passwordless || got.PasswordHash != "" {
		t.Fatalf("passwordless user = %+v", got)
	}
}
