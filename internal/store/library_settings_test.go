package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLibrarySettingsReadWriteAndCache(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()

	if got := db.LibrarySetting(ctx, "lib", LibSettingPosterLanguage); got != "" {
		t.Fatalf("default setting = %q, want empty", got)
	}

	err := db.SetLibrarySettings(ctx, "lib", map[string]string{
		LibSettingMetadataLanguage: "ja-JP",
		LibSettingPosterLanguage:   "original",
		LibSettingAutoScrape:       "off",
		LibSettingCoverStyle:       "minimal",
	})
	if err != nil {
		t.Fatalf("SetLibrarySettings: %v", err)
	}
	if got := db.LibrarySetting(ctx, "lib", LibSettingPosterLanguage); got != "original" {
		t.Fatalf("poster setting = %q", got)
	}
	// 返回值是副本，调用方改 map 不能污染缓存。
	m, err := db.LibrarySettings(ctx, "lib")
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 4 || m[LibSettingMetadataLanguage] != "ja-JP" {
		t.Fatalf("settings = %+v", m)
	}
	m[LibSettingPosterLanguage] = "en"
	if got := db.LibrarySetting(ctx, "lib", LibSettingPosterLanguage); got != "original" {
		t.Fatalf("cache polluted by caller map: %q", got)
	}
	all, err := db.AllLibrarySettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all["lib"][LibSettingAutoScrape] = "on"
	if got := db.LibrarySetting(ctx, "lib", LibSettingAutoScrape); got != "off" {
		t.Fatalf("AllLibrarySettings map polluted cache: %q", got)
	}

	// 空值表示删除该键、跟随全局；其它键保留。
	if err := db.SetLibrarySettings(ctx, "lib", map[string]string{LibSettingCoverStyle: ""}); err != nil {
		t.Fatal(err)
	}
	if got := db.LibrarySetting(ctx, "lib", LibSettingCoverStyle); got != "" {
		t.Fatalf("deleted setting = %q", got)
	}
	if got := db.LibrarySetting(ctx, "lib", LibSettingMetadataLanguage); got != "ja-JP" {
		t.Fatalf("other setting lost: %q", got)
	}

	// 其它库不受影响。
	lib2, err := db.UpsertLibrary(ctx, "另一个", "/strm2", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	if got := db.LibrarySetting(ctx, lib2.ID, LibSettingMetadataLanguage); got != "" {
		t.Fatalf("new library inherited setting %q", got)
	}

	// 删除媒体库时外键级联清掉覆盖设置，内存缓存同步失效。
	if err := db.DeleteLibrary(ctx, "lib"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM library_settings WHERE library_id = 'lib'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("library_settings rows after delete = %d, want 0", n)
	}
	if got := db.LibrarySetting(ctx, "lib", LibSettingMetadataLanguage); got != "" {
		t.Fatalf("cached setting survived library delete: %q", got)
	}
}

func TestScrapeItemsInLibraryPaging(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()

	// 只挑电影/剧集/季且带 tmdb_id 的条目，按 id 分页；单集不参与。
	for _, q := range []string{
		`UPDATE items SET tmdb_id = '11' WHERE id = 'm1'`,
		`UPDATE items SET tmdb_id = '22' WHERE id = 's1'`,
		`UPDATE items SET tmdb_id = '22' WHERE id = 'se1'`,
		`UPDATE items SET tmdb_id = '11' WHERE id = 'e1'`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	lib2, err := db.UpsertLibrary(ctx, "第二个", "/strm2", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(ctx, &Item{
		ID: "m2", LibraryID: lib2.ID, ParentID: lib2.ID, Type: TypeMovie, Name: "另一部", TmdbID: "33",
	}); err != nil {
		t.Fatal(err)
	}

	var got []string
	afterID := ""
	for {
		page, err := db.ScrapeItemsInLibrary(ctx, "lib", afterID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, it := range page {
			got = append(got, it.ID)
		}
		afterID = page[len(page)-1].ID
	}
	want := []string{"m1", "s1", "se1"}
	if len(got) != len(want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("items = %v, want %v", got, want)
		}
	}

	other, err := db.ScrapeItemsInLibrary(ctx, lib2.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 1 || other[0].ID != "m2" {
		t.Fatalf("lib2 items = %+v", other)
	}
}

func TestLibraryPathOverlapConflicts(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := db.CreateLibrary(ctx, "主库", []string{"/strm/media"}, "mixed"); err != nil {
		t.Fatal(err)
	}
	// 子目录被主库包含
	_, err := db.CreateLibrary(ctx, "子库", []string{"/strm/media/电影"}, "movies")
	var ov *LibraryPathOverlapError
	if !errors.As(err, &ov) || ov.Library != "主库" {
		t.Fatalf("child conflict err = %v", err)
	}
	// 父目录包含主库
	_, err = db.CreateLibrary(ctx, "父库", []string{"/strm"}, "movies")
	if !errors.As(err, &ov) || ov.Library != "主库" {
		t.Fatalf("parent conflict err = %v", err)
	}
	// 同名前缀的兄弟目录不算重叠
	if _, err := db.CreateLibrary(ctx, "旁库", []string{"/strm/media2"}, "movies"); err != nil {
		t.Fatalf("sibling should be allowed: %v", err)
	}
	// 同一个库提交互相包含的文件夹
	_, err = db.CreateLibrary(ctx, "自重叠", []string{"/strm/other", "/strm/other/子"}, "movies")
	if !errors.As(err, &ov) || ov.Library != "" {
		t.Fatalf("self overlap err = %v", err)
	}
	// 完全重复仍是旧错误，兼容既有调用方
	_, err = db.CreateLibrary(ctx, "重复", []string{"/strm/media"}, "movies")
	if !errors.Is(err, ErrLibraryPathExists) {
		t.Fatalf("duplicate err = %v, want ErrLibraryPathExists", err)
	}
	n, err := db.CountLibraryItems(ctx, "主库")
	if err != nil || n != 0 {
		t.Fatalf("CountLibraryItems = %d, %v", n, err)
	}
}

func TestScrapeItemsWithGapsInLibrary(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()
	stmts := []string{
		`UPDATE items SET tmdb_id='11', overview='', image_path='', backdrop_path='' WHERE id='m1'`,
		`UPDATE items SET tmdb_id='22', overview='有简介', image_path='images/a-primary.jpg',
		   backdrop_path='images/b.jpg', genres='["剧情"]', community_rating=8, production_year=2020
		 WHERE id='s1'`,
		`UPDATE items SET tmdb_id='22', overview='季简介', image_path='images/s.jpg' WHERE id='se1'`,
		`UPDATE items SET tmdb_id='22' WHERE id='e1'`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.ScrapeItemsWithGapsInLibrary(ctx, "lib", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "m1" {
		t.Fatalf("gap items = %+v, want only m1", got)
	}
	// 补全后不再命中（单集不在候选范围内）。
	if _, err := db.Exec(`UPDATE items SET overview='新简介', image_path='images/m.jpg',
	   backdrop_path='images/mb.jpg', genres='["剧情"]', community_rating=7, production_year=2021 WHERE id='m1'`); err != nil {
		t.Fatal(err)
	}
	got, err = db.ScrapeItemsWithGapsInLibrary(ctx, "lib", "", 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("gaps after fill = %+v, %v", got, err)
	}
}

func TestBackfillSkipsAutoScrapeOffLibraries(t *testing.T) {
	db := newTestDB(t)
	seedPlaybackFixture(t, db)
	ctx := context.Background()
	for _, q := range []string{
		`UPDATE items SET tmdb_id='11', image_path='', backdrop_path='' WHERE id='m1'`,
		`UPDATE items SET tmdb_id='22', image_path='', backdrop_path='' WHERE id='s1'`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	if n, err := db.CountPosterBackfillItems(ctx); err != nil || n != 2 {
		t.Fatalf("poster count before off = %d, %v", n, err)
	}
	if n, err := db.CountMissingArtworkCandidates(ctx, now-100, now-100); err != nil || n != 2 {
		t.Fatalf("artwork count before off = %d, %v", n, err)
	}
	if n, err := db.CountBackdropBackfillItems(ctx); err != nil || n != 2 {
		t.Fatalf("backdrop count before off = %d, %v", n, err)
	}
	if err := db.SetLibrarySettings(ctx, "lib", map[string]string{LibSettingAutoScrape: "off"}); err != nil {
		t.Fatal(err)
	}
	// 全局回填跳过关闭自动刮削的库
	if n, err := db.CountPosterBackfillItems(ctx); err != nil || n != 0 {
		t.Fatalf("poster count with off = %d, %v", n, err)
	}
	if page, err := db.PosterBackfillItemsPage(ctx, "", 10); err != nil || len(page) != 0 {
		t.Fatalf("poster page with off = %+v, %v", page, err)
	}
	if n, err := db.CountMissingArtworkCandidates(ctx, now-100, now-100); err != nil || n != 0 {
		t.Fatalf("artwork count with off = %d, %v", n, err)
	}
	if page, err := db.MissingArtworkCandidatesPage(ctx, now-100, now-100, "", 10); err != nil || len(page) != 0 {
		t.Fatalf("artwork page with off = %+v, %v", page, err)
	}
	if n, err := db.CountBackdropBackfillItems(ctx); err != nil || n != 0 {
		t.Fatalf("backdrop count with off = %d, %v", n, err)
	}
	if page, err := db.BackdropBackfillItemsPage(ctx, "", 10); err != nil || len(page) != 0 {
		t.Fatalf("backdrop page with off = %+v, %v", page, err)
	}
	// 手动按库维护不受限制
	if n, err := db.CountPosterBackfillItemsInLibrary(ctx, "lib"); err != nil || n != 2 {
		t.Fatalf("library poster count with off = %d, %v", n, err)
	}
	if page, err := db.PosterBackfillItemsPageInLibrary(ctx, "lib", "", 10); err != nil || len(page) != 2 {
		t.Fatalf("library poster page with off = %+v, %v", page, err)
	}
	// 关闭设置清空后恢复
	if err := db.SetLibrarySettings(ctx, "lib", map[string]string{LibSettingAutoScrape: ""}); err != nil {
		t.Fatal(err)
	}
	if n, err := db.CountPosterBackfillItems(ctx); err != nil || n != 2 {
		t.Fatalf("poster count after clear = %d, %v", n, err)
	}
}
