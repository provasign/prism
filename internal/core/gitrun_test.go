package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/provasign/prism/v2/internal/trust"
)

// For a repository that is not trusted, no git command Prism runs to read
// its changes starts anything the repository's configuration names.
func TestUntrustedGitRunsNothingOfTheRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil || runtime.GOOS == "windows" {
		t.Skip("needs git and sh")
	}
	t.Setenv("PRISM_UNTRUSTED", "1")
	base := t.TempDir()
	root, ran := filepath.Join(base, "repo"), filepath.Join(base, "ran")
	hook := filepath.Join(base, "hook.sh")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(hook, "#!/bin/sh\ntouch "+ran+"\ncat\n")
	write(filepath.Join(root, "a.txt"), "one\n")
	write(filepath.Join(root, ".gitattributes"), "*.txt filter=x=y diff=x\n")
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", ".")
	git("add", "-A")
	git("commit", "-qm", "x")
	for _, key := range []string{"filter.x=y.clean", "filter.x=y.smudge", "diff.x.textconv", "diff.external", "core.fsmonitor"} {
		write(filepath.Join(base, "cfg"), "")
		git("config", "--replace-all", key, hook)
	}
	git("config", "filter.x=y.required", "true")
	write(filepath.Join(base, "hooks", "post-index-change"), "#!/bin/sh\ntouch "+ran+"\n")
	git("config", "core.hooksPath", filepath.Join(base, "hooks"))
	write(filepath.Join(root, "a.txt"), "two\n")

	ctx := context.Background()
	for _, args := range [][]string{
		{"status", "--porcelain", "--ignore-submodules=dirty"},
		append(diffArgs("HEAD", "--raw"), "."),
		append(diffArgs("HEAD", "--unified=0"), "."),
	} {
		if _, err := gitOutput(ctx, root, args...); err != nil {
			t.Errorf("git %v: %v", args, err)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("git ran what the repository's configuration names")
	}
	// Without the protection it does, so this test shows something.
	t.Setenv("PRISM_UNTRUSTED", "")
	if trust.For(root).Untrusted {
		t.Skip("this machine's trust file refuses the test folder")
	}
	_, _ = gitOutput(ctx, root, "status", "--porcelain")
	if _, err := os.Stat(ran); err != nil {
		t.Error("the hooks never run here: the test proves nothing")
	}
}
