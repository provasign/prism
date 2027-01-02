package parts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Run the two validation paths on the same bytes before accepting anything.
// Explicitly invoke the incremental check so fallback cannot mask a missing case.
func compareAdmission(t *testing.T, dest, upload *Store, want bool) {
	t.Helper()
	db, rules, err := dest.authorize("demo", true)
	must(t, err)
	b, err := os.ReadFile(filepath.Join(upload.dir, "PUBLICATION"))
	must(t, err)
	var p publication
	must(t, json.Unmarshal(b, &p))
	old, reuse, err := db.inventory(p.Parent, "demo", rules.id)
	must(t, err)
	prior := db.validationFor(p.Parent)
	if prior == nil {
		t.Fatal("missing accepted validation index")
	}
	view := &publicationView{pin: p.Snapshot, checking: true, base: db, rules: rules, reuse: reuse, priorText: map[string]Part{}, javaTasks: map[string]bool{}}
	for _, part := range old.Parts {
		view.priorText[part.Name] = part
	}
	s := &Store{dir: upload.dir, view: view}
	// Exercise the receiver's deferred routes. Verify independently opens
	// the complete snapshot, including every external mask.
	m, _, err := s.inventory(p.Snapshot, "demo", rules.id)
	must(t, err)
	must(t, checkPartDirectory(m))
	if m.Java != nil {
		for _, task := range m.Java.Targets {
			view.javaTasks[task.Task] = true
		}
	}
	next := db.validationFor(p.Parent)
	next.Snapshot = p.Snapshot
	d := deltaCheck{ctx: t.Context(), jobs: 3, old: newRevision(db, old, prior), next: newRevision(s, m, next)}
	delta := d.check()
	view.priorText = nil
	full := s.Verify(t.Context(), p.Snapshot, "", Options{Jobs: 3})
	if delta == fullValidation || (delta == nil) != want || (full == nil) != want {
		t.Fatalf("expected acceptance %v, delta %v, complete %v", want, delta, full)
	}
	_, err = dest.Receive(t.Context(), upload.dir, "demo", 3)
	if (err == nil) != want {
		t.Fatalf("receive: %v, expected acceptance %v", err, want)
	}
	id, err := db.head()
	must(t, err)
	if want && id != p.Snapshot || !want && id != p.Parent {
		t.Fatal("incorrect accepted pointer")
	}
	if db.validationFor(id) == nil {
		t.Fatal("wrong cache generation")
	}
}

func seedReceiver(t *testing.T, s *Store) (*Store, string) {
	t.Helper()
	dest := newReceiver(t, "demo", "")
	upload, tr := staged(t, s, "demo", "", "")
	_, err := dest.Receive(t.Context(), upload.dir, "demo", 3)
	must(t, err)
	return dest, tr.Snapshot
}

func TestDeltaProviderRemoval(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "lib/target.py", "def unique_callee(): return 1\n")
	write(t, dir, "app/use.py", "from lib.target import unique_callee\ndef use(): return unique_callee()\n")
	write(t, dir, "other/n.py", "def number(): return 1\n")
	opt := Options{Modules: []string{"lib", "app", "other"}}
	update(t, s, dir, opt)
	dest, base := seedReceiver(t, s)
	write(t, dir, "other/n.py", "def number(): return 2\n")
	update(t, s, dir, opt)
	damaged, tr := staged(t, s, "demo", "", base)
	rewriteStage(t, damaged, tr.Snapshot, func(m *Manifest) {
		m.Parts = slices.DeleteFunc(m.Parts, func(p Part) bool { return p.Name == "lib" })
	})
	compareAdmission(t, dest, damaged, false)
	ok, tr := staged(t, s, "demo", "", base)
	compareAdmission(t, dest, ok, true)
	write(t, dir, "app/use.py", "def use(): return 3\n")
	write(t, dir, "lib/target.py", "def replacement(): return 4\n")
	update(t, s, dir, opt)
	ok, _ = staged(t, s, "demo", "", tr.Snapshot)
	compareAdmission(t, dest, ok, true)
}

