package textsearch

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// eachBackend runs fn once with each search engine this machine has.
func eachBackend(t *testing.T, fn func(t *testing.T)) {
	Backend()
	was, wasPath := backend, backendPath
	defer func() { backend, backendPath = was, wasPath }()
	for name, p := range map[string]string{
		"rg":     lookup("rg", "/opt/homebrew/bin/rg", "/usr/local/bin/rg", "/usr/bin/rg"),
		"grep":   lookup("grep", "/usr/bin/grep", "/bin/grep"),
		"native": "native",
	} {
		if p == "" {
			continue
		}
		backend, backendPath = name, p
		largeLists.key = ""
		t.Run(name, fn)
	}
}

func put(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func filesOf(r Result) string {
	var out []string
	for _, h := range r.Hits {
		out = append(out, h.File)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func countedFiles(r CountResult) string {
	var out []string
	for _, f := range r.Files {
		out = append(out, f.File)
	}
	return strings.Join(out, " ")
}

// A file left out for its size is named when it holds the term, and only
// then; naming it, or asking for any size, searches it.
func TestLargeFilesAreNamedOrSearched(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("x", 3<<20) // one line, longer than any buffer
	put(t, root, "db/big.sql", long+"\nneedle\n")
	put(t, root, "db/other.sql", long+"\n")
	put(t, root, "a.txt", "needle\n")
	eachBackend(t, func(t *testing.T) {
		large, complete := LargeFiles(t.Context(), root, "needle", Options{})
		r := Search(t.Context(), root, "needle", Options{})
		if Backend() == "grep" { // no limit
			if filesOf(r) != "a.txt db/big.sql" || len(large) != 0 {
				t.Fatalf("hits %v, large %v", filesOf(r), large)
			}
		} else {
			if filesOf(r) != "a.txt" {
				t.Errorf("hits %v", filesOf(r))
			}
			if !complete || len(large) != 1 || large[0].File != "db/big.sql" || large[0].Matches != 1 {
				t.Errorf("large %+v, complete %v", large, complete)
			}
			if none, _ := LargeFiles(t.Context(), root, "absent", Options{}); len(none) != 0 {
				t.Errorf("a large file without the term was named: %v", none)
			}
			if other, _ := LargeFiles(t.Context(), root, "needle", Options{Paths: []string{"a.txt"}}); len(other) != 0 {
				t.Errorf("a large file outside the scope was named: %v", other)
			}
		}
		if r := Search(t.Context(), root, "needle", Options{AnySize: true}); filesOf(r) != "a.txt db/big.sql" {
			t.Errorf("any size: %+v", r.Hits)
		}
		o := Options{Paths: []string{"db/big.sql"}}
		if r := Search(t.Context(), root, "needle", o); filesOf(r) != "db/big.sql" {
			t.Errorf("named: %v", filesOf(r))
		}
		if c := Count(t.Context(), root, "needle", o); c.TotalHits != 1 {
			t.Errorf("named, counted: %+v", c)
		}
		if large, _ := LargeFiles(t.Context(), root, "needle", o); len(large) != 0 {
			t.Errorf("a file searched by name was called left out: %v", large)
		}
	})
}

// A ":" in a file name, a file that cannot be opened, the user's ripgrep
// settings and a glob with a directory in it: each made matches vanish from
// an answer that said it was complete.
func TestSearchLosesNoFileUnsaid(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a.txt", "needle\n")
	put(t, root, "tests/z.go", "needle\n")
	put(t, root, "tests/deep/y.go", "needle\n")
	want := "a.txt tests/deep/y.go tests/z.go"
	if runtime.GOOS != "windows" {
		put(t, root, "2024:01.sql", "needle\n")
		want = "2024:01.sql " + want
		put(t, root, "secret.txt", "needle\n")
		if err := os.Chmod(filepath.Join(root, "secret.txt"), 0); err != nil {
			t.Fatal(err)
		}
	}
	settings := filepath.Join(t.TempDir(), "ripgreprc")
	if err := os.WriteFile(settings, []byte("--glob=!tests/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RIPGREP_CONFIG_PATH", settings)
	eachBackend(t, func(t *testing.T) {
		r := Search(t.Context(), root, "needle", Options{})
		if filesOf(r) != want {
			t.Errorf("hits %q, want %q", filesOf(r), want)
		}
		c := Count(t.Context(), root, "needle", Options{})
		if countedFiles(c) != want || !c.Complete {
			t.Errorf("count %q complete %v, want %q", countedFiles(c), c.Complete, want)
		}
		if runtime.GOOS != "windows" && os.Getuid() != 0 {
			for _, unread := range [][]string{r.Unreadable, c.Unreadable} {
				if strings.Join(unread, " ") != "secret.txt" {
					t.Errorf("unreadable %v", unread)
				}
			}
			none := Search(t.Context(), root, "absent", Options{Adaptive: true})
			if len(none.Hits) != 0 || strings.Join(none.Unreadable, " ") != "secret.txt" {
				t.Errorf("no match, and a file unread: %+v", none)
			}
		}
		for glob, files := range map[string]string{"tests/**": "tests/deep/y.go tests/z.go", "tests/*.go": "tests/z.go", "*.go": "tests/deep/y.go tests/z.go"} {
			if c := Count(t.Context(), root, "needle", Options{Glob: []string{glob}}); countedFiles(c) != files || c.TotalHits != len(strings.Fields(files)) {
				t.Errorf("count with %s: %+v, want %s", glob, c, files)
			}
			if r := Search(t.Context(), root, "needle", Options{Glob: []string{glob}, Adaptive: true}); filesOf(r) != files || !r.ResultsComplete {
				t.Errorf("search with %s: %+v, want %s", glob, r, files)
			}
		}
	})
}

// "/prism" in .gitignore is the root's binary, not cmd/prism.
func TestRootOnlyIgnoreRules(t *testing.T) {
	root := t.TempDir()
	put(t, root, ".gitignore", "/prism\nbuild/out\nvendor\n")
	put(t, root, "prism/x.go", "needle\n")
	put(t, root, "cmd/prism/main.go", "needle\n")
	put(t, root, "build/out/x.go", "needle\n")
	put(t, root, "build/in/x.go", "needle\n")
	put(t, root, "sub/vendor/x.go", "needle\n")
	put(t, root, "root.go", "needle\n")
	want := "build/in/x.go cmd/prism/main.go root.go"
	eachBackend(t, func(t *testing.T) {
		if r := Search(t.Context(), root, "needle", Options{}); filesOf(r) != want || r.TotalHits != 0 && r.TotalHits != 3 {
			t.Errorf("hits %q (%d), want %q", filesOf(r), r.TotalHits, want)
		}
		if c := Count(t.Context(), root, "needle", Options{}); countedFiles(c) != want {
			t.Errorf("count %q, want %q", countedFiles(c), want)
		}
	})
}
