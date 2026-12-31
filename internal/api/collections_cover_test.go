package api

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lime/internal/store"
)

func writeTestJPEG(t *testing.T, dir, rel string, c color.RGBA) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 200, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 200; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 「合集」视图（CollectionFolder id=collections）要有和媒体库同款生成封面：
// /Views 带 PrimaryImageTag，/Items/collections/Images/Primary|Backdrop 返回封面图，
// 跟随 library_cover_style 切换样式，关闭合集总开关后图片 404。
func TestCollectionsViewCoverLikeLibraries(t *testing.T) {
	env, viewer, vtok := newAuthedEnv(t)
	hash, _ := store.HashPassword("pw")
	admin, err := env.db.CreateUser(context.Background(), "admin", hash, true)
	if err != nil {
		t.Fatal(err)
	}
	atok, err := env.db.CreateToken(context.Background(), admin.ID, "dev")
	if err != nil {
		t.Fatal(err)
	}
	libA, err := env.db.UpsertLibrary(context.Background(), "A", "/strm/a", "movies")
	if err != nil {
		t.Fatal(err)
	}
	libB, err := env.db.UpsertLibrary(context.Background(), "B", "/strm/b", "movies")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*store.Item{
		{ID: "m1", LibraryID: libA.ID, ParentID: libA.ID, Type: store.TypeMovie, Name: "第一部", SortName: "第一部"},
		{ID: "m2", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "第二部", SortName: "第二部"},
		{ID: "m3", LibraryID: libB.ID, ParentID: libB.ID, Type: store.TypeMovie, Name: "第三部", SortName: "第三部"},
	} {
		if err := env.db.UpsertItem(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	writeTestJPEG(t, env.cfg.DataDir, "images/p1.jpg", color.RGBA{R: 180, G: 40, B: 40, A: 255})
	writeTestJPEG(t, env.cfg.DataDir, "images/p2.jpg", color.RGBA{R: 40, G: 120, B: 180, A: 255})
	writeTestJPEG(t, env.cfg.DataDir, "images/b2.jpg", color.RGBA{R: 40, G: 180, B: 80, A: 255})

	// 两个跨库手动合集，各带自己的海报；第二个还有独立背景图。
	c1 := colDecode(t, colDo(t, env, http.MethodPost, "/web/api/collections", atok,
		`{"Name":"合集一","ItemIds":["m1","m2"]}`))["Item"].(map[string]any)["Id"].(string)
	c2 := colDecode(t, colDo(t, env, http.MethodPost, "/web/api/collections", atok,
		`{"Name":"合集二","ItemIds":["m2","m3"]}`))["Item"].(map[string]any)["Id"].(string)
	if err := env.db.UpdateCollectionDetails(context.Background(), c1, "合集一", "", "images/p1.jpg", ""); err != nil {
		t.Fatal(err)
	}
	if err := env.db.UpdateCollectionDetails(context.Background(), c2, "合集二", "", "images/p2.jpg", "images/b2.jpg"); err != nil {
		t.Fatal(err)
	}
	// 固定创建时间：合集二更新，latest 样式应选它的背景图。
	if _, err := env.db.Exec(`UPDATE collections SET created_at = ? WHERE id = ?`, 1000, c1); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec(`UPDATE collections SET created_at = ? WHERE id = ?`, 2000, c2); err != nil {
		t.Fatal(err)
	}

	viewDTO := func() map[string]any {
		t.Helper()
		views := colDecode(t, colDo(t, env, http.MethodGet, "/Users/"+viewer.ID+"/Views", vtok, ""))
		for _, v := range colItems(t, views) {
			if v["Id"] == "collections" {
				return v
			}
		}
		t.Fatalf("collections view missing: %v", views)
		return nil
	}
	getCover := func(kind, tag string) *httptest.ResponseRecorder {
		return colDo(t, env, http.MethodGet, "/Items/collections/Images/"+kind+"?tag="+tag, vtok, "")
	}
	decodeJPEG := func(rr *httptest.ResponseRecorder) image.Image {
		t.Helper()
		if rr.Code != http.StatusOK {
			t.Fatalf("cover status = %d body = %s", rr.Code, rr.Body.String())
		}
		img, err := jpeg.Decode(bytes.NewReader(rr.Body.Bytes()))
		if err != nil {
			t.Fatalf("cover is not JPEG: %v", err)
		}
		return img
	}

	// 1. 默认 collage：/Views 带封面 tag，Primary/Backdrop 返回 1920x1080 生成封面。
	v := viewDTO()
	tags, _ := v["ImageTags"].(map[string]any)
	primaryTag, _ := tags["Primary"].(string)
	if primaryTag == "" || v["PrimaryImageTag"] != primaryTag || v["PrimaryImageItemId"] != "collections" {
		t.Fatalf("view cover tags missing: %v", v)
	}
	if bd, _ := v["BackdropImageTags"].([]any); len(bd) != 1 || bd[0] != primaryTag {
		t.Fatalf("view backdrop tags = %v", v["BackdropImageTags"])
	}
	img := decodeJPEG(getCover("Primary", primaryTag))
	if b := img.Bounds(); b.Dx() != coverW || b.Dy() != coverH {
		t.Fatalf("collage cover size = %dx%d, want %dx%d", b.Dx(), b.Dy(), coverW, coverH)
	}
	if rr := getCover("Backdrop", primaryTag); rr.Code != http.StatusOK {
		t.Fatalf("backdrop status = %d", rr.Code)
	}
	// 第二次请求复用同一份缓存（tag 不变、内容一致）。
	if again := viewDTO(); again["PrimaryImageTag"] != primaryTag {
		t.Fatalf("cover tag should be stable: %v -> %v", primaryTag, again["PrimaryImageTag"])
	}

	// 2. 切到 minimal：tag 跟着变，仍返回 1920x1080 生成封面。
	if err := env.db.SetSetting(context.Background(), "library_cover_style", "minimal"); err != nil {
		t.Fatal(err)
	}
	v = viewDTO()
	minTag, _ := v["ImageTags"].(map[string]any)["Primary"].(string)
	if minTag == "" || minTag == primaryTag {
		t.Fatalf("minimal tag should differ from collage: %q vs %q", minTag, primaryTag)
	}
	img = decodeJPEG(getCover("Primary", minTag))
	if b := img.Bounds(); b.Dx() != coverW || b.Dy() != coverH {
		t.Fatalf("minimal cover size = %dx%d", b.Dx(), b.Dy())
	}

	// 3. 切到 latest：直接返回最新合集背景图（合集二有背景图）。
	if err := env.db.SetSetting(context.Background(), "library_cover_style", "latest"); err != nil {
		t.Fatal(err)
	}
	v = viewDTO()
	latestTag, _ := v["ImageTags"].(map[string]any)["Primary"].(string)
	if latestTag == "" || latestTag == minTag {
		t.Fatalf("latest tag = %q", latestTag)
	}
	wantBackdrop, err := os.ReadFile(filepath.Join(env.cfg.DataDir, "images", "b2.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	rrLatest := getCover("Primary", latestTag)
	if rrLatest.Code != http.StatusOK || !bytes.Equal(rrLatest.Body.Bytes(), wantBackdrop) {
		t.Fatalf("latest cover should be newest collection backdrop, status=%d len=%d", rrLatest.Code, rrLatest.Body.Len())
	}

	// 4. 受限账号只看得到合集二 → 使用独立范围的封面缓存，不返回全局封面。
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, []string{libB.ID}); err != nil {
		t.Fatal(err)
	}
	v = viewDTO()
	scopedTag, _ := v["ImageTags"].(map[string]any)["Primary"].(string)
	if scopedTag == "" {
		t.Fatalf("restricted view cover tag missing: %v", v)
	}
	if rr := getCover("Primary", scopedTag); rr.Code != http.StatusOK {
		t.Fatalf("restricted cover status = %d", rr.Code)
	}
	if err := env.db.SetLibraryAccess(context.Background(), viewer.ID, nil); err != nil {
		t.Fatal(err)
	}

	// 5. 关闭合集总开关：视图消失，封面接口 404。
	if rr := colDo(t, env, http.MethodPut, "/web/api/settings", atok, `{"CollectionsEnabled":false}`); rr.Code != http.StatusNoContent {
		t.Fatalf("disable collections status = %d body = %s", rr.Code, rr.Body.String())
	}
	if rr := getCover("Primary", latestTag); rr.Code != http.StatusNotFound {
		t.Fatalf("disabled cover status = %d, want 404", rr.Code)
	}
}
