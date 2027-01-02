package parts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/grove/pkg/grove"
)

// The laptop gets a separate checkout of exactly the admitted bytes, never
// the unscreened source. Don't intersect symbol sets: lost endpoints count.
func compareScreened(t *testing.T, db *Store, root, id string, selection string) {
	t.Helper()
	ctx := t.Context()
	_, m, err := db.Snapshot(id)
	must(t, err)
	if m.Analyzers != selection || m.Engine != m.currentEngine() {
		t.Fatalf("missing analyzer metadata %q %q", m.Analyzers, m.Engine)
	}
	st, err := db.load(ctx, m, 2)
	must(t, err)
	_, dict, err := st.symbols()
	must(t, err)
	actual, err := st.edges(dict)
	must(t, err)
	laptop := t.TempDir()
	count := 0
	for _, p := range m.Parts {
		var files []textFile
		must(t, db.unpack(p.Text, &files))
		for _, f := range files {
			if f.Path == "payroll/withheld.go" {
				t.Fatal("private file admitted")
			}
			write(t, laptop, f.Path, string(f.Data))
			count++
		}
	}
	inv, err := scan(ctx, root, Options{Analyzers: selection})
	must(t, err)
	if len(inv.Files) != count {
		t.Fatal("inventory mismatch")
	}
	for _, item := range inv.Files {
		b, err := os.ReadFile(filepath.Join(laptop, item.Path))
		must(t, err)
		if digest(b) != item.Hash {
			t.Fatal("laptop bytes differ", item.Path)
		}
	}
	for _, item := range inv.Support {
		data, err := os.ReadFile(filepath.Join(root, item.Path))
		must(t, err)
		if digest(data) != item.Hash {
			t.Fatal("private build input changed")
		}
		write(t, laptop, item.Path, string(data))
	}
	enabled := true
	sqlite, err := grove.Open(ctx, grove.Config{RepoRoot: laptop, NativeAnalyzers: &enabled, NativeLanguages: strings.Split(selection, ","), Untrusted: true, OneShot: true})
	must(t, err)
	defer func() { must(t, sqlite.Close()) }()
	result, err := sqlite.Index(ctx, laptop)
	must(t, err)
	if len(result.Errors) > 0 {
		t.Fatal(result.Errors)
	}
	_, expected, err := sqlite.SnapshotGraph(ctx)
	must(t, err)
	type pair struct{ from, to string }
	calls := func(edges []backend.Edge) map[pair]string {
		out := map[pair]string{}
		for _, e := range edges {
			if e.Type == "calls" {
				out[pair{e.From, e.To}] = fmt.Sprint(e.Source, "/", e.Reason, "/", e.Lines)
			}
		}
		return out
	}
	got, want := calls(actual), calls(expected)
	var missing, extra, changed, native int
	for key, v := range want {
		if strings.HasPrefix(v, "native/") {
			native++
		}
		if x, ok := got[key]; !ok {
			missing++
			if missing < 4 {
				t.Log("missing", key, v)
			}
		} else if x != v {
			changed++
			if changed < 4 {
				t.Log("changed", key, v, x)
			}
		}
	}
	for k, v := range got {
		if _, ok := want[k]; !ok {
			extra++
			if extra < 4 {
				t.Log("extra", k, v)
			}
		}
	}
	t.Logf("files=%d calls=%d native=%d missing=%d extra=%d site/provenance=%d", count, len(want), native, missing, extra, changed)
	if missing+extra+changed > 0 || native == 0 {
		t.Fatal("screened parity failed")
	}
}

