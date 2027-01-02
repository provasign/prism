package parts

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestTemplateSiteConsensus(t *testing.T) {
	s, dir := setup(t)
	const file = "x.cpp"
	write(t, dir, file, "int a(){return 1;}\nint b(){return 2;}\ntemplate<class T> int wrap(T){return a();}\n")
	first := update(t, s, dir, Options{})
	_, m, err := s.Snapshot(first.Snapshot)
	must(t, err)
	base, err := s.load(t.Context(), m, 1)
	must(t, err)
	call := func(owner, name string, line int) nativeCall {
		return nativeCall{From: nativeLoc{File: file, Name: owner, Line: 3}, To: nativeLoc{File: file, Name: name, Line: line}, Pos: "3:38"}
	}
	left := call("wrap<int>", "a", 1)
	right := call("wrap<double>", "b", 2)
	report := &NativeSnapshot{Mapping: 1}
	got, err := linkNative(base, []nativeCall{left, right}, report)
	must(t, err)
	if report.AmbiguousSites != 1 || report.CallSites != 0 || !reflect.DeepEqual(got, base) {
		t.Fatal(report)
	}
	report = &NativeSnapshot{Mapping: 1}
	_, err = linkNative(base, []nativeCall{left, call("wrap<double>", "a", 1)}, report)
	must(t, err)
	if report.CallSites != 1 || report.UnmappedSites != 0 {
		t.Fatal(report)
	}
	for _, word := range []string{"operator<", "operator<int>", "wrap<int>::helper", "wrap<broken"} {
		if sourceName(nativeLoc{File: file, Name: word}) != word {
			t.Fatal(word)
		}
	}
}

func TestGoSurfaceAndTransitiveConsumers(t *testing.T) {
	s, dir := setup(t)
	mk := func(name string, deps ...string) nativeTask {
		return nativeTask{Name: name, Package: "example.test/" + name, Language: "go", Files: []string{name + "/x.go"}, Depends: deps}
	}
	opt := compilerOptions(t, mk("ui", "service"), mk("other"), mk("service", "lib"), mk("lib"))
	write(t, dir, "other/x.go", "package other\nfunc Independent() {}")
	write(t, dir, "service/x.go", "package service\nimport \"example.test/lib\"\ntype Value = lib.Item\nfunc Read() int{return lib.Build().Read()}\n")
	write(t, dir, "ui/x.go", "package ui\nimport \"example.test/service\"\nfunc Run(v service.Value) int{return v.Read()+service.Read()}\n")
	const base = "package lib\ntype Item struct{}\nconst C = 1\nfunc Build() Item{return Item{}}\nfunc (x Item) Read() int{return C}\n"
	write(t, dir, "lib/x.go", base)
	a := update(t, s, dir, opt)
	_, ma, err := s.Snapshot(a.Snapshot)
	must(t, err)
	objects := map[string]string{}
	for _, v := range ma.Native.Targets {
		objects[v.Name] = v.Object
	}
	body := strings.Replace(base, "return C", "return C+1", 1)
	write(t, dir, "lib/x.go", body)
	b := update(t, s, dir, opt)
	if !slices.Equal(b.Native.Recompiled, []string{"lib"}) || len(b.Native.Reused) != 3 {
		t.Fatal(b.Native)
	}
	_, mb, err := s.Snapshot(b.Snapshot)
	must(t, err)
	for _, v := range mb.Native.Targets {
		if (objects[v.Name] != v.Object) != (v.Name == "lib") {
			t.Fatalf("unexpected evidence change: %s", v.Name)
		}
	}
	for _, change := range []string{
		strings.Replace(body, "C = 1", "C = 2", 1),
		strings.Replace(body, "struct{}", "struct{ N int }", 1),
		strings.Replace(body, "return Item{}", "\nreturn Item{}", 1),
	} {
		write(t, dir, "lib/x.go", change)
		r := update(t, s, dir, opt)
		if !slices.Equal(r.Native.Recompiled, []string{"lib", "service", "ui"}) || !slices.Equal(r.Native.Reused, []string{"other"}) {
			t.Fatal(r.Native)
		}
	}
	last, err := s.head()
	must(t, err)
	write(t, dir, "lib/x.go", strings.Replace(body, "Read()", "Read(n int)", 1))
	if _, e := s.Index(t.Context(), dir, opt); e == nil {
		t.Fatal("accepted broken consumer")
	}
	if got, e := s.head(); e != nil || got != last {
		t.Fatal("published broken consumers", e)
	}
	write(t, dir, "lib/x.go", strings.Replace(body, "return C+1", "return missing", 1))
	if _, e := s.Index(t.Context(), dir, opt); e == nil {
		t.Fatal("accepted bad implementation")
	}
	if got, e := s.head(); e != nil || got != last {
		t.Fatal("published broken package", e)
	}
}

