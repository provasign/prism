package workspace

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A cache directory name never holds a character Windows refuses: a
// file:C:\ URL used to produce "file:C:" as a component.
func TestCacheSlugIsAValidPathEverywhere(t *testing.T) {
	for _, repo := range []string{
		`file:C:\Users\runner\AppData\Local\Temp\x\app`,
		"file:///home/u/app",
		"https://github.com/org/repo.git",
		"git@github.com:org/repo.git",
		"ssh://git@host:2222/org/repo",
	} {
		slug := cacheSlug(repo)
		if slug == "" {
			t.Errorf("%s: empty slug", repo)
		}
		for _, part := range strings.Split(filepath.ToSlash(slug), "/") {
			if strings.ContainsAny(part, `:*?"<>|\`) || part == ".." {
				t.Errorf("%s: invalid component %q in %q", repo, part, slug)
			}
		}
	}
	if got := filepath.ToSlash(cacheSlug("https://github.com/org/repo.git")); got != "github.com/org/repo" {
		t.Errorf("https slug = %q", got)
	}
	// A local repository gets a short name, not its whole path.
	long := `file:C:\Users\runneradmin\AppData\Local\Temp\TestWorkspaceCacheClone203184237\001\upstream\lib`
	if got := filepath.ToSlash(cacheSlug(long)); !strings.HasPrefix(got, "local/lib-") || len(got) > 24 {
		t.Errorf("local slug = %q", got)
	}
	if cacheSlug("file:/a/lib") == cacheSlug("file:/b/lib") {
		t.Error("two local repositories with one name share a cache directory")
	}
}

// A URL is printed when a repository is fetched, and when it cannot be.
func TestNoTokenInWhatIsPrintedOfAURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://svc:PLANTED@git.example.org/team/lib.git": "https://git.example.org/team/lib.git",
		"https://PLANTED@git.example.org/team/lib.git":     "https://git.example.org/team/lib.git",
		"https://svc:PLAN%TED@git.example.org/lib.git?a=b": "https://git.example.org/lib.git?a=b",
		"https://git.example.org/team/lib.git":             "https://git.example.org/team/lib.git",
		"git@git.example.org:team/lib.git":                 "git@git.example.org:team/lib.git",
	} {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%s) = %s, want %s", in, got, want)
		}
	}
	src := filepath.Join(t.TempDir(), "lib")
	for _, args := range [][]string{{"init", "-q", src}, {"-C", src, "-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	at := filepath.ToSlash(src)
	if !strings.HasPrefix(at, "/") {
		at = "/" + at // C:/...
	}
	for _, repo := range []string{
		"file://svc:PLANTED@localhost" + at,          // the ref is not there
		"file://svc:PLANTED@localhost" + at + "-not", // nor is the repository, and git says so itself
		"https://svc:PLANTED@127.0.0.1:1/x.git",
	} {
		_, _, err := FetchClone(repo, "nosuchref")
		if err == nil || strings.Contains(err.Error(), "PLANTED") {
			t.Errorf("%s: %v", repo, err)
		}
	}
}
