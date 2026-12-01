package api

import (
	"path/filepath"
	"testing"

	"lime/internal/store"
)

func TestLocalizeOneRejectsTraversal(t *testing.T) {
	root := filepath.Join(t.TempDir(), "电影")
	lib := &store.Library{Path: root, Paths: []string{root}}

	inside := filepath.Join(root, "子目录", "a.strm")
	if got := localizeOne([]*store.Library{lib}, inside); got != filepath.Clean(inside) {
		t.Fatalf("inside path = %q, want %q", got, filepath.Clean(inside))
	}

	mapped := "/pansave/电影/子目录/a.strm"
	if got := localizeOne([]*store.Library{lib}, mapped); got != filepath.Clean(inside) {
		t.Fatalf("mapped path = %q, want %q", got, filepath.Clean(inside))
	}

	traversal := "/pansave/电影/../../etc/passwd"
	if got := localizeOne([]*store.Library{lib}, traversal); got != "" {
		t.Fatalf("traversal path accepted: %q", got)
	}
}
