package core

import (
	"os"
	"path/filepath"
	"testing"
)

// A Go key under two required modules belongs to the longer module path,
// whichever go.mod lists first.
func TestRequirePinLongestModulePath(t *testing.T) {
	root := t.TempDir()
	gomod := "module example.com/app\n\ngo 1.22\n\nrequire (\n\texample.com/a v1.0.0\n\texample.com/a/b v1.2.0\n)\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"go:example.com/a/b/pkg#F": "requires example.com/a/b v1.2.0",
		"go:example.com/a/b#F":     "requires example.com/a/b v1.2.0",
		"go:example.com/a/x#F":     "requires example.com/a v1.0.0",
		"go:example.com/ab#F":      "",
	} {
		if got := requirePin(root, []string{key}); got != want {
			t.Errorf("requirePin(%s) = %q, want %q", key, got, want)
		}
	}
}
