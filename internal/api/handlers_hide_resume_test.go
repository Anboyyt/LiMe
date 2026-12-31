package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/store"
)

// 各客户端「移除观看记录」都发 HideFromResume；只要从继续观看里消失，
// 不清播放进度，重新播放后还能回来。
func TestHideFromResume(t *testing.T) {
	env, user, tok := newAuthedEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "M", "/strm/m", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeMovie, Name: "m1", SortName: "m1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertPlaystate(context.Background(), user.ID, "m1", 1000, false); err != nil {
		t.Fatal(err)
	}

	do := func(method, path string) int {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-Emby-Token", tok)
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr.Code
	}
	resumeTotal := func() int {
		var out struct {
			TotalRecordCount int
		}
		getJSON(t, env, tok, "/Users/"+user.ID+"/Items/Resume", &out)
		return out.TotalRecordCount
	}

	if got := resumeTotal(); got != 1 {
		t.Fatalf("initial resume total = %d, want 1", got)
	}

	if code := do(http.MethodPost, "/Users/"+user.ID+"/Items/m1/HideFromResume"); code != http.StatusNoContent {
		t.Fatalf("hide status = %d, want 204", code)
	}
	if got := resumeTotal(); got != 0 {
		t.Fatalf("after hide resume total = %d, want 0", got)
	}

	// 重新上报进度 = 又开始看了，自动取消隐藏。
	if err := env.db.UpsertPlaystate(context.Background(), user.ID, "m1", 2000, false); err != nil {
		t.Fatal(err)
	}
	if got := resumeTotal(); got != 1 {
		t.Fatalf("after replay resume total = %d, want 1", got)
	}

	// 再隐藏一次，然后用 Hide=false 恢复。
	if code := do(http.MethodPost, "/Users/"+user.ID+"/Items/m1/HideFromResume"); code != http.StatusNoContent {
		t.Fatalf("hide again status = %d", code)
	}
	if code := do(http.MethodPost, "/Users/"+user.ID+"/Items/m1/HideFromResume?Hide=false"); code != http.StatusNoContent {
		t.Fatalf("unhide status = %d", code)
	}
	if got := resumeTotal(); got != 1 {
		t.Fatalf("after unhide resume total = %d, want 1", got)
	}

	// 别人的 userId 且非管理员 → 403（这里 token 本人，换一个不存在的 userId）。
	if code := do(http.MethodPost, "/Users/someone-else/Items/m1/HideFromResume"); code != http.StatusForbidden {
		t.Fatalf("other user status = %d, want 403", code)
	}
}
