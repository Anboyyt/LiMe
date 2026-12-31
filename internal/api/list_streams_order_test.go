package api

import (
	"context"
	"testing"

	"lime/internal/store"
)

// 超过 300 条的大列表只给前 100 个片源带轨道，必须按列表顺序取前 100，
// 不能按 map 随机顺序（否则详情页前几集经常没有媒体信息）。
func TestStreamsForSourcesFollowsItemOrder(t *testing.T) {
	f := newUserFixture(t)
	h := f.env.api

	lib, err := f.env.db.UpsertLibrary(context.Background(), "动漫", "/strm/动漫", "tvshows")
	if err != nil {
		t.Fatal(err)
	}
	items := make([]*store.Item, 0, 3)
	sourcesByItem := map[string][]*store.MediaSource{}
	for i, id := range []string{"ep1", "ep2", "ep3"} {
		it := &store.Item{
			ID: id, LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeEpisode,
			Name: id, SortName: id, IndexNumber: i + 1, ParentIndexNumber: 1,
		}
		if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
		items = append(items, it)
		src := &store.MediaSource{ID: "src-" + id, ItemID: id, StrmPath: "/strm/动漫/" + id + ".strm", URL: "http://example"}
		sourcesByItem[id] = []*store.MediaSource{src}
		if err := f.env.db.UpsertMediaSource(context.Background(), src); err != nil {
			t.Fatal(err)
		}
		if err := f.env.db.ReplaceMediaStreams(context.Background(), src.ID, []store.MediaStream{
			{Index: i, Type: "Video", Codec: "h264", Width: 1920, Height: 1080},
		}); err != nil {
			t.Fatal(err)
		}
	}

	got := h.streamsForSources(context.Background(), items, sourcesByItem, 2)
	if len(got) != 2 {
		t.Fatalf("streams sources = %d, want 2", len(got))
	}
	if got["src-ep1"] == nil || got["src-ep2"] == nil {
		t.Fatalf("want first two items' sources, got keys %v", got)
	}
	if got["src-ep3"] != nil {
		t.Fatalf("third item's source should not be loaded")
	}
}