func nativeFixture(t *testing.T, root string) {
	t.Setenv("GOWORK", "off")
	write(t, root, "go.mod", "module example.test/app\n\ngo 1.23\n")
	write(t, root, "lib/lib.go", "package lib\ntype A struct{}\nfunc (A) Hit(){}\ntype B struct{}\nfunc (B) Hit(){}\nfunc New() A{return A{}}\n")
	write(t, root, "app.go", "package app\nimport \"example.test/app/lib\"\nfunc Start(){lib.New().Hit()}\n")
	write(t, root, "embed.go", "package app\nimport _ \"embed\"\n//go:embed \"data/demo file.rules\"\nvar rules string\n")
	write(t, root, "data/demo file.rules", "private build input")
	write(t, root, "app_test.go", "package app\nfunc exampleTest(){ Start() }\n")
	write(t, root, "prism.yaml", "sensitive_paths: payroll/**\n")
	write(t, root, "payroll/withheld.go", "package payroll\nfunc Withheld(){}\n")
}

func TestGroveScreenedParity(t *testing.T) {
	db, root := setup(t)
	nativeFixture(t, root)
	opt := Options{Analyzers: "go", Check: true}
	check := func(mode string) {
		t.Helper()
		r := update(t, db, root, opt)
		if r.Mode != mode || r.Analyzers != "go" {
			t.Fatal(r)
		}
		compareScreened(t, db, root, r.Snapshot, "go")
	}
	check("full")
	check("reuse")
	write(t, root, "data/demo file.rules", "changed input")
	check("full")
	got, err := db.Search(t.Context(), "", "changed input", "", 10)
	must(t, err)
	if len(got.Matches) != 0 {
		t.Fatal("published private embed input")
	}
	write(t, root, "lib/lib.go", "package lib\ntype A struct{}\nfunc (A) Hit(){}\ntype B struct{}\nfunc (B) Hit(){}\nfunc New() B{return B{}}\n")
	check("full")
	must(t, os.Remove(filepath.Join(root, "app_test.go")))
	check("full")
	if _, err := db.Index(t.Context(), root, Options{}); err == nil {
		t.Fatal("silently dropped native pass")
	}
	write(t, root, "go.mod", "module example.test/app\nreplace example.test/lib => ../outside\n")
	if _, err := db.Index(t.Context(), root, opt); err == nil {
		t.Fatal("accepted external replacement")
	}
}

// callGraph maps each call between admitted files to its evidence.
func callGraph(edges []backend.Edge, admitted map[string]bool) map[string]string {
	out := map[string]string{}
	for _, e := range edges {
		from, _, _ := strings.Cut(strings.TrimPrefix(e.From, "file:"), "::")
		to, _, _ := strings.Cut(strings.TrimPrefix(e.To, "file:"), "::")
		if e.Type == "calls" && admitted[from] && admitted[to] {
			out[e.From+" -> "+e.To] = fmt.Sprint(e.Source, "/", e.Reason, "/", e.Lines)
		}
	}
	return out
}

// A trusted build must give the graph a laptop gives for the same checkout,
// withheld files included, less what touches those files.
func compareTrusted(t *testing.T, db *Store, root, id string) {
	t.Helper()
	ctx := t.Context()
	_, m, err := db.Snapshot(id)
	must(t, err)
	if m.Analyzers != trustedBuild+allAnalyzers {
		t.Fatalf("missing trust in metadata %q", m.Analyzers)
	}
	st, err := db.load(ctx, m, 2)
	must(t, err)
	_, dict, err := st.symbols()
	must(t, err)
	actual, err := st.edges(dict)
	must(t, err)
	admitted := map[string]bool{}
	for _, u := range st {
		for _, f := range u.Files {
			admitted[f.Source.Path] = true
		}
	}
	enabled := true
	laptop, err := grove.Open(ctx, grove.Config{RepoRoot: root, NativeAnalyzers: &enabled, OneShot: true})
	must(t, err)
	defer func() {
		must(t, laptop.Close())
		must(t, os.RemoveAll(filepath.Join(root, ".grove")))
	}()
	_, err = laptop.Index(ctx, root)
	must(t, err)
	_, edges, err := laptop.SnapshotGraph(ctx)
	must(t, err)
	got, want := callGraph(actual, admitted), callGraph(edges, admitted)
	t.Logf("files=%d calls=%d", len(admitted), len(want))
	if len(want) == 0 || !maps.Equal(got, want) {
		for k, v := range want {
			if got[k] != v {
				t.Errorf("laptop %s %s, CI %q", k, v, got[k])
			}
		}
		for k, v := range got {
			if want[k] == "" {
				t.Errorf("only in CI %s %s", k, v)
			}
		}
	}
}

