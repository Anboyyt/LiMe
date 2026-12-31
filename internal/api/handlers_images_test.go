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
	"testing"
	"time"

	"lime/internal/config"
	"lime/internal/store"
)

// logo 必须原样返回：带 maxWidth 也不能走 JPEG 缩放，否则透明通道会丢。
func TestItemLogoImage(t *testing.T) {
	env := newTestEnv(t)

	lib, err := env.db.UpsertLibrary(context.Background(), "测试", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	logoRel := "images/logo.png"
	logoFull := filepath.Join(env.cfg.DataDir, filepath.FromSlash(logoRel))
	if err := os.MkdirAll(filepath.Dir(logoFull), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logoFull, []byte("PNGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, Type: store.TypeMovie, Name: "电影",
		LogoPath: logoRel,
	}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet,
		"/Items/m1/Images/Logo?maxWidth=100", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "PNGDATA" {
		t.Fatalf("logo image: status=%d body=%q", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("logo content-type = %q, want image/png", ct)
	}
}

// 本地海报（local: 前缀）应直接从媒体目录读取，不需要复制到 data/images。
func TestItemLocalImage(t *testing.T) {
	root := t.TempDir()
	env := newTestEnvWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = []string{root}
	})

	lib, err := env.db.UpsertLibrary(context.Background(), "本地", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	poster := filepath.Join(root, "作品", "poster.jpg")
	if err := os.MkdirAll(filepath.Dir(poster), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poster, []byte("LOCALPOSTER"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m-local", LibraryID: lib.ID, Type: store.TypeMovie, Name: "本地电影",
		ImagePath: "local:" + filepath.ToSlash(poster),
	}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/Items/m-local/Images/Primary", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "LOCALPOSTER" {
		t.Fatalf("local image: status=%d body=%q", rr.Code, rr.Body.String())
	}
}

// local: 路径必须限制在媒体库根目录内，越界一律 404。
func TestItemLocalImageTraversal(t *testing.T) {
	root := t.TempDir()
	env := newTestEnvWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = []string{root}
	})
	lib, err := env.db.UpsertLibrary(context.Background(), "本地", root, "movies")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(root), "secret.jpg")
	_ = os.WriteFile(outside, []byte("SECRET"), 0o644)

	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m-evil", LibraryID: lib.ID, Type: store.TypeMovie, Name: "越界",
		ImagePath: "local:" + filepath.ToSlash(outside),
	}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/Items/m-evil/Images/Primary", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
}

func TestItemImage(t *testing.T) {
	env := newTestEnv(t)

	lib, err := env.db.UpsertLibrary(context.Background(), "测试", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	// 准备一张本地海报
	imgRel := "images/poster.jpg"
	imgFull := filepath.Join(env.cfg.DataDir, filepath.FromSlash(imgRel))
	if err := os.MkdirAll(filepath.Dir(imgFull), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgFull, []byte("POSTER"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, Type: store.TypeMovie, Name: "电影",
		ImagePath: imgRel,
	}); err != nil {
		t.Fatal(err)
	}

	get := func(path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		return rr
	}

	if rr := get("/Items/m1/Images/Primary"); rr.Code != http.StatusOK || rr.Body.String() != "POSTER" {
		t.Fatalf("primary image: status=%d body=%q", rr.Code, rr.Body.String())
	}
	if rr := get("/Items/m1/Images/Primary/0"); rr.Code != http.StatusOK {
		t.Fatalf("primary image with index: status=%d", rr.Code)
	}
	if rr := get("/Items/m1/Images/Backdrop"); rr.Code != http.StatusNotFound {
		t.Fatalf("missing backdrop: status=%d", rr.Code)
	}
	if rr := get("/Items/nope/Images/Primary"); rr.Code != http.StatusNotFound {
		t.Fatalf("missing item: status=%d", rr.Code)
	}

	// 目录穿越必须被挡住
	if _, err := env.db.Exec(`UPDATE items SET image_path = '../secret.jpg' WHERE id = 'm1'`); err != nil {
		t.Fatal(err)
	}
	if rr := get("/Items/m1/Images/Primary"); rr.Code != http.StatusNotFound {
		t.Fatalf("traversal should 404, got %d", rr.Code)
	}
}

// 原图不超过请求尺寸时直接发原文件，不重新编码成 JPEG。
func TestItemImageNoUpscaleServesOriginal(t *testing.T) {
	env := newTestEnv(t)

	lib, err := env.db.UpsertLibrary(context.Background(), "测试", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	src := image.NewRGBA(image.Rect(0, 0, 100, 80))
	src.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	imgRel := "images/small.png"
	imgFull := filepath.Join(env.cfg.DataDir, filepath.FromSlash(imgRel))
	if err := os.MkdirAll(filepath.Dir(imgFull), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgFull, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m-small", LibraryID: lib.ID, Type: store.TypeMovie, Name: "小图",
		ImagePath: imgRel,
	}); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	env.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet,
		"/Items/m-small/Images/Primary?maxWidth=400", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if rr.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("content-type = %q, want image/png", rr.Header().Get("Content-Type"))
	}
	if !bytes.Equal(rr.Body.Bytes(), raw) {
		t.Fatalf("body changed: got %d bytes, want %d", rr.Body.Len(), len(raw))
	}
}

// 替换同路径的本地海报后，ImageTag 必须变化，否则客户端和缩放缓存都用旧图。
// local: 标签有 10 秒短缓存，这里用可控时钟验证 TTL 过后会重新 stat。
func TestImageTagTracksLocalFileChange(t *testing.T) {
	now := time.Now()
	oldNow := imageTagNow
	imageTagNow = func() time.Time { return now }
	defer func() {
		imageTagNow = oldNow
		invalidateImageTagCache()
	}()
	invalidateImageTagCache()

	p := filepath.Join(t.TempDir(), "poster.jpg")
	if err := os.WriteFile(p, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := "local:" + filepath.ToSlash(p)
	tag1 := imageTag(rel)

	if err := os.WriteFile(p, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 显式改 mtime，避免文件系统时间精度导致两次写入看起来一样。
	mtime := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	now = now.Add(imageTagCacheTTL + time.Second)
	tag2 := imageTag(rel)
	if tag1 == tag2 {
		t.Fatalf("tag did not change after replacing local image: %s", tag1)
	}
}
