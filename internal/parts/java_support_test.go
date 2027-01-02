package parts

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func buildSupportFixture(t *testing.T, value string) *javaSupport {
	t.Helper()
	work := t.TempDir()
	write(t, work, "Hidden.java", `package api; public class Hidden{
 public static final String CODE="`+value+`";
 public static class Nested { public static int readHidden(){return 3;} }
 }`)
	cmd := exec.CommandContext(t.Context(), filepath.Join(os.Getenv("JAVA_HOME"), "bin", "javac"), "-proc:none", "--release", "17", "-d", work, filepath.Join(work, "Hidden.java"))
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, file := range []string{"api/Hidden.class", "api/Hidden$Nested.class", "api/Unrelated.class"} {
		entry, e := z.Create(file)
		must(t, e)
		b := []byte("not a valid class")
		if !strings.Contains(file, "Unrelated") {
			b, e = os.ReadFile(filepath.Join(work, file))
			must(t, e)
		}
		_, e = entry.Write(b)
		must(t, e)
	}
	must(t, z.Close())
	p := filepath.Join(work, "trusted.jar")
	must(t, os.WriteFile(p, buf.Bytes(), 0600))
	return &javaSupport{Jar: p, SHA256: digest(buf.Bytes())}
}

func TestBinarySupportIsolation(t *testing.T) {
	jdk := requireJava(t)
	const marker = "PrivateFixtureNeverCopy57"
	pin := buildSupportFixture(t, marker)
	for _, modular := range []bool{false, true} {
		name := "classpath"
		if modular {
			name = "modules"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db, dir := setup(t)
			replica, _ := setup(t)
			const hidden = "lib/api/Hidden.java"
			const lib = "lib/api/Choice.java"
			const app = "app/client/Use.java"
			const caller = "package client; public class Use {\n public static final String COPY=api.Hidden.CODE;\n public int run(){return api.Choice.value()+api.Hidden.Nested.readHidden();}\n}"
			write(t, dir, hidden, "// password: "+marker+"\n deliberately invalid Java")
			write(t, dir, lib, "package api; public class Choice {\n public static int value(){return Hidden.Nested.readHidden();}\n}")
			write(t, dir, app, caller)
			model := javaExport{Version: 1, Targets: []javaTask{
				{Task: "app", Roots: []string{"app"}, Files: []string{app}, Classpath: []javaEntry{{Task: "lib", Module: modular}}, Release: 17, JDK: jdk},
				{Task: "lib", Roots: []string{"lib"}, Files: []string{lib, hidden}, Release: 17, JDK: jdk, BinarySupport: pin},
			}}
			if modular {
				write(t, dir, "lib/module-info.java", "module library { exports api; }")
				write(t, dir, "app/module-info.java", "module consumer { requires library; }")
				for i, task := range model.Targets {
					model.Targets[i].Files = append(task.Files, task.Task+"/module-info.java")
				}
			}
			opt := Options{JavaContext: filepath.Join(t.TempDir(), "context.json"), Resolver: true}
			writeJavaModel(t, opt.JavaContext, model)
			a := update(t, db, dir, opt)
			if a.Java.SupportTasks != 2 || a.Java.CoveredFiles != a.Files || a.Java.CallSites != 1 || a.Java.UnmappedSites != 0 || a.Java.ExcludedTasks != 0 {
				t.Fatal(a.Java)
			}
			if r := update(t, db, dir, opt); r.Mode != "reuse" || len(r.Java.Rematerialized) != 0 || r.Java.SupportTasks != 2 {
				t.Fatal(r)
			}
			_, err := db.Checkpoint(ctx, replica, "")
			must(t, err)
			// The consumer really does inline the marker. It must be present
			// locally for this to be a meaningful check of the upload boundary.
			raw, err := os.ReadFile(filepath.Join(db.dir, javaCacheDir, classArchive("app")))
			must(t, err)
			if !bytes.Contains(raw, []byte(marker)) {
				t.Fatal("fixture constant missing from local consumer bytecode")
			}
			write(t, dir, app, strings.Replace(caller, "return api", "return 1 + api", 1))
			b := update(t, db, dir, opt)
			if !slices.Equal(b.Java.Recompiled, []string{"app"}) || b.Java.ClassCacheHits != 1 || b.Java.RematerializedFiles != 0 {
				t.Fatal(b.Java)
			}
			_, err = db.Sync(ctx, replica, "")
			must(t, err)
			must(t, replica.Verify(ctx, "", dir, opt))
			for _, s := range []*Store{db, replica} {
				_, m, e := s.Snapshot("")
				must(t, e)
				for _, target := range m.Java.Targets {
					out, e := s.javaObject(target)
					must(t, e)
					if bytes.Contains(out.Facts, []byte("readHidden")) || bytes.Contains(out.Facts, []byte(hidden)) {
						t.Fatal("persisted support data")
					}
				}
				hits, e := s.Search(ctx, "", marker, "", 5)
				must(t, e)
				if len(hits.Matches) != 0 {
					t.Fatal("search leaked value")
				}
				entries, e := os.ReadDir(s.dir)
				must(t, e)
				for _, entry := range entries {
					if entry.IsDir() {
						if s == replica {
							t.Fatal("unexpected directory on replica", entry.Name())
						}
						continue
					}
					raw, e := os.ReadFile(filepath.Join(s.dir, entry.Name()))
					must(t, e)
					r := flate.NewReader(bytes.NewReader(raw))
					data, _ := io.ReadAll(io.LimitReader(r, 4<<20))
					r.Close()
					if bytes.Contains(raw, []byte(marker)) || bytes.Contains(data, []byte(marker)) || bytes.Contains(data, []byte("\xca\xfe\xba\xbe")) {
						t.Fatal("copied fixture into store")
					}
				}
			}
			bad := *pin
			bad.SHA256 = strings.Repeat("0", 64)
			model.Targets[1].BinarySupport = &bad
			writeJavaModel(t, opt.JavaContext, model)
			if _, err := db.Index(ctx, dir, opt); err == nil {
				t.Fatal("invalid support digest reused")
			}
			if id, _ := db.head(); id != b.Snapshot {
				t.Fatal("moved head on bad pin")
			}
			model.Targets[1].BinarySupport = pin
			writeJavaModel(t, opt.JavaContext, model)
			write(t, dir, lib, "package api; public class Choice {\n public static int value(){return Hidden.Nested.readHidden()+1;}\n}")
			if r := update(t, db, dir, opt); !slices.Equal(r.Java.Recompiled, []string{"lib"}) || !slices.Equal(r.Java.Reused, []string{"app"}) {
				t.Fatal("body edit invalidated client", r.Java)
			}
			model.Targets[1].BinarySupport = buildSupportFixture(t, "OtherFixture")
			writeJavaModel(t, opt.JavaContext, model)
			if r := update(t, db, dir, opt); len(r.Java.Recompiled) != 2 {
				t.Fatal("stale consumer", r.Java)
			}
			must(t, os.Rename(pin.Jar, pin.Jar+".offline"))
			defer os.Rename(pin.Jar+".offline", pin.Jar)
			must(t, replica.Verify(ctx, a.Snapshot, "", Options{}))
			if refs := callers(t, replica, "", "Choice.value"); len(refs) != 1 || refs[0].Source != "native" {
				t.Fatal(refs)
			}
		})
	}
}

func TestSupportClassSelection(t *testing.T) {
	requireJava(t)
	pin := buildSupportFixture(t, "Fixture")
	dst := t.TempDir()
	if err := pin.visit(map[string]bool{"api/Missing": true}, ""); err == nil {
		t.Fatal("missing binary accepted")
	}
	must(t, pin.visit(map[string]bool{"api/Hidden": true}, dst))
	for _, file := range []string{"api/Hidden.class", "api/Hidden$Nested.class"} {
		if _, err := os.Stat(filepath.Join(dst, file)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "api/Unrelated.class")); !os.IsNotExist(err) {
		t.Fatal("copied unrelated class")
	}
	must(t, os.WriteFile(pin.Jar, []byte("changed"), 0600))
	if err := pin.visit(map[string]bool{"api/Hidden": true}, t.TempDir()); err == nil {
		t.Fatal("replaced binary accepted")
	}
}