func TestSameContent(t *testing.T) {
	written := Manifest{Engine: "e", Parent: "a", Parts: []Part{{Name: "p", Routing: "r"}}}
	read := Manifest{Engine: "e", Parent: "b", Parts: []Part{{Name: "p", Routing: "r", Declarations: []byte{1}, References: []byte{2}}}}
	if !written.sameContent(read) || read.Parts[0].Declarations == nil {
		t.Fatal("stored filters made equal snapshots differ")
	}
	read.Parts[0].Links = "changed"
	if written.sameContent(read) {
		t.Fatal("missed changed links")
	}
}

func TestTrustedBuildParity(t *testing.T) {
	ctx := t.Context()
	cache, root := setup(t)
	nativeFixture(t, root)
	// Both helpers are withheld, one by policy and one for its contents.
	// Their callers keep their types, and the helpers leave no trace.
	// Use of a withheld type does not show its name, which the compiler knows.
	const holder = "type ZQHolder struct{ ZQRun func() }\nfunc (*ZQHolder) Do(f func()) { f() }\nfunc Hold() *ZQHolder { return nil }\n"
	write(t, root, "payroll/withheld.go", "package payroll\nimport \"example.test/app/lib\"\nfunc ZQPolicy() lib.B { return lib.B{} }\n"+holder)
	write(t, root, "lib/lib.go", "package lib\ntype A struct{}\nfunc (A) Hit(){}\ntype B struct{}\nfunc (B) Hit(){}\nfunc New() A{return A{}}\n")
	write(t, root, "zqsecret.go", "package app\nimport \"example.test/app/lib\"\nconst password = \"hunter2horse9\"\nfunc zqContent() lib.A { type zqInner struct{}; return lib.A{} }\n")
	write(t, root, "use.go", "package app\nimport \"example.test/app/payroll\"\nfunc One(){ payroll.ZQPolicy().Hit() }\nfunc Two(){ zqContent().Hit() }\nfunc back() {}\nfunc Three(){ payroll.Hold().Do(back) }\n")
	opt := Options{Analyzers: allAnalyzers, TrustBuild: true, Check: true}
	server := newReceiver(t, "demo", "")
	dir := ciOutput(t)
	first, err := cache.CI(ctx, root, dir, CIOptions{Repository: "demo", Checkpoint: true, Options: opt})
	must(t, err)
	if first.Index.Files == 0 || slices.Contains(first.Index.Incomplete, "go") || slices.Contains(first.Index.Partial, "go") {
		t.Fatalf("%+v", first.Index)
	}
	if _, err := os.Lstat(filepath.Join(root, ".grove")); !os.IsNotExist(err) {
		t.Fatal("left an index directory in the checkout")
	}
	_, err = server.Receive(ctx, dir, "demo", 2)
	must(t, err)
	view, err := server.Published(ctx, "demo", first.Snapshot)
	must(t, err)
	compareTrusted(t, view, root, first.Snapshot)
	for _, method := range []string{"A.Hit", "B.Hit"} {
		refs := callers(t, view, first.Snapshot, method)
		if !slices.ContainsFunc(refs, func(r Reference) bool { return r.Source == "native" && strings.Contains(r.From, "use.go") }) {
			t.Fatalf("a withheld helper did not type its caller of %s: %+v", method, refs)
		}
	}
	_, m, err := view.Snapshot(first.Snapshot)
	must(t, err)
	st, err := view.load(ctx, m, 1)
	must(t, err)
	published, err := json.Marshal(st)
	must(t, err)
	for _, secret := range []string{"withheld.go", "zqsecret", "zqInner", "::ZQPolicy", "::zqContent", "hunter2", "ZQHolder", "ZQRun"} {
		if strings.Contains(string(published), secret) {
			t.Errorf("published %s", secret)
		}
	}
	// The same checkout gives the same snapshot, though the build ran again.
	again, err := cache.CI(ctx, root, ciOutput(t), CIOptions{Repository: "demo", Base: first.Snapshot, Options: opt})
	must(t, err)
	if !again.Unchanged || again.Snapshot != first.Snapshot {
		t.Fatalf("%+v", again)
	}
	// A withheld file changes the graph of the others without being in the
	// inventory. An exact inventory match must not hide that.
	write(t, root, "payroll/withheld.go", "package payroll\nimport \"example.test/app/lib\"\nfunc ZQPolicy() lib.A { return lib.A{} }\n"+holder)
	changed, err := cache.CI(ctx, root, ciOutput(t), CIOptions{Repository: "demo", Base: first.Snapshot, Options: opt})
	must(t, err)
	if changed.Unchanged {
		t.Fatal("reused a graph typed by an older withheld file")
	}
	// Trust is part of what a store holds. It is never dropped or gained
	// without a fresh checkpoint.
	opt.TrustBuild = false
	if _, err := cache.CI(ctx, root, ciOutput(t), CIOptions{Repository: "demo", Base: first.Snapshot, Options: opt}); err == nil {
		t.Fatal("dropped the trusted selection")
	}
}

