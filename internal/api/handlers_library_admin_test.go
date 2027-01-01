package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/config"
)

func TestBrowseLibraryDirs(t *testing.T) {
	f := newUserFixture(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "电影"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "剧集"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "文件.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "影片.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodGet, "/web/api/browse?path="+root, nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("browse = %d: %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Dirs       []struct{ Name, Path string }
		MediaFiles int
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Dirs) != 2 || out.Dirs[0].Name != "剧集" || out.Dirs[1].Name != "电影" {
		t.Fatalf("dirs = %+v", out.Dirs)
	}
	if out.MediaFiles != 1 {
		t.Fatalf("MediaFiles = %d, want 1", out.MediaFiles)
	}
}

// 没配 LIME_LIBRARY_ROOTS 时，面板可以直接添加任意已挂载目录（Emby 式）。
func TestLibraryAdminAllowsAnyExistingDir(t *testing.T) {
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = nil
	})
	dir := t.TempDir()

	rr := f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "资料库", "Path": dir, "Kind": "mixed",
	}, f.adminTok)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create outside default roots = %d: %s", rr.Code, rr.Body.String())
	}
}

// 显式配了 LIME_LIBRARY_ROOTS 时仍然按白名单限制。
func TestLibraryAdminHonorsExplicitRoots(t *testing.T) {
	allowed := t.TempDir()
	other := t.TempDir()
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = []string{allowed}
	})

	rr := f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "越界", "Path": other, "Kind": "mixed",
	}, f.adminTok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create outside explicit roots = %d: %s", rr.Code, rr.Body.String())
	}
}

func TestParseMountInfoLine(t *testing.T) {
	cases := []struct {
		line   string
		mount  string
		fstype string
		ok     bool
	}{
		{`1030 1 8:1 /data/media /资料库 rw,relatime - ext4 /dev/sda1 rw`, "/资料库", "ext4", true},
		{`99 1 0:5 / /proc rw - proc proc rw`, "/proc", "proc", true},
		{`100 1 8:2 /a\040b /media/with\040space rw - xfs /dev/sdb1 rw`, "/media/with space", "xfs", true},
		{`bad line`, "", "", false},
	}
	for _, c := range cases {
		mp, fs, ok := parseMountInfoLine(c.line)
		if ok != c.ok || mp != c.mount || fs != c.fstype {
			t.Errorf("parseMountInfoLine(%q) = %q,%q,%v; want %q,%q,%v", c.line, mp, fs, ok, c.mount, c.fstype, c.ok)
		}
	}
}

func TestLibraryRootsEndpoint(t *testing.T) {
	root := t.TempDir()
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = []string{root}
	})

	rr := f.do(http.MethodGet, "/web/api/library-roots", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("roots = %d: %s", rr.Code, rr.Body.String())
	}
	var roots []struct{ Name, Path string }
	if err := json.Unmarshal(rr.Body.Bytes(), &roots); err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0].Path != filepath.ToSlash(filepath.Clean(root)) {
		t.Fatalf("roots = %+v", roots)
	}
}

func TestLibraryAdminAPI(t *testing.T) {
	f := newUserFixture(t)
	dir := t.TempDir()

	rr := f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "新库", "Path": dir, "Kind": "movies",
	}, f.adminTok)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rr.Code, rr.Body.String())
	}
	var lib struct{ ID, Name, Path, Kind string }
	if err := json.Unmarshal(rr.Body.Bytes(), &lib); err != nil {
		t.Fatal(err)
	}
	if lib.ID == "" || lib.Name != "新库" || lib.Kind != "movies" {
		t.Fatalf("created = %+v", lib)
	}

	rr = f.do(http.MethodGet, "/web/api/libraries", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rr.Code, rr.Body.String())
	}
	var libs []struct {
		ID   string
		Path string
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &libs); err != nil {
		t.Fatal(err)
	}
	if len(libs) != 1 || libs[0].ID != lib.ID {
		t.Fatalf("list = %+v", libs)
	}

	rr = f.do(http.MethodPut, "/web/api/libraries/"+lib.ID, map[string]string{
		"Name": "改名", "Path": dir, "Kind": "mixed",
	}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("update = %d: %s", rr.Code, rr.Body.String())
	}
	var updated struct{ Name, Kind string }
	_ = json.Unmarshal(rr.Body.Bytes(), &updated)
	if updated.Name != "改名" || updated.Kind != "mixed" {
		t.Fatalf("updated = %+v", updated)
	}

	// 普通用户不能改
	rr = f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "x", "Path": dir, "Kind": "movies",
	}, f.bobTok)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin create = %d", rr.Code)
	}

	// 不在允许根目录 / 不存在的路径
	rr = f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "x", "Path": "/no/such/path", "Kind": "movies",
	}, f.adminTok)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad path = %d: %s", rr.Code, rr.Body.String())
	}

	rr = f.do(http.MethodDelete, "/web/api/libraries/"+lib.ID, nil, f.adminTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rr.Code, rr.Body.String())
	}
}

func TestLibraryPathOverlapAPI(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "sub")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	f := newUserFixtureWithConfig(t, func(c *config.Config) {
		c.LibraryRoots = []string{parent}
	})
	if rr := f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "主库", "Path": parent, "Kind": "mixed",
	}, f.adminTok); rr.Code != http.StatusCreated {
		t.Fatalf("create parent = %d: %s", rr.Code, rr.Body.String())
	}
	rr := f.do(http.MethodPost, "/web/api/libraries", map[string]string{
		"Name": "子库", "Path": child, "Kind": "movies",
	}, f.adminTok)
	if rr.Code != http.StatusConflict {
		t.Fatalf("create child = %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "主库") {
		t.Fatalf("conflict body should mention library name: %s", rr.Body.String())
	}
}
