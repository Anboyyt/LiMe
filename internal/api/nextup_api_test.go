package api

import (
	"context"
	"net/url"
	"testing"
	"time"

	"lime/internal/store"
)

// /Shows/NextUp 要认识客户端的 EnableResumable / EnableRewatching /
// NextUpDateCutoff，并且面板默认不把看到一半的本集混进来。
func TestNextUpCompatibilityParams(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "测试剧", SortName: "测试剧"},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 1 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 1, ParentIndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 2 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 2, ParentIndexNumber: 1},
		{ID: "e3", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 3 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 3, ParentIndexNumber: 1},
	}
	for _, it := range items {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.db.SetPlayed(context.Background(), user.ID, "e1", true); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaystate(context.Background(), user.ID, "e2", 6000, false); err != nil {
		t.Fatal(err)
	}

	var res struct {
		Items []map[string]any
	}
	base := "/Shows/NextUp?Limit=10"

	// 面板默认 false：e2 看到一半 → 不出现。
	getJSON(t, env, tok, base, &res)
	if len(res.Items) != 0 {
		t.Fatalf("default nextup = %v, want empty (resumable off)", res.Items)
	}

	// 客户端要求包含可续播 → 返回 e2。
	res.Items = nil
	getJSON(t, env, tok, base+"&EnableResumable=true", &res)
	if len(res.Items) != 1 || res.Items[0]["Id"] != "e2" {
		t.Fatalf("EnableResumable=true = %v, want [e2]", res.Items)
	}

	// 客户端明确关闭 → 即使面板开启也不返回 e2。
	if err := env.db.SetSetting(context.Background(), "nextup_include_resumable", "true"); err != nil {
		t.Fatal(err)
	}
	res.Items = nil
	getJSON(t, env, tok, base+"&EnableResumable=false", &res)
	if len(res.Items) != 0 {
		t.Fatalf("EnableResumable=false = %v, want empty", res.Items)
	}

	// 未来 cutoff 过滤掉整部剧；过去 cutoff 正常返回。
	res.Items = nil
	getJSON(t, env, tok, base+"&NextUpDateCutoff="+url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339)), &res)
	if len(res.Items) != 0 {
		t.Fatalf("future cutoff = %v, want empty", res.Items)
	}
	res.Items = nil
	getJSON(t, env, tok, base+"&NextUpDateCutoff="+url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339)), &res)
	if len(res.Items) != 1 || res.Items[0]["Id"] != "e2" {
		t.Fatalf("past cutoff = %v, want [e2]", res.Items)
	}

	// EnableTotalRecordCount=false 时不返回总数。
	var resNoTotal struct {
		TotalRecordCount int
	}
	getJSON(t, env, tok, base+"&EnableTotalRecordCount=false", &resNoTotal)
	if resNoTotal.TotalRecordCount != 0 {
		t.Fatalf("TotalRecordCount = %d, want 0", resNoTotal.TotalRecordCount)
	}
}

// HomeScreen 要单独暴露 NextUp 分区，Flow 才会显示「接下来观看」。
func TestHomeScreenNextUpSection(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "剧集", "/strm/tv", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{ID: "s1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "测试剧", SortName: "测试剧"},
		{ID: "se1", LibraryID: lib.ID, ParentID: "s1", Type: store.TypeSeason, Name: "第 1 季", SeriesID: "s1", IndexNumber: 1},
		{ID: "e1", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 1 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 1, ParentIndexNumber: 1},
		{ID: "e2", LibraryID: lib.ID, ParentID: "se1", Type: store.TypeEpisode, Name: "第 2 集", SeriesID: "s1", SeasonID: "se1", IndexNumber: 2, ParentIndexNumber: 1},
	} {
		if err := env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.db.SetPlayed(context.Background(), user.ID, "e1", true); err != nil {
		t.Fatal(err)
	}

	var sections struct {
		Items []map[string]any
	}
	getJSON(t, env, tok, "/HomeScreen/Sections", &sections)
	found := false
	for _, s := range sections.Items {
		if s["Section"] == "NextUp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("HomeScreen sections missing NextUp: %v", sections.Items)
	}

	var content struct {
		Items []map[string]any
	}
	getJSON(t, env, tok, "/HomeScreen/Section/NextUp", &content)
	if len(content.Items) != 1 || content.Items[0]["Id"] != "e2" {
		t.Fatalf("NextUp section = %v, want [e2]", content.Items)
	}
}