func TestGoDeclarations(t *testing.T) {
	const code = "package x\nconst answer=42\nvar seed=func()int{return 2}()\ntype Number interface{~int}\nfunc Read[T Number](v T)T{return v}\nfunc Done(){}"
	key := func(text string) string { k, e := goDeclarations("x.go", []byte(text)); must(t, e); return k }
	base := key(code)
	if key(strings.Replace(code, "return v", "return v+1", 1)) != base {
		t.Fatal("body changed public surface")
	}
	for _, edit := range [][2]string{{"42", "23"}, {"return 2", "return 3"}, {"~int", "~int32"}, {"return v", "\nreturn v"}, {"v T", "v, w T"}} {
		if key(strings.Replace(code, edit[0], edit[1], 1)) == base {
			t.Fatal(edit)
		}
	}
}

func TestNestedTSReplica(t *testing.T) {
	requireTS(t)
	s, dir := setup(t)
	const code = "export function api(){return 1}\nexport function outer(){\n const nested = () => api();\n return nested();\n}\n"
	write(t, dir, "x.ts", code)
	opt := compilerOptions(t, nativeTask{Name: "ts", Language: "typescript", Files: []string{"x.ts"}})
	a := update(t, s, dir, opt)
	if a.Native.LocalSymbols != 1 || a.Native.CallSites != 2 {
		t.Fatal(a.Native)
	}
	write(t, dir, "x.ts", "export function api(){return 1}\nexport function outer(){return api()}\n")
	b := update(t, s, dir, opt)
	if b.Native.LocalSymbols != 0 {
		t.Fatal(b.Native)
	}
	dest, _ := setup(t)
	_, err := s.Sync(t.Context(), dest, "")
	must(t, err)
	t.Setenv("PATH", "")
	must(t, dest.Verify(t.Context(), a.Snapshot, "", Options{}))
	who, err := dest.Query(t.Context(), a.Snapshot, "nested", "calls")
	must(t, err)
	if len(who.Declarations) != 1 || len(who.References) != 1 || who.References[0].To != who.Declarations[0].ID {
		t.Fatal(who)
	}
	checkBinding(t, dest, a.Snapshot, "api", who.Declarations[0].ID, "sym:x.ts::api")
	checkBinding(t, dest, b.Snapshot, "api", "sym:x.ts::outer", "sym:x.ts::api")
	_, old, err := dest.Snapshot(a.Snapshot)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dest.dir, old.Native.LocalObject), []byte("corrupt"), 0600))
	if dest.Verify(t.Context(), a.Snapshot, "", Options{}) == nil {
		t.Fatal("accepted damaged local table")
	}
	must(t, dest.Verify(t.Context(), b.Snapshot, "", Options{}))
}

func TestGroveUpgrade(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "x.go", "package x\nfunc Run(){}")
	a := update(t, s, dir, Options{})
	_, m, e := s.Snapshot(a.Snapshot)
	must(t, e)
	m.Engine = previousEngine
	m.Parent = a.Snapshot
	prev, e := s.publish(m, nil)
	must(t, e)
	b := update(t, s, dir, Options{Check: true})
	_, up, e := s.Snapshot(b.Snapshot)
	must(t, e)
	if b.Mode != "full" || b.Parsed != 1 || up.Parent != prev || up.Engine == previousEngine {
		t.Fatal(b)
	}
	must(t, s.Verify(t.Context(), prev, "", Options{}))
	if r := update(t, s, dir, Options{}); r.Mode != "reuse" {
		t.Fatal(r)
	}
}