// Without the operator's word nothing of the repository's own may run.
func TestUntrustedByDefault(t *testing.T) {
	if _, err := exec.LookPath("mvn"); err != nil {
		t.Skip("requires Maven")
	}
	db, root := setup(t)
	ran := filepath.Join(t.TempDir(), "ran")
	write(t, root, "pom.xml", "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>y</artifactId><version>1</version></project>")
	write(t, root, "mvnw", "#!/bin/sh\ntouch '"+ran+"'\nexit 1\n")
	must(t, os.Chmod(filepath.Join(root, "mvnw"), 0700))
	write(t, root, "src/main/java/demo/Foo.java", "package demo; class Foo { static int value(){return 1;} int run(){return value();} }")
	r := update(t, db, root, Options{Analyzers: allAnalyzers})
	if _, err := os.Lstat(ran); err == nil {
		t.Fatal("ran a repository build tool without trust")
	}
	if !slices.Contains(r.Partial, "java") {
		t.Fatalf("no warning about the skipped build classpath: %+v", r)
	}
	for _, opt := range []Options{{TrustBuild: true}, {Analyzers: "go,go"}, {Analyzers: "cobol"}, {Analyzers: allAnalyzers, JavaContext: "x"}} {
		if _, err := db.Index(t.Context(), root, opt); err == nil {
			t.Fatalf("accepted %+v", opt)
		}
	}
}

