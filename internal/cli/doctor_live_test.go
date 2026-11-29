package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorTypeScriptWithoutDependencies(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "tsconfig.json", "{}")
	got := strings.Join(toolchainWarnings(root), "\n")
	if !strings.Contains(got, "node") {
		t.Fatalf("no TypeScript toolchain warning: %q", got)
	}
	writeFile(t, root, "node_modules/typescript/package.json", `{"version":"5.6.0"}`)
	if got := strings.Join(toolchainWarnings(root), "\n"); strings.Contains(got, "node_modules/typescript is missing") {
		t.Fatalf("warned with typescript installed: %q", got)
	}
}

func TestDoctorGoVersionHelpers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module x\n\ngo 1.99.1\n\ntoolchain go1.99.1\n")
	if v := goModVersion(filepath.Join(root, "go.mod")); v != "1.99.1" {
		t.Fatalf("goModVersion = %q", v)
	}
	for _, c := range []struct {
		a, b string
		less bool
	}{{"1.25.3", "1.26", true}, {"1.26", "1.26.0", false}, {"1.26.1", "1.26", false}, {"1.9", "1.10", true}, {"1.26rc1", "1.26", false}} {
		if got := versionLess(c.a, c.b); got != c.less {
			t.Errorf("versionLess(%s, %s) = %v", c.a, c.b, got)
		}
	}
	t.Setenv("GOTOOLCHAIN", "local")
	if got := strings.Join(toolchainWarnings(root), "\n"); !strings.Contains(got, "go.mod needs go 1.99.1") {
		t.Fatalf("no Go version warning: %q", got)
	}
}

func TestDoctorHarnessCommands(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".mcp.json", `{"mcpServers":{"prism":{"command":"prism-not-installed-zz","args":["mcp"]}}}`)
	writeFile(t, root, ".cursor/mcp.json", `{"mcpServers": {`)
	got := strings.Join(harnessCommandWarnings(root), "\n")
	if !strings.Contains(got, ".mcp.json runs prism-not-installed-zz, which is not on PATH") || !strings.Contains(got, ".cursor/mcp.json is not valid JSON") {
		t.Fatalf("harness warnings: %q", got)
	}
}

func TestDoctorSeveralPrismOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in executables are shell scripts")
	}
	a, b := t.TempDir(), t.TempDir()
	writeFile(t, a, "prism", "#!/bin/sh\necho prism v1.5.2\n")
	writeFile(t, b, "prism", "#!/bin/sh\necho prism v1.8.1\n")
	t.Setenv("PATH", a+string(os.PathListSeparator)+b)
	got := strings.Join(pathPrismWarnings(), "\n")
	if !strings.Contains(got, "2 prism executables on PATH") || !strings.Contains(got, "v1.5.2") || !strings.Contains(got, "v1.8.1") {
		t.Fatalf("PATH warning: %q", got)
	}
	t.Setenv("PATH", a)
	if w := pathPrismWarnings(); len(w) != 0 {
		t.Fatalf("one prism warned: %v", w)
	}
}

func TestDoctorLargeWAL(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".grove/grove.db", "x")
	f, err := os.Create(filepath.Join(root, ".grove", "grove.db-wal"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(70 << 20); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got := strings.Join(walWarnings(root), "\n"); !strings.Contains(got, "grove.db-wal is 70 MB") {
		t.Fatalf("WAL warning: %q", got)
	}
}
