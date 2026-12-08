package cli

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
)

// prism deps --symbol --server lists each uploaded repository's sites with
// the version it uses (format 2), or its declared pin (an older upload).
func TestDepsSymbolFromServer(t *testing.T) {
	store, err := linkserver.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(store.Handler("s3cret"))
	t.Cleanup(srv.Close)
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	for _, b := range []linkserver.Bundle{
		{Format: 2, Repo: "example.org/app", SHA: "abc123", Ref: "main", Created: "2026-12-07T00:00:00Z",
			Dependencies: []linkserver.Dependency{{Ecosystem: "go", Name: "example.com/lib", Version: "v1.4.2", Evidence: "locked"}},
			Refs:         []linkserver.Site{{Key: "go:example.com/lib#F", File: "main.go", From: "main", Line: 7, Dep: 1}}},
		{Format: 1, Repo: "example.org/old", SHA: "def456", Ref: "main", Created: "2026-12-07T00:00:00Z",
			Requires: []linkserver.Require{{Manifest: "go.mod", Ecosystem: "go", Name: "example.com/lib", Version: "v1.0.0"}},
			Refs:     []linkserver.Site{{Key: "go:example.com/lib#F", File: "a.go", Line: 3}}},
	} {
		if err := store.Put(b); err != nil {
			t.Fatal(err)
		}
	}
	var rc int
	out := captureStdout(func() {
		rc = cmdDeps([]string{"--symbol", "go:example.com/lib#F", "--server", srv.URL, "--dir", t.TempDir()})
	})
	if rc != 0 {
		t.Fatalf("rc = %d, output:\n%s", rc, out)
	}
	for _, want := range []string{"2 of 2 searched", "main.go:7  main  [example.com/lib v1.4.2, locked]", "requires example.com/lib v1.0.0 (declared", "a.go:3"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
