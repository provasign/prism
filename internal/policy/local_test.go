package policy

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What is shown on this machine follows the settings of every folder, as
// they are on the disk now, and a setting that is not clear hides nothing
// that it does not name.
func TestLocal(t *testing.T) {
	top := t.TempDir()
	root := filepath.Join(top, "repo")
	write := func(name, text string) {
		t.Helper()
		file := filepath.Join(top, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("prism.yaml", "sensitive_paths: above.go\n")
	write("repo/prism.yaml", "sensitive_paths:\n  - priv/\n  - /top.go\n")
	write("repo/a/prism.yaml", "sensitive_paths: d.go\n")
	write("repo/b/prism.yaml", "sensitive_paths: [open.go\n")
	l := NewLocal(root)
	at := time.Now()
	l.now = func() time.Time { return at }
	check := func(want map[string]bool) {
		t.Helper()
		for file, held := range want {
			if l.Named(file) != held {
				t.Errorf("%s: held %v, want %v", file, !held, held)
			}
		}
	}
	check(map[string]bool{
		"above.go": true, "x/y/above.go": true, "priv/p.go": true, "x/priv/q/p.go": true, "./priv/p.go": true, "top.go": true, "x/top.go": false,
		"a/d.go": true, "a/deep/d.go": true, "d.go": false, "b/d.go": false, "b/other.go": false, "main.go": false, "no/such/folder/f.go": false,
	})
	write("repo/c/prism.yaml", "sensitive_paths: late.go\n")
	write("repo/a/prism.yaml", "port: 1\n")
	at = at.Add(localAge + time.Second)
	check(map[string]bool{"c/late.go": true, "a/d.go": false, "priv/p.go": true})
}