func TestGroveScreenedPartialGo(t *testing.T) {
	db, root := setup(t)
	nativeFixture(t, root)
	write(t, root, "prism.yaml", "sensitive_paths: lib/**,payroll/**\n")
	opt := Options{Analyzers: "go"}
	for _, mode := range []string{"full", "reuse"} {
		r := update(t, db, root, opt)
		if !slices.Equal(r.Partial, []string{"go"}) || len(r.Incomplete) > 0 || r.Mode != mode {
			t.Fatalf("expected partial Go warning on %s: %+v", mode, r)
		}
	}
	write(t, root, "prism.yaml", "sensitive_paths: payroll/**\n")
	if r := update(t, db, root, opt); len(r.Partial) > 0 || r.Mode != "full" {
		t.Fatalf("expected restored dependency to clear warning: %+v", r)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := db.Index(t.Context(), root, opt); err == nil {
		t.Fatal("reused analyzer output with no Go toolchain")
	}
	// With all, a dead pass is a warning. It must not look like a partial one.
	fresh, _ := setup(t)
	r := update(t, fresh, root, Options{Analyzers: allAnalyzers})
	if !slices.Contains(r.Incomplete, "go") || slices.Contains(r.Partial, "go") ||
		!slices.ContainsFunc(r.Notes, func(n string) bool {
			return strings.HasPrefix(n, "analyzer go did not finish: go executable not found")
		}) {
		t.Fatalf("%+v %q", r, r.Notes)
	}
}

func TestGroveScreenedCI(t *testing.T) {
	ctx := t.Context()
	cache, root := setup(t)
	nativeFixture(t, root)
	write(t, root, "lib/service.go", "package lib\ntype Service interface { Run() }\n")
	write(t, root, "use.go", "package app\nimport \"example.test/app/lib\"\nfunc Use(s lib.Service){ s.Run() }\n")
	// Interfaces that the parser cannot know as such.
	write(t, root, "derived.go", "package app\nimport \"example.test/app/lib\"\ntype Derived lib.Service\ntype Box[T any] interface{ Get() T }\ntype Numbers Box[int]\nfunc Via(d Derived, n Numbers) int { d.Run(); return n.Get() }\n")
	write(t, root, "index.d.ts", "export { run } from 'other';\n")
	server := newReceiver(t, "demo", "")
	cfg := CIOptions{Repository: "demo", Checkpoint: true, Options: Options{Analyzers: "go"}}
	for step := 0; step < 3; step++ {
		dir := ciOutput(t)
		next, err := cache.CI(ctx, root, dir, cfg)
		must(t, err)
		if step == 1 {
			if !next.Unchanged || next.Index.Mode != "reuse" {
				t.Fatal(next)
			}
			cache, _ = setup(t)
			base, err := server.CIBase(ctx, "demo")
			must(t, err)
			cfg.Recovery = &base
			write(t, root, "extra.go", "package app\nfunc Another(){Start()}\n")
			continue
		}
		_, err = server.Receive(ctx, dir, "demo", 2)
		must(t, err)
		db, err := server.Published(ctx, "demo", next.Snapshot)
		must(t, err)
		must(t, db.Verify(ctx, next.Snapshot, "", Options{}))
		got, err := db.Query(ctx, next.Snapshot, "Service.Run", "calls")
		must(t, err)
		if len(got.Declarations) != 1 || !slices.ContainsFunc(got.References, func(ref Reference) bool {
			return ref.Reason == "method-set" && ref.To == got.Declarations[0].ID && ref.Lines == "3:28"
		}) {
			t.Fatalf("missing published Go interface method: %+v", got)
		}
		module, err := db.Query(ctx, next.Snapshot, "<module>", "")
		must(t, err)
		if len(module.Declarations) != 1 || module.Declarations[0].Line != 1 {
			t.Fatalf("missing module location: %+v", module)
		}
		compareScreened(t, db, root, next.Snapshot, "go")
		cfg.Checkpoint = false
		cfg.Base = next.Snapshot
	}
}

func TestGroveScreenedForgedMember(t *testing.T) {
	s := backend.Symbol{ID: "x.go::I@blob", BlobSHA: "blob", FilePath: "x.go", Name: "I", Language: "go", Kind: "interface"}
	st := state{"p": {Files: []record{{Source: source{Path: s.FilePath}, Symbols: []backend.Symbol{s}}}}}
	_, dict, err := st.symbols()
	must(t, err)
	edges := []backend.Edge{{From: s.ID, To: s.ID + "#Forged", Type: "calls", Source: "native", Reason: "method-set"}}
	must(t, st.registerGoMethods(edges, dict))
	must(t, st.install(edges, dict))
	if err := (&publicationView{}).validateRecords(&st["p"].Links); err == nil {
		t.Fatal("call alone authorized a raw method endpoint")
	}
	st["p"].Links[0].To = token(s) + "#Forged"
	if err := checkEdgeOwners(st, dict, nil); err == nil {
		t.Fatal("accepted a forged stable method endpoint")
	}
	edges[0].Type = "contains"
	edges[0].To = s.ID + "#Bad/Name"
	if err := st.registerGoMethods(edges, dict); err == nil {
		t.Fatal("synthesized a malformed member")
	}
}

func TestGroveScreenedJava(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("requires JDK")
	}
	db, root := setup(t)
	nativeFixture(t, root)
	write(t, root, "src/main/java/demo/Foo.java", "package demo; class Foo { static int value(){return 1;} }")
	write(t, root, "src/main/java/demo/App.java", "package demo; class App { int run(){return Foo.value();} }")
	r := update(t, db, root, Options{Analyzers: "go,java", Check: true})
	if refs := callers(t, db, r.Snapshot, "Foo.value"); len(refs) != 1 || refs[0].Source != "native" {
		t.Fatalf("Java attribution missing on mixed checkout: %+v", refs)
	}
	compareScreened(t, db, root, r.Snapshot, "go,java")
}

