package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"lime/internal/store"
)

// 面板播放记录支持删单条和清空；只删流水，不动播放进度。
func TestPlaybackHistoryDelete(t *testing.T) {
	f := newUserFixture(t)
	for i := 0; i < 3; i++ {
		if err := f.env.db.AddPlaybackHistory(context.Background(), &store.PlaybackHistory{
			UserID:     f.admin.ID,
			UserName:   "admin",
			DeviceName: "test",
			ItemID:     fmt.Sprintf("item-%d", i),
			ItemName:   fmt.Sprintf("片%d", i),
			ItemType:   "Movie",
			Event:      "start",
		}); err != nil {
			t.Fatal(err)
		}
	}

	var list []map[string]any
	getJSON(t, f.env, f.adminTok, "/web/api/playback-history?limit=10", &list)
	if len(list) != 3 {
		t.Fatalf("initial rows = %d, want 3", len(list))
	}

	id := int64(list[0]["Id"].(float64))
	if rr := f.do(http.MethodDelete, fmt.Sprintf("/web/api/playback-history/%d", id), nil, f.adminTok); rr.Code != http.StatusNoContent {
		t.Fatalf("delete one = %d: %s", rr.Code, rr.Body.String())
	}
	list = nil
	getJSON(t, f.env, f.adminTok, "/web/api/playback-history?limit=10", &list)
	if len(list) != 2 {
		t.Fatalf("after delete rows = %d, want 2", len(list))
	}

	// 非管理员不能删。
	if rr := f.do(http.MethodDelete, fmt.Sprintf("/web/api/playback-history/%d", id), nil, f.bobTok); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin delete = %d, want 403", rr.Code)
	}
	// 不存在的 id。
	if rr := f.do(http.MethodDelete, "/web/api/playback-history/999999", nil, f.adminTok); rr.Code != http.StatusNotFound {
		t.Fatalf("missing id = %d, want 404", rr.Code)
	}
	// 清空必须带 confirm。
	if rr := f.do(http.MethodDelete, "/web/api/playback-history?all=1", nil, f.adminTok); rr.Code != http.StatusBadRequest {
		t.Fatalf("clear without confirm = %d, want 400", rr.Code)
	}
	if rr := f.do(http.MethodDelete, "/web/api/playback-history?all=1&confirm=1", nil, f.adminTok); rr.Code != http.StatusOK {
		t.Fatalf("clear = %d: %s", rr.Code, rr.Body.String())
	}
	list = nil
	getJSON(t, f.env, f.adminTok, "/web/api/playback-history?limit=10", &list)
	if len(list) != 0 {
		t.Fatalf("after clear rows = %d, want 0", len(list))
	}
}
