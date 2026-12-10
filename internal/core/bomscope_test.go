package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBOMScopeLeftOut(t *testing.T) {
	root := t.TempDir()
	for f, body := range map[string]string{
		"go.mod":             "module example.com/m\n",
		"prism.yaml":         "bom_exclude: __fixtures__, docs/research\nbom_exclude: *.gen.c\n",
		"py/testdata/.keep":  "",
		"svc/go.mod":         "module example.com/svc\n",
		"svc/testdata/.keep": "",
	} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newBOMScope(root)
	for file, want := range map[string]string{
		"main.go":                   "",
		"internal/testdata/a/x.c":   leftOutGoTestdata, // the root go.mod covers it
		"svc/testdata/k.java":       leftOutGoTestdata,
		"testdata.go":               "",
		"web/__fixtures__/x.js":     leftOutConfigured,
		"web/fixtures/x.js":         "",
		"docs/research/h/a.py":      leftOutConfigured,
		"docs/researchers/a.py":     "",
		"lib/codec.gen.c":           leftOutConfigured,
		"other/research/docs/a.py":  "",
		"internal/testdatax/a/x.c":  "",
		"vendor/testdata/x.c":       leftOutGoTestdata,
		"nested/docs/research/x.py": "",
	} {
		if got := s.leftOut(file); got != want {
			t.Errorf("leftOut(%s) = %q, want %q", file, got, want)
		}
	}
}

// Outside a Go module, testdata is an ordinary directory.
func TestBOMScopeTestdataNeedsGoModule(t *testing.T) {
	s := newBOMScope(t.TempDir())
	if got := s.leftOut("src/testdata/x.py"); got != "" {
		t.Errorf("leftOut = %q; a repository without go.mod has no Go testdata", got)
	}
}

// A key or certificate file left out counts in the note with the source
// files, each file once.
func TestBOMScopeNoteWithFilesLeftOut(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newBOMScope(root)
	counted, note := s.filter(map[string][]string{"main.go": nil, "a/testdata/x.go": nil})
	if len(counted) != 1 || note != "1 file(s) under Go testdata (a/testdata)" {
		t.Fatalf("filter = %v, %q", counted, note)
	}
	got := s.noteWith([]string{"b/testdata/key.pem", "b/testdata/cert.pem", "a/testdata/x.go"})
	if want := "3 file(s) under Go testdata (a/testdata, b/testdata)"; got != want {
		t.Errorf("noteWith = %q, want %q", got, want)
	}
}
