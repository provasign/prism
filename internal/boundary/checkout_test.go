package boundary

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

func TestCheckoutReadsOnlyItsRepository(t *testing.T) {
	testtool.Require(t, "git")
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	write := func(rel, text string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to, rel string) {
		if err := os.Symlink(to, filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Skip("no links here:", err)
		}
	}
	write("api/a.json", "inside")
	write("../other/b.json", "outside")
	link("api/a.json", "ok.json")
	link("../other/b.json", "out.json")
	link(filepath.Join(base, "other", "b.json"), "absolute.json")
	link("out.json", "twice.json")
	link("../other", "dir")
	link("api", "own")
	link(".git/config", "config.json")
	link("local.json", "untracked.json")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	write("local.json", "never added")
	c := OpenCheckout(root)
	for file, want := range map[string]string{"api/a.json": "inside", "ok.json": "inside", "own/a.json": "inside", "local.json": "never added"} {
		if got, err := c.ReadFile(file); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", file, got, err)
		}
	}
	for file, want := range map[string]error{"out.json": ErrOutside, "absolute.json": ErrOutside, "twice.json": ErrOutside, "dir/b.json": ErrOutside,
		"../other/b.json": ErrOutside, "config.json": ErrNotTracked, "untracked.json": ErrNotTracked, ".git/config": ErrNotTracked} {
		if got, err := c.ReadFile(file); !errors.Is(err, want) || got != nil {
			t.Errorf("%s: %q, %v", file, got, err)
		}
	}
	c = OpenCheckout(root)
	c.CheckLinks(".json")
	if got := c.Refused(); len(got) != 5 {
		t.Errorf("refused: %v", got)
	}
}

// What is published is what git tracks, whichever way it is asked for.
func TestPublishedReadsWhatGitTracks(t *testing.T) {
	testtool.Require(t, "git")
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	for _, f := range []string{"docs/a.json", "b.json", "c.json", "d.json"} {
		write(f, "tracked")
	}
	git("init", "-q")
	git("add", ".")
	git("update-index", "--skip-worktree", "c.json")
	git("update-index", "--assume-unchanged", "d.json")
	write("new.json", "mine")
	c, err := OpenPublished(root)
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]error{"docs/a.json": nil, "b.json": nil, "./docs/../b.json": nil, "new.json": ErrNotTracked, "c.json": ErrPrivate, "d.json": ErrPrivate, "../x": ErrOutside} {
		if got, err := c.ReadFile(file); !errors.Is(err, want) || (err == nil) != (string(got) == "tracked") {
			t.Errorf("%s: %q %v", file, got, err)
		}
	}
	if got := c.Files(".json"); len(got) != 4 {
		t.Errorf("files: %v", got)
	}
	// The directory becomes a link between two reads.
	if err := os.Rename(filepath.Join(root, "docs"), filepath.Join(root, "saved")); err != nil {
		t.Fatal(err)
	}
	write("local/a.json", "mine")
	write("../other/a.json", "outside")
	for _, to := range []string{"local", "../other", "saved"} {
		if err := os.Symlink(to, filepath.Join(root, "docs")); err != nil {
			t.Skip("no links here:", err)
		}
		for _, tree := range []*Checkout{c, OpenCheckout(root)} {
			if got, err := tree.ReadFile("docs/a.json"); err == nil {
				t.Errorf("docs -> %s: %q", to, got)
			}
		}
		// Also when the link appears after Resolve looked.
		if f, err := c.openPlain("docs/a.json"); err == nil {
			f.Close()
			t.Errorf("docs -> %s: opened through the link", to)
		}
		if err := os.Remove(filepath.Join(root, "docs")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_INDEX_FILE", filepath.Join(root, "b.json"))
	if _, err := OpenPublished(root); err == nil {
		t.Error("opened with an index git cannot read")
	}
	if !InGit(filepath.Join(root, "local")) || InGit(base) && InGit(os.TempDir()) != InGit(base) {
		t.Error("in git: wrong")
	}
}
