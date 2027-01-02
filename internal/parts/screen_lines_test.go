package parts

import (
	"bytes"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// Matching only the lines near a word must decide as matching whole files
// does. The sources of this repository and the fixtures in them hold most
// forms of most rules.
func TestScreeningWindows(t *testing.T) {
	files, unsafe := 0, 0
	for _, root := range []string{"../..", os.Getenv("PRISM_SCREENING_ROOT")} {
		if root == "" {
			continue
		}
		must(t, fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if base := d.Name(); base != "." && strings.HasPrefix(base, ".") || base == "node_modules" || name == "docs/research" {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !sourceCode(name) && !strings.HasSuffix(name, ".md") && !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
				return nil
			}
			data, err := fs.ReadFile(os.DirFS(root), name)
			if err != nil || len(data) > 128<<10 || bytes.IndexByte(data, 0) >= 0 {
				return err
			}
			files++
			whole := [][]byte{data}
			want := unsafeText(name, whole, whole, whole)
			near, tokens, digits := screenedText(data)
			if got := unsafeText(name, near, tokens, digits); got != want {
				t.Errorf("%s: whole file %v, near words %v", name, want, got)
			}
			if want {
				unsafe++
			}
			return nil
		}))
	}
	t.Logf("%d files, %d withheld", files, unsafe)
	if files < 300 || unsafe < 20 {
		t.Fatal("too few files to compare")
	}
}

func TestLinesAround(t *testing.T) {
	word := [][]byte{[]byte("x")}
	for _, tc := range []struct {
		text   string
		blocks string
	}{
		{"", ""},
		{"x", "x"},
		{"a\nb\nc\nx\nd\ne\nf", "b\nc\nx\nd\n"},
		{"x\nx\nd\ne\nf\ng\nh\nx", "x\nx\nd\n|g\nh\nx"},
		{"x\na\nb\nc\nx\n", "x\na\nb\nc\nx\n"},
		{"a\n\nx\n", "a\n\nx\n"},
	} {
		got := string(bytes.Join(linesAround([]byte(tc.text), []byte(tc.text), word, 2, 1), []byte("|")))
		if got != tc.blocks {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.blocks)
		}
	}
	if got := digitLines([]byte("a 123-45-6789\nb 12 34\n4111 1111 1111 1111")); len(got) != 2 {
		t.Errorf("%q", got)
	}
}
