package parts

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

func requireJava(t *testing.T) int {
	t.Helper()
	home := os.Getenv("JAVA_HOME")
	if home == "" {
		t.Skip("set JAVA_HOME to a JDK 17+ to exercise javac")
	}
	data, e := os.ReadFile(filepath.Join(home, "release"))
	must(t, e)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "JAVA_VERSION=") {
			f, _, _ := strings.Cut(strings.Trim(strings.TrimPrefix(line, "JAVA_VERSION="), "\""), ".")
			n, _, _ := strings.Cut(f, "-")
			v, err := strconv.Atoi(n)
			if err != nil || v < 17 {
				t.Skip("requires JDK 17+")
			}
			return v
		}
	}
	t.Fatal("unknown JDK version")
	return 0
}

func writeJavaModel(t *testing.T, path string, x javaExport) {
	t.Helper()
	data, e := json.Marshal(x)
	must(t, e)
	must(t, os.WriteFile(path, data, 0600))
}

func TestJavaCompilerPersistence(t *testing.T) {
	version := requireJava(t)
	s, dir := setup(t)
	ctx := t.Context()
	const lib = "lib/pkg/Choice.java"
	const app = "app/pkg/Client.java"
	const provider = "package pkg; public class Choice {\n public static final int N=1;\n public static int choose(Number n){return 1;}\n}"
	const client = "package pkg; public class Client {\n public int run(){return Choice.choose(Integer.valueOf(Choice.N));}\n}"
	write(t, dir, lib, provider)
	write(t, dir, app, client)
	model := javaExport{Version: 1, Targets: []javaTask{
		{Task: "app", Files: []string{app}, Roots: []string{"app"}, JDK: version, Release: 17, Classpath: []javaEntry{{Task: "lib"}}},
		{Task: "lib", Files: []string{lib}, Roots: []string{"lib"}, JDK: version, Release: 17},
	}}
	opt := Options{Modules: []string{"lib", "app"}}
	before := update(t, s, dir, opt)
	opt.JavaContext = filepath.Join(t.TempDir(), "model.json")
	writeJavaModel(t, opt.JavaContext, model)
	first := update(t, s, dir, opt)
	if first.Parsed != 0 || first.Mode != "rebind" || first.Snapshot == before.Snapshot || first.Java.CallSites != 1 || first.Java.CompiledFiles != 2 {
		t.Fatal(first)
	}
	replica, _ := setup(t)
	_, e := s.Sync(ctx, replica, "")
	must(t, e)
	must(t, replica.Verify(ctx, "", "", Options{}))
	ref := func(store *Store, id string) string {
		t.Helper()
		got := callers(t, store, id, "Choice.choose")
		if len(got) != 1 || got[0].Source != "native" {
			t.Fatalf("expected one compiler-selected overload: %+v", got)
		}
		return got[0].To
	}
	initial := ref(replica, "")
	db, e := Open(replica.dir)
	must(t, e)
	if r := update(t, db, dir, opt); r.Snapshot != first.Snapshot || r.Java.CompiledFiles != 0 {
		t.Fatal(r)
	}
	// Promoting a replica to a builder must work without any copied bytecode.
	if _, err := os.Stat(filepath.Join(db.dir, javaCacheDir)); !os.IsNotExist(err) {
		t.Fatal("replicated the local cache")
	}
	write(t, dir, app, strings.Replace(client, "return Choice", "return 1 + Choice", 1))
	r := update(t, db, dir, opt)
	if !slices.Equal(r.Java.Recompiled, []string{"app"}) || !slices.Equal(r.Java.Rematerialized, []string{"lib"}) || r.Java.RematerializedFiles != 1 || ref(db, "") != initial {
		t.Fatal(r)
	}
	write(t, dir, app, client)
	if r = update(t, db, dir, opt); r.Java.ClassCacheHits != 1 || r.Java.RematerializedFiles != 0 || ref(db, "") != initial {
		t.Fatal(r)
	}
	must(t, os.WriteFile(filepath.Join(db.dir, javaCacheDir, classArchive("lib")), []byte("bad"), 0600))
	write(t, dir, app, strings.Replace(client, "return Choice", "return 1 + Choice", 1))
	if r = update(t, db, dir, opt); r.Java.ClassCacheHits != 0 || r.Java.RematerializedFiles != 1 || ref(db, "") != initial {
		t.Fatal(r)
	}
	body := strings.Replace(provider, "return 1", "return 2", 1)
	write(t, dir, lib, body)
	r = update(t, db, dir, opt)
	if !slices.Equal(r.Java.Recompiled, []string{"lib"}) || len(r.LinksChanged) != 0 {
		t.Fatal(r)
	}
	write(t, dir, lib, strings.Replace(body, "N=1", "N=2", 1))
	if r = update(t, db, dir, opt); r.Java.CompiledFiles != 2 {
		t.Fatal("inlined constant must invalidate consumer", r)
	}
	added := strings.TrimSuffix(body, "}") + " public static int choose(Integer n){return 3;}\n}"
	write(t, dir, lib, added)
	opt.Check = true
	r = update(t, db, dir, opt)
	if !r.Checked || r.Parsed != 1 || r.Java.CompiledFiles != 2 || !slices.Contains(r.LinksChanged, "app") || ref(db, "") == initial || ref(db, first.Snapshot) != initial {
		t.Fatal(r)
	}
	opt.Check = false
	write(t, dir, lib, body)
	r = update(t, db, dir, opt)
	if ref(db, "") != initial || r.Java.CompiledFiles != 2 {
		t.Fatal(r)
	}
	must(t, db.Verify(ctx, "", dir, opt))
	expectFailure := func(o Options, fragment string) {
		t.Helper()
		_, err := db.Index(ctx, dir, o)
		if err == nil || !strings.Contains(err.Error(), fragment) {
			t.Fatalf("wanted %q got %v", fragment, err)
		}
		head, e := db.head()
		must(t, e)
		if head != r.Snapshot {
			t.Fatal("failure moved head")
		}
	}
	expectFailure(Options{}, "requires -java-context")
	write(t, dir, lib, "package pkg; public class Choice { broken }")
	expectFailure(opt, "compile lib")
	write(t, dir, lib, body)
	write(t, dir, "app/pkg/New.java", "package pkg; class New {}")
	expectFailure(opt, "unlisted Java source")
	must(t, os.Remove(filepath.Join(dir, "app/pkg/New.java")))
	model.Targets[1].Classpath = []javaEntry{{Task: "app"}}
	writeJavaModel(t, opt.JavaContext, model)
	expectFailure(opt, "cycle")
	model.Targets[1].Classpath = nil
	model.Inputs = map[string]string{"settings.gradle": digest([]byte("old"))}
	writeJavaModel(t, opt.JavaContext, model)
	expectFailure(opt, "re-export")
	model.Inputs = nil
	writeJavaModel(t, opt.JavaContext, model)
	_, m, e := db.Snapshot("")
	must(t, e)
	must(t, os.WriteFile(filepath.Join(db.dir, m.Java.Targets[0].Object), []byte("corrupt"), 0600))
	expectFailure(opt, "corrupt")
	if e = db.Verify(ctx, "", "", opt); e == nil {
		t.Fatal("corrupt compiler cache accepted")
	}
}

