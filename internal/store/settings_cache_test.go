package store

import (
	"context"
	"testing"
)

// 设置读走内存缓存后，写入必须立刻可见；不存在的键缓存为空串，
// 之后 SetSetting 也不能继续读到旧的空值。
func TestSettingsCacheSeesWrites(t *testing.T) {
	db := newTestDB(t)
	if v, err := db.GetSetting(context.Background(), "cache_test_key"); err != nil || v != "" {
		t.Fatalf("missing setting = %q, %v", v, err)
	}
	if err := db.SetSetting(context.Background(), "cache_test_key", "first"); err != nil {
		t.Fatal(err)
	}
	if v, err := db.GetSetting(context.Background(), "cache_test_key"); err != nil || v != "first" {
		t.Fatalf("after set = %q, %v", v, err)
	}
	if err := db.SetSetting(context.Background(), "cache_test_key", "second"); err != nil {
		t.Fatal(err)
	}
	if v, err := db.GetSetting(context.Background(), "cache_test_key"); err != nil || v != "second" {
		t.Fatalf("after overwrite = %q, %v", v, err)
	}
	// 直接查库确认缓存没有把错误值带回 DB。
	var raw string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, "cache_test_key").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != "second" {
		t.Fatalf("db value = %q, want second", raw)
	}
}
