package library

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"lime/internal/store"
)

func TestLibScanStatusPersistsAndForgets(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	s := New(db, log)
	if _, ok := s.LibScanStatus("lib1"); ok {
		t.Fatal("unexpected status before any scan")
	}
	s.recordLibScan("lib1", LibScanStatus{Started: 100, Finished: 200, Count: 3, Fast: true})
	if st, ok := s.LibScanStatus("lib1"); !ok || st.Count != 3 || !st.Fast || st.Finished != 200 {
		t.Fatalf("status after record = %+v, %v", st, ok)
	}
	// 重新构造 Scanner（进程重启）后仍能从 settings 恢复。
	s2 := New(db, log)
	if st, ok := s2.LibScanStatus("lib1"); !ok || st.Count != 3 || st.Started != 100 {
		t.Fatalf("persisted status = %+v, %v", st, ok)
	}
	s2.ForgetLibrary("lib1")
	if _, ok := s2.LibScanStatus("lib1"); ok {
		t.Fatal("status should be removed after ForgetLibrary")
	}
	s3 := New(db, log)
	if _, ok := s3.LibScanStatus("lib1"); ok {
		t.Fatal("forgotten status should not be reloaded")
	}
}
