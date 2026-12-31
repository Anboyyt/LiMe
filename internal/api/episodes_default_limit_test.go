package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"lime/internal/store"
)

// 超长剧（蜡笔小新 2466 集、柯南 1274 集）的 /Shows/{id}/Episodes 不带
// Limit 时要返回全部集，不能默认截断在 1000。
func TestShowEpisodesWithoutLimitReturnsAll(t *testing.T) {
	f := newUserFixture(t)

	lib, err := f.env.db.UpsertLibrary(context.Background(), "动漫", "/strm/动漫", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	items := []*store.Item{
		{ID: "series1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeSeries, Name: "超长剧", SortName: "超长剧"},
		{ID: "season1", LibraryID: lib.ID, ParentID: "series1", SeriesID: "series1", Type: store.TypeSeason, Name: "Season 1", SortName: "Season 1"},
	}
	const total = 1005
	for i := 1; i <= total; i++ {
		items = append(items, &store.Item{
			ID: fmt.Sprintf("ep%04d", i), LibraryID: lib.ID, ParentID: "season1",
			SeriesID: "series1", SeasonID: "season1", Type: store.TypeEpisode,
			Name: fmt.Sprintf("第%d集", i), SortName: fmt.Sprintf("%04d", i),
			IndexNumber: i, ParentIndexNumber: 1,
		})
	}
	for _, it := range items {
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}

	var res struct {
		Items            []json.RawMessage `json:"Items"`
		TotalRecordCount int               `json:"TotalRecordCount"`
	}
	rr := f.do(http.MethodGet, "/Shows/series1/Episodes", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.TotalRecordCount != total || len(res.Items) != total {
		t.Fatalf("total=%d items=%d, want %d", res.TotalRecordCount, len(res.Items), total)
	}

	// 显式 Limit 仍按客户端要求分页。
	rr = f.do(http.MethodGet, "/Shows/series1/Episodes?Limit=1000", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1000 || res.TotalRecordCount != total {
		t.Fatalf("limited total=%d items=%d, want total %d items 1000", res.TotalRecordCount, len(res.Items), total)
	}
}
