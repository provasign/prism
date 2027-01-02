package parts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func compilerOptions(t *testing.T, tasks ...nativeTask) Options {
	t.Helper()
	model := filepath.Join(t.TempDir(), "native.json")
	b, e := json.Marshal(nativeConfig{1, tasks})
	must(t, e)
	must(t, os.WriteFile(model, b, 0600))
	return Options{NativeContext: model, Resolver: true, Check: true}
}

func checkBinding(t *testing.T, s *Store, id, name, from, to string) {
	t.Helper()
	refs := callers(t, s, id, name)
	if len(refs) != 1 || refs[0].Source != "native" || refs[0].From != from || refs[0].To != to {
		t.Fatalf("expected compiler edge %s -> %s, got %+v", from, to, refs)
	}
}

func TestNativeGoDependency(t *testing.T) {
	s, dir := setup(t)
	lib := nativeTask{Name: "lib", Language: "go", Package: "example.test/lib", Files: []string{"lib/a.go"}}
	app := nativeTask{Name: "app", Language: "go", Package: "example.test/app", Files: []string{"app/b.go"}, Depends: []string{"lib"}}
	const a = "package lib\nfunc First() int {return 1}\nfunc Second() int {return 2}\n"
	const b = "package app\nimport x \"example.test/lib\"\nfunc Run() int {return x.First()}\n"
	write(t, dir, lib.Files[0], a)
	write(t, dir, app.Files[0], b)
	base := update(t, s, dir, Options{})
	opt := compilerOptions(t, app, lib)
	first := update(t, s, dir, opt)
	if first.Mode != "rebind" || first.Parsed != 0 || first.Snapshot == base.Snapshot || first.Native.CallSites != 1 {
		t.Fatal(first)
	}
	checkBinding(t, s, "", "First", "sym:app/b.go::Run", "sym:lib/a.go::First")
	if got := update(t, s, dir, opt); got.Snapshot != first.Snapshot || got.Native.CheckedFiles != 0 {
		t.Fatal(got)
	}
	write(t, dir, app.Files[0], strings.Replace(b, "First", "Second", 1))
	r := update(t, s, dir, opt)
	if !slices.Equal(r.Native.Recompiled, []string{"app"}) || len(callers(t, s, "", "First")) != 0 {
		t.Fatal(r)
	}
	checkBinding(t, s, first.Snapshot, "First", "sym:app/b.go::Run", "sym:lib/a.go::First")
	checkBinding(t, s, "", "Second", "sym:app/b.go::Run", "sym:lib/a.go::Second")
	write(t, dir, lib.Files[0], strings.Replace(a, "return 2", "return 3", 1))
	latest := update(t, s, dir, opt)
	if !slices.Equal(latest.Native.Recompiled, []string{"lib"}) || !slices.Equal(latest.Native.Reused, []string{"app"}) {
		t.Fatal(latest)
	}
	fail := func(o Options) {
		t.Helper()
		if _, e := s.Index(t.Context(), dir, o); e == nil {
			t.Fatal("unexpected success")
		}
		id, e := s.head()
		must(t, e)
		if id != latest.Snapshot {
			t.Fatal("published after failed compilation")
		}
	}
	fail(Options{})
	fail(compilerOptions(t, app))
	fail(compilerOptions(t, app, lib, lib))
	cycle := lib
	cycle.Depends = []string{"app"}
	fail(compilerOptions(t, cycle, app))
	write(t, dir, app.Files[0], strings.Replace(b, "First", "Absent", 1))
	fail(opt)
	write(t, dir, app.Files[0], strings.Replace(b, "First", "Second", 1))
	_, m, e := s.Snapshot("")
	must(t, e)
	must(t, os.WriteFile(filepath.Join(s.dir, m.Native.Targets[0].Object), []byte("corrupt"), 0600))
	opt.Check = false
	fail(opt)
	if s.Verify(t.Context(), "", "", Options{}) == nil {
		t.Fatal("accepted damaged object")
	}
}

func requireTS(t *testing.T) {
	t.Helper()
	if os.Getenv("PRISM_PARTS_TYPESCRIPT") == "" {
		path, e := filepath.Abs("../../bin/node_modules/typescript/lib/typescript.js")
		must(t, e)
		if _, e = os.Stat(path); os.IsNotExist(e) {
			t.Skip("install TypeScript under bin or set PRISM_PARTS_TYPESCRIPT")
		}
		t.Setenv("PRISM_PARTS_TYPESCRIPT", path)
	}
}

