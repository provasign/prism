package parts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

func TestMixedCompilerAndStructural(t *testing.T) {
	version := requireJava(t)
	db, dir := setup(t)
	replica, _ := setup(t)
	must(t, os.CopyFS(dir, os.DirFS("testdata/mixed")))
	const lib = "provider/pkg/Api.java"
	const app = "consumer/pkg/App.java"
	const api = "package pkg; public class Api {\n public static int run(Number x){return 1;}\n public static int run(Integer x){return 2;}\n}"
	write(t, dir, lib, api)
	write(t, dir, app, "package pkg; public class App {\n public int act(){return Api.run(Integer.valueOf(1));}\n}")
	opt := Options{Resolver: true, Check: true, JavaContext: filepath.Join(t.TempDir(), "tasks.json"), Modules: []string{"probes/go", "probes/ts", "probes/jcl", "probes/cobol"}}
	writeJavaModel(t, opt.JavaContext, javaExport{Version: 1, Targets: []javaTask{
		{Task: "provider", Roots: []string{"provider"}, Files: []string{lib}, JDK: version, Release: 17},
		{Task: "consumer", Roots: []string{"consumer"}, Files: []string{app}, Classpath: []javaEntry{{Task: "provider"}}, JDK: version, Release: 17},
	}})
	step := func() Result {
		t.Helper()
		r := update(t, db, dir, opt)
		_, e := db.Sync(t.Context(), replica, "")
		must(t, e)
		must(t, replica.Verify(t.Context(), "", "", Options{}))
		return r
	}
	binding := func(id string) string {
		t.Helper()
		rows := callers(t, replica, id, "Api.run")
		if len(rows) != 1 || rows[0].Source != "native" {
			t.Fatal(rows)
		}
		return rows[0].To
	}
	edit := func(path, from, to string) {
		data, e := os.ReadFile(filepath.Join(dir, path))
		must(t, e)
		i := strings.LastIndex(string(data), from)
		if i < 0 {
			t.Fatal(path)
		}
		write(t, dir, path, string(data[:i])+to+string(data[i+len(from):]))
	}
	first := step()
	initial := binding("")
	if len(callers(t, replica, "", "LPROG")) != 2 {
		t.Fatal("missing mainframe callers")
	}
	edit("probes/go/route.go", "GoLeft", "GoRight")
	edit("probes/ts/route.ts", "tsLeft", "tsRight")
	write(t, dir, lib, strings.Replace(api, "public static int run(Integer", "private static int run(Integer", 1))
	mixed := step()
	if mixed.Mode != "scoped" || mixed.Parsed != 3 || mixed.Java.CompiledFiles != 2 || binding("") == initial || binding(first.Snapshot) != initial || len(callers(t, replica, "", "GoRight")) != 1 || len(callers(t, replica, "", "tsRight")) != 1 {
		t.Fatalf("mixed %+v %+v", mixed, mixed.Resolver)
	}
	current := binding("")
	edit("probes/jcl/work.jcl", "LPROG", "RPROG")
	r := step()
	if r.Mode != "full" || r.Java.CompiledFiles != 0 || binding("") != current || len(callers(t, replica, "", "LPROG")) != 1 || len(callers(t, replica, "", "RPROG")) != 1 {
		t.Fatal(r)
	}
}

func TestDeclarationPageRepairAndFallback(t *testing.T) {
	db, dir := setup(t)
	const goCode = "package a\nfunc Left() int{return 1}\nfunc Right() int{return 2}\nfunc Run() int{return Left()}\n"
	write(t, dir, "a/a.go", goCode)
	write(t, dir, "b/b.ts", "export function hello(){return world()}\nexport function world(){return 1}\n")
	o := Options{Resolver: true, Check: true}
	update(t, db, dir, o)
	_, m, e := db.Snapshot("")
	must(t, e)
	page := m.Parts[slices.IndexFunc(m.Parts, func(p Part) bool { return p.Name == "b" })].Facts
	if db.page(page) == nil {
		t.Fatal("no declaration projection")
	}
	write(t, db.dir, pagePrefix+page, "damaged")
	write(t, dir, "a/a.go", strings.Replace(goCode, "return Left", "return Right", 1))
	r := update(t, db, dir, o)
	if r.Mode != "scoped" || r.Resolver.FactPacksRead != 2 || db.page(page) == nil {
		t.Fatal(r.Resolver)
	}
	write(t, dir, "a/a.go", goCode)
	r = update(t, db, dir, o)
	if r.Resolver.FactPacksRead != 1 || r.Resolver.PagesRead != 1 {
		t.Fatal(r.Resolver)
	}
	write(t, dir, "new/new.py", "def new():\n    return 42\n")
	r = update(t, db, dir, o)
	if r.Mode != "full" || len(callers(t, db, "", "world")) != 1 {
		t.Fatal(r)
	}
}

func TestMaskedModuleGuard(t *testing.T) {
	if !backend.SameMaskedLines("x\n  \ny", "x\n     \ny") || backend.SameMaskedLines("x\n  \ny", "x\n  z\ny") || backend.SameMaskedLines("x\n  \ny", "x\n\n\ny") {
		t.Fatal("masked lines")
	}
}

func TestCrossComponentScriptImport(t *testing.T) {
	s, dir := setup(t)
	o := Options{Resolver: true, Check: true}
	const path = "packages/view/widget.tsx"
	const component = "import {firstWidget, secondWidget} from '../shared/api';\nexport function Widget(){\n return <span>{firstWidget()}</span>;\n}\n"
	write(t, dir, "packages/view/package.json", "{}")
	write(t, dir, "packages/shared/package.json", "{}")
	write(t, dir, "packages/shared/api.ts", "export function firstWidget(){return 1;}\nexport function secondWidget(){return 2;}\n")
	write(t, dir, path, component)
	write(t, dir, "services/backend/go.mod", "module backend\n")
	write(t, dir, "services/backend/main.go", "package backend\nfunc firstWidget() int {return 1}\nfunc secondWidget() int{return 2}\n")
	write(t, dir, "services/backend/schema.sql", "select 1;")
	write(t, dir, "docs/guide.md", "# Widgets")
	write(t, dir, "services/backend/settings.yaml", "enabled: true\n")
	before := update(t, s, dir, o)
	expect := func(id, name string) {
		t.Helper()
		got := callers(t, s, id, name)
		if len(got) != 1 || got[0].Part != "packages/view" || !strings.HasPrefix(got[0].To, "sym:packages/shared/api.ts::") {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	expect("", "firstWidget")
	write(t, dir, path, strings.Replace(component, "{firstWidget()}", "{secondWidget()}", 1))
	after := update(t, s, dir, o)
	if after.Mode != "scoped" || !slices.Equal(after.LinksChanged, []string{"packages/view"}) || len(callers(t, s, "", "firstWidget")) != 0 {
		t.Fatal(after)
	}
	expect("", "secondWidget")
	expect(before.Snapshot, "firstWidget")
	write(t, dir, "services/backend/settings.yaml", "enabled: false\n")
	if change := update(t, s, dir, o); change.Parsed != 1 || change.Mode == "scoped" {
		t.Fatal(change)
	}
	expect("", "secondWidget")
	must(t, os.Remove(filepath.Join(dir, "packages/shared/api.ts")))
	if deleted := update(t, s, dir, o); deleted.Deleted != 1 || len(callers(t, s, "", "secondWidget")) != 0 {
		t.Fatal(deleted)
	}
}
