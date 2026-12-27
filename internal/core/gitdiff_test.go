package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// gitChangedRanges is what verify sees changed since base.
func gitChangedRanges(root, base string) (map[string][]lineRange, error) {
	b, err := openGitBase(context.Background(), root, base)
	if err != nil {
		return nil, err
	}
	c, err := b.changes(context.Background())
	if err != nil {
		return nil, err
	}
	return c.ranges, nil
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeIn(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The user's git settings, a "-diff" attribute and an unusual file name shape
// a patch; none of them may hide a change (each made verify say "clean").
func TestGitChangesUnderAnySettings(t *testing.T) {
	names := []string{"plain.go", "sp ace/a.go", "é.go", "sub/b.go"}
	if os.PathSeparator == '/' {
		names = append(names, "q\"uo\\te\t.go")
	}
	settings := map[string][]string{
		"none":     nil,
		"noprefix": {"diff.noprefix", "true"},
		"mnemonic": {"diff.mnemonicPrefix", "true"},
		"external": {"diff.external", "false"},
		"relative": {"diff.relative", "true"},
		"context":  {"diff.interHunkContext", "20"},
		"color":    {"color.ui", "always"},
		"renames":  {"diff.renames", "copies"},
		"srcdst":   {"diff.dstPrefix", "new/"},
	}
	for name, set := range settings {
		for _, attributes := range []string{"", "*.go -diff\n", "*.go diff=odd\n"} {
			t.Run(name+"/"+strings.TrimSpace(attributes), func(t *testing.T) {
				dir := t.TempDir()
				gitIn(t, dir, "init", "-q")
				for _, n := range names {
					writeIn(t, dir, n, "a\nb\nc\nd\ne\nf\n")
				}
				writeIn(t, dir, "gone.go", "a\n")
				writeIn(t, dir, ".gitattributes", attributes)
				// A line longer than any buffer, in a file that comes first.
				writeIn(t, dir, "a.json", strings.Repeat("x", 3<<20)+"\n")
				gitIn(t, dir, "add", "-A")
				gitIn(t, dir, "commit", "-qm", "base")
				if set != nil {
					gitIn(t, dir, append([]string{"config"}, set...)...)
				}
				gitIn(t, dir, "config", "diff.odd.textconv", "false")
				if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil {
					t.Fatal(err)
				}
				writeIn(t, dir, "a.json", strings.Repeat("y", 3<<20)+"\n")
				for _, n := range names {
					// Line 2 changed, line 4 gone, and a line that reads as a
					// patch header.
					writeIn(t, dir, n, "a\nB\nc\ne\n++ b/other.go\nf\n")
				}
				b, err := openGitBase(t.Context(), dir, "HEAD")
				if err != nil {
					t.Fatal(err)
				}
				c, err := b.changes(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				want := []lineRange{{2, 2}, {4, 3}, {5, 5}}
				for _, n := range names {
					if got := c.ranges[n]; !reflect.DeepEqual(got, want) {
						t.Errorf("%q: ranges %v, want %v", n, got, want)
					}
				}
				if got := c.deleted(); !reflect.DeepEqual(got, []string{"gone.go"}) {
					t.Errorf("deleted %v", got)
				}
				if len(c.status) != len(names)+2 {
					t.Errorf("files %v", c.status)
				}
			})
		}
	}
}

// GIT_DIFF_OPTS overrides --unified: context lines are not changes.
func TestGitChangesIgnoreContextFromTheEnvironment(t *testing.T) {
	t.Setenv("GIT_DIFF_OPTS", "--unified=3")
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	writeIn(t, dir, "sub/a.go", "a\nb\nc\nd\ne\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "base")
	writeIn(t, dir, "sub/a.go", "a\nb\nC\nd\ne") // and the last newline gone
	got, err := gitChangedRanges(filepath.Join(dir, "sub"), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if want := []lineRange{{3, 3}, {5, 5}}; !reflect.DeepEqual(got["a.go"], want) {
		t.Fatalf("ranges %v, want %v", got, want)
	}
}

// A renamed file is a deleted and a new one; a base that is a range is the
// pull request it describes, or an error, and never "every file is new".
func TestGitBaseRangesAndRenames(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	body := "package a\n\nfunc A() {}\n\nfunc B() {}\n\nfunc C() {}\n"
	writeIn(t, dir, "a.go", body)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "one")
	first := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-qb", "topic")
	gitIn(t, dir, "mv", "a.go", "b.go")
	gitIn(t, dir, "commit", "-qm", "two")
	gitIn(t, dir, "checkout", "-q", "main")
	writeIn(t, dir, "main.go", "package a\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "three")
	gitIn(t, dir, "checkout", "-q", "topic")

	for _, base := range []string{first, "HEAD~1", "HEAD~1..HEAD", "HEAD~1..", "main...HEAD", "main...topic"} {
		b, err := openGitBase(t.Context(), dir, base)
		if err != nil {
			t.Fatalf("%s: %v", base, err)
		}
		if b.rev != first {
			t.Errorf("%s resolved to %s, want %s", base, b.rev, first)
		}
		c, err := b.changes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if want := map[string]string{"a.go": "D", "b.go": "A"}; !reflect.DeepEqual(c.status, want) {
			t.Errorf("%s: %v, want %v", base, c.status, want)
		}
		if old, err := b.show(t.Context(), "a.go"); err != nil || string(old) != body {
			t.Errorf("%s: base content %q, %v", base, old, err)
		}
		if old, err := b.show(t.Context(), "b.go"); err != nil || old != nil {
			t.Errorf("%s: a new file has base content %q, %v", base, old, err)
		}
	}
	if _, err := openGitBase(t.Context(), dir, "HEAD~1..main"); err == nil || !strings.Contains(err.Error(), "not checked out") {
		t.Errorf("a range that ends elsewhere: %v", err)
	}
	if _, err := openGitBase(t.Context(), dir, "nope...HEAD"); err == nil || !strings.Contains(err.Error(), `unknown revision "nope"`) {
		t.Errorf("a range from nowhere: %v", err)
	}
}

// Only "the base has no such file" reads as a new file.
func TestGitShowFailureIsNotANewFile(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	writeIn(t, dir, "a.go", "package a\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "one")
	b, err := openGitBase(t.Context(), dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	blob := gitIn(t, dir, "rev-parse", "HEAD:a.go")
	object := filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])
	if err := os.Remove(object); err != nil {
		t.Skip("the object is packed:", err)
	}
	if got, err := b.show(t.Context(), "a.go"); err == nil {
		t.Fatalf("a missing object read as %q", got)
	}
}