func TestScreenedRepositoryParity(t *testing.T) {
	root := os.Getenv("PRISM_PARITY_ROOT")
	if root == "" {
		t.Skip("set PRISM_PARITY_ROOT to a pinned checkout")
	}
	t.Setenv("GOWORK", "off")
	ctx := t.Context()
	cache, _ := setup(t)
	server := newReceiver(t, "demo", "")
	cfg := CIOptions{Repository: "demo", Checkpoint: true, Options: Options{Analyzers: "go"}}
	trusted := os.Getenv("PRISM_PARITY_TRUST") != ""
	if trusted {
		cfg.Analyzers, cfg.TrustBuild = allAnalyzers, true
	}
	checkRoster(t, root)
	for _, phase := range []string{"cold", "warm", "recovery"} {
		to := ciOutput(t)
		if phase == "recovery" {
			base, err := server.CIBase(ctx, "demo")
			must(t, err)
			cache, _ = setup(t)
			cfg.Recovery = &base
		}
		r, err := cache.CI(ctx, root, to, cfg)
		must(t, err)
		if phase == "warm" && (!r.Unchanged || r.Index.Mode != "reuse") {
			t.Fatal("expected exact reuse")
		}
		if !r.Unchanged {
			_, err = server.Receive(ctx, to, "demo", 4)
			must(t, err)
		}
		view, err := server.Published(ctx, "demo", r.Snapshot)
		must(t, err)
		must(t, view.Verify(ctx, r.Snapshot, "", Options{}))
		t.Logf("%s excluded=%d skipped=%d Incomplete=%v Partial=%v", phase, r.Index.Excluded, len(r.Index.Skipped), r.Index.Incomplete, r.Index.Partial)
		if trusted {
			compareTrusted(t, view, root, r.Snapshot)
		} else {
			compareScreened(t, view, root, r.Snapshot, "go")
		}
		cfg.Base = r.Snapshot
		cfg.Checkpoint = false
	}
}

// Check the independently supplied target roster without running an
// explicit compiler or using the model to select what gets compared.
func checkRoster(t *testing.T, root string) []nativeTask {
	t.Helper()
	name := os.Getenv("PRISM_PARITY_MODEL")
	if name == "" {
		t.Fatal("set PRISM_PARITY_MODEL and PRISM_PARITY_TARGETS for the pinned checkout")
	}
	want, err := strconv.Atoi(os.Getenv("PRISM_PARITY_TARGETS"))
	must(t, err)
	data, err := os.ReadFile(name)
	must(t, err)
	var model nativeConfig
	must(t, json.Unmarshal(data, &model))
	if model.Version != 1 || len(model.Targets) != want || want < 1 {
		t.Fatal("wrong target count")
	}
	inv, err := scan(t.Context(), root, Options{Analyzers: "go"})
	must(t, err)
	paths := map[string]bool{}
	for _, f := range inv.Files {
		paths[f.Path] = true
	}
	seen := map[string]bool{}
	for _, target := range model.Targets {
		if target.Language != "go" || target.Name == "" || len(target.Files) == 0 || seen[target.Name] {
			t.Fatal("invalid target", target.Name)
		}
		seen[target.Name] = true
		for _, file := range target.Files {
			if !paths[file] {
				t.Fatal("missing target input", file)
			}
		}
	}
	t.Logf("all %d target file sets admitted", len(seen))
	return model.Targets
}

