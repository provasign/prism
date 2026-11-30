package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

func apiDiffFixture(t *testing.T, base, edits map[string]string) *APIDiffResult {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	for rel, content := range base {
		write(rel, content)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	t.Cleanup(gc.Shutdown)
	for rel, content := range edits {
		if content == "" {
			_ = os.Remove(filepath.Join(dir, rel))
			continue
		}
		write(rel, content)
	}
	res, err := NewHandler(config.Default(), dir, gc).APIDiff(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return res
}

const apiLibBase = `package lib

type Store interface {
	Get(k string) string
}

func Open(path string) Store { return nil }

func Close() {}

func Helper() int { return 1 }

func Keep() {}
`

// MKT-07: each kind of exported-API change is classified, and the verdict
// follows the worst one.
func TestAPIDiffClassifiesChanges(t *testing.T) {
	res := apiDiffFixture(t, map[string]string{
		"lib/lib.go":       apiLibBase,
		"app/app.go":       "package app\n\nimport \"example.com/m/lib\"\n\nfunc Run() { lib.Close(); _ = lib.Open(\"x\") }\n",
		"internal/x/x.go":  "package x\n\nfunc Gone() {}\n",
		"cmd/tool/main.go": "package main\n\nfunc Flag() {}\n\nfunc main() {}\n",
	}, map[string]string{
		"cmd/tool/main.go": "package main\n\nfunc main() {}\n",
		"lib/lib.go": `package lib

type Store interface {
	Get(k string) string
	Put(k, v string)
}

func Open(path string, readOnly bool) Store { return nil }

func helper() int { return 1 }

func Keep() {}

func New() Store { return nil }
`,
		"internal/x/x.go": "package x\n",
	})
	if res.Verdict != "breaking" {
		t.Fatalf("verdict %q", res.Verdict)
	}
	got := map[string]string{}
	for _, c := range res.Breaking {
		got[c.Symbol] = c.Kind
	}
	want := map[string]string{"Close": "removed", "Helper": "unexported", "Open": "signature", "Store.Put": "interface-member"}
	for sym, kind := range want {
		if got[sym] != kind {
			t.Errorf("%s: kind %q, want %q (all: %v)", sym, got[sym], kind, got)
		}
	}
	if _, ok := got["Gone"]; ok {
		t.Error("a Go internal/ package is not public API")
	}
	if _, ok := got["Flag"]; ok {
		t.Error("a Go main package is not public API")
	}
	if len(res.Added) != 1 || res.Added[0].Symbol != "New" {
		t.Errorf("added = %+v", res.Added)
	}
	text := APIDiffText(res)
	if !strings.Contains(text, "callers: app/app.go:5:Run") {
		t.Errorf("signature change lists no caller:\n%s\n%+v", text, res.Breaking)
	}
}

func TestAPIDiffAdditionsOnly(t *testing.T) {
	res := apiDiffFixture(t, map[string]string{"lib/lib.go": apiLibBase},
		map[string]string{"lib/lib.go": apiLibBase + "\nfunc Extra() {}\n\nfunc private() {}\n"})
	if res.Verdict != "additions-only" || len(res.Added) != 1 || len(res.Breaking) != 0 {
		t.Fatalf("got %+v", res)
	}
}
