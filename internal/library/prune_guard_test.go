package library

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"lime/internal/store"
)

func newGuardScanner(t *testing.T) (*Scanner, *store.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	return New(db, logger), db
}

func guardItemCount(t *testing.T, db *store.DB, libID string) int {
	t.Helper()
	_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// 有目录读失败时，pruneSafe 必须拒绝清理，哪怕本次要走删除流程。
func TestPruneSafeRejectsWalkErrors(t *testing.T) {
	sc, db := newGuardScanner(t)
	root := t.TempDir()
	lib, err := db.CreateLibrary(context.Background(), "测试库", []string{root}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if sc.pruneSafe(context.Background(), lib, 10, 1, map[string]int{root: 1}) {
		t.Fatal("walk errors must disable prune")
	}
}

// 子目录临时不可读（网络盘/子挂载抖动）时，扫描不能把它当成
// 「文件已删除」而清掉条目。根目录仍然可读，只有这一层失败。
func TestUnreadableSubdirKeepsItems(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 下 chmod 000 不影响读取")
	}
	if os.Geteuid() == 0 {
		t.Skip("root 会忽略目录权限")
	}

	sc, db := newGuardScanner(t)
	root := t.TempDir()
	category := filepath.Join(root, "电影")
	movieDir := filepath.Join(category, "片子 (2020) {tmdb-9}")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStrm(t, filepath.Join(movieDir, "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=9&size=1000&file_name=a.mp4")

	lib, err := db.CreateLibrary(context.Background(), "测试库", []string{root}, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if got := guardItemCount(t, db, lib.ID); got != 1 {
		t.Fatalf("items after first scan = %d, want 1", got)
	}

	// 模拟挂载抖动：分类目录暂时读不到，但根目录还在。
	if err := os.Chmod(category, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(category, 0o755) })

	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if got := guardItemCount(t, db, lib.ID); got != 1 {
		t.Fatalf("items after unreadable-subdir scan = %d, want 1 (must not prune)", got)
	}

	// 恢复后文件仍在，条目和片源都应正常保留。
	if err := os.Chmod(category, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if got := guardItemCount(t, db, lib.ID); got != 1 {
		t.Fatalf("items after recovery scan = %d, want 1", got)
	}
	if n, err := db.CountSources(context.Background(), lib.ID); err != nil || n != 1 {
		t.Fatalf("sources after recovery = %d, %v, want 1", n, err)
	}
}

// 面板「上次扫描」要显示处理/跳过/耗时，状态里必须记录上一轮的汇总。
func TestStatusRecordsLastSkippedAndDuration(t *testing.T) {
	sc, db := newGuardScanner(t)
	root := t.TempDir()
	dir := filepath.Join(root, "电影", "片子 (2020) {tmdb-9}")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStrm(t, filepath.Join(dir, "a.strm"),
		"http://host/strm/123/drive?drive_id=6&file_id=9&size=1000&file_name=a.mp4")
	if _, err := db.CreateLibrary(context.Background(), "测试库", []string{root}, "movies"); err != nil {
		t.Fatal(err)
	}

	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatal(err)
	}
	st := sc.Status()
	if st.LastSkipped != 1 {
		t.Fatalf("LastSkipped = %d, want 1", st.LastSkipped)
	}
	if st.LastDurationMs <= 0 {
		t.Fatalf("LastDurationMs = %d, want > 0", st.LastDurationMs)
	}
	if st.LastCount != 0 {
		t.Fatalf("LastCount = %d, want 0 (fast scan skipped everything)", st.LastCount)
	}
}
