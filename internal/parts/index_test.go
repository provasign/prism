package parts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func write(t *testing.T, dir, file, body string) {
	t.Helper()
	dest := filepath.Join(dir, file)
	must(t, os.MkdirAll(filepath.Dir(dest), 0700))
	must(t, os.WriteFile(dest, []byte(body), 0600))
}
func setup(t *testing.T) (*Store, string) {
	s, err := Open(filepath.Join(t.TempDir(), "db"))
	must(t, err)
	return s, t.TempDir()
}
func update(t *testing.T, s *Store, dir string, opt Options) Result {
	t.Helper()
	r, err := s.Index(t.Context(), dir, opt)
	must(t, err)
	return r
}
func callers(t *testing.T, s *Store, id, name string) []Reference {
	t.Helper()
	resp, err := s.Query(t.Context(), id, name, "calls")
	must(t, err)
	return resp.References
}

func TestProviderLifecycle(t *testing.T) {
	s, dir := setup(t)
	opt := Options{Check: true}
	const lib = "library/src/main/java/javatest/JavaSupport.java"
	const app = "consumer/src/main/java/javatest/JavaRoute.java"
	write(t, dir, "library/pom.xml", "<project/>")
	write(t, dir, "consumer/pom.xml", "<project/>")
	write(t, dir, app, "package javatest; class JavaRoute { int run(int n) { return JavaSupport.javaLeft(n); } }")
	before := update(t, s, dir, opt)
	if len(callers(t, s, before.Snapshot, "javaLeft")) != 0 {
		t.Fatal("unexpected link")
	}
	write(t, dir, lib, "package javatest; class JavaSupport { static int javaLeft(int n) { return n+1; } }")
	added := update(t, s, dir, opt)
	if added.Parsed != 1 || !slices.Equal(added.FactsChanged, []string{"library"}) || !slices.Contains(added.LinksChanged, "consumer") {
		t.Fatalf("provider addition: %+v", added)
	}
	if len(callers(t, s, "", "javaLeft")) != 1 {
		t.Fatal("caller was not linked")
	}
	write(t, dir, lib, "package javatest; class JavaSupport { static int javaLeft(int n) { return n+2; } }")
	edited := update(t, s, dir, opt)
	if edited.Parsed != 1 || slices.Contains(edited.LinksChanged, "consumer") {
		t.Fatalf("caller was rewritten: %+v", edited)
	}
	must(t, os.Remove(filepath.Join(dir, lib)))
	deleted := update(t, s, dir, opt)
	if deleted.Deleted != 1 || deleted.Parsed != 0 || len(callers(t, s, "", "javaLeft")) != 0 || !slices.Contains(deleted.LinksChanged, "consumer") {
		t.Fatalf("provider removal: %+v", deleted)
	}
	if len(callers(t, s, added.Snapshot, "javaLeft")) != 1 {
		t.Fatal("lost historical link")
	}
	must(t, s.Verify(t.Context(), added.Snapshot, "", opt))
	if update(t, s, dir, opt).Snapshot != deleted.Snapshot {
		t.Fatal("no-op advanced HEAD")
	}
}