func TestNativeTSClosure(t *testing.T) {
	requireTS(t)
	s, dir := setup(t)
	provider := nativeTask{Name: "math", Language: "typescript", Files: []string{"lib/math.ts"}}
	app := nativeTask{Name: "ui", Language: "typescript", Files: []string{"app/ui.tsx"}, Depends: []string{"math"}}
	js := nativeTask{Name: "js", Language: "typescript", Files: []string{"js/x.js", "js/y.jsx"}}
	const math = "export function double(n:number){return n*2}\n"
	const ui = "import {double as twice} from '../lib/math';\nexport function render(){return <span>{twice(4)}</span>}\n"
	write(t, dir, "lib/math.ts", math)
	write(t, dir, "app/ui.tsx", ui)
	write(t, dir, "js/x.js", "export function count(){return 3}\n")
	write(t, dir, "js/y.jsx", "import { count as total } from './x';\nexport function panel(){return <div>{total()}</div>}\n")
	opt := compilerOptions(t, app, provider, js)
	opt.Check = false
	first := update(t, s, dir, opt)
	if first.Native.CallSites != 2 {
		t.Fatal(first.Native)
	}
	checkBinding(t, s, "", "double", "sym:app/ui.tsx::render", "sym:lib/math.ts::double")
	checkBinding(t, s, "", "count", "sym:js/y.jsx::panel", "sym:js/x.js::count")
	write(t, dir, "lib/math.ts", strings.Replace(math, "n*2", "n+n", 1))
	r := update(t, s, dir, opt)
	if !slices.Equal(r.Native.Recompiled, []string{"math", "ui"}) || !slices.Equal(r.Native.Reused, []string{"js"}) {
		t.Fatal(r.Native)
	}
	write(t, dir, "app/ui.tsx", strings.Replace(ui, "twice(4)", "twice('wrong')", 1))
	if _, e := s.Index(t.Context(), dir, opt); e == nil {
		t.Fatal("expected type error")
	}
	id, e := s.head()
	must(t, e)
	if id != r.Snapshot {
		t.Fatal("published invalid update")
	}
	replica, _ := setup(t)
	_, e = s.Sync(t.Context(), replica, "")
	must(t, e)
	t.Setenv("PRISM_PARTS_TYPESCRIPT", "/missing")
	t.Setenv("PATH", "")
	must(t, replica.Verify(t.Context(), "", "", Options{}))
	checkBinding(t, replica, "", "double", "sym:app/ui.tsx::render", "sym:lib/math.ts::double")
}

func TestNativeWithJava(t *testing.T) {
	version := requireJava(t)
	requireTS(t)
	s, dir := setup(t)
	write(t, dir, "Example.java", "public class Example {\n static int pick(){return 1;}\n static int run(){return pick();}\n}\n")
	write(t, dir, "x.go", "package x\nfunc Add() int {return 1}\nfunc Start() int {return Add()}\n")
	const ts = "export function get(){return 1}\nexport function read(){return get()}\n"
	write(t, dir, "x.ts", ts)
	opt := compilerOptions(t, nativeTask{Name: "g", Language: "go", Package: "example.test/x", Files: []string{"x.go"}}, nativeTask{Name: "t", Language: "typescript", Files: []string{"x.ts"}})
	opt.JavaContext = filepath.Join(t.TempDir(), "java.json")
	writeJavaModel(t, opt.JavaContext, javaExport{Version: 1, Targets: []javaTask{{Task: "j", Files: []string{"Example.java"}, Roots: []string{"."}, JDK: version, Release: 17}}})
	a := update(t, s, dir, opt)
	if a.Parts != 1 || a.Java.CallSites != 1 || a.Native.CallSites != 2 {
		t.Fatal(a, a.Java, a.Native)
	}
	write(t, dir, "x.ts", strings.Replace(ts, "return get()", "return 2", 1))
	b := update(t, s, dir, opt)
	if b.Java.CompiledFiles != 0 || b.Native.CallSites != 1 || !slices.Equal(b.Native.Recompiled, []string{"t"}) || len(callers(t, s, "", "get")) != 0 {
		t.Fatal(b, b.Java, b.Native)
	}
	if refs := callers(t, s, "", "Example.pick"); len(refs) != 1 || refs[0].Source != "native" {
		t.Fatal(refs)
	}
	checkBinding(t, s, "", "Add", "sym:x.go::Start", "sym:x.go::Add")
	must(t, s.Verify(t.Context(), "", "", Options{}))
}
