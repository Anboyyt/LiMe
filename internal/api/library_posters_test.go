package api

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/dto"
	"lime/internal/store"
)

func TestLibraryDefaultPoster(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "空库", "/strm/空库", "movies")
	if err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Users/"+f.admin.ID+"/Views", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("views = %d: %s", rr.Code, rr.Body.String())
	}
	var views dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views.Items) != 1 || views.Items[0].ImageTags["Primary"] == "" {
		t.Fatalf("default image tags = %+v", views.Items)
	}

	rr = f.do(http.MethodGet, "/Items/"+lib.ID+"/Images/Primary", nil, "")
	if rr.Code != http.StatusOK || rr.Body.Len() == 0 {
		t.Fatalf("default image = %d, %d bytes", rr.Code, rr.Body.Len())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/jpeg") {
		t.Fatalf("content type = %q", ct)
	}
}

func TestLibraryPosterGenerated(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm/电影", "movies")
	if err != nil {
		t.Fatal(err)
	}

	// 写一张假海报到 data/images
	imgRel := "images/poster.jpg"
	imgAbs := filepath.Join(f.env.cfg.DataDir, filepath.FromSlash(imgRel))
	if err := os.MkdirAll(filepath.Dir(imgAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgAbs, []byte("\xff\xd8\xff\xe0fakejpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	it := &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影", ImagePath: imgRel,
	}
	if err := f.env.db.UpsertItem(context.Background(), it); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/Users/"+f.admin.ID+"/Views", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("views = %d: %s", rr.Code, rr.Body.String())
	}
	var views dto.QueryResult
	if err := json.Unmarshal(rr.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views.Items) != 1 || len(views.Items[0].ImageTags) == 0 {
		t.Fatalf("library image tags = %+v", views.Items)
	}
	tag := views.Items[0].ImageTags["Primary"]
	if tag == "" {
		t.Fatalf("missing primary tag: %+v", views.Items[0])
	}

	rr = f.do(http.MethodGet, "/Items/"+lib.ID+"/Images/Primary?tag="+tag, nil, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("library image = %d: %s", rr.Code, rr.Body.String())
	}
	if rr.Body.Len() == 0 {
		t.Fatal("empty library image")
	}
}

// Infuse 的库封面只认静态图：GIF 要转首帧 JPEG；SenPlayer/VidHub 仍拿 GIF。
func TestLibraryGIFCoverInfuseStatic(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "动画", "/strm/动画", "movies")
	if err != nil {
		t.Fatal(err)
	}
	gifPath := filepath.Join(f.env.cfg.DataDir, "library-images", lib.ID+"-custom.gif")
	if err := os.MkdirAll(filepath.Dir(gifPath), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(gifPath)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewPaletted(image.Rect(0, 0, 32, 18), color.Palette{color.Black, color.White})
	if err := gif.Encode(out, img, nil); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	_ = out.Close()

	path := "/Items/" + lib.ID + "/Images/Primary?maxWidth=440"
	rr := f.doUA(http.MethodGet, path, nil, "Infuse-Direct/8.5.7", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("infuse image = %d: %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/jpeg") {
		t.Fatalf("infuse content type = %q, want jpeg", ct)
	}
	if !strings.Contains(rr.Header().Get("Vary"), "User-Agent") {
		t.Fatalf("vary = %q", rr.Header().Get("Vary"))
	}

	for _, ua := range []string{"SenPlayer/2.0", "VidHub/1.0"} {
		rr = f.doUA(http.MethodGet, path, nil, ua, "")
		if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/gif") {
			t.Fatalf("%s content type = %q, want gif", ua, ct)
		}
	}

	rr = f.doUA(http.MethodGet, path+"&animated=1", nil, "Infuse-Direct/8.5.7", "")
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/gif") {
		t.Fatalf("animated content type = %q, want gif", ct)
	}
}

// 大尺寸 GIF 库封面带 maxWidth 请求时也应原样返回 GIF，不能缩放转成 JPEG；
// still=1 仍返回首帧 JPEG 供面板预览。
func TestLibraryGIFCoverServedAnimated(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "动画2", "/strm/动画2", "movies")
	if err != nil {
		t.Fatal(err)
	}
	gifPath := filepath.Join(f.env.cfg.DataDir, "library-images", lib.ID+"-custom.gif")
	if err := os.MkdirAll(filepath.Dir(gifPath), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(gifPath)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewPaletted(image.Rect(0, 0, 800, 450), color.Palette{color.Black, color.White})
	if err := gif.Encode(out, img, nil); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(gifPath)
	if err != nil {
		t.Fatal(err)
	}

	rr := f.doUA(http.MethodGet, "/Items/"+lib.ID+"/Images/Primary?maxWidth=400", nil,
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("gif image = %d: %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/gif") {
		t.Fatalf("web content type = %q, want gif", ct)
	}
	if rr.Body.String() != string(want) {
		t.Fatalf("gif body changed: got %d bytes, want %d", rr.Body.Len(), len(want))
	}

	rr = f.doUA(http.MethodGet, "/Items/"+lib.ID+"/Images/Primary?maxWidth=400&still=1", nil,
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("still image = %d: %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/jpeg") {
		t.Fatalf("still content type = %q, want jpeg", ct)
	}
}
