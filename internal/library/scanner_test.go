package library

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lime/internal/store"
	"lime/internal/strm"
)

// 没有 TMDB ID 的电影按目录归并：同一目录里的多个 .strm 是同一部片的不同文件，
// 不能因为文件名不同就各成一个条目。
func TestMovieIdentityKeyMergesSameDir(t *testing.T) {
	same1 := movieIdentityKey(strm.Metadata{}, filepath.Join("艺术", "演员", "YUJ-057", "YUJ-057-C.strm"), "yuj-057-c", true)
	same2 := movieIdentityKey(strm.Metadata{}, filepath.Join("艺术", "演员", "YUJ-057", "YUJ-057.strm"), "yuj-057", true)
	if same1 != same2 {
		t.Fatalf("同目录应归并: %q != %q", same1, same2)
	}
	other := movieIdentityKey(strm.Metadata{}, filepath.Join("艺术", "演员", "YUJ-058", "YUJ-058.strm"), "yuj-058", true)
	if same1 == other {
		t.Fatalf("不同目录不应归并: %q", same1)
	}
	// 有 TMDB ID 时仍以它为准，多版本目录照样合并。
	withTmdb := movieIdentityKey(strm.Metadata{TmdbID: "123"}, filepath.Join("电影", "A (2020) {tmdb-123}", "1080p", "a.strm"), "a", true)
	if withTmdb != "tmdb:123" {
		t.Fatalf("tmdb key = %q", withTmdb)
	}
	// 库根目录下的孤立文件没有目录可用，退回标题#年份。
	if got := movieIdentityKey(strm.Metadata{Year: 2020}, "x.strm", "x", false); got != "x#2020" {
		t.Fatalf("root fallback = %q", got)
	}
}

// 扁平目录（一个目录几百部）不能按目录归并，否则整个目录塌缩成一个条目。
func TestMovieIdentityKeyFlatDirSplits(t *testing.T) {
	dir := filepath.Join("动漫", "2024")
	a := movieIdentityKey(strm.Metadata{Year: 2024}, filepath.Join(dir, "A.strm"), "a", false)
	b := movieIdentityKey(strm.Metadata{Year: 2024}, filepath.Join(dir, "B.strm"), "b", false)
	if a == b {
		t.Fatalf("扁平目录里的不同片不应归并: %q", a)
	}
	// 同一部的多版本（标题相同）仍然合并成一个条目。
	same := movieIdentityKey(strm.Metadata{Year: 2024}, filepath.Join(dir, "A 1080p.strm"), "a", false)
	if a != same {
		t.Fatalf("同标题多版本应归并: %q != %q", a, same)
	}
}

// 小目录（只有 3 个文件）但目录名不是标题时，同样不能按目录归并。
func TestMovieIdentityKeySmallFlatDirSplits(t *testing.T) {
	dir := filepath.Join("动漫", "1969-1989")
	a := movieIdentityKey(strm.Metadata{}, filepath.Join(dir, "第1部.strm"), "第1部", false)
	b := movieIdentityKey(strm.Metadata{}, filepath.Join(dir, "第2部.strm"), "第2部", false)
	if a == b {
		t.Fatalf("小扁平目录里的不同片不应归并: %q", a)
	}
}

// 裸年份目录只提供展示年份，同一部剧跨年份目录的集数仍归成一个剧。
func TestIdentityKeyIgnoresBareDirYear(t *testing.T) {
	a := identityKey(strm.Metadata{Year: 2001, YearFromDir: true}, "某剧")
	b := identityKey(strm.Metadata{Year: 2002, YearFromDir: true}, "某剧")
	if a != b {
		t.Fatalf("裸年份不应拆分剧集: %q != %q", a, b)
	}
	if got := identityKey(strm.Metadata{Year: 2020}, "某剧"); got != "某剧#2020" {
		t.Fatalf("标题目录年份仍应参与归并: %q", got)
	}
}

// 同一番号被整理到不同演员目录时也要归并成一个条目、多个片源。
func TestMovieIdentityKeyMergesSameCodeAcrossDirs(t *testing.T) {
	a := movieIdentityKey(strm.Metadata{}, filepath.Join("艺术", "河北彩伽", "SONE-266", "SONE-266.strm"), "sone-266", true)
	b := movieIdentityKey(strm.Metadata{}, filepath.Join("艺术", "河北彩花", "SONE-266", "SONE-266.strm"), "sone-266", true)
	if a != b || a != "code:SONE-266" {
		t.Fatalf("same code should merge: %q vs %q", a, b)
	}
}

