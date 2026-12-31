package policy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/config"
)

// repo makes a repository below a folder of its own, so that a test can put
// settings above it.
func repo(t *testing.T, files map[string]string) (root string, tree *boundary.Checkout) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "lot", "shop")
	write(t, root, files)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A", "-f"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	tree, err := boundary.OpenPublished(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, tree
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The settings of every folder count, committed or not, and those above the
// repository. Where the command runs has no part in it.
func TestForReadsEveryFolder(t *testing.T) {
	files := map[string]string{"a.go": "x", "part/b.go": "x", "part/notes.md": "x", "part/deep/c.go": "x", "beside/d.go": "x", "beside/notes.md": "x"}
	for name, c := range map[string]struct {
		tracked, local, above map[string]string
		held                  string // of a.go part/b.go part/notes.md part/deep/c.go beside/d.go beside/notes.md
		problems              bool
	}{
		"nothing":                 {held: ""},
		"tracked in a folder":     {tracked: map[string]string{"part/prism.yaml": "sensitive_paths: b.go, deep/"}, held: "part/b.go part/deep/c.go"},
		"local in a folder":       {local: map[string]string{"part/prism.yaml": "sensitive_paths: b.go, deep/"}, held: "part/b.go part/deep/c.go"},
		"local, misnamed":         {local: map[string]string{"part/prism.yml": "sensitive_paths: [\"b.go\"]"}, held: "part/b.go", problems: true},
		"local at the root":       {local: map[string]string{"prism.yaml": "sensitive_paths:\n  - 'part/deep/*.go'\n  - d.go"}, held: "part/deep/c.go beside/d.go"},
		"local, changed":          {tracked: map[string]string{"prism.yaml": "sensitive_paths: a.go"}, local: map[string]string{"prism.yaml": "sensitive_paths: d.go"}, held: "beside/d.go"},
		"local, unclear":          {local: map[string]string{"part/deep/prism.yaml": "sensitive-paths: x"}, held: "part/deep/c.go", problems: true},
		"local, not text":         {local: map[string]string{"beside/prism.yaml": "a\x00b"}, held: "beside/d.go beside/notes.md", problems: true},
		"above":                   {above: map[string]string{"prism.yaml": "sensitive_paths: shop/a.go, notes.md"}, held: "a.go part/notes.md beside/notes.md"},
		"two above":               {above: map[string]string{"../prism.yaml": "sensitive_paths: \"*/shop/part/deep/\", lot/shop/a.go, shop/beside/d.go"}, held: "a.go part/deep/c.go"},
		"above, unclear":          {above: map[string]string{"prism.yml": "sensitive_path: x"}, held: "a.go part/b.go part/notes.md part/deep/c.go beside/d.go beside/notes.md", problems: true},
		"tracked, gone":           {tracked: map[string]string{"part/prism.yaml": "version: 1"}, local: map[string]string{"part/prism.yaml": ""}, held: "part/b.go part/notes.md part/deep/c.go", problems: true},
		"a folder for a file":     {local: map[string]string{"beside/prism.yml/x": "x"}, held: "beside/d.go beside/notes.md", problems: true},
		"too large":               {local: map[string]string{"prism.yaml": strings.Repeat("# x\n", MaxSettings/4+1)}, held: "a.go part/b.go part/notes.md part/deep/c.go beside/d.go beside/notes.md", problems: true},
		"a folder without a file": {local: map[string]string{"empty/prism.yaml": "sensitive_paths: \"**\""}, held: ""},
	} {
		all := map[string]string{}
		for f, text := range files {
			all[f] = text
		}
		for f, text := range c.tracked {
			all[f] = text
		}
		root, tree := repo(t, all)
		for f, text := range c.local {
			if text == "" {
				if err := os.Remove(filepath.Join(root, f)); err != nil {
					t.Fatal(err)
				}
				continue
			}
			write(t, root, map[string]string{f: text})
		}
		write(t, filepath.Dir(root), c.above)
		for _, from := range []string{root, filepath.Join(root, "part"), filepath.Join(root, "beside"), filepath.Dir(root)} {
			t.Chdir(from)
			p := For(root, tree)
			var held []string
			for _, f := range strings.Fields("a.go part/b.go part/notes.md part/deep/c.go beside/d.go beside/notes.md") {
				if !p.Text(f) {
					held = append(held, f)
				}
			}
			if got := strings.Join(held, " "); got != c.held || (len(p.Problems()) > 0) != c.problems {
				t.Errorf("%s, from %s: held %q, want %q; problems %q", name, filepath.Base(from), got, c.held, p.Problems())
			}
		}
	}
}

// Two policies that differ in anything are told apart: links that were sent
// under one are not those of the other.
func TestPolicyString(t *testing.T) {
	of := func(dir, text string) string {
		p := &Policy{}
		if text == "-" {
			p.Add(dir, nil)
		} else {
			p.Add(dir, config.Parse([]byte(text)))
		}
		return p.String()
	}
	seen := map[string]string{}
	for _, c := range [][2]string{{"", ""}, {"", "sensitive_paths: a"}, {"a/", "sensitive_paths: a"}, {"", "sensitive_paths: a, b"}, {"", "sensitive_paths: 'a, b'"},
		{"", "-"}, {"a/", "-"}} {
		s := of(c[0], c[1])
		if was, dup := seen[s]; dup {
			t.Errorf("%q is the same for %q and %q", s, was, c)
		}
		seen[s] = c[0] + " " + c[1]
	}
	var none *Policy
	if none.Held("a") || none.Unclear("a") || none.String() != "" || (&Policy{}).String() != "" || !none.Text("a.go") || none.Text(".env") {
		t.Error("no policy")
	}
}

// A folder that cannot be entered may have settings that name any of its
// files.
func TestFolderThatCannotBeEntered(t *testing.T) {
	root, tree := repo(t, map[string]string{"a.go": "x", "locked/b.go": "x"})
	locked := filepath.Join(root, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("this user enters any folder")
	}
	for name, p := range map[string]*Policy{"For": For(root, tree), "Along": Along(root, "locked/b.go", func(string) bool { return false })} {
		if !p.Held("locked/b.go") || !p.Unclear("locked/b.go") || p.Held("a.go") || len(p.Problems()) != 1 {
			t.Errorf("%s: %q %q", name, p, p.Problems())
		}
	}
}

func TestPolicyThatGrows(t *testing.T) {
	p := &Policy{}
	p.Add("", config.Parse([]byte("sensitive_paths: b.go\n")))
	for range 2 { // the second time from what was said
		if p.Held("part/a.go") || !p.Held("part/b.go") {
			t.Error("one rule")
		}
	}
	p.Add("part/", config.Parse([]byte("sensitive_paths: a.go\n")))
	if !p.Held("part/a.go") || p.Held("a.go") {
		t.Error("what was said of a file before a rule came stays")
	}
}
