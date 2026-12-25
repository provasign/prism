package textsearch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The class is written the POSIX way: `[^\w$]` means "not a word
// character" to ripgrep and Go, and "not a backslash, a w or a $" to grep.
const classAndWildcard = `\b(get|post|put)\b.*[^[:alnum:]_$]create\b`

func classAndWildcardRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	src := "const router = Router();\nrouter.post('/', orders.create);\nrouter.get('/:id', orders.recreate);\nbpostb [^w$]createb\n"
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "routes.js"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// A regex with a class written with a backslash and a wildcard finds its
// line whatever runs the search. On Windows, Git's grep took the pattern
// from its command line without the backslashes and found nothing, so a
// handler passed by reference had no route (TestLinkServerNodeRouteCallers).
func TestRegexWithClassAndWildcardFindsItsLine(t *testing.T) {
	root := classAndWildcardRepo(t)
	res := Search(context.Background(), root, classAndWildcard, Options{Regex: true, CaseSensitive: true, MaxHits: 20, MaxPerFile: 20})
	if len(res.Hits) != 1 || filepath.ToSlash(res.Hits[0].File) != "src/routes.js" || res.Hits[0].Line != 2 {
		t.Fatalf("backend %s: hits %+v; want src/routes.js:2 only", res.Backend, res.Hits)
	}
	if c := Count(context.Background(), root, classAndWildcard, Options{Regex: true, CaseSensitive: true}); !c.Complete || c.TotalHits != 1 {
		t.Fatalf("backend %s: count %+v; want 1", c.Backend, c)
	}
}

// The same through grep with the pattern on standard input, as Windows
// runs it, on any machine that has grep.
func TestGrepTakesItsPatternOnStandardInput(t *testing.T) {
	if _, err := exec.LookPath("grep"); err != nil {
		t.Skip("no grep")
	}
	was := grepPatternOnStdin
	grepPatternOnStdin = true
	defer func() { grepPatternOnStdin = was }()
	if args, stdin := grepPattern("a|b"); len(args) != 2 || args[0] != "-f" || args[1] != "-" || stdin != "a|b\n" {
		t.Fatalf("grepPattern = %q, %q", args, stdin)
	}
	root := classAndWildcardRepo(t)
	for _, regex := range []bool{true, false} {
		pattern, want := classAndWildcard, 2
		if !regex {
			pattern, want = "[^w$]createb", 4 // a fixed string
		}
		opts := Options{Regex: regex, CaseSensitive: true, MaxHits: 20, MaxPerFile: 20}.withDefaults()
		res, ok := runGrep(context.Background(), root, pattern, opts)
		if !ok || len(res.Hits) != 1 || res.Hits[0].Line != want {
			t.Fatalf("regex %v: runGrep = %+v, %v; want line %d", regex, res.Hits, ok, want)
		}
		c, ok := runGrepCount(context.Background(), root, pattern, opts)
		if !ok || c.TotalHits != 1 {
			t.Fatalf("regex %v: runGrepCount = %+v, %v; want 1", regex, c, ok)
		}
	}
}
