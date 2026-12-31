package store

import (
	"context"
	"testing"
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
