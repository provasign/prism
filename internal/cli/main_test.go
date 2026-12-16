package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// The per-user registry of known repositories must never be written by
// tests: point it at a directory that is removed afterwards.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "prism-state-")
	if err != nil {
		panic(err)
	}
	os.Setenv("PRISM_STATE_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// noMaven puts a mvn that fails first on PATH, for a test whose pom.xml has
// no resolvable Maven setup: javac reads the sources without Maven's
// classpath. A real mvn would answer the same way, but on a CI runner with
// an empty ~/.m2 only after downloading its plugins (the v2.11.0 and
// v2.12.0 release gates timed out in this package on it).
func noMaven(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"mvn": "#!/bin/sh\nexit 1\n", "mvn.cmd": "@exit /b 1\r\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
