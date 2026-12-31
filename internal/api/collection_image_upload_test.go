package api

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lime/internal/store"
)

func pngBytesColored(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func getImage(t *testing.T, env *testEnv, tok, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if tok != "" {
		req.Header.Set("X-Emby-Token", tok)
	}
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	return rr
}

func deleteImage(t *testing.T, env *testEnv, tok, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.Header.Set("X-Emby-Token", tok)
	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, req)
	return rr
}

// 封面生成器把「合集」视图（CollectionFolder id=collections）当媒体库上传封面：
// 以前落到演员查找后返回 404 item not found，现在必须 204 并能读回、带新 tag，
// 删除后回落到自动生成的合集封面。
func TestUploadCollectionsViewImage(t *testing.T) {
	env, tok := newUploadAdminEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/movies", "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*store.Item{
		{ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "第一部", SortName: "第一部"},
		{ID: "m2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "第二部", SortName: "第二部"},
	} {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	if rr := colDo(t, env, http.MethodPost, "/web/api/collections", tok, `{"Name":"合集","ItemIds":["m1","m2"]}`); rr.Code != http.StatusOK {
		t.Fatalf("create collection = %d, body = %s", rr.Code, rr.Body.String())
	}

	// 未上传前 /Views 里合集视图带自动生成的封面 tag。
	viewTag := func() string {
		req := httptest.NewRequest(http.MethodGet, "/emby/Items/collections", nil)
		req.Header.Set("X-Emby-Token", tok)
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("get collections view = %d, body = %s", rec.Code, rec.Body.String())
		}
		tags, _ := colDecode(t, rec)["ImageTags"].(map[string]any)
		tag, _ := tags["Primary"].(string)
		return tag
	}
	before := viewTag()

	first := pngBytesColored(t, color.RGBA{R: 255, A: 255})
	if rr := uploadImage(t, env, tok, "/emby/Items/collections/Images/Primary", first); rr.Code != http.StatusNoContent {
		t.Fatalf("upload collections view cover = %d, body = %s", rr.Code, rr.Body.String())
	}
	got := getImage(t, env, tok, "/emby/Items/collections/Images/Primary")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), first) {
		t.Fatalf("get collections view cover = %d, bytes equal = %v", got.Code, bytes.Equal(got.Body.Bytes(), first))
	}
	after := viewTag()
	if after == "" || after == before {
		t.Fatalf("custom cover tag = %q, want non-empty and changed from %q", after, before)
	}

	// Thumb 与 Primary 同图，重新上传后 tag 继续变化。
	second := pngBytesColored(t, color.RGBA{B: 255, A: 255})
	if rr := uploadImage(t, env, tok, "/emby/Items/collections/Images/Thumb", second); rr.Code != http.StatusNoContent {
		t.Fatalf("upload collections view thumb = %d, body = %s", rr.Code, rr.Body.String())
	}
	got = getImage(t, env, tok, "/emby/Items/collections/Images/Primary")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), second) {
		t.Fatal("thumb upload did not replace primary cover")
	}
	if again := viewTag(); again == after {
		t.Fatalf("tag did not change after re-upload: %q", again)
	}

	if rr := deleteImage(t, env, tok, "/emby/Items/collections/Images/Primary"); rr.Code != http.StatusNoContent {
		t.Fatalf("delete collections view cover = %d, body = %s", rr.Code, rr.Body.String())
	}
	got = getImage(t, env, tok, "/emby/Items/collections/Images/Primary")
	if got.Code != http.StatusOK || bytes.Equal(got.Body.Bytes(), second) {
		t.Fatalf("after delete status = %d, still custom = %v", got.Code, bytes.Equal(got.Body.Bytes(), second))
	}
}

