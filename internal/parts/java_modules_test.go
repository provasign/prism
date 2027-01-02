package parts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestModulePathEvidence(t *testing.T) {
	jdk := requireJava(t)
	s, dir := setup(t)
	const exports = "module library { exports api; }"
	const caller = "package client; public class Use {\n public int run(){ return api.Choice.value(); }\n}"
	write(t, dir, "lib/module-info.java", exports)
	write(t, dir, "lib/api/Choice.java", "package api; public class Choice {\n public static int value(){return 1;}\n}")
	write(t, dir, "app/module-info.java", "module consumer { requires library; }")
	write(t, dir, "app/client/Use.java", caller)
	m := javaExport{Version: 1, Targets: []javaTask{
		{Task: "app", Roots: []string{"app"}, Files: []string{"app/module-info.java", "app/client/Use.java"}, Classpath: []javaEntry{{Task: "lib", Module: true}}, Release: 17, JDK: jdk},
		{Task: "lib", Roots: []string{"lib"}, Files: []string{"lib/module-info.java", "lib/api/Choice.java"}, Release: 17, JDK: jdk, Flags: []string{"--module-version=1.0-SNAPSHOT"}},
	}}
	opt := Options{JavaContext: filepath.Join(t.TempDir(), "java.json")}
	writeJavaModel(t, opt.JavaContext, m)
	base := update(t, s, dir, opt)
	if base.Java.CallSites != 1 || base.Java.CoveredFiles != 4 {
		t.Fatal(base.Java)
	}
	refs := callers(t, s, base.Snapshot, "Choice.value")
	if len(refs) != 1 || refs[0].Source != "native" || !strings.Contains(refs[0].From, "app/client") {
		t.Fatal(refs)
	}
	write(t, dir, "app/client/Use.java", strings.Replace(caller, "return api", "return 1 + api", 1))
	edit := update(t, s, dir, opt)
	if !slices.Equal(edit.Java.Recompiled, []string{"app"}) || edit.Java.CallSites != 1 {
		t.Fatal(edit.Java)
	}
	reject := func() {
		t.Helper()
		if _, err := s.Index(t.Context(), dir, opt); err == nil {
			t.Fatal("invalid model or inaccessible method published")
		}
		id, _, err := s.Snapshot("")
		must(t, err)
		if id != edit.Snapshot {
			t.Fatal("previous revision displaced")
		}
	}
	// No Java method changed. Removing the export must invalidate the consumer.
	write(t, dir, "lib/module-info.java", "module library {}")
	reject()
	write(t, dir, "lib/module-info.java", exports)
	m.Targets[0].Classpath[0].Module = false
	writeJavaModel(t, opt.JavaContext, m)
	reject()
	m.Targets[0].Classpath[0].Module = true
	m.Targets[0].StripPreview = true
	writeJavaModel(t, opt.JavaContext, m)
	reject()
	m.Targets[0].StripPreview = false
	m.Targets[0].Flags = []string{"--module-path=/not-an-exported-input"}
	writeJavaModel(t, opt.JavaContext, m)
	reject()
	m.Targets[0].Flags = []string{"--add-modules=ALL-MODULE-PATH"}
	m.Targets[0].Files = m.Targets[0].Files[1:]
	must(t, os.Remove(filepath.Join(dir, "app/module-info.java")))
	writeJavaModel(t, opt.JavaContext, m)
	r := update(t, s, dir, opt)
	if r.Java.CallSites != 1 || r.Java.CoveredFiles != 3 {
		t.Fatal(r.Java)
	}
	must(t, s.Verify(t.Context(), r.Snapshot, dir, opt))
}