// Independently require compiler export data for the production targets, as
// a trusted build gets it. Matching two partial graphs alone cannot establish
// coverage. The untrusted policy runs no C compiler and cannot reach it.
func TestScreenedRepositoryCoverage(t *testing.T) {
	root := os.Getenv("PRISM_PARITY_ROOT")
	if root == "" {
		t.Skip("set PRISM_PARITY_ROOT to a pinned checkout")
	}
	t.Setenv("GOWORK", "off")
	targets := checkRoster(t, root)
	ctx := t.Context()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	inv, err := scan(ctx, root, Options{Analyzers: "go"})
	must(t, err)
	src, err := os.OpenRoot(root)
	must(t, err)
	defer src.Close()
	_, err = materializeScreened(ctx, src, inv, dir)
	must(t, err)
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-export", "-mod=readonly", "-json=Dir,ImportPath,GoFiles,Export,Incomplete,Error", "./...")
	cmd.Dir = dir
	cmd.Env = []string{"GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOENV=off", "GOVCS=*:off"}
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SystemRoot", "LOCALAPPDATA", "TEMP", "TMPDIR", "GOCACHE", "GOPATH", "GOMODCACHE", "GOROOT", "GOOS", "GOARCH"} {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	out, err := cmd.Output()
	must(t, err)
	dec := json.NewDecoder(bytes.NewReader(out))
	compiled := map[string][]string{}
	for {
		var pkg struct {
			Dir, ImportPath, Export string
			GoFiles                 []string
			Incomplete              bool
			Error                   *struct{ Err string }
		}
		err := dec.Decode(&pkg)
		if err == io.EOF {
			break
		}
		must(t, err)
		if pkg.Incomplete || pkg.Error != nil || pkg.Export == "" {
			continue
		}
		rel, err := filepath.Rel(dir, pkg.Dir)
		must(t, err)
		for _, f := range pkg.GoFiles {
			compiled[pkg.ImportPath] = append(compiled[pkg.ImportPath], filepath.ToSlash(filepath.Join(rel, f)))
		}
	}
	covered := 0
	for _, target := range targets {
		files := compiled[target.Package]
		slices.Sort(files)
		slices.Sort(target.Files)
		if !slices.Equal(files, target.Files) {
			t.Errorf("%s: compiler covered %d files, expected %d with identical paths", target.Name, len(files), len(target.Files))
			continue
		}
		covered++
	}
	t.Logf("independent Go compiler coverage %d/%d targets", covered, len(targets))
}

func TestNoteScreensReason(t *testing.T) {
	if got := note("analyzer go lacks some types", "a.go:3:4: undefined: lib.Run"); got != "analyzer go lacks some types: a.go:3:4: undefined: lib.Run" {
		t.Error(got)
	}
	if got := note("x", `a.go:3:16: cannot use "correct \"horse" (untyped string constant) as int value`); got != `x: a.go:3:16: cannot use "…" (untyped string constant) as int value` {
		t.Error(got)
	}
	for _, why := range []string{
		`a.go:3:16: undefined: AKIA` + `Z7QX2LMN4PRS6TUV`,
		`a.go:3:16: in const dbPassword = 'x9K!` + `2mQ7vR4p'`,
	} {
		if got := note("analyzer go lacks some types", why); got != "analyzer go lacks some types" {
			t.Error(got)
		}
	}
}