// 单合集（BoxSet）封面写回：POST /Items/{collectionId}/Images/Primary 必须 204，
// 写 collections.poster_path / backdrop_path 并加锁，TMDB 回填不再覆盖；删除后回落成员图。
func TestUploadBoxSetCollectionImage(t *testing.T) {
	env, tok := newUploadAdminEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/movies", "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*store.Item{
		{ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "第一部", SortName: "第一部"},
		{ID: "m2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "第二部", SortName: "第二部"},
	} {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	writeTestJPEG(t, env.cfg.DataDir, "images/m1.jpg", color.RGBA{R: 10, G: 200, B: 10, A: 255})
	if err := env.db.SetItemImage(context.Background(), "m1", "primary", "images/m1.jpg"); err != nil {
		t.Fatal(err)
	}
	created := colDo(t, env, http.MethodPost, "/web/api/collections", tok, `{"Name":"系列合集","ItemIds":["m1","m2"]}`)
	if created.Code != http.StatusOK {
		t.Fatalf("create collection = %d, body = %s", created.Code, created.Body.String())
	}
	cid := colDecode(t, created)["Item"].(map[string]any)["Id"].(string)

	// 1. 上传 Primary。
	first := pngBytesColored(t, color.RGBA{R: 200, G: 20, B: 20, A: 255})
	if rr := uploadImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary", first); rr.Code != http.StatusNoContent {
		t.Fatalf("upload boxset cover = %d, body = %s", rr.Code, rr.Body.String())
	}
	col, err := env.db.GetCollection(context.Background(), cid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(col.PosterPath, "collection-images/") || !col.PosterLocked || col.BackdropLocked {
		t.Fatalf("collection after primary upload = %+v", col)
	}
	got := getImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), first) {
		t.Fatalf("get boxset cover = %d, bytes equal = %v", got.Code, bytes.Equal(got.Body.Bytes(), first))
	}
	detail := colDecode(t, colDo(t, env, http.MethodGet, "/Items/"+cid, tok, ""))
	if tags, _ := detail["ImageTags"].(map[string]any); tags == nil || tags["Primary"] != imageTag(col.PosterPath) {
		t.Fatalf("detail ImageTags = %v, want tag of %q", detail["ImageTags"], col.PosterPath)
	}

	// 2. TMDB 回填只补没锁定的 backdrop，不能覆盖已上传的 poster。
	if err := env.db.UpdateCollectionDetails(context.Background(), cid, "系列合集", "新简介", "images/tmdb-poster.jpg", "images/tmdb-backdrop.jpg"); err != nil {
		t.Fatal(err)
	}
	col, _ = env.db.GetCollection(context.Background(), cid)
	if !col.PosterLocked || col.PosterPath == "images/tmdb-poster.jpg" {
		t.Fatalf("locked poster overwritten: %+v", col)
	}
	if col.BackdropPath != "images/tmdb-backdrop.jpg" || col.BackdropLocked {
		t.Fatalf("unlocked backdrop not updated: %+v", col)
	}

	// 3. 上传 Backdrop（Thumb 与背景图同一字段），同样加锁。
	backdrop := pngBytesColored(t, color.RGBA{G: 20, B: 200, A: 255})
	if rr := uploadImage(t, env, tok, "/emby/Items/"+cid+"/Images/Backdrop", backdrop); rr.Code != http.StatusNoContent {
		t.Fatalf("upload boxset backdrop = %d, body = %s", rr.Code, rr.Body.String())
	}
	col, _ = env.db.GetCollection(context.Background(), cid)
	if !col.BackdropLocked || !strings.HasPrefix(col.BackdropPath, "collection-images/") {
		t.Fatalf("backdrop not locked: %+v", col)
	}
	got = getImage(t, env, tok, "/emby/Items/"+cid+"/Images/Backdrop")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), backdrop) {
		t.Fatalf("get boxset backdrop = %d, bytes equal = %v", got.Code, bytes.Equal(got.Body.Bytes(), backdrop))
	}
	if err := env.db.UpdateCollectionDetails(context.Background(), cid, "系列合集", "新简介", "images/other-p.jpg", "images/other-b.jpg"); err != nil {
		t.Fatal(err)
	}
	col, _ = env.db.GetCollection(context.Background(), cid)
	if !strings.HasPrefix(col.BackdropPath, "collection-images/") || !strings.HasPrefix(col.PosterPath, "collection-images/") {
		t.Fatalf("locked artwork overwritten: %+v", col)
	}

	// 4. 重新上传 Primary：旧自定义文件被删，路径与 tag 变化。
	oldPoster := col.PosterPath
	oldFull := filepath.Join(env.cfg.DataDir, filepath.FromSlash(oldPoster))
	second := pngBytesColored(t, color.RGBA{R: 120, G: 120, B: 120, A: 255})
	if rr := uploadImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary", second); rr.Code != http.StatusNoContent {
		t.Fatalf("re-upload boxset cover = %d, body = %s", rr.Code, rr.Body.String())
	}
	col, _ = env.db.GetCollection(context.Background(), cid)
	if col.PosterPath == oldPoster {
		t.Fatal("poster path did not change on re-upload")
	}
	if _, err := os.Stat(oldFull); !os.IsNotExist(err) {
		t.Fatalf("old custom cover still exists: %v", err)
	}
	got = getImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), second) {
		t.Fatal("re-uploaded cover not served")
	}

	// 5. 删除 Primary：清字段、解锁、删文件，图片回落到成员海报。
	newFull := filepath.Join(env.cfg.DataDir, filepath.FromSlash(col.PosterPath))
	if rr := deleteImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary"); rr.Code != http.StatusNoContent {
		t.Fatalf("delete boxset cover = %d, body = %s", rr.Code, rr.Body.String())
	}
	col, _ = env.db.GetCollection(context.Background(), cid)
	if col.PosterPath != "" || col.PosterLocked {
		t.Fatalf("collection after delete = %+v", col)
	}
	if _, err := os.Stat(newFull); !os.IsNotExist(err) {
		t.Fatalf("deleted cover file still exists: %v", err)
	}
	got = getImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary")
	memberPoster, err := os.ReadFile(filepath.Join(env.cfg.DataDir, "images", "m1.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), memberPoster) {
		t.Fatalf("after delete fallback = %d, member poster = %v", got.Code, bytes.Equal(got.Body.Bytes(), memberPoster))
	}

	// 6. 删除 Backdrop 后背景图清空。
	if rr := deleteImage(t, env, tok, "/emby/Items/"+cid+"/Images/Backdrop"); rr.Code != http.StatusNoContent {
		t.Fatalf("delete boxset backdrop = %d, body = %s", rr.Code, rr.Body.String())
	}
	col, _ = env.db.GetCollection(context.Background(), cid)
	if col.BackdropPath != "" || col.BackdropLocked {
		t.Fatalf("backdrop not cleared: %+v", col)
	}

	// 7. 未知 ID 仍是 404，不再是误伤。
	rr := uploadImage(t, env, tok, "/emby/Items/not-a-real-id/Images/Primary", first)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown id upload = %d, want 404", rr.Code)
	}
}

