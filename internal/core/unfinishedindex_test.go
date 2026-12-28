package core

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/workspace"
)

// An index run that was cut short (Ctrl-C, a caller's timeout) leaves files
// without their callers. Whoever reads that index without indexing first
// has to know: a CBOM, a saved copy, an upload, another repository.
func TestUnfinishedIndexIsNotTrusted(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod":  "module example.com/cut\n\ngo 1.22\n",
		"main.go": "package main\n\nimport \"crypto/sha256\"\n\nfunc main() { _ = sha256.Sum256(nil) }\n",
	}, nil)
	ctx := context.Background()
	root := workspace.Root{Path: dir}
	state := func() grove.IndexState {
		t.Helper()
		s, err := grove.ReadIndexState(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if why := linkedStaleReason(root, state()); why != "" {
		t.Fatalf("a finished index: %q", why)
	}
	if _, err := SaveIndex(ctx, dir, filepath.Join(t.TempDir(), "ok.idx")); err != nil {
		t.Fatalf("saving a finished index: %v", err)
	}

	db, err := sql.Open("sqlite", filepath.Join(dir, ".grove", "grove.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO meta (key, value) VALUES ('index-unfinished', '{"files":["main.go"]}') ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	if why := linkedStaleReason(root, state()); !strings.Contains(why, "not finished") {
		t.Errorf("read for another repository: %q", why)
	}
	_, err = CBOM(ctx, dir, CBOMOptions{})
	var stale *StaleIndexError
	if !errors.As(err, &stale) || !stale.Unfinished || !strings.Contains(err.Error(), "prism index") {
		t.Errorf("CBOM: %v", err)
	}
	if BOMStamp(dir) != "" {
		t.Error("reports made from it are cached")
	}
	if _, err := SaveIndex(ctx, dir, filepath.Join(t.TempDir(), "cut.idx")); err == nil {
		t.Error("it was saved for other machines")
	}
	b, err := linkbundle.Build(ctx, dir, "cut", "main")
	if err != nil {
		t.Fatal(err)
	}
	if b.Index == nil || !b.Index.Stale {
		t.Errorf("uploaded as current: %+v", b.Index)
	}

	// The next index finishes it.
	if err := grove.RefreshIndex(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if why := linkedStaleReason(root, state()); why != "" {
		t.Errorf("after the next index: %q", why)
	}
	if _, err := CBOM(ctx, dir, CBOMOptions{}); err != nil {
		t.Errorf("CBOM after the next index: %v", err)
	}
}