func TestDiscovery(t *testing.T) {
	s, dir := setup(t)
	opt := Options{Check: true}
	write(t, dir, ".gitignore", "hidden/\n")
	write(t, dir, "hidden/skip.go", "package hidden")
	write(t, dir, "a/.gitignore", "ignored.go\n")
	write(t, dir, "a/ignored.go", "package ignored")
	write(t, dir, "a/nested/go.mod", "module example.com/demo\n")
	write(t, dir, "a/nested/lib.go", "package lib\nfunc F() int {return 1}\n")
	write(t, dir, "a/credentials.json", "{}")
	external := t.TempDir()
	write(t, external, "extra.go", "package extra")
	must(t, os.Symlink(filepath.Join(external, "extra.go"), filepath.Join(dir, "leak.go")))
	a := update(t, s, dir, opt)
	if a.Files != 2 || !slices.Equal(a.FactsChanged, []string{"a/nested"}) {
		t.Fatalf("inventory: %+v", a)
	}
	path := filepath.Join(dir, "a/nested/lib.go")
	st, err := os.Stat(path)
	must(t, err)
	write(t, dir, "a/nested/lib.go", "package lib\nfunc F() int {return 2}\n")
	must(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
	if b := update(t, s, dir, opt); b.Parsed != 1 || b.Snapshot == a.Snapshot {
		t.Fatal("mtime alias")
	}
	write(t, dir, ".gitignore", "")
	if b := update(t, s, dir, opt); b.Parsed != 1 || b.Files != 3 {
		t.Fatalf("ignore change: %+v", b)
	}
	must(t, os.Remove(filepath.Join(dir, "a/nested/go.mod")))
	if b := update(t, s, dir, opt); b.Parsed != 0 || !slices.Contains(b.Removed, "a/nested") {
		t.Fatalf("ownership change: %+v", b)
	}
}
func TestAtomicAndIntegrity(t *testing.T) {
	s, dir := setup(t)
	opt := Options{}
	write(t, dir, "lib/a.py", "def run():\n    return 1\n")
	a := update(t, s, dir, opt)
	unlock, err := s.lock()
	must(t, err)
	_, err = s.Index(t.Context(), dir, opt)
	unlock()
	if err == nil {
		t.Fatal("accepted concurrent writer")
	}
	_, m, err := s.Snapshot(a.Snapshot)
	must(t, err)
	if _, err = s.publish(m, nil); err == nil {
		t.Fatal("accepted stale parent")
	}
	if _, _, err = s.Snapshot("../CURRENT"); err == nil {
		t.Fatal("unsafe id")
	}
	bad, err := Open(filepath.Join(dir, "private", "db"))
	must(t, err)
	if _, err = bad.Index(t.Context(), dir, opt); err == nil {
		t.Fatal("nested store")
	}
	if _, err = os.Stat(filepath.Join(dir, "private")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote into source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.Index(ctx, dir, opt); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = s.Index(t.Context(), t.TempDir(), opt); err == nil {
		t.Fatal("store reused with wrong tree")
	}
	write(t, dir, "lib/a.py", "def run():\n    return 2\n")
	if err = s.Verify(t.Context(), "", dir, opt); err == nil {
		t.Fatal("did not detect drift")
	}
	write(t, s.dir, m.Parts[0].Facts, "corrupted")
	if err = s.Verify(t.Context(), "", "", opt); err == nil {
		t.Fatal("corrupt pack accepted")
	}
	if _, err = s.Index(t.Context(), dir, opt); err == nil {
		t.Fatal("built from corrupt pack")
	}
	if k, _ := s.head(); k != a.Snapshot {
		t.Fatal("failed operation moved CURRENT")
	}
}

func TestBinaryTextExcludedOnReopen(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "docs/mail.txt", "\x89PNG\r\n\x1a\n\x00\x00\xff\xfe\x80")
	a := update(t, s, dir, Options{})
	if a.Files != 0 || a.Symbols != 0 || a.Excluded == 0 {
		t.Fatal("indexed binary content as text")
	}
	again, err := Open(s.dir)
	must(t, err)
	must(t, again.Verify(t.Context(), a.Snapshot, dir, Options{}))
}

func TestSyncAndPinnedReader(t *testing.T) {
	s, dir := setup(t)
	opt := Options{}
	copyStore, _ := setup(t)
	write(t, dir, "lib/a.go", "package lib\nfunc Left() int {return 1}\nfunc Right() int {return 2}\nfunc Use() int {return Left()}\n")
	a := update(t, s, dir, opt)
	first, err := s.Sync(t.Context(), copyStore, "")
	must(t, err)
	if first.Objects != 5 || len(callers(t, copyStore, "", "Left")) != 1 {
		t.Fatal(first)
	}
	write(t, dir, "lib/a.go", "package lib\nfunc Left() int {return 3}\nfunc Right() int {return 2}\nfunc Use() int {return Left()}\n")
	b := update(t, s, dir, opt)
	second, err := s.Sync(t.Context(), copyStore, "")
	must(t, err)
	if len(b.LinksChanged) != 0 || second.Objects != 4 {
		t.Fatalf("unchanged links retransmitted: %+v %+v", b, second)
	}
	same, err := s.Sync(t.Context(), copyStore, "")
	must(t, err)
	if same.Bytes != 0 || same.Objects != 0 {
		t.Fatal(same)
	}
	if _, err = s.Sync(t.Context(), copyStore, a.Snapshot); err == nil {
		t.Fatal("allowed rollback")
	}
	write(t, dir, "lib/a.go", "package lib\nfunc Left() int {return 3}\nfunc Right() int {return 2}\nfunc Use() int {return Right()}\n")
	update(t, s, dir, opt)
	_, err = s.Sync(t.Context(), copyStore, "")
	must(t, err)
	if len(callers(t, copyStore, a.Snapshot, "Left")) != 1 || len(callers(t, copyStore, "", "Left")) != 0 || len(callers(t, copyStore, "", "Right")) != 1 {
		t.Fatal("pinned revision lost")
	}
	must(t, copyStore.Verify(t.Context(), "", dir, opt))
}

func TestRoutingObjectsAndDamagedScanCache(t *testing.T) {
	s, dir := setup(t)
	var code strings.Builder
	code.WriteString("package lib\n")
	for i := 0; i < 350; i++ {
		fmt.Fprintf(&code, "func Example%d() int {return %d}\n", i, i)
	}
	write(t, dir, "lib.go", code.String())
	opt := Options{}
	r := update(t, s, dir, opt)
	_, m, err := s.Snapshot(r.Snapshot)
	must(t, err)
	if len(m.Parts) != 1 || m.Parts[0].Routing == "" {
		t.Fatal("no routing object")
	}
	id := m.Parts[0].Routing
	replica, _ := setup(t)
	_, err = s.Sync(t.Context(), replica, "")
	must(t, err)
	must(t, replica.Verify(t.Context(), "", dir, opt))
	match, err := replica.Query(t.Context(), "", "Example250", "")
	must(t, err)
	if len(match.Declarations) != 1 {
		t.Fatal("missing declaration")
	}
	write(t, s.dir, "scan-cache", "broken metadata")
	if update(t, s, dir, opt).Snapshot != r.Snapshot {
		t.Fatal("hint changed identity")
	}
	write(t, replica.dir, id, "bad route")
	if _, err = replica.Query(t.Context(), "", "Example250", ""); err == nil {
		t.Fatal("accepted corrupt routing object")
	}
}

func TestAllLanguages(t *testing.T) {
	s, dir := setup(t)
	must(t, os.CopyFS(dir, os.DirFS("testdata/mixed")))
	opt := Options{Check: true, Buckets: 12}
	parent := update(t, s, dir, opt)
	if parent.Files != 38 || parent.Symbols != 70 || parent.Edges != 118 {
		t.Fatalf("cold graph: %+v", parent)
	}
	for _, test := range [][3]string{
		{"ts/route.ts", "tsLeft", "tsRight"}, {"tsx/route.tsx", "tsxLeft", "tsxRight"},
		{"js/route.js", "jsLeft", "jsRight"}, {"jsx/route.jsx", "jsxLeft", "jsxRight"},
		{"go/route.go", "GoLeft", "GoRight"}, {"python/route.py", "pyLeft", "pyRight"},
		{"java/JavaRoute.java", "javaLeft", "javaRight"}, {"kotlin/Route.kt", "ktLeft", "ktRight"},
		{"rust/lib.rs", "rs_left", "rs_right"}, {"c/route.c", "cLeft", "cRight"},
		{"cpp/route.cpp", "cppLeft", "cppRight"}, {"csharp/Route.cs", "CsLeft", "CsRight"},
		{"php/route.php", "phpLeft", "phpRight"}, {"swift/Route.swift", "swiftLeft", "swiftRight"},
		{"objc/route.m", "objcLeft:", "objcRight:"}, {"cobol/CRUN.cbl", "LPROG", "RPROG"}, {"jcl/work.jcl", "LPROG", "RPROG"},
	} {
		t.Run(test[0], func(t *testing.T) {
			file, left, right := "probes/"+test[0], test[1], test[2]
			has := func(k, name string) bool {
				return slices.ContainsFunc(callers(t, s, k, name), func(r Reference) bool { return strings.HasPrefix(r.From, "sym:"+file+"::") })
			}
			if !has(parent.Snapshot, left) || has(parent.Snapshot, right) {
				t.Fatal("wrong initial call")
			}
			data, err := os.ReadFile(filepath.Join(dir, file))
			must(t, err)
			code := string(data)
			idx := strings.LastIndex(code, left)
			if idx < 0 {
				t.Fatal("fixture missing target")
			}
			write(t, dir, file, code[:idx]+right+code[idx+len(left):])
			a := update(t, s, dir, opt)
			if a.Parsed != 1 || len(a.FactsChanged) != 1 || len(a.LinksChanged) != 1 || has(a.Snapshot, left) || !has(a.Snapshot, right) || !has(parent.Snapshot, left) {
				t.Fatalf("bad update: %+v", a)
			}
			must(t, s.Verify(t.Context(), a.Snapshot, "", opt))
			parent = a
		})
	}
}