// 合集 APNG 封面：先立即 204，后台转 GIF 后更新 poster_path 并清掉中间 PNG。
func TestUploadBoxSetCollectionAPNG(t *testing.T) {
	oldConvert := convertAPNG
	fakeGIF := []byte("GIF89a-collection")
	convertAPNG = func([]byte) ([]byte, error) { return fakeGIF, nil }
	defer func() { convertAPNG = oldConvert }()

	env, tok := newUploadAdminEnv(t)
	lib, err := env.db.UpsertLibrary(context.Background(), "电影", "/strm/movies", "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*store.Item{
		{ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "第一部", SortName: "第一部"},
		{ID: "m2", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie, Name: "第二部", SortName: "第二部"},
	} {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	created := colDo(t, env, http.MethodPost, "/web/api/collections", tok, `{"Name":"动态合集","ItemIds":["m1","m2"]}`)
	if created.Code != http.StatusOK {
		t.Fatalf("create collection = %d, body = %s", created.Code, created.Body.String())
	}
	cid := colDecode(t, created)["Item"].(map[string]any)["Id"].(string)

	apng := append(append([]byte{}, pngBytes(t)...), []byte("acTL")...)
	if rr := uploadImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary", apng); rr.Code != http.StatusNoContent {
		t.Fatalf("upload apng cover = %d, body = %s", rr.Code, rr.Body.String())
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		col, err := env.db.GetCollection(context.Background(), cid)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(col.PosterPath, ".gif") {
			got := getImage(t, env, tok, "/emby/Items/"+cid+"/Images/Primary")
			if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), fakeGIF) {
				t.Fatalf("converted cover status = %d, is gif = %v", got.Code, bytes.Equal(got.Body.Bytes(), fakeGIF))
			}
			pngFull := filepath.Join(env.cfg.DataDir, "collection-images", strings.TrimSuffix(filepath.Base(col.PosterPath), ".gif")+".png")
			for {
				if _, err := os.Stat(pngFull); os.IsNotExist(err) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("intermediate APNG still exists: %s", pngFull)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !col.PosterLocked {
				t.Fatal("poster lock lost after APNG conversion")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("poster path not updated to gif: %q", col.PosterPath)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
