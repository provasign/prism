package parts

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchReplicaLifecycle(t *testing.T) {
	ctx := t.Context()
	s, dir := setup(t)
	dest, _ := setup(t)
	opt := Options{Check: true, Resolver: true}
	write(t, dir, "docs/readme.md", "αβ\r\nπ PepperMint\nPepperMint\n")
	write(t, dir, "docs-old/ref.rst", "PepperMint\n")
	write(t, dir, "app/lib.go", "package app\n// PepperMint\nfunc Public(){}\n")
	write(t, dir, "api/build.gradle", "// PepperMint\n")
	write(t, dir, "api/data.properties", "flavor=PepperMint\n")
	write(t, dir, "app/go.mod", "module example.org/PepperMint\n")
	a := update(t, s, dir, opt)
	if a.Files != 6 || len(a.TextChanged) != 4 {
		t.Fatal(a)
	}
	_, err := s.Checkpoint(ctx, dest, "")
	must(t, err)
	write(t, dir, "docs/readme.md", "Lemon\n")
	b := update(t, s, dir, opt)
	if b.Parsed != 1 || len(b.TextChanged) != 1 || b.TextChanged[0] != "docs" {
		t.Fatal(b)
	}
	_, err = s.Sync(ctx, dest, "")
	must(t, err)
	must(t, dest.Verify(ctx, "", dir, opt))
	must(t, os.Rename(dir, dir+"-offline"))
	t.Cleanup(func() { _ = os.Rename(dir+"-offline", dir) })
	for _, tc := range []struct {
		id, term, path string
		limit, n       int
		cut            bool
	}{
		{a.Snapshot, "PepperMint", "", 20, 7, false},
		{a.Snapshot, "Pe", "docs", 1, 1, true},
		{a.Snapshot, "PepperMint", "docs/", 2, 2, false},
		{"", "PepperMint", "", 20, 5, false},
		{"", "PepperMint", "docs", 20, 0, false},
		{"", "Lemon", "docs/readme.md", 20, 1, false},
		{"", "L", "docs", 20, 1, false},
		{"", "lemon", "docs", 20, 0, false},
		{"", "// PepperMint", "app", 20, 1, false},
	} {
		got, e := dest.Search(ctx, tc.id, tc.term, tc.path, tc.limit)
		must(t, e)
		if len(got.Matches) != tc.n || got.Truncated != tc.cut {
			t.Fatalf("%+v got %+v", tc, got)
		}
		if tc.cut && (got.Matches[0].Line != 2 || got.Matches[0].Column != 4 || got.Matches[0].Excerpt != "π PepperMint") {
			t.Fatal(got)
		}
	}
	miss, e := dest.Search(ctx, "", "NotInAnyTextIndex123456789", "", 5)
	must(t, e)
	if miss.PacksRead != 0 {
		t.Fatal(miss)
	}
	for _, bad := range []string{"", "x\ny", "\x00"} {
		if _, e := dest.Search(ctx, "", bad, "", 3); e == nil {
			t.Fatal("accepted invalid query")
		}
	}
	if _, e := dest.Search(ctx, "", "x", "../", 3); e == nil {
		t.Fatal("accepted traversal")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := dest.Search(canceled, "", "x", "", 3); e == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestExcludeBeforeStorage(t *testing.T) {
	s, dir := setup(t)
	dest, _ := setup(t)
	ctx := t.Context()
	const marker = "PrivateFixtureNeverPublish"
	write(t, dir, ".prismignore", "staff/\nreports/*.txt\n*.internal.md\n")
	write(t, dir, "public/readme.md", "public overview\n")
	for _, name := range []string{"staff/a.go", "reports/t.txt", "notes.internal.md", ".env.production", "credentials.json", "secrets/keys.md", "id_ed25519", "nested/.ssh/test.md", ".aws/config.md", "nested/.env.staging.json", "auth.json", "private-key.txt", "file.key", "private.pem", "acct/PII.csv", "confidential/plan.md"} {
		write(t, dir, name, marker)
	}
	for name, body := range map[string]string{
		"one.go":            "package main\nconst apiKey = \"" + marker + "\"",
		"two.json":          "{\"password\":\"" + marker + "\"}",
		"three.yaml":        "kind: Secret\ndata: " + marker,
		"four.md":           "-----BEGIN RSA PRIVATE KEY-----\n" + marker,
		"five.txt":          "https://user:" + marker + "@example.invalid",
		"six.txt":           "Bearer " + marker,
		"seven.txt":         "ghp_" + marker,
		"eight.txt":         "AKIA" + "ABCDEFGHIJKLMNOP " + marker,
		"nine.txt":          "123-45-6789 " + marker,
		"ten.txt":           "4111 1111 1111 1111 " + marker,
		"eleven.properties": "db.password=" + marker,
		"twelve.md":         "\x89PNG\x00" + marker,
		"thirteen.xml":      "<token>" + marker + "</token>",
	} {
		write(t, dir, name, body)
	}
	must(t, os.Symlink("staff/a.go", filepath.Join(dir, "alias.go")))
	opt := Options{Resolver: true, Check: true}
	a := update(t, s, dir, opt)
	if a.Files != 1 || a.Parsed != 1 || a.Excluded == 0 {
		t.Fatalf("unexpected screened inventory %+v", a)
	}
	if b := update(t, s, dir, Options{}); b.Mode != "reuse" {
		t.Fatal(b)
	}
	_, e := s.Sync(ctx, dest, "")
	must(t, e)
	for _, db := range []*Store{s, dest} {
		must(t, db.Verify(ctx, "", dir, opt))
		result, e := db.Search(ctx, "", marker, "", 20)
		must(t, e)
		if len(result.Matches) > 0 {
			t.Fatal("found excluded content")
		}
		entries, e := os.ReadDir(db.dir)
		must(t, e)
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			raw, e := os.ReadFile(filepath.Join(db.dir, entry.Name()))
			must(t, e)
			for _, offset := range []int{0, 64} {
				if len(raw) <= offset {
					continue
				}
				reader := flate.NewReader(bytes.NewReader(raw[offset:]))
				decoded, _ := io.ReadAll(io.LimitReader(reader, 8<<20))
				reader.Close()
				if bytes.Contains(raw, []byte(marker)) || bytes.Contains(decoded, []byte(marker)) {
					t.Fatal("leaked fixture into store", entry.Name())
				}
			}
		}
	}
}

func TestExclusionChangeAndRemoval(t *testing.T) {
	ctx := t.Context()
	s, dir := setup(t)
	opt := Options{Resolver: true}
	write(t, dir, "docs/a.md", "initial-safe\n")
	write(t, dir, "docs/b.md", "public-doc\n")
	a := update(t, s, dir, opt)
	write(t, dir, "docs/a.md", "api_key: fixture-value\n")
	b := update(t, s, dir, opt)
	if b.Files != 1 || b.Deleted != 1 || a.Snapshot == b.Snapshot {
		t.Fatal(b)
	}
	oldCopy, _ := setup(t)
	if _, err := s.Checkpoint(ctx, oldCopy, b.Snapshot); err != nil {
		t.Fatal(err)
	}
	write(t, dir, ".prismignore", "docs/\n")
	update(t, s, dir, opt)
	if _, err := s.Sync(ctx, oldCopy, ""); err == nil {
		t.Fatal("updated replica with incompatible policy")
	}
	dest, _ := setup(t)
	if _, e := s.Sync(ctx, dest, ""); e == nil {
		t.Fatal("synced history from a different policy")
	}
	_, e := s.Checkpoint(ctx, dest, "")
	must(t, e)
	got, e := dest.Search(ctx, "", "public-doc", "", 5)
	must(t, e)
	if len(got.Matches) != 0 {
		t.Fatal("replicated excluded file")
	}
	write(t, dir, ".prismignore", "[invalid\n")
	if _, e := s.Index(ctx, dir, opt); e == nil {
		t.Fatal("accepted malformed policy")
	}
}

func TestJavaScreenedDependency(t *testing.T) {
	version := requireJava(t)
	s, dir := setup(t)
	opt := Options{JavaContext: filepath.Join(t.TempDir(), "model.json"), Check: true, Resolver: true}
	var tasks []javaTask
	for _, name := range []string{"Client", "Lib", "Other"} {
		file := name + "/" + name + ".java"
		write(t, dir, file, "public class "+name+" {}")
		tasks = append(tasks, javaTask{Task: name, Files: []string{file}, Roots: []string{name}, Release: 17, JDK: version})
	}
	tasks[0].Classpath = []javaEntry{{Task: "Lib"}}
	writeJavaModel(t, opt.JavaContext, javaExport{Version: 1, Targets: tasks})
	first := update(t, s, dir, opt)
	if first.Java.CoveredFiles != 3 {
		t.Fatal(first.Java)
	}
	write(t, dir, "Lib/Lib.java", `public class Lib { String password = "fixture-value"; }`)
	after := update(t, s, dir, opt)
	if after.Java.ExcludedTasks != 2 || after.Java.CoveredFiles != 1 || after.Files != 2 {
		t.Fatal(after.Java)
	}
	if r := update(t, s, dir, opt); r.Mode != "reuse" || r.Java.ExcludedTasks != 2 {
		t.Fatal(r)
	}
	_, m, e := s.Snapshot("")
	must(t, e)
	if len(m.Java.Targets) != 1 || m.Java.Targets[0].Task != "Other" {
		t.Fatal(m.Java)
	}
	write(t, dir, "Lib/Lib.java", "public class Lib {}")
	if r := update(t, s, dir, opt); r.Java.CoveredFiles != 3 || r.Java.ExcludedTasks != 0 {
		t.Fatal(r.Java)
	}
}

func TestScreenAdditionalCompilerInputs(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".prismignore", "finance/\n")
	write(t, dir, "finance/n.h", "int excluded;")
	write(t, dir, "input.h", `const char *password="fixture";`)
	write(t, dir, "valid.h", "int token = 5;")
	root, e := os.OpenRoot(dir)
	must(t, e)
	defer root.Close()
	for _, file := range []string{"finance/n.h", "input.h"} {
		if _, err := screenedInput(root, file); err == nil {
			t.Fatal("accepted unsafe compiler input")
		}
	}
	if _, err := screenedInput(root, "valid.h"); err != nil {
		t.Fatal(err)
	}
}

