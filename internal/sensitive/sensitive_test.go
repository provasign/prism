package sensitive

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
)

func TestMatch(t *testing.T) {
	for p, want := range map[string]bool{
		".env": true, "config/.env.production": true, "deploy/server.pem": true, "keys/id_rsa": true,
		"keys/id_rsa.pub": true, "aws/credentials": true, "app/secrets.yaml": true, ".npmrc": true,
		".env.example": false, "main.go": false, "docs/env.md": false, "src/keyboard.ts": false, "secrets.d/a.go": false, "aws/credentials/a.go": false,
	} {
		if got := Match(p); got != want {
			t.Errorf("Match(%q) = %v, want %v", p, got, want)
		}
	}
	Add("private/*.json")
	if !Match("private/token.json") || Match("public/token.json") {
		t.Error("added path pattern")
	}
}

// What a repository names is sensitive, whatever the defaults say of it.
func TestMatchAny(t *testing.T) {
	for _, c := range []struct {
		pattern, file string
		want          bool
	}{
		{".env.example", ".env.example", true}, {".env.example", "deploy/.env.example", true}, {".env.*", "a/.env.sample", true}, {"deploy/.env.template", "deploy/.env.template", true},
		{"deploy/.env.template", ".env.template", false}, {"internal.txt", "a/Internal.txt", true}, {"Private/A.md", "private/a.md", true}, {"docs/*.md", "docs/a.md", true}, {"docs/*.md", "docs/b/a.md", false}, {"docs/*/a.md", "docs/b/a.md", true},
		{"private/", "private/a/b.go", true}, {"private/", "x/private/a", true}, {"/private/", "x/private/a", false}, {"private/**", "private/b.go", true}, {"/private/", "private/b.go", true}, {"./a.txt", "a.txt", true}, {"/a.txt", "b/a.txt", false},
		{"**/private/**", "x/y/private/a/b", true}, {"**/*.md", "a.md", true}, {"**", "x/y", true}, {"", "a", false}, {"[", "[", true}, {`private\a.txt`, "private/a.txt", true},
	} {
		if got := MatchAny(c.file, []string{"nothing", c.pattern}); got != c.want {
			t.Errorf("%q, %q: %v", c.pattern, c.file, got)
		}
	}
	if ByDefault(".env.example") || !ByDefault("a/.env.local") {
		t.Error("the defaults")
	}
}