func TestJavaClasspathOrder(t *testing.T) {
	version := requireJava(t)
	db, dir := setup(t)
	var model javaExport
	model.Version = 1
	for _, name := range []string{"a", "b"} {
		file := name + "/pkg/Util.java"
		write(t, dir, file, "package pkg; public class Util {\n public static int get(){return 1;}\n}")
		model.Targets = append(model.Targets, javaTask{Task: name, JDK: version, Release: 17, Files: []string{file}, Roots: []string{name}})
	}
	write(t, dir, "c/app/C.java", "package app; public class C {\n int work(){return pkg.Util.get();}\n}")
	model.Targets = append(model.Targets, javaTask{Task: "c", JDK: version, Release: 17, Files: []string{"c/app/C.java"}, Roots: []string{"c"}, Classpath: []javaEntry{{Task: "a"}, {Task: "b"}}})
	opt := Options{JavaContext: filepath.Join(t.TempDir(), "model.json"), Modules: []string{"a", "b", "c"}}
	for _, owner := range []string{"a", "b"} {
		writeJavaModel(t, opt.JavaContext, model)
		r := update(t, db, dir, opt)
		refs := callers(t, db, "", "Util.get")
		if len(refs) != 1 || refs[0].Source != "native" || !strings.Contains(refs[0].To, owner+"/pkg/Util.java") {
			t.Fatalf("classpath order selected wrong target: %+v", refs)
		}
		if owner == "b" && (r.Parsed != 0 || r.Java.CompiledFiles != 1 || r.Mode != "rebind" || !slices.Equal(r.LinksChanged, []string{"c"})) {
			t.Fatal(r)
		}
		slices.Reverse(model.Targets[2].Classpath)
	}
}

