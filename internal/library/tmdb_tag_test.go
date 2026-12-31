package library

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/store"
)

// 目录名比较前要剥掉各种写法的 TMDB 标记，否则「一片一目录」归并会失配。
func TestPlainNameStripsTmdbTags(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"某剧 (2020) {tmdb-123}", "某剧"},
		{"某剧 (2020) [tmdbid=456]", "某剧"},
		{"某剧 (2020) 【TMDB-789】", "某剧"},
		{"某剧 [tmdb-123]", "某剧"},
	}
	for _, tc := range cases {
		if got := plainName(tc.in); got != tc.want {
			t.Errorf("plainName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// 带新格式 TMDB 标记的标题目录不能被当成资源站整季目录。
func TestIsSeasonDirNameWithTmdbTag(t *testing.T) {
	for _, name := range []string{
		"某剧 S01 (2020) {tmdb-1}",
		"某剧 S01 (2020) [tmdbid=1]",
		"某剧 S01 (2020) 【TMDB=1】",
	} {
		if isSeasonDirName(name) {
			t.Errorf("isSeasonDirName(%q) = true, want false", name)
		}
	}
	if !isSeasonDirName("Show.S02.2021.Complete.1080p") {
		t.Error("release season folder should still be recognized")
	}
}

// 端到端模拟 NAS 目录：旧写法 {tmdb-xxx} 与新增的 []、【】写法混在一起，
// 带标记的正常识别并归并，不带标记的照旧入库但不带 TMDB ID。
func TestScanTmdbTagFormats(t *testing.T) {
	root := t.TempDir()
	urlFor := func(id int) string {
		return fmt.Sprintf("http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=%d&size=1000&file_name=a.mp4", id)
	}

	// 旧写法：电影 + 双版本，应归并成 1 个条目 2 个片源。
	writeStrm(t, filepath.Join(root, "电影", "逐爱天堂 Angel (2007) {tmdb-11801}",
		"逐爱天堂 Angel (2007) {tmdb-11801} - 1080p", "逐爱天堂.Angel.2007.1080p.strm"), urlFor(1))
	writeStrm(t, filepath.Join(root, "电影", "逐爱天堂 Angel (2007) {tmdb-11801}",
		"逐爱天堂 Angel (2007) {tmdb-11801} - 2160p", "逐爱天堂.Angel.2007.2160p.strm"), urlFor(2))

	// 新写法：方括号 + tmdbid=。
	writeStrm(t, filepath.Join(root, "电影", "沙丘 Dune (2021) [tmdbid=438631]",
		"沙丘.Dune.2021.1080p.strm"), urlFor(3))

	// 新写法：中文方括号 + 大写 + 连接符 =，剧集带季和两集。
	writeStrm(t, filepath.Join(root, "剧集", "某剧 (2020) 【TMDB=999】", "Season 1",
		"某剧.2020.S01E01.1080p.strm"), urlFor(4))
	writeStrm(t, filepath.Join(root, "剧集", "某剧 (2020) 【TMDB=999】", "Season 1",
		"某剧.2020.S01E02.1080p.strm"), urlFor(5))

	// 无标记：照旧入库，但 TmdbID 为空，不会自动刮削。
	writeStrm(t, filepath.Join(root, "电影", "无标记电影 (2022)", "无标记电影.2022.1080p.strm"), urlFor(6))

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "auto"); err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatalf("scan: %v", err)
	}

	libs, err := db.ListLibraries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	// 期望：3 部电影（旧写法双版本归并成 1）+ 1 部剧 + 1 季 + 2 集 = 7
	if total != 7 {
		for _, it := range items {
			t.Logf("item: type=%s name=%s tmdb=%s", it.Type, it.Name, it.TmdbID)
		}
		t.Fatalf("total = %d, want 7", total)
	}

	byTmdb := map[string]*store.Item{}
	for _, it := range items {
		if it.TmdbID != "" {
			byTmdb[it.TmdbID] = it
		}
	}
	want := map[string]struct {
		typ   string
		name  string
		year  int
		extra bool
	}{
		"11801":  {store.TypeMovie, "逐爱天堂 Angel", 2007, false},
		"438631": {store.TypeMovie, "沙丘 Dune", 2021, false},
		"999":    {store.TypeSeries, "某剧", 2020, false},
	}
	for id, w := range want {
		it, ok := byTmdb[id]
		if !ok {
			t.Fatalf("missing item for tmdb %s", id)
		}
		if it.Type != w.typ || it.Name != w.name || it.ProductionYear != w.year {
			t.Errorf("tmdb %s: type=%s name=%q year=%d, want %s/%q/%d",
				id, it.Type, it.Name, it.ProductionYear, w.typ, w.name, w.year)
		}
	}

	// 旧写法双版本必须仍归并成同一个条目、两个片源。
	movie := byTmdb["11801"]
	sources, err := db.MediaSourcesByItem(context.Background(), movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 {
		t.Fatalf("movie sources = %d, want 2", len(sources))
	}

	// 无标记目录不能带上任何 TMDB ID。
	for _, it := range items {
		if strings.Contains(it.Name, "无标记电影") && it.TmdbID != "" {
			t.Fatalf("untagged item got tmdb id %q", it.TmdbID)
		}
	}
}
