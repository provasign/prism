package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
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

// C# references are announced as unsupported; Kotlin's are partial once its
// pass has run, absent before.
func TestDepsCoverageCSharpAndKotlin(t *testing.T) {
	files := map[string][]string{"src/App.cs": nil, "app/Main.kt": nil}
	for _, tc := range []struct {
		complete map[string]bool
		kotlin   string
	}{{map[string]bool{"kotlin": true}, "partial"}, {map[string]bool{}, "absent"}} {
		states := map[string]string{}
		for _, c := range depsCoverage(files, tc.complete, "", true) {
			states[c.Language] = c.State
		}
		if states["csharp"] != "unsupported" || states["kotlin"] != tc.kotlin {
			t.Errorf("complete %v: coverage %v, want csharp unsupported, kotlin %s", tc.complete, states, tc.kotlin)
		}
	}
}

// A C# symbol gets no keys, so linked repositories are searched for its
// name, with the reason given.
func TestLinkTargetCSharpUnsupported(t *testing.T) {
	tg := targetFor(t.TempDir(), "csharp", "method", "src/Lib.cs", "Lib.Codec.Parse")
	if len(tg.Keys) != 0 {
		t.Fatalf("csharp keys %v, want none", tg.Keys)
	}
	_, fallback, why := sortLinkTargets([]linkTarget{tg}, true, map[string]bool{}, map[string]bool{"csharp": true})
	if len(fallback) != 1 || why != "C# references are recorded in uploads to a link server, not in a linked checkout's index" {
		t.Errorf("fallback %v, why %q", fallback, why)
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

	b, err := linkbundle.BuildAttributed(ctx, app, "example.org/app", "main", TrackedAttribution)
	if err != nil {
		t.Fatal(err)
	}
	// A Go repository has no HTTP boundaries: format 3 adds nothing to it.
	if b.Format != linkserver.FormatVersion || b.Boundaries != nil || b.Index == nil || len(b.Coverage) == 0 || len(b.Dependencies) == 0 {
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

// Review acceptance test: no field of an exported bundle carries a
// machine-local path, here a Go replacement directory outside the
// repository given by absolute path.
func TestBundleCarriesNoLocalPath(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	parent, _ := filepath.EvalSymlinks(t.TempDir())
	libDir := filepath.Join(parent, "synthetic-machine-local-xyz", "lib")
	depsWrite(t, libDir, "go.mod", "module example.com/lib\n\ngo 1.22\n")
	depsWrite(t, libDir, "lib.go", "package lib\n\nfunc F() int { return 1 }\n")
	app := filepath.Join(parent, "app")
	depsWrite(t, app, "go.mod", "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.0.0\n\nreplace example.com/lib => "+libDir+"\n")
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
	b, err := linkbundle.BuildAttributed(ctx, app, "example.org/app", "main", TrackedAttribution)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Dependencies) == 0 {
		t.Fatalf("no dependencies exported: %+v", b)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"synthetic-machine-local-xyz", parent} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("bundle carries %q: %s", leak, raw)
		}
	}
}

