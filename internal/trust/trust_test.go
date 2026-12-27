package trust

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

// A repository picks where its prism.yaml is, and so which directory is
// asked about. What the user said of the whole covers every part of it, its
// other work trees, and its path in another letter case.
func TestUntrustedCoversWhatIsInside(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PRISM_UNTRUSTED", "")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, inner, tree := filepath.Join(base, "Repo"), filepath.Join(base, "Repo", "packages", "app"), filepath.Join(base, "tree")
	for _, d := range []string{inner, tree, filepath.Join(repo, ".git", "worktrees", "tree"), filepath.Join(base, "other")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "tree")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Set(repo, Untrusted); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{repo, inner, tree} {
		if !For(d).Untrusted {
			t.Errorf("%s is trusted: %s", d, For(d))
		}
	}
	if For(filepath.Join(base, "other")).Untrusted {
		t.Error("a neighbour is untrusted")
	}
	lower := filepath.Join(base, "repo")
	if _, err := os.Stat(lower); err == nil && !For(lower).Untrusted {
		t.Error("the same directory in another letter case is trusted")
	}
	if err := Set(inner, Trusted); err != nil {
		t.Fatal(err)
	}
	if For(inner).Untrusted || !For(repo).Untrusted {
		t.Error("the nearer decision does not win")
	}
	// The .git file is the checkout's own: it can bring a refusal along,
	// and no trust.
	if err := Set(repo, Trusted); err != nil {
		t.Fatal(err)
	}
	if d := For(tree); d.Source != "default" {
		t.Errorf("a work tree takes trust from the repository its .git file names: %s", d)
	}
}

func TestADamagedTrustFileTrustsNothing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PRISM_UNTRUSTED", "")
	repo := t.TempDir()
	if err := Set(repo, Untrusted); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(Path())
	half := b[:len(b)/2]
	if err := os.WriteFile(Path(), half, 0o600); err != nil {
		t.Fatal(err)
	}
	if !For(repo).Untrusted || !For(t.TempDir()).Untrusted {
		t.Error("trusted by default although the decisions cannot be read")
	}
	if err := Set(repo, Trusted); err == nil {
		t.Error("the file was written over, and what it held is lost")
	}
	if now, _ := os.ReadFile(Path()); string(now) != string(half) {
		t.Errorf("the file changed: %q", now)
	}
}

func TestDecisionsMadeAtOnceAreAllKept(t *testing.T) {
	if dir := os.Getenv("PRISM_TEST_TRUST_ONE"); dir != "" {
		if err := Set(dir, Untrusted); err != nil {
			t.Fatal(err)
		}
		return
	}
	cfg, base := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	const n = 24
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		dir := filepath.Join(base, fmt.Sprint(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestDecisionsMadeAtOnceAreAllKept$")
		cmd.Env = append(os.Environ(), "PRISM_TEST_TRUST_ONE="+dir)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v %s", err, out)
			}
		}()
	}
	wg.Wait()
	if got := len(Roots()); got != n {
		t.Errorf("%d of %d decisions are recorded", got, n)
	}
}
