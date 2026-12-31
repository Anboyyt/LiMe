package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/store"
)

func TestLocalVideoStreamAndPersonUpload(t *testing.T) {
	env := newTestEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := env.db.CreateToken(context.Background(), admin.ID, "dev")

	root := t.TempDir()
	video := filepath.Join(root, "片.mp4")
	content := []byte("0123456789abcdef")
	if err := os.WriteFile(video, content, 0o644); err != nil {
		t.Fatal(err)
	}
	lib, err := env.db.UpsertLibrary(context.Background(), "本地", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	item := &store.Item{ID: "m-local", LibraryID: lib.ID, ParentID: lib.ID,
		Type: store.TypeMovie, Name: "片", SortName: "片"}
	if err := env.db.UpsertItem(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src-local", ItemID: item.ID, StrmPath: video, URL: filepath.ToSlash(video),
		Cloud: "local", Container: "mp4", Size: int64(len(content)), FileName: "片.mp4",
	}); err != nil {
		t.Fatal(err)
	}

	// 本地视频：stream 直接返回文件内容，支持 Range。
	req := httptest.NewRequest(http.MethodGet, "/Videos/m-local/stream?static=true&MediaSourceId=src-local", nil)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != string(content) {
		t.Fatalf("stream status=%d body=%q", rr.Code, rr.Body.String())
	}

	// 人物头像写回：用人物 ID 走 /Items/{id}/Images/Primary。
	if err := env.db.UpsertPersons(context.Background(), []store.PersonImage{{ID: store.PersonID("演员甲"), Name: "演员甲"}}); err != nil {
		t.Fatal(err)
	}
	pid := store.PersonID("演员甲")
	req = httptest.NewRequest(http.MethodPost, "/Items/"+pid+"/Images/Primary", strings.NewReader("jpeg-bytes"))
	req.Header.Set("X-Emby-Token", tok)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("upload status = %d: %s", rr.Code, rr.Body.String())
	}
	p, err := env.db.PersonImageByID(context.Background(), pid)
	if err != nil || p.ImageURL == "" {
		t.Fatalf("person image url = %+v, %v", p, err)
	}

	req = httptest.NewRequest(http.MethodGet, "/Persons/"+pid+"/Images/Primary", nil)
	rr = httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "jpeg-bytes" {
		t.Fatalf("person image status=%d body=%q", rr.Code, rr.Body.String())
	}
}
