package probe

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"lime/internal/store"
)

// 入队后被实时删除的片源加载不到是正常竞态，只记 DEBUG，不刷 WARN。
func TestProbeMissingSourceDoesNotWarn(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	p := &Prober{db: db, log: log}

	p.probeOne("missing-source", false, false)

	out := buf.String()
	if strings.Contains(out, "level=WARN") {
		t.Fatalf("missing source logged WARN: %s", out)
	}
	if !strings.Contains(out, "probe source missing") {
		t.Fatalf("missing source should log debug, got: %s", out)
	}
}
