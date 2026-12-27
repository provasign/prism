package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// A declaration's name is found past its annotations, comments and receiver:
// each of these gave the line or column of something else, in an answer that
// called itself complete.
func TestDeclNamePosition(t *testing.T) {
	for _, c := range []struct {
		lang, kind, name, src string
		line, col             int
	}{
		{"java", "method", "save", "@Operation(\n    summary = \"save the user\",\n    description = \"save (x)\")\n@Transactional\npublic void save(int a) {\n    save(a);\n}", 5, 13},
		{"java", "method", "save", "@Override public void save(int a) {}", 1, 23},
		{"java", "method", "save", "/**\n * save it: save(1)\n */\n@Named(\"save\") // save\npublic <T> void save(T a) {}", 5, 17},
		{"java", "constructor", "Point", "public Point(int x) {}", 1, 8},
		{"java", "class", "Route", "@Route(\"x\")\npublic class Route extends Base<Route> {", 2, 14},
		{"java", "annotation", "Named", "public @interface Named {", 1, 19},
		{"csharp", "method", "Hold", "[Route(\"Hold\")]\n[HttpPost, Produces(typeof(Hold))]\npublic IActionResult Hold()\n{", 3, 22},
		{"go", "method", "Error", "func (e Error) Error() string { return \"\" }", 1, 16},
		{"go", "method", "Error", "func (e *Error) Error() string { return \"\" }", 1, 17},
		{"go", "function", "Map", "func Map[T, U any](in []T, f func(T) U) []U {", 1, 6},
		{"go", "struct", "Error", "type Error struct {", 1, 6},
		{"python", "function", "save", "@app.route(\n    \"/save\",\n    methods=[\"POST\"],  # save(\n)\n@login_required\ndef save(a):\n    \"\"\"save\"\"\"", 6, 5},
		{"python", "class", "User", "@register(User=1)\nclass User(Base):", 2, 7},
		{"typescript", "method", "save", "@Post('save')\nasync save(@Body() a: number) {", 2, 7},
		{"typescript", "method", "save", "@Input() public save = (a: number) => 1", 1, 17},
		{"typescript", "function", "useIt", "export const useIt = (a: number) => useIt2(a)", 1, 14},
		{"typescript", "function", "load", "export async function load<T>(a: T) {", 1, 23},
		{"rust", "function", "parse", "#[instrument(name = \"parse\", skip(parse))]\npub fn parse<'a>(s: &'a str) -> &'a str {", 2, 8},
		{"kotlin", "function", "save", "@Named(\"save\")\nfun <T> T.save(a: Int) {}", 2, 11},
		{"kotlin", "function", "save", "fun `save`(a: Int) {}", 1, 6},
		{"swift", "function", "save", "@objc(save:)\nfunc save(_ a: Int) {}", 2, 6},
		{"php", "method", "save", "#[Route('/save', name: 'save')]\n// save(\n# save(\npublic function save($a) {}", 4, 17},
		{"cpp", "function", "save", "[[nodiscard]] int Store::save(int a) {", 1, 26},
		{"ruby", "method", "save", "def save a, b", 1, 5},
		{"go", "function", "Gone", "func Other() {}", 0, 0},
	} {
		src := append([]string{"// line before"}, strings.Split(c.src, "\n")...)
		d := grove.SymbolRecord{Name: c.name, Kind: c.kind, Language: c.lang, Span: grove.SpanInfo{Start: 2, End: len(src)}}
		line, col := declNamePosition(src, d)
		want := c.line
		if want > 0 {
			want++
		}
		if line != want || col != c.col {
			t.Errorf("%s %s in %q: %d:%d, want %d:%d", c.lang, c.name, c.src, line, col, want, c.col)
		}
	}
}

// Every occurrence on a line is an edit, and a namesake on it is not one.
func TestEditSitesEveryAccessOnALine(t *testing.T) {
	h := evidenceHandler(t, map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.22\n",
		"e.go":   "package app\n\ntype E struct{ count int }\n\ntype F struct{ count int }\n\nfunc (e *E) Add(f F) {\n\te.count = e.count + f.count\n}\n",
	})
	raw, err := h.Invoke("prism_change_impact", map[string]any{"query": "E.count"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(toStrings(anySlice(raw.(map[string]any)["editSites"])), "\n")
	if !strings.Contains(joined, "e.go:8:4:") || !strings.Contains(joined, "e.go:8:14:") || strings.Contains(joined, "e.go:8:24:") {
		t.Fatalf("sites:\n%s", joined)
	}
}

// change-impact --diff and references keep every site however the rows are
// written: past 150 they are per file, and the diff's sites were all lost.
func TestDiffAndReferencesPastTheRowLimit(t *testing.T) {
	callers := func(args string, n int) string {
		var b strings.Builder
		b.WriteString("package m\n")
		for i := 0; i < n; i++ {
			a := args
			if i >= 200 {
				a = "1"
			}
			fmt.Fprintf(&b, "\nfunc C%d() { Do(%s) }\n", i, a)
		}
		return b.String()
	}
	h, dir := apiDiffSetup(t, map[string]string{"do.go": "package m\n\nfunc Do(a int) {}\n", "c.go": callers("1", 230)}, nil)
	writeIn(t, dir, "do.go", "package m\n\nfunc Do(a, b int) {}\n")
	writeIn(t, dir, "c.go", callers("1, 2", 230))
	out, err := h.toolChangeImpactDiff(t.Context(), map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	change := anyMaps(out.(map[string]any)["changes"])[0]
	if change["touchedCount"] != 201 || change["untouchedCount"] != 30 {
		t.Fatalf("touched %v untouched %v", change["touchedCount"], change["untouchedCount"])
	}
	text := renderImpactDiffText(out.(map[string]any))
	if !strings.Contains(text, "201 site(s) the diff touched, 30 it did not") || !strings.Contains(text, "c.go:403:15: func C200() { Do(1) }") {
		t.Fatalf("text:\n%.2000s", text)
	}

	refs, err := h.toolReferences(t.Context(), map[string]any{"name": "Do", "file": "do.go", "kind": "call"})
	if err != nil {
		t.Fatal(err)
	}
	if n := refs.(map[string]any)["count"]; n != 230 {
		t.Fatalf("references --kind call: %v", n)
	}
}

// Past the per-file form's limit the files and their counts are still given.
func TestEditCollectorCountsForm(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.py"), []byte(strings.Repeat("x = write(1)\n", editSitesFileMax+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	c := newEditCollector(dir)
	for i := 1; i <= editSitesFileMax+1; i++ {
		c.add("a.py", i, 0, "write")
	}
	rows, keys := c.finish()
	if len(rows) != 1 || rows[0] != "a.py (2001)" || len(keys) != editSitesFileMax+1 {
		t.Fatalf("rows %v, %d keys", rows, len(keys))
	}
	out := map[string]any{}
	h := &Handler{Root: dir}
	h.attachEditSites(context.Background(), out, &grove.ChangeImpactResult{}, c, "write", nil)
	if got := formatEditSitesText(out); !strings.HasPrefix(got, "editSites (2001 in 1 files; every occurrence this change touches, too many to give each position") {
		t.Fatalf("text:\n%s", got)
	}
}