func TestIgnorePathsAndScreening(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".prismignore", "# Local material\n**/hr/private.txt\nsource/raw/**\n*.restricted.md\n")
	root, e := os.OpenRoot(dir)
	must(t, e)
	defer root.Close()
	rules, e := readExclusions(root)
	must(t, e)
	for _, name := range []string{"HR/Private.txt", "finance/HR/private.txt", "source/raw", "cases/a.RESTRICTED.md", "nested/.env.local"} {
		if !rules.deny(name, false) {
			t.Fatal("rule missed", name)
		}
	}
	if rules.deny("hr/public.txt", false) {
		t.Fatal("unrelated file excluded")
	}
	if unsafeContent("Parser.java", []byte("Token token = parser.nextToken();")) {
		t.Fatal("parser variable flagged as secret")
	}
}

func TestTextIntegrity(t *testing.T) {
	ctx := t.Context()
	for _, item := range []string{"text", "grams", "legacy"} {
		s, dir := setup(t)
		write(t, dir, "readme.md", "sample text")
		update(t, s, dir, Options{})
		_, m, e := s.Snapshot("")
		must(t, e)
		if item == "legacy" {
			m.Format = 2
			b, e := json.Marshal(m)
			must(t, e)
			id, e := s.put(b)
			must(t, e)
			must(t, s.atomic("CURRENT", []byte(id+"\n")))
			if _, e = s.Index(ctx, dir, Options{}); e == nil {
				t.Fatal("reused unscreened store")
			}
		} else {
			id := m.Parts[0].Text
			if item == "grams" {
				id = m.Parts[0].Grams
			}
			must(t, os.WriteFile(filepath.Join(s.dir, id), []byte("damaged"), 0600))
		}
		if _, e = s.Search(ctx, "", "sample", "", 10); e == nil {
			t.Fatal("searched damaged " + item)
		}
		if e = s.Verify(ctx, "", "", Options{}); e == nil {
			t.Fatal("verified damaged " + item)
		}
		dest, _ := setup(t)
		if _, e = s.Checkpoint(ctx, dest, ""); e == nil {
			t.Fatal("copied damaged " + item)
		}
		if id, e := dest.head(); e != nil || strings.TrimSpace(id) != "" {
			t.Fatal("published damaged data")
		}
	}
}

func TestSearchScopesWithBucketSuffixes(t *testing.T) {
	for _, buckets := range []int{0, 17} {
		s, dir := setup(t)
		for _, file := range []string{"tasks#1/README.asciidoc", "tasks#1/nested/build.gradle", "tasks#1/nested/read.mdx", "other/doc.md"} {
			write(t, dir, file, "one search term\n")
		}
		update(t, s, dir, Options{Check: true, Buckets: buckets})
		for path, want := range map[string]int{"tasks#1": 3, "tasks#1/nested": 2, "tasks#1/README.asciidoc": 1, "tasks": 0, "": 4} {
			got, e := s.Search(t.Context(), "", "one search", path, 10)
			must(t, e)
			if len(got.Matches) != want {
				t.Fatalf("scope %q buckets %d, got %+v", path, buckets, got)
			}
		}
		if _, e := s.Search(t.Context(), "", "x", "/", 10); e == nil {
			t.Fatal("accepted absolute scope")
		}
	}
}
