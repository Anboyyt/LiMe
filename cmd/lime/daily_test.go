package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lime/internal/api"
	"lime/internal/config"
	"lime/internal/scrape"
	"lime/internal/store"
)

func TestNextDailyDue(t *testing.T) {
	now := time.Date(2026, 12, 19, 3, 5, 0, 0, time.Local)

	// 时间还没到：返回今天的计划时间。
	if due, key, next := nextDailyDue(now, "04:30", ""); due || key != "2026-12-19 04:30" || !next.Equal(time.Date(2026, 12, 19, 4, 30, 0, 0, time.Local)) {
		t.Fatalf("future: due=%v key=%q next=%v", due, key, next)
	}
	// 刚过定时点且没跑过：在补跑窗口内立即到期。
	if due, _, _ := nextDailyDue(now, "03:00", ""); !due {
		t.Fatal("should catch up within grace window")
	}
	// 今天已经跑过：排到明天。
	if due, _, next := nextDailyDue(now, "03:00", "2026-12-19 03:00"); due || !next.Equal(time.Date(2026, 12, 20, 3, 0, 0, 0, time.Local)) {
		t.Fatalf("already ran: due=%v next=%v", due, next)
	}
	// 超过补跑窗口：不补跑，排到明天。
	if due, _, next := nextDailyDue(now, "01:00", ""); due || !next.Equal(time.Date(2026, 12, 20, 1, 0, 0, 0, time.Local)) {
		t.Fatalf("expired: due=%v next=%v", due, next)
	}
}

func TestDailyCollectionAllowed(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !dailyCollectionAllowed(context.Background(), db) {
		t.Fatal("default should allow daily collections")
	}
	_ = db.SetSetting(context.Background(), "collections_auto_enabled", "false")
	if dailyCollectionAllowed(context.Background(), db) {
		t.Fatal("auto collections off should skip")
	}
	_ = db.SetSetting(context.Background(), "collections_auto_enabled", "true")
	_ = db.SetSetting(context.Background(), "collections_enabled", "false")
	if dailyCollectionAllowed(context.Background(), db) {
		t.Fatal("collections master off should skip")
	}
	_ = db.SetSetting(context.Background(), "collections_enabled", "1")
	if !dailyCollectionAllowed(context.Background(), db) {
		t.Fatal("re-enabled should allow")
	}
}

func TestDailyTimeReached(t *testing.T) {
	now := time.Date(2026, 12, 19, 4, 30, 0, 0, time.Local)
	if !dailyTimeReached(now, "04:30") {
		t.Fatal("same time should be reached")
	}
	if !dailyTimeReached(now, "3:00") {
		t.Fatal("earlier time should be reached")
	}
	if dailyTimeReached(now, "05:00") {
		t.Fatal("later time should not be reached")
	}
	if dailyTimeReached(now, "off") || dailyTimeReached(now, "") {
		t.Fatal("off/empty should never be reached")
	}
	if got := dailyKey(now, "04:30"); got != "2026-12-19 04:30" {
		t.Fatalf("dailyKey = %q", got)
	}
}

// 夜间链：刮削结束后按顺序执行到点任务并写 daily_last_*，当天重复调用不重复跑。
func TestRunNightlyChainCoversOncePerDay(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = db.SetSetting(context.Background(), "cover_daily_at", "00:00")
	_ = db.SetSetting(context.Background(), "collection_daily_at", "00:00")
	_ = db.SetSetting(context.Background(), "library_cover_style", "latest")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{DataDir: dir, Version: config.DefaultVersion}
	scraper := scrape.New(cfg, db, log)
	coverGen := api.NewCoverGenerator(cfg, db, log)

	runNightlyChain(context.Background(), db, scraper, coverGen, log, log, log)
	key := dailyKey(time.Now(), "00:00")
	if v, _ := db.GetSetting(context.Background(), "daily_last_covers"); v != key {
		t.Fatalf("daily_last_covers = %q, want %q", v, key)
	}
	// 没配 TMDB key：合集链跳过，不写 daily_last_collections。
	if v, _ := db.GetSetting(context.Background(), "daily_last_collections"); v != "" {
		t.Fatalf("daily_last_collections = %q, want empty", v)
	}
	runNightlyChain(context.Background(), db, scraper, coverGen, log, log, log)
	runs, err := db.TaskRuns(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	covers := 0
	for _, r := range runs {
		if r.Kind == "covers" {
			covers++
		}
	}
	if covers != 1 {
		t.Fatalf("covers runs = %d, want 1", covers)
	}
}

// 备份压缩开关打开时生成 .gz，关闭时保持明文 .db。
func TestRunBackupOnceGzip(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	backupDir := filepath.Join(dir, "backups")

	_ = db.SetSetting(context.Background(), "backup_compress", "1")
	if err := runBackupOnce(context.Background(), backupDir, db, 3, log); err != nil {
		t.Fatalf("compressed backup: %v", err)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	var gz string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".gz") {
			gz = e.Name()
		}
	}
	if gz == "" {
		t.Fatalf("no .gz backup created: %v", entries)
	}
	raw, err := os.ReadFile(filepath.Join(backupDir, gz))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
		t.Fatalf("backup is not gzip: %x", raw[:min(2, len(raw))])
	}

	_ = db.SetSetting(context.Background(), "backup_compress", "0")
	if err := runBackupOnce(context.Background(), backupDir, db, 3, log); err != nil {
		t.Fatalf("plain backup: %v", err)
	}
	entries, err = os.ReadDir(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	plain := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "lime.db.bak-") && !strings.HasSuffix(e.Name(), ".gz") {
			plain = true
		}
	}
	if !plain {
		t.Fatalf("no plain backup created: %v", entries)
	}
}
