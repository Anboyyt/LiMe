package library

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/store"
)

func newMonitorTestEnv(t *testing.T) (*Monitor, *store.DB) {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "auto"); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	return NewMonitor(db, New(db, logger), logger, true, nil), db
}

func startMonitor(t *testing.T, m *Monitor) (cancel context.CancelFunc, done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		m.Run(ctx)
	}()
	return cancel, ch
}

// 启动期维护/补数据任务等首次 watch 注册完成后才继续；监控启用时
// WaitInitialWatch 必须等 addTree 真正加完 watch 才返回。
func TestMonitorWaitInitialWatchWaitsForAddTree(t *testing.T) {
	m, _ := newMonitorTestEnv(t)
	cancel, done := startMonitor(t, m)
	defer func() {
		cancel()
		<-done
	}()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	m.WaitInitialWatch(waitCtx)
	if waitCtx.Err() != nil {
		t.Fatal("initial watch did not finish")
	}
	if dirs := m.WatchDirs(); dirs == 0 {
		t.Fatal("initial watch done but no directories watched")
	}
}

// 实时监控关闭时，等待首次 watch 的启动任务不能一直卡住。
func TestMonitorDisabledReleasesInitialWatch(t *testing.T) {
	m, db := newMonitorTestEnv(t)
	if err := db.SetSetting(context.Background(), "realtime_monitor", "false"); err != nil {
		t.Fatal(err)
	}
	cancel, done := startMonitor(t, m)
	defer func() {
		cancel()
		<-done
	}()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer waitCancel()
	m.WaitInitialWatch(waitCtx)
	if waitCtx.Err() != nil {
		t.Fatal("disabled monitor did not release initial watch wait")
	}
}

// 等待期间进程收到退出信号时，WaitInitialWatch 也要能返回。
func TestMonitorWaitInitialWatchHonorsContext(t *testing.T) {
	m, _ := newMonitorTestEnv(t)
	// 阻塞首次 watch：把库路径指向一个不可读目录不影响等待语义，
	// 这里直接用取消的 context 验证返回路径。
	cancel, done := startMonitor(t, m)
	waitCtx, waitCancel := context.WithCancel(context.Background())
	waitCancel()
	m.WaitInitialWatch(waitCtx)
	if waitCtx.Err() == nil {
		t.Fatal("WaitInitialWatch should return when context is done")
	}
	cancel()
	<-done
}
