package core

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

// GAP-11 conformance: per language, an interface with two implementations,
// a caller through the interface, a test, and a helper the test calls. The
// edit changes the interface method and one implementation and removes the
// helper. change-impact must list both implementations and the caller;
// verify must report the untouched implementation, the caller and the test
// still calling the helper; test-plan must put the test in its first tier.
// Name-based (GROVE_NATIVE=0) so every machine gets the same answer.
func TestLanguageConformance(t *testing.T) {
	t.Setenv("GROVE_NATIVE", "0")
	for _, lang := range []string{"csharp", "rust", "kotlin", "cpp", "swift"} {
		t.Run(lang, func(t *testing.T) { runConformance(t, lang) })
	}
}

func runConformance(t *testing.T, lang string) {
	src := filepath.Join("testdata", "conformance", lang)
	var want struct{ Query, Impl, Caller, Test, Helper string }
	raw, err := os.ReadFile(filepath.Join(src, "expect.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyTree(t, filepath.Join(src, "base"), dir)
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
	h := NewHandler(config.Default(), dir, gc)
	text := func(tool string, args map[string]any) string {
		out, err := h.Invoke(tool, args)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		s, _ := h.RenderToolText(true, tool, args, out)
		return s
	}

	impact := text("prism_change_impact", map[string]any{"query": want.Query})
	for _, name := range []string{strings.Replace(want.Impl, "Square", "Circle", 1), want.Impl, want.Caller} {
		if !strings.Contains(impact, name+"  ") {
			t.Errorf("change-impact %s does not list %s:\n%s", want.Query, name, impact)
		}
	}

	copyTree(t, filepath.Join(src, "after"), dir)
	verify := text("prism_verify", map[string]any{})
	missed := verify[strings.Index(verify, "MISSED SITES"):]
	if i := strings.Index(missed, "\n\n"); i > 0 {
		missed = missed[:i]
	}
	for _, name := range []string{want.Impl, want.Caller, want.Test} {
		if !strings.Contains(missed, "  "+name+" ") && !strings.Contains(missed, "."+name+" ") {
			t.Errorf("verify does not report %s as missed:\n%s", name, verify)
		}
	}
	if !strings.Contains(missed, "calls "+want.Helper+" ") {
		t.Errorf("verify does not report the call to removed %s:\n%s", want.Helper, verify)
	}

	plan := text("prism_test_plan", map[string]any{})
	first := plan
	if i := strings.Index(first, "Run for safety"); i > 0 {
		first = first[:i]
	}
	if !strings.Contains(first, want.Test) {
		t.Errorf("test-plan run-first tier lacks %s:\n%s", want.Test, plan)
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}
