package store

import (
	"context"
	"errors"
	"testing"
)

// 列表查询带 context：请求已取消时直接返回，不再执行 SQL。
func TestListQueriesRespectCanceledContext(t *testing.T) {
	db := newTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, _, err := db.QueryItems(ctx, ItemQuery{Limit: 10}); !errors.Is(err, context.Canceled) {
		t.Fatalf("QueryItems err = %v, want context.Canceled", err)
	}
	if _, _, err := db.NextUpQuery(ctx, NextUpOptions{UserID: "u1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("NextUpQuery err = %v, want context.Canceled", err)
	}
	if _, err := db.QueryItemIDs(ctx, ItemQuery{Limit: 10}); !errors.Is(err, context.Canceled) {
		t.Fatalf("QueryItemIDs err = %v, want context.Canceled", err)
	}
	if _, err := db.GetItem(ctx, "m1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetItem err = %v, want context.Canceled", err)
	}
	if _, err := db.GetCollection(ctx, "c1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetCollection err = %v, want context.Canceled", err)
	}
	if _, err := db.UserByToken(ctx, "tok"); !errors.Is(err, context.Canceled) {
		t.Fatalf("UserByToken err = %v, want context.Canceled", err)
	}
}

// 写入路径同样带 context：请求取消后写事务/写语句不再继续排队等待写连接。
func TestWriteQueriesRespectCanceledContext(t *testing.T) {
	db := newTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := db.SetSetting(ctx, "k", "v"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SetSetting err = %v, want context.Canceled", err)
	}
	if err := db.UpsertItem(ctx, &Item{ID: "m1", Type: TypeMovie}); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpsertItem err = %v, want context.Canceled", err)
	}
	if _, err := db.CreateUser(ctx, "u", "hash", false); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateUser err = %v, want context.Canceled", err)
	}
	if _, err := db.BeginBatch(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("BeginBatch err = %v, want context.Canceled", err)
	}
}

// 旧路径不再有独立的后台包装：所有调用点都必须显式给 ctx，
// 这里用 Background 验证正常读写不受影响。
func TestQueriesWorkWithBackgroundContext(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()
	if _, _, err := db.QueryItems(ctx, ItemQuery{Limit: 5}); err != nil {
		t.Fatalf("QueryItems = %v", err)
	}
	if _, _, err := db.NextUpQuery(ctx, NextUpOptions{UserID: "u1"}); err != nil {
		t.Fatalf("NextUpQuery = %v", err)
	}
	if _, err := db.QueryItemIDs(ctx, ItemQuery{Limit: 5}); err != nil {
		t.Fatalf("QueryItemIDs = %v", err)
	}
	if _, err := db.GetItem(ctx, "m1"); err != nil {
		t.Fatalf("GetItem = %v", err)
	}
}
