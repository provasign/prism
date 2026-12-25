package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

// Moving a method to another file of the same Go package removes nothing:
// every caller still compiles. The gate used to report each caller of a
// moved method as a missed site ("Store.Run removed: calls Run at line
// 266"). A method that is really gone, and one moved to another package,
// are still reported.
func TestVerifyMoveWithinAPackageIsNotARemoval(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.26\n")
	write("store/store.go", `package store

type Store struct{}

func (s *Store) Run(n int) int { return n }

func (s *Store) Gone() {}

func Helper() int { return 1 }

func (s *Store) Keep() {}
`)
	write("store/extra.go", "package store\n\nfunc Extra() int { return 2 }\n")
	write("other/other.go", "package other\n\nfunc Other() {}\n")
	write("app/app.go", `package app

import "example.com/m/store"

func Use(s *store.Store) int {
	s.Gone()
	return s.Run(1) + store.Helper() + store.Extra()
}
`)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatalf("index: %v", err)
	}

	// Run moves to a new file of the package. Extra moves into store.go
	// and its file is deleted. Gone is deleted. Helper moves to another
	// package. The callers in app are not edited.
	write("store/store.go", `package store

type Store struct{}

func Extra() int { return 2 }

func (s *Store) Keep() {}
`)
	write("store/run.go", "package store\n\nfunc (s *Store) Run(n int) int { return n }\n")
	write("other/other.go", "package other\n\nfunc Other() {}\n\nfunc Helper() int { return 1 }\n")
	if err := os.Remove(filepath.Join(dir, "store/extra.go")); err != nil {
		t.Fatal(err)
	}
	git("add", "-A") // the new file is part of the change
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatalf("re-index: %v", err)
	}
	out, err := h.Invoke("prism_verify", map[string]any{})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	data, _ := json.Marshal(out)
	text := string(data)
	for _, moved := range []string{"Store.Run removed", "Run removed", "Extra removed", "calls Run", "calls Extra"} {
		if strings.Contains(text, moved) {
			t.Errorf("a move within the package is reported (%q):\n%s", moved, text)
		}
	}
	for _, gone := range []string{"calls Gone", "calls Helper"} {
		if !strings.Contains(text, gone) {
			t.Errorf("a real removal is no longer reported (%q):\n%s", gone, text)
		}
	}
}
