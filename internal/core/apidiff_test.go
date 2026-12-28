package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

func apiDiffFixture(t *testing.T, base, edits map[string]string) *APIDiffResult {
	t.Helper()
	h, _ := apiDiffSetup(t, base, edits)
	res, err := h.APIDiff(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// apiDiffSetup commits base in a fresh repository, then writes edits to the
// working tree without staging them.
func apiDiffSetup(t *testing.T, base, edits map[string]string) (*Handler, string) {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	for rel, content := range base {
		write(rel, content)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatalf("grove ensure: %v", err)
	}
	t.Cleanup(gc.Shutdown)
	for rel, content := range edits {
		if content == "" {
			_ = os.Remove(filepath.Join(dir, rel))
			continue
		}
		write(rel, content)
	}
	return NewHandler(config.Default(), dir, gc), dir
}

func TestAPIDiffIdentityParsers(t *testing.T) {
	for _, tc := range []struct {
		name, file, content, want string
	}{
		{"go", "go.mod", "module github.com/a/b/v2 // two\n\ngo 1.22\n", "github.com/a/b/v2"},
		{"npm", "package.json", `{"name": "@acme/lib", "version": "1.0.0"}`, "@acme/lib"},
		{"maven", "pom.xml", "<project><parent><groupId>org.acme</groupId><artifactId>p</artifactId></parent><artifactId>lib</artifactId></project>", "org.acme:lib"},
		{"maven own group", "pom.xml", "<project><groupId>com.x</groupId><artifactId>lib</artifactId><dependencies><dependency><groupId>g</groupId><artifactId>d</artifactId></dependency></dependencies></project>", "com.x:lib"},
		{"cargo", "Cargo.toml", "[package]\nname = \"mycrate\" # c\nversion = \"1.0.0\"\n[dependencies]\nname = \"no\"\n", "mycrate"},
		{"pep 621", "pyproject.toml", "[build-system]\nrequires = []\n[project]\nname = 'pkg'\n", "pkg"},
		{"poetry", "pyproject.toml", "[tool.poetry]\nname = \"pkg2\"\n", "pkg2"},
		{"empty", "go.mod", "", ""},
	} {
		if got := apiIdentityManifests[tc.file].parse([]byte(tc.content)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A new major version's module path breaks every importer though no symbol
// changed (Prism v2.0.0 was reported additions-only before this check).
func TestAPIDiffModulePathChangeIsBreaking(t *testing.T) {
	res := apiDiffFixture(t, map[string]string{"lib/lib.go": "package lib\n\nfunc Keep() {}\n"},
		map[string]string{"go.mod": "module example.com/m/v2\n\ngo 1.22\n"})
	if res.Verdict != "breaking" || len(res.Breaking) != 1 || res.Breaking[0].Kind != "identity" ||
		res.Breaking[0].Before != "example.com/m" || res.Breaking[0].After != "example.com/m/v2" {
		t.Fatalf("module path change: %+v", res)
	}
	if !strings.Contains(APIDiffText(res), "Go module path") {
		t.Errorf("text does not name the change:\n%s", APIDiffText(res))
	}
}

// Untracked files are not the published API: left out and counted, unless
// asked for; a staged new file counts.
func TestAPIDiffSkipsUntrackedFiles(t *testing.T) {
	h, dir := apiDiffSetup(t, map[string]string{"lib/lib.go": "package lib\n\nfunc Keep() {}\n"},
		map[string]string{"scratch/notes.go": "package scratch\n\nfunc Scratch() {}\n"})
	res, err := h.APIDiff(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 0 || res.SkippedUntracked != 1 || res.Verdict != "compatible" {
		t.Fatalf("untracked file was compared: %+v", res)
	}
	if !strings.Contains(APIDiffText(res), "--include-untracked") {
		t.Errorf("text does not say what was left out:\n%s", APIDiffText(res))
	}
	res, err = h.APIDiffWith(t.Context(), "HEAD", APIDiffOptions{IncludeUntracked: true})
	if err != nil || len(res.Added) != 1 {
		t.Fatalf("--include-untracked: %+v %v", res, err)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "scratch/notes.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	res, err = h.APIDiff(t.Context(), "HEAD")
	if err != nil || len(res.Added) != 1 || res.SkippedUntracked != 0 {
		t.Fatalf("staged new file: %+v %v", res, err)
	}
}

const apiLibBase = `package lib

type Store interface {
	Get(k string) string
}

func Open(path string) Store { return nil }

func Close() {}

func Helper() int { return 1 }

func Keep() {}
`

// MKT-07: each kind of exported-API change is classified, and the verdict
// follows the worst one.
func TestAPIDiffClassifiesChanges(t *testing.T) {
	res := apiDiffFixture(t, map[string]string{
		"lib/lib.go":       apiLibBase,
		"app/app.go":       "package app\n\nimport \"example.com/m/lib\"\n\nfunc Run() { lib.Close(); _ = lib.Open(\"x\") }\n",
		"internal/x/x.go":  "package x\n\nfunc Gone() {}\n",
		"cmd/tool/main.go": "package main\n\nfunc Flag() {}\n\nfunc main() {}\n",
	}, map[string]string{
		"cmd/tool/main.go": "package main\n\nfunc main() {}\n",
		"lib/lib.go": `package lib

type Store interface {
	Get(k string) string
	Put(k, v string)
}

func Open(path string, readOnly bool) Store { return nil }

func helper() int { return 1 }

func Keep() {}

func New() Store { return nil }
`,
		"internal/x/x.go": "package x\n",
	})
	if res.Verdict != "breaking" {
		t.Fatalf("verdict %q", res.Verdict)
	}
	got := map[string]string{}
	for _, c := range res.Breaking {
		got[c.Symbol] = c.Kind
	}
	want := map[string]string{"Close": "removed", "Helper": "unexported", "Open": "signature", "Store.Put": "interface-member"}
	for sym, kind := range want {
		if got[sym] != kind {
			t.Errorf("%s: kind %q, want %q (all: %v)", sym, got[sym], kind, got)
		}
	}
	if _, ok := got["Gone"]; ok {
		t.Error("a Go internal/ package is not public API")
	}
	if _, ok := got["Flag"]; ok {
		t.Error("a Go main package is not public API")
	}
	if len(res.Added) != 1 || res.Added[0].Symbol != "New" {
		t.Errorf("added = %+v", res.Added)
	}
	text := APIDiffText(res)
	if !strings.Contains(text, "callers: app/app.go:5:Run") {
		t.Errorf("signature change lists no caller:\n%s\n%+v", text, res.Breaking)
	}
}

func TestAPIDiffAdditionsOnly(t *testing.T) {
	res := apiDiffFixture(t, map[string]string{"lib/lib.go": apiLibBase},
		map[string]string{"lib/lib.go": apiLibBase + "\nfunc Extra() {}\n\nfunc private() {}\n"})
	if res.Verdict != "additions-only" || len(res.Added) != 1 || len(res.Breaking) != 0 {
		t.Fatalf("got %+v", res)
	}
}

// What the text of a signature does not show is breaking too.
func TestAPIDiffOutsideTheSignature(t *testing.T) {
	res := apiDiffFixture(t, map[string]string{"a.ts": "export function f() {}\n", "A.cs": "public class A {\n    public event Action<int> E;\n    private int n;\n}\n",
		"B.kt": "object B {\n    @JvmStatic fun f(x: Int) {}\n}\n"},
		map[string]string{"a.ts": "function f() {}\n", "A.cs": "public class A {\n    public event Action<string> E;\n    private long n;\n}\n",
			"B.kt": "object B {\n    fun f(x: Int) {}\n}\n"})
	if len(res.Breaking) != 3 {
		t.Errorf("%+v", res)
	}
}
