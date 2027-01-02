package parts

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/grove/pkg/grove"
)

// Use independent checkouts so that a write to the screened tree, even
// opening a SQLite store for convenience, is a visible regression.
func TestGroveBackendParity(t *testing.T) {
	ctx := t.Context()
	db, root := setup(t)
	laptop := t.TempDir()
	disabled := false
	sqlite, err := grove.Open(ctx, grove.Config{RepoRoot: laptop, NativeAnalyzers: &disabled, OneShot: true, Untrusted: true})
	must(t, err)
	t.Cleanup(func() { must(t, sqlite.Close()) })
	edit := func(path, body string) {
		for _, dir := range []string{root, laptop} {
			if body == "" {
				must(t, os.Remove(filepath.Join(dir, path)))
			} else {
				write(t, dir, path, body)
			}
		}
	}
	check := func() {
		t.Helper()
		res, err := sqlite.Index(ctx, laptop)
		must(t, err)
		if len(res.Errors) > 0 {
			t.Fatal(res.Errors)
		}
		wantS, wantE, err := sqlite.SnapshotGraph(ctx)
		must(t, err)
		r := update(t, db, root, Options{Resolver: true, Check: true, Jobs: 3})
		_, m, err := db.Snapshot(r.Snapshot)
		must(t, err)
		st, err := db.load(ctx, m, 2)
		must(t, err)
		gotS, dict, err := st.symbols()
		must(t, err)
		gotE, err := st.edges(dict)
		must(t, err)
		ids := func(syms []backend.Symbol) []string {
			out := make([]string, 0, len(syms))
			for _, sym := range syms {
				out = append(out, sym.ID)
			}
			slices.Sort(out)
			return out
		}
		if !slices.Equal(ids(gotS), ids(wantS)) {
			t.Fatalf("%s symbols %v, SQLite %v", r.Mode, ids(gotS), ids(wantS))
		}
		slices.SortFunc(wantE, edgeOrder)
		if !slices.Equal(gotE, wantE) {
			t.Fatalf("%s edges %+v, SQLite %+v", r.Mode, gotE, wantE)
		}
		if _, err := os.Stat(filepath.Join(root, ".grove")); !os.IsNotExist(err) {
			t.Fatal("partitioned writer touched checkout", err)
		}
	}
	edit("a.go", "package p\nfunc A() int {return 1}\nfunc B() int {return 2}\n")
	edit("b.go", "package p\nfunc Use() int {return A()}\n")
	check()
	check()
	edit("b.go", "package p\nfunc Use() int {return B()+1}\n")
	check()
	edit("a.go", "")
	check()
	edit("pkg/src/main/java/com/x/Base.java", "package com.x;\nclass Base {}\n")
	edit("generated/Child.java", "package com.x;\nclass Child extends Base {}\n")
	check()
}

func TestGrove753Upgrade(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "a.go", "package a\nfunc A() {}")
	a := update(t, s, dir, Options{})
	_, m, err := s.Snapshot(a.Snapshot)
	must(t, err)
	m.Engine, m.Parent = previousEngine753, a.Snapshot
	before, err := s.publish(m, nil)
	must(t, err)
	b := update(t, s, dir, Options{Check: true, Resolver: true})
	_, up, err := s.Snapshot(b.Snapshot)
	must(t, err)
	if up.Engine != backend.Version || up.Parent != before || b.Parsed != 1 || b.Mode != "full" {
		t.Fatal(b)
	}
	must(t, s.Verify(t.Context(), before, "", Options{}))
	if next := update(t, s, dir, Options{}); next.Mode != "reuse" || next.Snapshot != b.Snapshot {
		t.Fatal(next)
	}
	for _, suffix := range []string{typedEngine, ";javac-calls/v2", ";javac-calls/v2" + typedEngine} {
		m.Engine = previousEngine753 + suffix
		if !m.needsEngineUpgrade() {
			t.Fatal(m.Engine)
		}
	}
}