// Git says what a pattern means. Whatever it would ignore is sensitive, and
// what is sensitive beyond that is another reading of the same text.
func TestPatternsMeanWhatGitMeans(t *testing.T) {
	files := strings.Split("a.md|b.md|A.MD|docs/a.md|docs/b/a.md|docs/b/c/a.md|x/docs/a.md|private/a.go|private/b/a.go|x/private/a.go|src/private/a.go|src/privates/a.go|"+
		"data[1].json|data1.json|data2.json|x/data[1].json|src/[id]/app.go|src/i/app.go|src/x/app.go|src/[id]/b/app.go|src/[...slug]/app.go|src/[[...slug]]/app.go|[id]-draft1.md|"+
		"draft[12].md|draft1.md|draft2.md|draft3.md|draft!.md|[!a].md|key.pem|x/key.key|key.{pem,key}|a b.md|a,b.md|a|b/a|[|a[b.md|a{b.md|{id}/a.go|caf\u00e9.md|cafe\u0301.md|cafe.md|cafes.md|a]b.md|a+b.md|aab.md|.x.md|x/.x.md", "|")
	dir := t.TempDir()
	git := func(in string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.ignorecase=true", "-c", "core.excludesFile=" + os.DevNull}, args...)...)
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.Output()
		if e, ok := err.(*exec.ExitError); err != nil && (!ok || e.ExitCode() != 1) {
			t.Fatal(args, err)
		}
		return string(out)
	}
	git("", "init", "-q")
	for pattern, more := range map[string]string{
		"a.md": "", "*.md": "", "/a.md": "", "docs/a.md": "", "docs/*.md": "", "docs/*": "", "docs/*/a.md": "", "docs/**/a.md": "", "docs/**": "", "**/docs/a.md": "", "**/*.md": "", "docs": "", "/docs": "",
		"private": "", "private/": "", "/private/": "", "src/private": "", "src/private/": "", "x/": "", "**/private/**": "", "**": "", "*": "", "a": "", "?.md": "", "a?b.md": "", "a+b.md": "", "a]b.md": "", ".*": "", "**.md": "", "src/**/b/*.go": "",
		"draft[!1].md": "", "draft[^1].md": "", "draft[1-2].md": "", `data\[1\].json`: "", `a\ b.md`: "", "[ab].md": "", "[!a].md": "[!a].md", "docs?a.md": "", "[]a].md": "",
		// brackets also stand for themselves
		"draft[12].md": "draft[12].md", "data[1].json": "data[1].json|x/data[1].json", "src/[id]/app.go": "src/[id]/app.go", "src/[id]/*.go": "src/[id]/app.go", "src/[id]": "src/[id]/app.go|src/[id]/b/app.go", "/src/[id]/**": "src/[id]/app.go|src/[id]/b/app.go",
		"src/[...slug]/app.go": "src/[...slug]/app.go", "[[...slug]]": "src/[[...slug]]/app.go", "[id]-draft[12].md": "[id]-draft1.md",
		// what git has no reading for
		"*.{pem,key}": "key.pem|x/key.key", "{docs,private}/a.*": "docs/a.md|private/a.go", "{docs/b,private}": "docs/b/a.md|docs/b/c/a.md|private/a.go|private/b/a.go", "{id}": "",
		"caf\u00e9.md": "cafe\u0301.md", "cafe\u0301.md": "caf\u00e9.md", `docs\a.md`: "docs/a.md", "./docs/a.md": "docs/a.md", "docs//a.md": "docs/a.md", " a.md ": "a.md|A.MD|docs/a.md|docs/b/a.md|docs/b/c/a.md|x/docs/a.md",
		"[": "[", "a[b.md": "a[b.md", "a{b.md": "", ".": strings.Join(files, "|"), "/": strings.Join(files, "|"), "": "", "  ": "",
	} {
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(pattern+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ignored := map[string]bool{}
		for _, f := range strings.Split(git(strings.Join(files, "\x00"), "check-ignore", "--no-index", "-z", "--stdin"), "\x00") {
			ignored[f] = true
		}
		var beyond []string
		for _, f := range files {
			held := MatchAny(f, []string{pattern})
			switch {
			case ignored[f] && !held:
				t.Errorf("%q: git takes %q", pattern, f)
			case held && !ignored[f]:
				beyond = append(beyond, f)
			}
		}
		if got := strings.Join(beyond, "|"); got != more {
			t.Errorf("%q: beyond what git takes: %q, want %q", pattern, got, more)
		}
	}
}

func TestCheck(t *testing.T) {
	for text, bad := range map[string]bool{
		"data[1].json": false, "src/[id]/app.go": false, "[[...slug]]": false, "*.{a,b}": false, "{id}": false, "{a{b,c},d}": false, `data\[1\].json`: false, `private\a.txt`: false, "a]b": false, "[!a]": false, "": false, "~": false, "a..b": false,
		"[": true, "a[b.md": true, "src/[id/a.go": true, "[]": true, "[z-a]": true, "[[:alpha:]]": true, "*.{pem": true, "key}": true, "../a": true, "a/../b": true, "~/a": true, `[a-`: true, "{{{{{a,b},c},d},e},f}": true,
	} {
		if got := config.CheckPathPattern(text); (got != "") != bad {
			t.Errorf("%q: %q", text, got)
		}
	}
	if MatchAny("a.go", []string{"[z-a]"}) || MatchAny("a.go", []string{"~/a"}) || !MatchAny("x/a[b.md", []string{"a[b.md"}) || !MatchAny("a.go", []string{"{a,b}.go"}) {
		t.Error("what cannot be read for sure still stands for itself")
	}
}