func TestPortableText(t *testing.T) {
	for in, want := range map[string]string{
		"replaced by the directory /home/u/src/lib":     "replaced by the directory a local path",
		`built from C:\Users\u\lib`:                     "built from a local path",
		"read from /repo/root/sub/go.mod":               "read from sub/go.mod",
		"a go.work member, built from its directory":    "a go.work member, built from its directory",
		"namespace matched to the package id by prefix": "namespace matched to the package id by prefix",
		"node_modules/wrap/node_modules/left-pad":       "node_modules/wrap/node_modules/left-pad",
	} {
		if got := portableText(in, "/repo/root"); got != want {
			t.Errorf("portableText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Review acceptance test: an app calls a function its wrapper re-exports
// from the wrapper's private left-pad@1.1.0, beside the app's own
// left-pad@1.3.0. The site goes to 1.1.0 locally and after bundle export.
// Needs a typescript package: GROVE_TEST_TYPESCRIPT (as grove's tests).
func TestReexportedSiteLocalAndExported(t *testing.T) {
	tsDir := os.Getenv("GROVE_TEST_TYPESCRIPT")
	if tsDir == "" {
		t.Skip("GROVE_TEST_TYPESCRIPT not set")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	app, _ := filepath.EvalSymlinks(t.TempDir())
	pad := func(dir, v string) {
		depsWrite(t, app, dir+"/package.json", `{"name":"left-pad","version":"`+v+`","types":"index.d.ts","main":"index.js"}`)
		depsWrite(t, app, dir+"/index.d.ts", "export declare function leftPad(s: string, n: number): string;\n")
		depsWrite(t, app, dir+"/index.js", "exports.leftPad = (s, n) => s.padStart(n);\n")
	}
	pad("node_modules/left-pad", "1.3.0")
	pad("node_modules/wrap/node_modules/left-pad", "1.1.0")
	depsWrite(t, app, "node_modules/wrap/package.json", `{"name":"wrap","version":"1.0.0","types":"index.d.ts"}`)
	depsWrite(t, app, "node_modules/wrap/index.d.ts", "export { leftPad } from 'left-pad';\n")
	depsWrite(t, app, "package.json", `{"name":"app","dependencies":{"left-pad":"^1.3.0","wrap":"1.0.0"},"devDependencies":{"typescript":"5"}}`)
	depsWrite(t, app, "tsconfig.json", `{"compilerOptions":{"strict":true,"module":"commonjs","target":"es2020","moduleResolution":"node"},"include":["src"]}`)
	depsWrite(t, app, "package-lock.json", `{"lockfileVersion":3,"packages":{"":{"name":"app"},
"node_modules/left-pad":{"version":"1.3.0"},
"node_modules/wrap":{"version":"1.0.0"},
"node_modules/wrap/node_modules/left-pad":{"version":"1.1.0"},
"node_modules/typescript":{"version":"5.9.3","dev":true}}}`)
	depsWrite(t, app, "src/through.ts", "import { leftPad } from 'wrap'\n\nexport function b(s: string): string {\n  return leftPad(s, 2)\n}\n")
	if err := os.Symlink(tsDir, filepath.Join(app, "node_modules", "typescript")); err != nil {
		t.Skip("symlinks unavailable")
	}
	gc := grove.NewClient().WithTokenFromDir(app)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	ctx := context.Background()
	if _, err := gc.Index(ctx, app); err != nil {
		t.Fatalf("index: %v", err)
	}
	gc.Shutdown()
	const key = "npm:left-pad#leftPad"
	rep, err := Deps(ctx, app, DepsOptions{Symbol: key, Sites: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Sites) != 1 || rep.Sites[0].Dependency != "left-pad 1.1.0" {
		t.Fatalf("local sites = %+v", rep.Sites)
	}
	b, err := linkbundle.BuildAttributed(ctx, app, "example.org/app", "main", TrackedAttribution)
	if err != nil {
		t.Fatal(err)
	}
	b.SHA = "0123abc"
	store, err := linkserver.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(b); err != nil {
		t.Fatal(err)
	}
	resp := store.Consumers(linkserver.ConsumersRequest{Keys: []string{key}})
	if len(resp.Repos) != 1 || len(resp.Repos[0].Sites) != 1 {
		t.Fatalf("server answer = %+v", resp)
	}
	r := resp.Repos[0]
	s := r.Sites[0]
	if s.Dep < 1 || s.Dep > len(r.Dependencies) || r.Dependencies[s.Dep-1].Version != "1.1.0" {
		t.Errorf("exported site = %+v, dependencies %+v", s, r.Dependencies)
	}
}

// Many tolerated compile errors make Java's reference sites partial; a few
// do not.
func TestJavacErrorsNote(t *testing.T) {
	for _, c := range []struct {
		files, errors int
		partial       bool
	}{{3000, 70000, true}, {3000, 49, false}, {3000, 120, false}, {3000, 150, true}, {0, 0, false}} {
		if got := javacErrorsNote(c.files, c.errors) != ""; got != c.partial {
			t.Errorf("%d files, %d errors: partial=%v, want %v", c.files, c.errors, got, c.partial)
		}
	}
}

// An advisory names the module that is built: a replaced Go module is
// found by its replacement too.
func TestDepsNameMatchesGoReplacement(t *testing.T) {
	d := &DepsDependency{Ecosystem: "go", Name: "github.com/docker/docker",
		Note: "replaced by github.com/docker/engine v0.0.0-20190822205725-ed20165a37b4"}
	for want, ok := range map[string]bool{
		"github.com/docker/docker":        true,
		"github.com/docker/engine":        true,
		"github.com/docker/engine/client": true,
		"github.com/docker/engines":       false,
	} {
		if got := depsNameMatches(want, d); got != ok {
			t.Errorf("%s: %v, want %v", want, got, ok)
		}
	}
	local := &DepsDependency{Ecosystem: "go", Name: "example.com/x", Note: "replaced by ../x"}
	if depsNameMatches("../x", local) {
		t.Error("a local replacement directory is not a module name")
	}
}

// A package of one of the repository's own Go modules that no dependency
// provides (under testdata, or not loaded with the module) is first-party
// code, not an unknown dependency.
func TestDepsOwnGoModulePackage(t *testing.T) {
	o := depsOwn{goMods: []string{"example.com/app", "example.com/app/tools/v2"}}
	for key, want := range map[string]bool{
		"go:example.com/app/testdata/proto#Message": true,
		"go:example.com/app#Run":                    true,
		"go:example.com/app/tools/v2/gen#Main":      true,
		"go:example.com/application#Run":            false,
		"go:example.com/other/pkg#F":                false,
	} {
		if got := o.unresolved(key); got != want {
			t.Errorf("unresolved(%s) = %v, want %v", key, got, want)
		}
	}
}
