package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/session"
)

// Of code in a file that the settings name, no operation gives a line, a
// comment or a signature: names, places and callers only. That holds for the
// settings of a folder too, and what is compared with another version is
// compared as it is.
func TestNamedCodeIsInNoAnswer(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.org"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write("go.mod", "module example.com/s\n\ngo 1.26\n")
	write("prism.yaml", "sensitive_paths:\n  - priv/\n")
	write("priv/p.go", "package priv\n\n// Rate is PLANTEDdoc.\nfunc Rate(n int) string {\n\treturn \"PLANTEDbody\"\n}\n\nconst Limit = \"PLANTEDconst\"\n\ntype Card struct {\n\tPin string // PLANTEDfield\n}\n\nfunc (c Card) Show() string { return Rate(1) + \"PLANTEDcall\" }\n")
	write("priv/q.py", "def charge(n, key=\"PLANTEDdefault\"):\n    return key + \"PLANTEDpy\"\n\ndef same(n, key=\"PLANTEDsame\"):\n    return charge(n)\n")
	write("sub/prism.yaml", "sensitive_paths: d.go\n")
	write("sub/deep/d.go", "package deep\n\nfunc Deep() string { return \"PLANTEDdeep\" }\n")
	write("use/u.go", "package use\n\nimport \"example.com/s/priv\"\n\nfunc Use() string { return priv.Rate(2) + priv.Limit }\n\nfunc Test(c priv.Card) string { return c.Show() }\n")
	write("lib/secrets.go", "package lib\n\nfunc Vault() string { return \"by its name\" }\n")
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "x")
	write("priv/q.py", "def charge(n, key=\"PLANTEDdefault2\", z=1):\n    return key + \"PLANTEDpy\"\n\ndef same(n, key=\"PLANTEDsame\"):\n    return charge(n)\n")

	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	cfg, err := config.LoadFromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	planted := regexp.MustCompile(`PLANTED\w+`)
	invoke := func(tool string, args map[string]any) string {
		t.Helper()
		// A handler of its own: a file shown once is not shown again.
		h := NewHandlerWithLedger(cfg, dir, gc, session.NewLedger("test"))
		out, err := h.Invoke(tool, args)
		if err != nil {
			t.Errorf("%s %v: %v", tool, args, err)
			return ""
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	for _, c := range []struct {
		tool, has string
		args      map[string]any
	}{
		{"prism_lookup", "priv/p.go", map[string]any{"name": "Rate"}},
		{"prism_lookup", "priv/p.go", map[string]any{"name": "Card.Show"}},
		{"prism_lookup", "sub/deep/d.go", map[string]any{"name": "Deep"}},
		{"prism_lookup", "priv/p.go", map[string]any{"name": "Rat"}},
		{"prism_query", "use/u.go", map[string]any{"terms": []any{"Rate", "Card"}, "include": []any{"graph", "docs"}}},
		{"prism_query", "sub/deep/d.go", map[string]any{"terms": []any{"Deep"}}},
		{"prism_search", "priv/p.go", map[string]any{"query": "Limit"}},
		{"prism_search", "sub/deep/d.go", map[string]any{"query": "Deep", "scope": "text"}},
		{"prism_search", "priv/q.py", map[string]any{"query": "charge", "scope": "symbols"}},
		{"prism_change_impact", "priv/p.go", map[string]any{"query": "Rate"}},
		{"prism_change_impact", "priv/p.go", map[string]any{"query": "Card"}},
		{"prism_change_impact", "priv/p.go", map[string]any{"query": "Limit"}},
		{"prism_references", "priv/p.go", map[string]any{"name": "Rate"}},
		{"prism_rename_plan", "priv/p.go", map[string]any{"query": "Rate", "newName": "Rato"}},
		{"prism_verify", "priv/q.py", map[string]any{}},
		{"prism_read", "", map[string]any{"file": "priv/p.go"}},
		{"prism_read", "", map[string]any{"file": "sub/deep/d.go"}},
	} {
		out := invoke(c.tool, c.args)
		if got := planted.FindAllString(out, -1); got != nil {
			t.Errorf("%s %v gives %v", c.tool, c.args, got)
		}
		if !strings.Contains(out, c.has) {
			t.Errorf("%s %v does not name %s: %s", c.tool, c.args, c.has, out)
		}
	}
	h := NewHandlerWithLedger(cfg, dir, gc, session.NewLedger("test"))
	diff, err := h.APIDiff(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(diff); planted.Match(b) {
		t.Errorf("api-diff gives %s", b)
	}
	// same is not changed. Without its text it would look new.
	if out := invoke("prism_verify", map[string]any{}); strings.Contains(out, `"same"`) && strings.Contains(out, "signature of same") {
		t.Errorf("verify takes an unchanged function for a changed one: %s", out)
	}
	// Asked for, it is shown.
	if out := invoke("prism_read", map[string]any{"file": "priv/p.go", "include_sensitive": true}); !strings.Contains(out, "PLANTEDbody") {
		t.Errorf("asked for, and still withheld: %s", out)
	}
	// By its name alone a file is still code; a search says only where.
	if out := invoke("prism_lookup", map[string]any{"name": "Vault"}); !strings.Contains(out, "by its name") {
		t.Errorf("secrets.go is code: %s", out)
	}
	if out := invoke("prism_search", map[string]any{"query": "Vault", "scope": "text"}); strings.Contains(out, "by its name") {
		t.Errorf("a search shows a line of secrets.go: %s", out)
	}
}
