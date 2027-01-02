package parts

import (
	"maps"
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

// Exercise actual compiler-backed calls on both paths. The structural test
// above deliberately disables native analysis. A same-named decoy makes a
// spurious target visible even if the expected call is also present.
func TestGroveNativeParity(t *testing.T) {
	t.Setenv("GOWORK", "off")
	ctx := t.Context()
	db, root := setup(t)
	laptop := t.TempDir()
	lib := nativeTask{Name: "lib", Language: "go", Package: "example.test/parity/lib", Files: []string{"lib/lib.go"}}
	app := nativeTask{Name: "app", Language: "go", Package: "example.test/parity/app", Files: []string{"app/app.go"}, Depends: []string{"lib"}}
	opt := compilerOptions(t, lib, app)
	for _, dir := range []string{root, laptop} {
		write(t, dir, "go.mod", "module example.test/parity\n\ngo 1.23\n")
		write(t, dir, "lib/lib.go", `package lib
type Number int
func (n Number) Value() int { return int(n) }
type Decoy int
func (n Decoy) Value() int { return -1 }
func First() Number { return 1 }
func Second() Number { return 2 }
`)
	}
	enabled := true
	sqlite, err := grove.Open(ctx, grove.Config{RepoRoot: laptop, NativeAnalyzers: &enabled, OneShot: true})
	must(t, err)
	defer func() { must(t, sqlite.Close()) }()
	type pair struct{ from, to string }
	calls := func(edges []backend.Edge) map[pair]string {
		out := map[pair]string{}
		for _, e := range edges {
			if e.Type == "calls" {
				out[pair{e.From, e.To}] = string(e.Source)
			}
		}
		return out
	}
	for _, fn := range []string{"First", "Second"} {
		for _, dir := range []string{root, laptop} {
			write(t, dir, "app/app.go", `package app
import alias "example.test/parity/lib"
func Run() int { return alias.`+fn+`().Value() }
`)
		}
		result, err := sqlite.Index(ctx, laptop)
		must(t, err)
		if len(result.Errors) > 0 {
			t.Fatal(result.Errors)
		}
		_, edges, err := sqlite.SnapshotGraph(ctx)
		must(t, err)
		want := calls(edges)
		if len(want) != 2 {
			t.Fatalf("%s laptop calls: %v", fn, want)
		}
		for key, src := range want {
			if src != "native" {
				t.Fatalf("laptop analyzer did not resolve %v: %s", key, src)
			}
		}
		r := update(t, db, root, opt)
		_, m, err := db.Snapshot(r.Snapshot)
		must(t, err)
		st, err := db.load(ctx, m, 2)
		must(t, err)
		_, dict, err := st.symbols()
		must(t, err)
		links, err := st.edges(dict)
		must(t, err)
		if got := calls(links); !maps.Equal(got, want) {
			t.Fatalf("%s CI calls %v, laptop calls %v", fn, got, want)
		}
	}
}