func TestDeltaIntegrityAndFallback(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "docs/first.md", "A short document\n")
	write(t, dir, "src/work.py", "def work(): pass\n")
	update(t, s, dir, Options{})
	dest, base := seedReceiver(t, s)
	write(t, dir, "src/work.py", "def work(): return 2\n")
	update(t, s, dir, Options{})
	upload, tr := staged(t, s, "demo", "", base)
	db, _, err := dest.authorize("demo", true)
	must(t, err)
	reader, err := dest.Published(t.Context(), "demo", base)
	must(t, err)
	_, m, err := reader.Snapshot("")
	must(t, err)
	for _, key := range []string{m.Parts[0].Text, m.Parts[0].Facts, m.Parts[0].Links, m.Parts[0].Grams} {
		b, err := db.read(key)
		must(t, err)
		must(t, db.atomic("public-"+key, []byte("corrupt")))
		if _, err = dest.Receive(t.Context(), upload.dir, "demo", 2); err == nil {
			t.Fatal("accepted corrupt parent object")
		}
		must(t, db.atomic("public-"+key, b))
	}
	id, err := db.head()
	must(t, err)
	if id != base {
		t.Fatal("head moved")
	}
	must(t, db.atomic(validationFile, []byte("torn metadata")))
	if db.validationFor(base) != nil {
		t.Fatal("trusted corrupt cache")
	}
	_, err = dest.Receive(t.Context(), upload.dir, "demo", 2)
	must(t, err)
	if db.validationFor(tr.Snapshot) == nil || db.validationFor(base) != nil {
		t.Fatal("fallback failed to repair summary")
	}
	// A retry has valid upload bytes. The installed copy must still be intact.
	original, err := db.read(tr.Snapshot)
	must(t, err)
	must(t, db.atomic("public-"+tr.Snapshot, []byte("corrupt installed root")))
	if _, err = dest.Receive(t.Context(), upload.dir, "demo", 2); err == nil {
		t.Fatal("acknowledged corrupt accepted copy")
	}
	must(t, db.atomic("public-"+tr.Snapshot, original))
	retry, err := dest.Receive(t.Context(), upload.dir, "demo", 2)
	must(t, err)
	if retry.Revisions != 0 || retry.Snapshot != tr.Snapshot {
		t.Fatal(retry)
	}
}

func TestDeltaNative(t *testing.T) {
	s, dir := setup(t)
	opt := compilerOptions(t, nativeTask{Name: "app", Language: "go", Package: "example.test/app", Files: []string{"main.go"}})
	write(t, dir, "main.go", "package app\nfunc First(){}\nfunc Second(){}\nfunc Use(){First()}\n")
	update(t, s, dir, opt)
	dest, base := seedReceiver(t, s)
	write(t, dir, "main.go", "package app\nfunc First(){}\nfunc Second(){}\nfunc Use(){Second()}\n")
	update(t, s, dir, opt)
	bad, tr := staged(t, s, "demo", "", base)
	rewriteStage(t, bad, tr.Snapshot, func(m *Manifest) { m.Native.CallSites++ })
	compareAdmission(t, dest, bad, false)
	ok, _ := staged(t, s, "demo", "", base)
	compareAdmission(t, dest, ok, true)
}

func TestDeltaJavaRemap(t *testing.T) {
	version := requireJava(t)
	s, dir := setup(t)
	model := javaExport{Version: 1}
	for _, name := range []string{"a", "b"} {
		file := name + "/pkg/Util.java"
		write(t, dir, file, "package pkg; public class Util {\n public static int get(){return 1;}\n}")
		model.Targets = append(model.Targets, javaTask{Task: name, JDK: version, Release: 17, Files: []string{file}, Roots: []string{name}})
	}
	const path = "c/app/C.java"
	write(t, dir, path, "package app; public class C {\n int work(){return pkg.Util.get();}\n}")
	model.Targets = append(model.Targets, javaTask{Task: "c", JDK: version, Release: 17, Files: []string{path}, Roots: []string{"c"}, Classpath: []javaEntry{{Task: "a"}, {Task: "b"}}})
	opt := Options{JavaContext: filepath.Join(t.TempDir(), "model.json"), Modules: []string{"a", "b", "c"}}
	writeJavaModel(t, opt.JavaContext, model)
	update(t, s, dir, opt)
	dest, base := seedReceiver(t, s)
	slices.Reverse(model.Targets[2].Classpath)
	writeJavaModel(t, opt.JavaContext, model)
	update(t, s, dir, opt)
	bad, tr := staged(t, s, "demo", "", base)
	rewriteStage(t, bad, tr.Snapshot, func(m *Manifest) { m.Java.MatchedMethods++ })
	compareAdmission(t, dest, bad, false)
	ok, tr := staged(t, s, "demo", "", base)
	compareAdmission(t, dest, ok, true)
	db, err := dest.Published(t.Context(), "demo", "")
	must(t, err)
	refs := callers(t, db, "", "Util.get")
	if len(refs) != 1 || !strings.Contains(refs[0].To, "b/pkg/Util.java") {
		t.Fatal(refs)
	}
	write(t, dir, path, "package app; public class C {\n int work(){return 0;}\n}")
	update(t, s, dir, opt)
	ok, _ = staged(t, s, "demo", "", tr.Snapshot)
	compareAdmission(t, dest, ok, true)
}
