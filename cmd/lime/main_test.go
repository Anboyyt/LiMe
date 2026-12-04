package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"lime/internal/config"
)

func TestAutoDetectLibraries(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"电影", "剧集", "动漫", "纪录片", "演唱会", "随便什么"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	specs := autoDetectLibraries([]string{root})
	if len(specs) != 6 {
		t.Fatalf("got %d libraries, want 6: %+v", len(specs), specs)
	}

	want := map[string]string{
		"电影":   "movies",
		"剧集":   "tvshows",
		"动漫":   "tvshows",
		"纪录片":  "tvshows",
		"演唱会":  "movies",
		"随便什么": "mixed",
	}
	for _, s := range specs {
		if want[s.Name] != s.Kind {
			t.Errorf("%s kind = %q, want %q", s.Name, s.Kind, want[s.Name])
		}
		if s.Path != filepath.Join(root, s.Name) {
			t.Errorf("%s path = %q", s.Name, s.Path)
		}
	}
}

func TestAutoDetectLibrariesSingleFlatRoot(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Example 2024", "Another 2023"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	specs := autoDetectLibraries([]string{root})
	if len(specs) != 1 {
		t.Fatalf("got %d libraries, want 1: %+v", len(specs), specs)
	}
	if specs[0].Kind != "mixed" || specs[0].Path != root {
		t.Errorf("unexpected spec: %+v", specs[0])
	}
}

func TestAutoDetectLibrariesMissingRoot(t *testing.T) {
	if specs := autoDetectLibraries([]string{filepath.Join(t.TempDir(), "nope")}); len(specs) != 0 {
		t.Fatalf("want no libraries, got %+v", specs)
	}
}

// 标题级目录里偶尔有一个名字带「电影」，不应把每个标题都建成库。
func TestAutoDetectLibrariesTitleDirsNotCategories(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 29; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("Title %02d (2024)", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "电影收藏"), 0o755); err != nil {
		t.Fatal(err)
	}

	specs := autoDetectLibraries([]string{root})
	if len(specs) != 1 {
		t.Fatalf("got %d libraries, want 1: %+v", len(specs), specs)
	}
	if specs[0].Path != root || specs[0].Kind != "mixed" {
		t.Errorf("unexpected spec: %+v", specs[0])
	}
}

func TestAddLibrarySpecMergesSameNameAndKind(t *testing.T) {
	out := addLibrarySpec(nil, config.LibrarySpec{Name: "媒体库", Path: "/strm", Paths: []string{"/strm"}, Kind: "mixed"})
	out = addLibrarySpec(out, config.LibrarySpec{Name: "媒体库", Path: "/media", Paths: []string{"/media"}, Kind: "mixed"})
	if len(out) != 1 || len(out[0].Paths) != 2 {
		t.Fatalf("mixed roots not merged: %+v", out)
	}

	// 分类库同样按同名同类型合并。
	out = addLibrarySpec(out, config.LibrarySpec{Name: "电影", Path: "/strm/电影", Paths: []string{"/strm/电影"}, Kind: "movies"})
	out = addLibrarySpec(out, config.LibrarySpec{Name: "电影", Path: "/media/电影", Paths: []string{"/media/电影"}, Kind: "movies"})
	if len(out) != 2 || len(out[1].Paths) != 2 {
		t.Fatalf("movies roots not merged: %+v", out)
	}

	// 同名但类型不同，保持为两个库。
	out = addLibrarySpec(out, config.LibrarySpec{Name: "电影", Path: "/media/电影2", Paths: []string{"/media/电影2"}, Kind: "mixed"})
	if len(out) != 3 {
		t.Fatalf("different kind should not merge: %+v", out)
	}
}

func TestAutoDetectMergesMultipleRoots(t *testing.T) {
	var roots []string
	for i := 0; i < 2; i++ {
		root := filepath.Join(t.TempDir(), "strm")
		if err := os.MkdirAll(filepath.Join(root, "Example 2024"), 0o755); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}

	specs := autoDetectLibraries(roots)
	if len(specs) != 1 {
		t.Fatalf("got %d specs, want merged 1: %+v", len(specs), specs)
	}
	if len(specs[0].Paths) != 2 {
		t.Fatalf("paths = %v, want 2", specs[0].Paths)
	}
}

func TestMediaLibraryName(t *testing.T) {
	for root, want := range map[string]string{
		"/strm":    "媒体库",
		"/media":   "媒体库",
		"./strm":   "媒体库",
		"/data/影视": "影视",
	} {
		if got := mediaLibraryName(root); got != want {
			t.Errorf("mediaLibraryName(%q) = %q, want %q", root, got, want)
		}
	}
}
