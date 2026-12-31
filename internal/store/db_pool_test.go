package store

import (
	"context"
	"sync"
	"testing"
	"time"
)

// 写连接被长事务占住时，并发写入只在单连接写池里排队，
// 不能把读池连接占满导致普通读请求被堵住。
func TestWritePoolDoesNotStarveReads(t *testing.T) {
	db := newTestDB(t)
	if got := db.DB.Stats().MaxOpenConnections; got != 8 {
		t.Fatalf("read pool max conns = %d, want 8", got)
	}
	if got := db.wdb.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("write pool max conns = %d, want 1", got)
	}
	if _, err := db.Exec(`CREATE TABLE pool_test (v INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO pool_test (v) VALUES (1)`); err != nil {
		t.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO pool_test (v) VALUES (2)`); err != nil {
		t.Fatal(err)
	}

	// 模拟实时入库/探测同时写库：这些写入会排在写连接后面等事务结束。
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(v int) {
			defer wg.Done()
			<-start
			if _, err := db.Exec(`INSERT INTO pool_test (v) VALUES (?)`, v); err != nil {
				t.Errorf("concurrent write: %v", err)
			}
		}(i + 10)
	}
	close(start)
	time.Sleep(100 * time.Millisecond)

	readDone := make(chan error, 1)
	go func() {
		var n int
		readDone <- db.QueryRow(`SELECT COUNT(*) FROM pool_test`).Scan(&n)
	}()
	select {
	case err := <-readDone:
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("read: %v", err)
		}
	case <-time.After(1 * time.Second):
		_ = tx.Rollback()
		t.Fatal("read blocked behind queued writers")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestLibraryAccessCacheInvalidatedOnUpdate(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)

	ids, err := db.LibraryAccess(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Fatalf("initial access = %v, want empty", ids)
	}
	if err := db.SetLibraryAccess(context.Background(), "u1", []string{"lib"}); err != nil {
		t.Fatal(err)
	}
	ids, err = db.LibraryAccess(context.Background(), "u1")
	if err != nil || len(ids) != 1 || ids[0] != "lib" {
		t.Fatalf("access after grant = %v, err=%v", ids, err)
	}
	if err := db.SetLibraryAccess(context.Background(), "u1", nil); err != nil {
		t.Fatal(err)
	}
	ids, err = db.LibraryAccess(context.Background(), "u1")
	if err != nil || len(ids) != 0 {
		t.Fatalf("access after revoke = %v, err=%v", ids, err)
	}
}