func TestJavaJarChangesInvalidate(t *testing.T) {
	version := requireJava(t)
	s, dir := setup(t)
	jar := filepath.Join(t.TempDir(), "dep.jar")
	opt := Options{JavaContext: filepath.Join(t.TempDir(), "model.json")}
	file := "a/A.java"
	write(t, dir, file, "class A {}")
	writeJavaModel(t, opt.JavaContext, javaExport{Version: 1, Targets: []javaTask{{Task: "a", JDK: version, Release: 17, Files: []string{file}, Roots: []string{"a"}, Classpath: []javaEntry{{Jar: jar}}}}})
	for i := range 2 {
		f, e := os.Create(jar)
		must(t, e)
		z := zip.NewWriter(f)
		_, e = z.Create("resource-" + strconv.Itoa(i))
		must(t, e)
		must(t, z.Close())
		must(t, f.Close())
		r := update(t, s, dir, opt)
		if r.Java.CompiledFiles != 1 || r.Parsed != 1-i {
			t.Fatal(r)
		}
	}
}

func TestJavaPartialOverlap(t *testing.T) {
	// Two sites share one structural edge. Replacing one must preserve the
	// unresolved site's location and evidence on the original candidate.
	_, dir := setup(t)
	write(t, dir, "One.java", "class One {\n int go(){return 1;}\n int old(){return 2;}\n int exact(){return 3;}\n}")
	inv, err := scan(t.Context(), dir, Options{})
	must(t, err)
	base, err := build(t.Context(), dir, inv, nil, Options{}, new(Result))
	must(t, err)
	ids := map[string]string{}
	part := inv.Files[0].Part
	u := base[part]
	for _, sym := range u.Files[0].Symbols {
		ids[sym.Name] = token(sym)
	}
	u.Links = []backend.Edge{{Type: "calls", From: ids["go"], To: ids["old"], Lines: "2:9,2:16", Source: "astkit"}}
	out := &javaOutput{Facts: []byte("D\tOne.java\t2:2\tgo\tgo\nD\tOne.java\t4:2\texact\texact\nC\tgo\t2:9\texact\t-1\n")}
	merged, e := linkJava(base, map[string]*javaOutput{"main": out}, new(JavaSnapshot))
	must(t, e)
	got := merged[part].Links
	if len(got) != 2 || got[0].To != ids["exact"] || got[0].Source != "native" || got[0].Lines != "2:9" || got[1].To != ids["old"] || got[1].Lines != "2:16" || u.Links[0].Lines != "2:9,2:16" {
		t.Fatal(got)
	}
}

func TestJavaImplicitJarClasspath(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "unexpected.jar")
	f, e := os.Create(jar)
	must(t, e)
	z := zip.NewWriter(f)
	m, e := z.Create("META-INF/MANIFEST.MF")
	must(t, e)
	_, e = m.Write([]byte("Manifest-Version: 1.0\r\nClass-Path: hidden.jar\r\n\r\n"))
	must(t, e)
	must(t, z.Close())
	must(t, f.Close())
	if _, e = jarDigest(jar); e == nil || !strings.Contains(e.Error(), "Class-Path") {
		t.Fatal(e)
	}
}

func TestJavaCancelBeforeCompilation(t *testing.T) {
	db, dir := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := db.Index(ctx, dir, Options{JavaContext: "no-such-context"}); e == nil {
		t.Fatal("cancelled update published")
	}
	if id, _ := db.head(); id != "" {
		t.Fatal(id)
	}
}
