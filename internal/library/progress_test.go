package library

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lime/internal/store"
)

func newProgressScanner(t *testing.T, root string) *Scanner {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "auto"); err != nil {
		t.Fatal(err)
	}
	return New(db, slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
}

// 全量扫描的分母必须是本轮遍历到的文件数，而不是旧库片源数；
// 快速扫描没变更时 Queued=0，有 1 个文件变化时 Total 只能是 1，
// 不能拿整库片源数当分母（那正是面板显示 500/263006、进度 0% 的原因）。
func TestScanProgressCounts(t *testing.T) {
	root := t.TempDir()
	paths := make([]string, 0, 3)
	for _, name := range []string{"a", "b", "c"} {
		p := filepath.Join(root, "电影", name+".strm")
		writeStrm(t, p, "http://host/strm/1?drive_id=6&file_id="+name+"&size=100&file_name="+name+".mp4")
		paths = append(paths, p)
	}

	sc := newProgressScanner(t, root)

	if _, err := sc.ScanAll(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	st := sc.Status()
	if !st.WalkDone || st.Walked != 3 || st.Queued != 3 || st.Total != 3 {
		t.Fatalf("full scan progress = %+v, want walked/queued/total 3", st)
	}
	if st.Current != 3 || st.Failed != 0 {
		t.Fatalf("full scan current/failed = %d/%d, want 3/0", st.Current, st.Failed)
	}
	if st.Running {
		t.Fatal("scan should be idle after finish")
	}

	// 增量扫描：全部没变，不应有任何待写任务。
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatalf("fast scan: %v", err)
	}
	st = sc.Status()
	if !st.WalkDone || st.Walked != 3 {
		t.Fatalf("fast scan walked = %+v, want 3", st)
	}
	if st.Queued != 0 || st.Total != 0 || st.Current != 0 {
		t.Fatalf("fast scan with no changes = %+v, want queued/total/current 0", st)
	}

	// 只改一个文件的 mtime：分母应该是 1，而不是整库 3。
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(paths[1], future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScanAllFast(); err != nil {
		t.Fatalf("fast scan after change: %v", err)
	}
	st = sc.Status()
	if st.Walked != 3 || st.Queued != 1 || st.Total != 1 || st.Current != 1 {
		t.Fatalf("fast scan after change = %+v, want walked 3, queued/total/current 1", st)
	}
}

// 收尾阶段（建索引/清理）要有自己的计数，面板才能显示「清理 1200/5600」
// 而不是停在 100%。
func TestScanPhaseProgress(t *testing.T) {
	sc := newProgressScanner(t, t.TempDir())

	sc.setScanPhase("prune")
	sc.setPhaseProgress(12, 100)
	st := sc.Status()
	if st.Phase != "prune" || st.PhaseCurrent != 12 || st.PhaseTotal != 100 {
		t.Fatalf("phase progress = %+v", st)
	}

	sc.clearScanPhase()
	if st = sc.Status(); st.Phase != "" || st.PhaseCurrent != 0 || st.PhaseTotal != 0 {
		t.Fatalf("phase should be cleared: %+v", st)
	}
}

// 本地 NFO/剧集图片按剧集根目录缓存：一季几百集只解析一次 tvshow.nfo，
// 重置缓存后必须能读到新文件。
func TestScanLocalMetaCache(t *testing.T) {
	root := t.TempDir()
	series := filepath.Join(root, "某剧")
	season := filepath.Join(series, "Season 1")
	if err := os.MkdirAll(season, 0o755); err != nil {
		t.Fatal(err)
	}
	nfoPath := filepath.Join(series, "tvshow.nfo")
	writeNFO := func(title string) {
		t.Helper()
		if err := os.WriteFile(nfoPath, []byte("<tvshow><title>"+title+"</title></tvshow>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeNFO("旧标题")

	sc := newProgressScanner(t, root)
	sc.resetMetaCaches()
	if m, _ := sc.loadSeriesNFO(season); m == nil || m.Title != "旧标题" {
		t.Fatalf("series nfo = %+v", m)
	}

	writeNFO("新标题")
	if m, _ := sc.loadSeriesNFO(season); m == nil || m.Title != "旧标题" {
		t.Fatalf("cached series nfo should stay old, got %+v", m)
	}
	sc.resetMetaCaches()
	if m, _ := sc.loadSeriesNFO(season); m == nil || m.Title != "新标题" {
		t.Fatalf("series nfo after reset = %+v", m)
	}

	// 剧集海报同样按根目录缓存，扫描期间不重复 stat。
	poster := filepath.Join(series, "poster.jpg")
	if err := os.WriteFile(poster, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, _ := sc.loadSeriesArt(series, nil); p != poster {
		t.Fatalf("series poster = %q, want %q", p, poster)
	}
	if err := os.Remove(poster); err != nil {
		t.Fatal(err)
	}
	if p, _ := sc.loadSeriesArt(series, nil); p != poster {
		t.Fatalf("cached poster = %q, want %q", p, poster)
	}
	sc.resetMetaCaches()
	if p, _ := sc.loadSeriesArt(series, nil); p != "" {
		t.Fatalf("poster after reset and removal = %q, want empty", p)
	}
}
