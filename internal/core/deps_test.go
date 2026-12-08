package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkserver"
)

func depsWrite(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An application calling a library module it requires through a directory
// replace: the inventory attributes the sites to the library, marked local,
// and the package and symbol views list them.
func TestDepsGoInventoryAndViews(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	parent, _ := filepath.EvalSymlinks(t.TempDir())
	depsWrite(t, parent, "lib/go.mod", "module example.com/lib\n\ngo 1.22\n")
	depsWrite(t, parent, "lib/lib.go", "package lib\n\ntype Client struct{}\n\nfunc New() *Client { return &Client{} }\n\nfunc (c *Client) Do() int { return 1 }\n")
	app := filepath.Join(parent, "app")
	depsWrite(t, app, "go.mod", "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.0.0\n\nreplace example.com/lib => ../lib\n")
	depsWrite(t, app, "main.go", "package main\n\nimport \"example.com/lib\"\n\nfunc main() {\n\tc := lib.New()\n\t_ = c.Do()\n}\n")
	depsWrite(t, app, "main_test.go", "package main\n\nimport (\n\t\"testing\"\n\n\t\"example.com/lib\"\n)\n\nfunc TestDo(t *testing.T) { _ = lib.New().Do() }\n")
	gc := grove.NewClient().WithTokenFromDir(app)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	ctx := context.Background()
	if _, err := gc.Index(ctx, app); err != nil {
		t.Fatalf("index: %v", err)
	}
	gc.Shutdown()

	rep, err := Deps(ctx, app, DepsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var lib *DepsDependency
	for i := range rep.Dependencies {
		if rep.Dependencies[i].Name == "example.com/lib" {
			lib = &rep.Dependencies[i]
		}
	}
	if lib == nil || !lib.Local || lib.Sites != 4 || lib.TestSites != 2 || lib.Symbols != 2 {
		t.Fatalf("example.com/lib = %+v (all %+v)", lib, rep.Dependencies)
	}
	goCov := false
	for _, c := range rep.Coverage {
		if c.Language == "go" && c.State == "complete" {
			goCov = true
		}
	}
	if !goCov {
		t.Errorf("go coverage not complete: %+v", rep.Coverage)
	}

	pkg, err := Deps(ctx, app, DepsOptions{Package: "example.com/lib", Sites: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.Symbols) != 2 || len(pkg.Sites) != 4 {
		t.Fatalf("package view: symbols %+v sites %+v", pkg.Symbols, pkg.Sites)
	}
	sym, err := Deps(ctx, app, DepsOptions{Symbol: "go:example.com/lib#Client.Do"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sym.Sites) != 2 || sym.Sites[0].File != "main.go" || sym.Sites[0].Line != 7 {
		t.Fatalf("symbol view: %+v", sym.Sites)
	}
	text := FormatDepsText(sym, DepsOptions{Symbol: "go:example.com/lib#Client.Do"}, "app")
	if !strings.Contains(text, "main.go:7  main") || !strings.Contains(text, "main_test.go:9") {
		t.Errorf("symbol text:\n%s", text)
	}
	if none, _ := Deps(ctx, app, DepsOptions{Package: "example.com/none"}); none.Missing == "" {
		t.Errorf("an unknown package was not reported as missing: %+v", none)
	}
}

func TestDepsUnusedCountsImports(t *testing.T) {
	listed := []DepsDependency{
		{Ecosystem: "go", Name: "modernc.org/sqlite", Direct: true},           // blank import
		{Ecosystem: "go", Name: "example.com/gone", Direct: true},             // nothing
		{Ecosystem: "go", Name: "example.com/called", Direct: true, Sites: 3}, // referenced
		{Ecosystem: "go", Name: "example.com/indirect"},                       // not direct
		{Scope: "web", Ecosystem: "npm", Name: "lodash", Direct: true, Path: "node_modules/lodash"},
		{Scope: "web", Ecosystem: "npm", Name: "@types/lodash", Direct: true, Dev: true, Path: "node_modules/@types/lodash"},
		{Scope: "web", Ecosystem: "npm", Name: "left-pad", Direct: true, Path: "node_modules/left-pad"},
		{Scope: "web", Ecosystem: "npm", Name: "@types/node", Direct: true, Dev: true, Path: "node_modules/@types/node"},
	}
	imports := map[string][]string{
		"db.go":           {"database/sql", "modernc.org/sqlite"},
		"web/src/a.ts":    {"lodash/fp", "node:fs"},
		"other/src/b.ts":  {"left-pad"}, // outside the web build unit
		"web/src/types.d": {},
	}
	unused, note := depsUnused(listed, imports)
	var names []string
	for _, d := range unused {
		names = append(names, d.Name)
	}
	if strings.Join(names, ",") != "example.com/gone,left-pad" {
		t.Errorf("unused = %v", names)
	}
	if !strings.Contains(note, "not seen") {
		t.Errorf("note does not state its limits: %q", note)
	}
}

func TestDepsPythonOwnModulesAndCoverage(t *testing.T) {
	files := map[string][]string{
		"scripts/run_all.py":     nil,
		"scripts/helpers.py":     nil,
		"pkg/core/__init__.py":   nil,
		"main.go":                nil,
		"native/thing.rs":        nil,
		"src/App.java":           nil,
		"web/index.ts":           nil,
		"pkg/core/stubs/foo.pyi": nil,
	}
	own := pythonOwnModules(files)
	for _, m := range []string{"run_all", "helpers", "pkg", "core", "scripts", "foo"} {
		if !own[m] {
			t.Errorf("%s is not counted as the repository's own module", m)
		}
	}
	if own["requests"] {
		t.Error("requests counted as own")
	}
	cov := depsCoverage(files, map[string]bool{"go": true, "java": true}, "Maven classpath not resolvable; external types unresolved", true)
	states := map[string]string{}
	for _, c := range cov {
		states[c.Language] = c.State
	}
	want := map[string]string{"go": "complete", "java": "partial", "python": "import-scoped", "rust": "import-scoped", "typescript": "absent"}
	for lang, st := range want {
		if states[lang] != st {
			t.Errorf("coverage %s = %q, want %q (all %v)", lang, states[lang], st, states)
		}
	}
}

func TestJavaOwnType(t *testing.T) {
	own := javaOwnTypeNames(map[string][]string{
		"guava/src/com/google/common/base/Preconditions.java":                   nil,
		"guava-tests/benchmark/com/google/common/math/MathBenchmarking.java":    nil,
		"guava-tests/benchmark/com/google/common/collect/BenchmarkHelpers.java": nil,
		"guava/src/com/google/common/base/package-info.java":                    nil,
	})
	for key, want := range map[string]bool{
		"jvm:com.google.common.base#Preconditions":             true,  // resolved from an installed jar
		"jvm:com.google.common.collect.BenchmarkHelpers#Sizes": true,  // unresolved, type in the package part
		"jvm:MathBenchmarking#randomBigInteger":                true,  // unresolved simple name
		"jvm:com.google.common.base#Strings":                   false, // no such own file
		"jvm:org.junit#Assert":                                 false,
		"jvm:com.google.common#base":                           false, // a package, not a type
		"jvm:common.base#Preconditions":                        true,  // suffix of the own name
	} {
		if got := javaOwnType(key, own); got != want {
			t.Errorf("javaOwnType(%s) = %v, want %v", key, got, want)
		}
	}
}

func TestOwnNamespaces(t *testing.T) {
	root := t.TempDir()
	depsWrite(t, root, "Cargo.toml", "[package]\nname = \"my-app\"\nversion = \"0.1.0\"\n")
	depsWrite(t, root, "src/A.cs", "namespace Acme.App\n{\n}\nnamespace Acme.App.Models;\n")
	depsWrite(t, root, "web/a.php", "<?php\nnamespace Acme\\Web;\n")
	depsWrite(t, root, "k/A.kt", "package com.acme.k\n\nclass A\n")
	files := map[string][]string{"src/A.cs": nil, "web/a.php": nil, "k/A.kt": nil}
	own := ownNamespaces(root, files)
	for _, k := range []string{"cs:Acme.App", "cs:Acme.App.Models", `php:Acme\Web`, "jvm:com.acme.k", "rs:my_app"} {
		if !own[k] {
			t.Errorf("%s not own (all %v)", k, own)
		}
	}
	if own["cs:Newtonsoft.Json"] || keyNamespace("cs:Acme.App#A.Run") != "cs:Acme.App" {
		t.Error("keyNamespace or ownNamespaces wrong")
	}
}

// Format 2 round trip: a bundle built from an indexed repository carries
// its dependency instances; the server, which has none of the repository's
// files, answers a symbol's consumers with the instance each site uses.
func TestBundleFormat2RoundTrip(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	parent, _ := filepath.EvalSymlinks(t.TempDir())
	depsWrite(t, parent, "lib/go.mod", "module example.com/lib\n\ngo 1.22\n")
	depsWrite(t, parent, "lib/lib.go", "package lib\n\nfunc F() int { return 1 }\n")
	app := filepath.Join(parent, "app")
	depsWrite(t, app, "go.mod", "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.0.0\n\nreplace example.com/lib => ../lib\n")
	depsWrite(t, app, "main.go", "package main\n\nimport \"example.com/lib\"\n\nfunc main() { _ = lib.F() }\n")
	gc := grove.NewClient().WithTokenFromDir(app)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	ctx := context.Background()
	if _, err := gc.Index(ctx, app); err != nil {
		t.Fatalf("index: %v", err)
	}
	gc.Shutdown()

	b, err := linkserver.BuildAttributed(ctx, app, "example.org/app", "main", BundleAttribution)
	if err != nil {
		t.Fatal(err)
	}
	if b.Format != 2 || b.Index == nil || len(b.Coverage) == 0 || len(b.Dependencies) == 0 {
		t.Fatalf("bundle = format %d index %+v coverage %+v deps %+v", b.Format, b.Index, b.Coverage, b.Dependencies)
	}
	b.SHA = "0123abc" // no git in the fixture
	store, err := linkserver.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(b); err != nil {
		t.Fatal(err)
	}
	resp := store.Consumers(linkserver.ConsumersRequest{Keys: []string{"go:example.com/lib#F"}})
	if len(resp.Repos) != 1 || len(resp.Repos[0].Sites) != 1 {
		t.Fatalf("answer = %+v", resp.Repos)
	}
	r := resp.Repos[0]
	if r.Sites[0].Dep != 1 || len(r.Dependencies) != 1 || r.Dependencies[0].Name != "example.com/lib" || !r.Dependencies[0].Local {
		t.Errorf("site instance = %+v, dependencies %+v", r.Sites[0], r.Dependencies)
	}
}
