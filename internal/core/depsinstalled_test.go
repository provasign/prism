package core

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNpmPackageOf(t *testing.T) {
	for spec, want := range map[string]string{
		"lodash": "lodash", "lodash/fp": "lodash", "@scope/pkg": "@scope/pkg", "@scope/pkg/sub/x": "@scope/pkg",
		"./x": "", "../y": "", "/abs": "", "node:fs": "", "@scope": "",
	} {
		if got := npmPackageOf(spec); got != want {
			t.Errorf("%q: %q, want %q", spec, got, want)
		}
	}
}

func TestJSNotInstalled(t *testing.T) {
	root := t.TempDir()
	mk := func(p string) {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(p)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk("node_modules/installed")
	mk("web/node_modules/nested")
	mk("node_modules/@types/typed-only")
	imports := map[string][]string{
		"web/src/a.ts":  {"installed", "nested", "typed-only", "missing", "@s/gone/x", "undeclared", "./local", "node:fs"},
		"tools/b.js":    {"nested", "installed"},
		"web/README.md": {"missing-md"},
	}
	declared := map[string]bool{"installed": true, "nested": true, "typed-only": true, "missing": true, "@s/gone": true, "missing-md": true}
	got := jsNotInstalled(root, imports, declared)
	want := map[string][]string{"typescript": {"@s/gone", "missing"}, "javascript": {"nested"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("not installed: %v, want %v", got, want)
	}
	// Yarn Plug'n'Play has no node_modules: nothing is judged.
	if err := os.WriteFile(filepath.Join(root, ".pnp.cjs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := jsNotInstalled(root, imports, declared); len(got) != 0 {
		t.Errorf("with Plug'n'Play: %v", got)
	}
}

func TestNotInstalledDetail(t *testing.T) {
	d := notInstalledDetail([]string{"a", "b", "c", "d", "e", "f", "g"})
	if !strings.HasPrefix(d, "7 imported packages are not installed") || !strings.Contains(d, "a, b, c, d, e and 2 more") {
		t.Errorf("detail: %s", d)
	}
	if d := notInstalledDetail([]string{"x"}); !strings.HasPrefix(d, "1 imported package is not installed") {
		t.Errorf("one: %s", d)
	}
}
