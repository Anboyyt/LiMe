package logbuf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingWriterAndTail(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(dir, 64, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if _, err := w.Write([]byte("line-" + string(rune('a'+i)) + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) > 3 { // lime.log + .1 + .2
		t.Fatalf("too many rotated files: %v", names)
	}
	tail := Tail(dir, 1<<10)
	if !strings.Contains(tail, "line-") {
		t.Fatalf("tail missing content: %q", tail)
	}
}

func TestParseLevel(t *testing.T) {
	if ParseLevel("debug").String() != "DEBUG" || ParseLevel("WARN").String() != "WARN" ||
		ParseLevel("bogus").String() != "INFO" {
		t.Fatalf("level parsing wrong")
	}
}

func TestTailSkipsMissingDir(t *testing.T) {
	if got := Tail(filepath.Join(t.TempDir(), "missing"), 1024); got != "" {
		t.Fatalf("tail = %q, want empty", got)
	}
}
