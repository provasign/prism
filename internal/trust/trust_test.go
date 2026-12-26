package trust

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTrustPrecedenceAndRepoCannotGrantItself(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PRISM_UNTRUSTED", "")
	SetOverride("")
	root := t.TempDir()
	// A hostile repository claims trust in its own config; it is never read.
	if err := os.WriteFile(filepath.Join(root, "prism.yaml"), []byte("trusted: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := For(root); d.Untrusted || d.Source != "default" {
		t.Fatalf("default: %v", d)
	}
	if err := Set(root, Untrusted); err != nil {
		t.Fatal(err)
	}
	if d := For(root); !d.Untrusted || d.Source != "trust file" {
		t.Fatalf("after untrust: %v", d)
	}
	SetOverride(Trusted)
	if d := For(root); d.Untrusted {
		t.Fatalf("--trusted must override the file: %v", d)
	}
	SetOverride("")
	if err := Set(root, Trusted); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRISM_UNTRUSTED", "1")
	if d := For(root); !d.Untrusted || d.Source != "PRISM_UNTRUSTED" {
		t.Fatalf("env must override the file: %v", d)
	}
	// Windows has no Unix permission bits; the 0600 check is Unix-only.
	if fi, err := os.Stat(Path()); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("trust file mode: %v %v", fi, err)
	}
}

func TestNoticeOnceAndTempRootsNotRecorded(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("PRISM_UNTRUSTED", "")
	SetOverride("")
	// A root outside the temp directory is recorded after the first note.
	home, _ := os.UserHomeDir()
	real := filepath.Join(home, ".prism-trust-test-root-does-not-need-to-exist")
	if n := NoticeOnce(real); !strings.Contains(n, "prism untrust") {
		t.Fatalf("first notice: %q", n)
	}
	if n := NoticeOnce(real); n != "" {
		t.Fatalf("second notice: %q", n)
	}
	tmp := t.TempDir()
	// Not recorded in the file, but said once per process: a long watch or
	// MCP session reindexes the same scratch root many times.
	if first, second := NoticeOnce(tmp), NoticeOnce(tmp); first == "" || second != "" {
		t.Fatalf("temp root notice: first %q, second %q", first, second)
	}
	// A new process (empty in-process map) does not repeat it either: each
	// CLI call is its own process.
	mu.Lock()
	delete(shownTemp, key(tmp))
	mu.Unlock()
	if n := NoticeOnce(tmp); n != "" {
		t.Fatalf("temp root notice repeated in a new process: %q", n)
	}
	for _, r := range Roots() {
		if strings.HasPrefix(r[0], filepath.Clean(os.TempDir())) {
			t.Fatalf("temp root recorded: %v", r)
		}
	}
}

// An index asked for with --untrusted stays untrusted for the commands
// after it; `prism trust` and `prism untrust` stand above the flag.
func TestRememberIndex(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PRISM_UNTRUSTED", "")
	root := t.TempDir()
	remember := func(untrusted bool) Decision {
		t.Helper()
		if err := RememberIndex(root, untrusted); err != nil {
			t.Fatal(err)
		}
		return For(root)
	}
	if d := remember(false); d.Untrusted || d.Source != "default" {
		t.Fatalf("--trusted on a new root: %v", d)
	}
	if d := remember(true); !d.Untrusted || d.Source != LastIndex {
		t.Fatalf("after --untrusted: %v", d)
	}
	if NoticeOnce(root) != "" {
		t.Error("the notice that build tools run was shown for a root where they do not")
	}
	if d := remember(false); d.Untrusted {
		t.Fatalf("after --trusted: %v", d)
	}
	for _, state := range []string{Trusted, Untrusted} {
		if err := Set(root, state); err != nil {
			t.Fatal(err)
		}
		if d := remember(state == Trusted); d.Untrusted != (state == Untrusted) || d.Source != "trust file" {
			t.Fatalf("an explicit %s was changed by a flag: %v", state, d)
		}
	}
}