func TestVersionRankPrefersBest(t *testing.T) {
	order := []strm.Metadata{
		{Height: 2160, VideoRange: "DoVi"},
		{Height: 2160, VideoRange: "HDR10+"},
		{Height: 2160, VideoRange: "HDR10"},
		{Height: 2160, VideoRange: "HDR"},
		{Height: 2160, VideoRange: "SDR"},
		{Height: 1080, VideoRange: "HDR"},
		{Height: 1080, VideoRange: "SDR"},
		{Height: 720, VideoRange: "SDR"},
	}
	for i := 1; i < len(order); i++ {
		if versionRank(order[i-1]) >= versionRank(order[i]) {
			t.Fatalf("rank order broken at %d: %d >= %d",
				i, versionRank(order[i-1]), versionRank(order[i]))
		}
	}
}

func TestScanSmallLibrary(t *testing.T) {
	root := t.TempDir()

	writeStrm(t, filepath.Join(root, "电影", "逐爱天堂 Angel (2007) {tmdb-11801}",
		"逐爱天堂 Angel (2007) {tmdb-11801} - 1080p",
		"逐爱天堂.Angel.2007.1080p.25fps.SDR.H.265.8bit.AAC2.0.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=111&size=1000&file_name=a.mp4")

	writeStrm(t, filepath.Join(root, "电影", "逐爱天堂 Angel (2007) {tmdb-11801}",
		"逐爱天堂 Angel (2007) {tmdb-11801} - 2160p",
		"逐爱天堂.Angel.2007.2160p.25fps.SDR.H.265.8bit.AAC2.0.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=222&size=2000&file_name=b.mp4")

	writeStrm(t, filepath.Join(root, "剧集", "二炮手 (2014) {tmdb-95750}", "Season 1",
		"二炮手.2014.S01E03.1080p.25fps.SDR.H.264.8bit.AAC2.0.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=333&size=3000&file_name=c.mp4")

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

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))

	count, err := sc.ScanAll()
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if count != 3 {
		t.Fatalf("scanned %d, want 3", count)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	// 期望：1 部电影（两个版本合并）+ 1 部剧 + 1 季 + 1 集 = 4
	if total != 4 {
		for _, it := range items {
			t.Logf("item: type=%s name=%s", it.Type, it.Name)
		}
		t.Fatalf("total = %d, want 4", total)
	}

	for _, it := range items {
		if it.Type == store.TypeMovie {
			sources, err := db.MediaSourcesByItem(context.Background(), it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(sources) != 2 {
				t.Fatalf("movie sources = %d, want 2", len(sources))
			}
			if sources[0].Container != "mp4" {
				t.Fatalf("container = %q, want mp4", sources[0].Container)
			}
			if !strings.Contains(sources[0].VersionName, "2160p") ||
				!strings.Contains(sources[1].VersionName, "1080p") {
				t.Fatalf("version names = %q / %q", sources[0].VersionName, sources[1].VersionName)
			}
			if sources[0].SortRank >= sources[1].SortRank {
				t.Fatalf("2160p rank %d should be before 1080p rank %d",
					sources[0].SortRank, sources[1].SortRank)
			}
		}
	}
}

// 扁平年份目录：同一部剧跨年份的集数归成一个剧，同目录的不同电影各自独立。
func TestScanFlatYearDirs(t *testing.T) {
	root := t.TempDir()
	// 每集对应云盘上不同的文件：片源按 (drive_id, cloud_file_id) 去重，
	// 共用一个 file_id 会让后面几集被当成同一文件顶掉片源，变成空壳被清掉。
	for i, f := range []string{
		filepath.Join("2001", "某剧 第1话.strm"),
		filepath.Join("2001", "某剧 第2话.strm"),
		filepath.Join("2002", "某剧 第3话.strm"),
		filepath.Join("2002", "某剧 第4话.strm"),
	} {
		writeStrm(t, filepath.Join(root, f),
			fmt.Sprintf("http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=%d&size=10&file_name=x%d.mp4", 100+i, i+1))
	}
	writeStrm(t, filepath.Join(root, "1990", "甲作品.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=2&size=10&file_name=a.mp4")
	writeStrm(t, filepath.Join(root, "1990", "乙作品.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=3&size=10&file_name=b.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "mixed"); err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	series, episodes, movies := 0, 0, 0
	for _, it := range items {
		switch it.Type {
		case store.TypeSeries:
			series++
		case store.TypeEpisode:
			episodes++
		case store.TypeMovie:
			movies++
		}
	}
	if series != 1 || episodes != 4 || movies != 2 {
		t.Logf("items total=%d", total)
		for _, it := range items {
			t.Logf("item: type=%s name=%s", it.Type, it.Name)
		}
		t.Fatalf("series=%d episodes=%d movies=%d, want 1/4/2", series, episodes, movies)
	}
}

// 只靠本地 tvshow.nfo 的演员也要挂到 Series 上，否则按演员筛选不到剧。
func TestScanSeriesUsesTVShowNFOPeople(t *testing.T) {
	root := t.TempDir()
	showDir := filepath.Join(root, "剧集", "本地剧 (2023) {tmdb-99}")
	writeStrm(t, filepath.Join(showDir, "Season 1", "本地剧.S01E01.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=1&size=10&file_name=a.mp4")

	nfoXML := `<?xml version="1.0" encoding="utf-8"?>
<tvshow>
  <title>本地剧</title>
  <plot>本地简介</plot>
  <actor><name>本地演员</name><role>主角</role></actor>
</tvshow>`
	if err := os.WriteFile(filepath.Join(showDir, "tvshow.nfo"), []byte(nfoXML), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "tvshows"); err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	var series *store.Item
	for _, it := range items {
		if it.Type == store.TypeSeries {
			series = it
		}
	}
	if series == nil {
		t.Fatal("series item not found")
	}
	if !strings.Contains(series.People, "本地演员") {
		t.Fatalf("series people = %q", series.People)
	}

	matches, total, err := db.QueryItems(context.Background(), store.ItemQuery{
		Persons: []string{"本地演员"}, Types: []string{store.TypeSeries},
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(matches) != 1 || matches[0].ID != series.ID {
		t.Fatalf("person filter total=%d items=%v", total, matches)
	}
}

// 入库时间要用 STRM 文件的真实修改时间，不能用扫描时刻，
// 否则整库扫描的条目会挤在同一秒，首页「最近添加」等于随机顺序。
func TestScanUsesSTRMMtimeForCreatedAt(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "电影", "片名 (2020) {tmdb-1}", "片名.2020.strm")
	writeStrm(t, path,
		"http://192.168.50.155:16868/strm/123/drive?drive_id=6&file_id=1&size=10&file_name=a.mp4")

	mtime := time.Date(2024, 3, 1, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}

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

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, it := range items {
		if it.Type != store.TypeMovie {
			continue
		}
		found = true
		if got := it.CreatedAt.Unix(); got != mtime.Unix() {
			t.Fatalf("created_at = %d, want %d (strm mtime)", got, mtime.Unix())
		}
	}
	if !found {
		t.Fatal("movie item not found")
	}
}

// 同目录 .nfo 应覆盖文件名解析：标题、简介、时长、类型、演员和本地海报都从 NFO 取。
func TestScanUsesLocalNFO(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "艺术", "瀬戸環奈", "SONE-846")
	writeStrm(t, filepath.Join(dir, "SONE-846.strm"),
		"http://192.168.50.155:16868/strm/115/drive?drive_id=1&file_id=9&size=1000&file_name=x.mp4")

	nfoBody := `<?xml version="1.0" encoding="UTF-8" ?>
<movie>
  <title>SONE-846 本地标题</title>
  <originaltitle>SONE-846 Original</originaltitle>
  <plot>本地简介</plot>
  <year>2025</year>
  <runtime>172</runtime>
  <mpaa>JP-18+</mpaa>
  <genre>剧情</genre>
  <actor><name>瀬戸環奈</name><type>Actor</type></actor>
  <poster>poster.jpg</poster>
  <fanart>fanart.jpg</fanart>
  <premiered>2025-09-08</premiered>
</movie>`
	if err := os.WriteFile(filepath.Join(dir, "SONE-846.nfo"), []byte(nfoBody), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"poster.jpg", "fanart.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "movies"); err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	var movie *store.Item
	for _, it := range items {
		if it.Type == store.TypeMovie {
			movie = it
		}
	}
	if movie == nil {
		t.Fatal("movie item not found")
	}
	if movie.Name != "SONE-846 本地标题" {
		t.Fatalf("name = %q", movie.Name)
	}
	if movie.OriginalTitle != "SONE-846 Original" {
		t.Fatalf("original title = %q", movie.OriginalTitle)
	}
	if movie.Overview != "本地简介" || movie.ProductionYear != 2025 {
		t.Fatalf("overview/year = %q %d", movie.Overview, movie.ProductionYear)
	}
	if movie.RunTimeTicks != 172*60*10_000_000 {
		t.Fatalf("runtime ticks = %d", movie.RunTimeTicks)
	}
	if movie.OfficialRating != "JP-18+" {
		t.Fatalf("official rating = %q", movie.OfficialRating)
	}
	if !strings.Contains(movie.Genres, "剧情") || !strings.Contains(movie.People, "瀬戸環奈") {
		t.Fatalf("genres/people = %q / %q", movie.Genres, movie.People)
	}
	if !strings.HasPrefix(movie.ImagePath, "local:") || !strings.HasSuffix(movie.ImagePath, "poster.jpg") {
		t.Fatalf("image path = %q", movie.ImagePath)
	}
	if !strings.HasPrefix(movie.BackdropPath, "local:") || !strings.HasSuffix(movie.BackdropPath, "fanart.jpg") {
		t.Fatalf("backdrop path = %q", movie.BackdropPath)
	}
	if movie.ScrapedAt == 0 {
		t.Fatal("scraped_at should be set for local metadata")
	}
}

// 本地元数据库常见布局：标题 (年份) {tmdbid-xxx} + 资源站整季目录 +
// tvshow.nfo/每集 episodedetails。各季单集 NFO 的 <year> 是播出年份，
// 不能让同一部剧拆成多个 Series。
func TestScanLocalMetaSeriesSeasonsMerge(t *testing.T) {
	root := t.TempDir()
	showDir := filepath.Join(root, "有家室的男人 (2019) {tmdbid-93352}")
	showNFO := `<?xml version="1.0" encoding="utf-8"?>
<tvshow>
  <title>有家室的男人</title>
  <originaltitle>द फ़ैमिली मैन</originaltitle>
  <year>2019</year>
  <tmdbid>93352</tmdbid>
  <uniqueid type="tmdb">93352</uniqueid>
  <actor><name>本地演员</name><role>主角</role></actor>
</tvshow>`
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(showDir, "tvshow.nfo"), []byte(showNFO), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"poster.jpg", "fanart.jpg"} {
		if err := os.WriteFile(filepath.Join(showDir, name), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	seasons := []struct {
		n    int
		year int
	}{{1, 2019}, {2, 2021}, {3, 2025}}
	seq := 1
	for _, s := range seasons {
		seasonDir := filepath.Join(showDir, fmt.Sprintf(
			"有家室的男人.The.Family.Man.S%02d.%d.Complete.1080p.Amazon.WEB-DL.AVC.DDP.5.1-DBTV", s.n, s.year))
		for ep := 1; ep <= 2; ep++ {
			stem := fmt.Sprintf("The.Family.Man.S%02dE%02d.%d.1080p.Amazon.WEB-DL.AVC.DDP.5.1-DBTV", s.n, ep, s.year)
			writeStrm(t, filepath.Join(seasonDir, stem+".strm"),
				fmt.Sprintf("http://host/strm/1/drive?drive_id=1&file_id=%d&size=100&file_name=x.mp4", seq))
			seq++
			epNFO := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<episodedetails>
  <title>第%d集</title>
  <year>%d</year>
  <season>%d</season>
  <episode>%d</episode>
</episodedetails>`, ep, s.year, s.n, ep)
			if err := os.WriteFile(filepath.Join(seasonDir, stem+".nfo"), []byte(epNFO), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "tvshows"); err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	seriesCount, seasonCount, episodeCount := 0, 0, 0
	var series *store.Item
	for _, it := range items {
		switch it.Type {
		case store.TypeSeries:
			seriesCount++
			series = it
		case store.TypeSeason:
			seasonCount++
		case store.TypeEpisode:
			episodeCount++
		}
	}
	if seriesCount != 1 || seasonCount != 3 || episodeCount != 6 {
		t.Fatalf("series=%d seasons=%d episodes=%d, want 1/3/6", seriesCount, seasonCount, episodeCount)
	}
	if series == nil {
		t.Fatal("series item not found")
	}
	if series.Name != "有家室的男人" || series.ProductionYear != 2019 || series.TmdbID != "93352" {
		t.Fatalf("series name/year/tmdb = %q/%d/%q", series.Name, series.ProductionYear, series.TmdbID)
	}
	if !strings.HasSuffix(series.ImagePath, "poster.jpg") {
		t.Fatalf("series image = %q, want root poster.jpg", series.ImagePath)
	}
}

// 没有 TMDB ID 时，单集 NFO 的年份也不能把不同季拆开；剧名和年份取 tvshow.nfo。
func TestScanLocalMetaEpisodeYearDoesNotSplitSeries(t *testing.T) {
	root := t.TempDir()
	showDir := filepath.Join(root, "某本地剧")
	writeStrm(t, filepath.Join(showDir, "Season 1", "某本地剧.S01E01.strm"),
		"http://host/strm/1/drive?drive_id=1&file_id=1&size=100&file_name=a.mp4")
	writeStrm(t, filepath.Join(showDir, "Season 2", "某本地剧.S02E01.strm"),
		"http://host/strm/1/drive?drive_id=1&file_id=2&size=100&file_name=b.mp4")
	showNFO := `<?xml version="1.0" encoding="utf-8"?>
<tvshow><title>某本地剧</title><year>2019</year></tvshow>`
	if err := os.WriteFile(filepath.Join(showDir, "tvshow.nfo"), []byte(showNFO), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, year := range []int{2019, 2021} {
		dir := filepath.Join(showDir, fmt.Sprintf("Season %d", i+1))
		epNFO := fmt.Sprintf(`<episodedetails><title>第1集</title><year>%d</year><season>%d</season><episode>1</episode></episodedetails>`, year, i+1)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("某本地剧.S%02dE01.nfo", i+1)), []byte(epNFO), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "tvshows"); err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	seriesCount, seasonCount := 0, 0
	var series *store.Item
	for _, it := range items {
		switch it.Type {
		case store.TypeSeries:
			seriesCount++
			series = it
		case store.TypeSeason:
			seasonCount++
		}
	}
	if seriesCount != 1 || seasonCount != 2 {
		t.Fatalf("series=%d seasons=%d, want 1/2", seriesCount, seasonCount)
	}
	if series.Name != "某本地剧" || series.ProductionYear != 2019 {
		t.Fatalf("series name/year = %q/%d", series.Name, series.ProductionYear)
	}
}

// 没有 NFO 也要识别目录里的 poster.jpg/fanart.jpg。
func TestScanLocalImagesWithoutNFO(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "作品", "MIDA-213")
	writeStrm(t, filepath.Join(dir, "MIDA-213.strm"),
		"http://192.168.50.155:16868/strm/115/drive?drive_id=1&file_id=7&size=100&file_name=x.mp4")
	for _, name := range []string{"poster.jpg", "fanart.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "movies"); err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Type != store.TypeMovie {
			continue
		}
		if !strings.HasSuffix(it.ImagePath, "poster.jpg") || !strings.HasSuffix(it.BackdropPath, "fanart.jpg") {
			t.Fatalf("image/backdrop = %q / %q", it.ImagePath, it.BackdropPath)
		}
		return
	}
	t.Fatal("movie item not found")
}

// 同一目录里文件名不同（-C 后缀 / cd1、cd2）的两个 .strm 应归并成一个条目、两个片源。
// 修复前它们会各成一个条目，但共用同目录的 poster.jpg，UI 上就是两张一模一样的卡片。
func TestScanMergesSameFolderSTRMs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "艺术", "演员", "YUJ-057")
	writeStrm(t, filepath.Join(dir, "YUJ-057-C.strm"),
		"http://192.168.50.155:16868/strm/115/drive?drive_id=1&file_id=11&size=1000&file_name=a.mp4")
	writeStrm(t, filepath.Join(dir, "YUJ-057.strm"),
		"http://192.168.50.155:16868/strm/115/drive?drive_id=1&file_id=12&size=1000&file_name=a.mp4")
	if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "test", root, "movies"); err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, _, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	var movies []*store.Item
	for _, it := range items {
		if it.Type == store.TypeMovie {
			movies = append(movies, it)
		}
	}
	if len(movies) != 1 {
		t.Fatalf("movies = %d, want 1", len(movies))
	}
	n, err := db.CountSourcesForItem(context.Background(), movies[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("sources = %d, want 2", n)
	}
}

func writeStrm(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 本地视频（mp4 等）也要入库，片源标记 Cloud=local，URL 存绝对路径。
func TestScanLocalVideo(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "演员", "ABC-123")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(dir, "ABC-123.mp4")
	if err := os.WriteFile(video, []byte("not-a-real-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	nfoXML := `<?xml version="1.0" encoding="utf-8"?>
<movie><title>测试本地片</title><actor><name>本地演员A</name></actor></movie>`
	if err := os.WriteFile(filepath.Join(dir, "ABC-123.nfo"), []byte(nfoXML), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLibrary(context.Background(), "本地", root, "movies"); err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	libs, _ := db.ListLibraries(context.Background())
	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].Type != store.TypeMovie {
		t.Fatalf("items = %d %+v", total, items)
	}
	if items[0].Name != "测试本地片" {
		t.Fatalf("name = %q", items[0].Name)
	}
	srcs, err := db.MediaSourcesByItem(context.Background(), items[0].ID)
	if err != nil || len(srcs) != 1 {
		t.Fatalf("sources = %v, %v", srcs, err)
	}
	if srcs[0].Cloud != "local" || srcs[0].URL != filepath.ToSlash(video) {
		t.Fatalf("source = %+v", srcs[0])
	}
}

// AV 库常用软链接整理；WalkDir 默认不跟目录软链接，导致大量文件扫不到。
func TestScanFollowsSymlinkedDirs(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real", "ABC-123")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "ABC-123.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	scan := func(root string) int {
		db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := db.UpsertLibrary(context.Background(), "链接库", root, "movies"); err != nil {
			t.Fatal(err)
		}
		sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
		if _, err := sc.ScanAll(); err != nil {
			t.Fatal(err)
		}
		libs, _ := db.ListLibraries(context.Background())
		_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: libs[0].ID, Recursive: true})
		if err != nil {
			t.Fatal(err)
		}
		return total
	}

	// 库里的子目录是软链接
	root := filepath.Join(base, "lib")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real"), filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if got := scan(root); got != 1 {
		t.Fatalf("symlinked subdir items = %d, want 1", got)
	}

	// 库根本身是软链接
	rootLink := filepath.Join(base, "lib-link")
	if err := os.Symlink(root, rootLink); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if got := scan(rootLink); got != 1 {
		t.Fatalf("symlinked root items = %d, want 1", got)
	}
}

// 预告片/花絮目录里的视频不能当正片入库，否则所有 trailer.mp4 会归成一个条目。
func TestScanSkipsExtrasDirs(t *testing.T) {
	root := t.TempDir()
	code := filepath.Join(root, "演员", "ABC-123")
	for _, f := range []string{
		filepath.Join(code, "ABC-123.mp4"),
		filepath.Join(code, "trailers", "trailer.mp4"),
		filepath.Join(code, "extras", "making.mp4"),
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "extras", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	_, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("items = %d, want 1 (trailers/extras should be skipped)", total)
	}
}

// 同一个云盘文件被两个目录的 STRM 引用时，只能出现一个条目和一条片源。
// 以前两份路径算出的条目 ID 不同，片源去重会删掉其中一条，留下只有海报、
// 没有视频链接的空壳卡片。
func TestScanMergesSameCloudFileAcrossDirs(t *testing.T) {
	root := t.TempDir()
	url := "http://192.168.50.155:16868/strm/123/drive?drive_id=5&file_id=999&size=1000&file_name=x.mp4"
	for _, dir := range []string{"演员A", "演员B"} {
		writeStrm(t, filepath.Join(root, dir, "259LUXU-1672", "259LUXU-1672-C.strm"), url)
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	items, total, err := db.QueryItems(context.Background(), store.ItemQuery{LibraryID: lib.ID, Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("items = %d, want 1 (same cloud file should merge)", total)
	}
	if items[0].Type != store.TypeMovie {
		t.Fatalf("type = %s, want Movie", items[0].Type)
	}
	sources, err := db.MediaSourcesByItem(context.Background(), items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 {
		t.Fatalf("sources = %d, want 1", len(sources))
	}
}

// 扫描结束后要清掉历史上留下的「电影条目没有片源」空壳。
func TestScanPurgesExistingOrphanMovie(t *testing.T) {
	root := t.TempDir()
	writeStrm(t, filepath.Join(root, "电影", "ABC-123.strm"),
		"http://192.168.50.155:16868/strm/123/drive?drive_id=5&file_id=1&size=10&file_name=x.mp4")

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	lib, err := db.UpsertLibrary(context.Background(), "test", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &store.Item{
		ID: "orphan", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "旧空壳", SortName: "旧空壳", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	sc := New(db, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetItem(context.Background(), "orphan"); err == nil {
		t.Fatal("orphan movie should be purged after scan")
	}
}
