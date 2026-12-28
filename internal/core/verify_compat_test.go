package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

func TestGoAddedTrailingVariadic(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		want          bool
	}{
		{"func f(x int) int", "func f(x int, opts ...string) int", true},
		{"func (h *Handler) f(x int)", "func (h *Handler) f(x int, opts ...string)", true},
		{"func f(x int)", "func f(x string, opts ...string)", false},
		{"func f(x int) int", "func f(x int, opts ...string) string", false},
		{"func f(x int)", "func f(x int, opts string)", false},
		{"func f(x int)", "func g(x int, opts ...string)", false},
		{"nonsense", "func f(x int, opts ...string)", false},
	} {
		if got := goAddedTrailingVariadic(tc.before, tc.after); got != tc.want {
			t.Errorf("goAddedTrailingVariadic(%q, %q) = %v, want %v", tc.before, tc.after, got, tc.want)
		}
	}
}

func TestVerifyOptionalGoVariadicDoesNotFlagValidCallers(t *testing.T) {
	h, dir, _ := verifyFixture(t)
	path := filepath.Join(dir, "core", "core.go")
	if err := os.WriteFile(path, []byte("package core\n\ntype S struct{}\n\nfunc (S) Do(x string, n ...int) string { return x }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := h.Invoke("prism_verify", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["verdict"] != "complete" || len(anySlice(m["missedSites"])) != 0 {
		t.Fatalf("optional variadic parameter flagged existing callers: %v", m)
	}
}

func TestSameGoSignatureTypes(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		want          bool
	}{
		{"func (windsurfHarness) Apply(r *mcpRegistration) (string, bool)", "func (windsurfHarness) Apply(*mcpRegistration) (string, bool)", true},
		{"func f(a, b int) (n int, err error)", "func f(x int, y int) (int, error)", true},
		{"func (s *S) f(x int)", "func (t *S) f(y int)", true},
		{"func f(a, b int)", "func f(a int, b string)", false},
		{"func f(a int)", "func f(a int, b int)", false},
		{"func (s S) f(x int)", "func (s *S) f(x int)", false},
		{"func f(x int) int", "func g(x int) int", false},
		{"func f[T any](x T)", "func f[U any](x U)", false}, // type parameters stay strict
		{"nonsense", "func f(x int)", false},
	} {
		if got := sameGoSignatureTypes(tc.before, tc.after); got != tc.want {
			t.Errorf("sameGoSignatureTypes(%q, %q) = %v, want %v", tc.before, tc.after, got, tc.want)
		}
	}
	// Other languages keep the text comparison: callers can pass arguments by name.
	py := grove.SymbolChange{SignatureChanged: true,
		Before: &grove.SymbolRecord{Language: "python", Signature: "def f(a)"},
		After:  &grove.SymbolRecord{Language: "python", Signature: "def f(b)"}}
	if !signatureChanged(py) {
		t.Error("a Python parameter rename must stay a signature change")
	}
}

// BUG-VERIFY-02: renaming or dropping a Go parameter name changes no caller,
// so verify must not report the callers as missed.
func TestVerifyGoParameterRenameIsNotASignatureChange(t *testing.T) {
	for _, src := range []string{
		"package core\n\ntype S struct{}\n\nfunc (S) Do(y string) string { return y }\n",
		"package core\n\ntype S struct{}\n\nfunc (S) Do(string) string { return \"\" }\n",
	} {
		h, dir, _ := verifyFixture(t)
		if err := os.WriteFile(filepath.Join(dir, "core", "core.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := h.Invoke("prism_verify", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		m := out.(map[string]any)
		if len(anySlice(m["missedSites"])) != 0 {
			t.Fatalf("parameter-name edit flagged callers: %v", m)
		}
	}
}

func TestSyntheticAnonymousJavaSymbol(t *testing.T) {
	for _, tc := range []struct {
		file, name string
		want       bool
	}{
		{"src/Builder.java", "Builder.<anonymous@286:43>.match", true},
		{"src/Builder.java", "Builder.NamedMatcher.match", false},
		{"src/builder.go", "Builder.<anonymous@286:43>.match", false},
	} {
		got := isSyntheticAnonymousJavaSymbol(grove.SymbolRecord{
			FilePath: tc.file, QualifiedName: tc.name,
		})
		if got != tc.want {
			t.Errorf("isSyntheticAnonymousJavaSymbol(%q, %q) = %v, want %v", tc.file, tc.name, got, tc.want)
		}
	}
}

// variadicRepo commits base files, applies edits on top, and runs verify.
func variadicVerify(t *testing.T, base, edits map[string]string) map[string]any {
	t.Helper()
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/v\n\ngo 1.26\n")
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
	h := NewHandler(config.Default(), dir, gc)
	for rel, content := range edits {
		write(rel, content)
	}
	out, err := h.Invoke("prism_verify", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)
}

func TestVerifyGoVariadicStillFlagsInterfaceImplementation(t *testing.T) {
	m := variadicVerify(t, map[string]string{
		"core/core.go": "package core\n\ntype Doer interface {\n\tDo(x string) string\n}\n\ntype S struct{}\n\nfunc (S) Do(x string) string { return x }\n\nvar _ Doer = S{}\n",
		"use/use.go":   "package use\n\nimport \"example.com/v/core\"\n\nfunc Run(d core.Doer) string { return d.Do(\"a\") }\n",
	}, map[string]string{
		"core/core.go": "package core\n\ntype Doer interface {\n\tDo(x string) string\n}\n\ntype S struct{}\n\nfunc (S) Do(x string, n ...int) string { return x }\n\nvar _ Doer = S{}\n",
	})
	if m["verdict"] == "complete" {
		t.Fatalf("S no longer implements Doer, but verify said complete: %v", m)
	}
}

func TestVerifyGoVariadicStillFlagsFunctionValue(t *testing.T) {
	m := variadicVerify(t, map[string]string{
		"core/core.go": "package core\n\nfunc Do(x string) string { return x }\n",
		"use/use.go":   "package use\n\nimport \"example.com/v/core\"\n\nvar Hook func(string) string = core.Do\n\nfunc Run() string { return core.Do(\"a\") }\n",
	}, map[string]string{
		"core/core.go": "package core\n\nfunc Do(x string, n ...int) string { return x }\n",
	})
	if m["verdict"] == "complete" {
		t.Fatalf("Hook's type no longer matches core.Do, but verify said complete: %v", m)
	}
}

func TestVerifyGoVariadicIgnoresUntypedBinding(t *testing.T) {
	m := variadicVerify(t, map[string]string{
		"core/core.go": "package core\n\nfunc Do(x string) string { return x }\n\nvar local = Do\n\nfunc Self() string { f := Do; return f(\"b\") }\n",
	}, map[string]string{
		"core/core.go": "package core\n\nfunc Do(x string, n ...int) string { return x }\n\nvar local = Do\n\nfunc Self() string { f := Do; return f(\"b\") }\n",
	})
	if m["verdict"] != "complete" || len(anySlice(m["missedSites"])) != 0 {
		t.Fatalf("untyped bindings still compile, but verify flagged them: %v", m)
	}
}

func TestVerifyGoVariadicStillFlagsMethodValue(t *testing.T) {
	m := variadicVerify(t, map[string]string{
		"core/core.go": "package core\n\ntype S struct{}\n\nfunc (S) Do(x string) string { return x }\n",
		"use/use.go":   "package use\n\nimport \"example.com/v/core\"\n\nvar Hook func(string) string = core.S{}.Do\n\nfunc Run() string { return core.S{}.Do(\"a\") }\n",
	}, map[string]string{
		"core/core.go": "package core\n\ntype S struct{}\n\nfunc (S) Do(x string, n ...int) string { return x }\n",
	})
	if m["verdict"] == "complete" {
		t.Fatalf("Hook's type no longer matches S.Do, but verify said complete: %v", m)
	}
}

func TestVerifyGoVariadicIgnoresUntypedMethodValue(t *testing.T) {
	m := variadicVerify(t, map[string]string{
		"core/core.go": "package core\n\ntype S struct{}\n\nfunc (S) Do(x string) string { return x }\n\nfunc Self(s S) string { f := s.Do; return f(\"b\") }\n",
	}, map[string]string{
		"core/core.go": "package core\n\ntype S struct{}\n\nfunc (S) Do(x string, n ...int) string { return x }\n\nfunc Self(s S) string { f := s.Do; return f(\"b\") }\n",
	})
	if m["verdict"] != "complete" || len(anySlice(m["missedSites"])) != 0 {
		t.Fatalf("an untyped method value still compiles, but verify flagged it: %v", m)
	}
}

func TestGoChangedResults(t *testing.T) {
	for _, tc := range []struct {
		before, after string
		want          []int
		total         int
		ok            bool
	}{
		{"func f(x int) (a, b []string, n, plain int)", "func f(x int) (a, b []string, n int, formats [5]int)", []int{3}, 4, true},
		{"func (s *S) f() (int, error)", "func (s *S) f() (string, error)", []int{0}, 2, true},
		{"func f() int", "func f() (n int)", nil, 1, false},          // a name only: no change
		{"func f() int", "func f() (int, error)", nil, 0, false},     // a result added
		{"func f(x int) int", "func f(x string) int", nil, 0, false}, // a parameter changed
		{"func f(x int) int", "func f(x string) string", nil, 0, false},
		{"nonsense", "func f() int", nil, 0, false},
	} {
		got, total, ok := goChangedResults(tc.before, tc.after)
		if ok != tc.ok || total != tc.total || fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("goChangedResults(%q, %q) = %v, %d, %v; want %v, %d, %v", tc.before, tc.after, got, total, ok, tc.want, tc.total, tc.ok)
		}
	}
}

func TestGoCallDiscards(t *testing.T) {
	changed, total := []int{4}, 5
	for line, want := range map[string]bool{
		"\tpicks, _, _, hidden, _ := s.candidates(ctx, nil, allow, nil, []uint64{h})":      true,
		"\tpicks, direct, searched, hidden, plain := s.candidates(ctx, refs, allow, x, h)": false,
		"\tif _, _, _, _, _ = candidates(ctx); true {":                                     true,
		"\tvar a, b, c, d, _ = store.idx.candidates(ctx)":                                  true,
		"\tpicks, _, _, _ := s.candidates(ctx)":                                            false, // not this many results
		"\tpicks, _, _, hidden, _ := s.other(ctx)":                                         false,
		"\treturn s.candidates(ctx)":                                                       false,
		"\tuse(s.candidates(ctx))":                                                         false,
		"\t_, _, _, _, _ = candidates(ctx).x":                                              false,
		"\t_, _, _, _, _ = candidates(f(\")\"), b) // c":                                   true,
		"\tif _, _, _, _, _ = candidates(ctx); candidates(ctx) > 60 {":                     false,
		"\t_, _, _, _, _ = candidates(1,":                                                  false, // the rest is not seen
		"\tok := a == candidates(ctx)":                                                     false,
		"":                                                                                 false,
	} {
		if got := goCallDiscards(line, "candidates", changed, total); got != want {
			t.Errorf("goCallDiscards(%q) = %v, want %v", line, got, want)
		}
	}
}

// A Go result changed type. A caller that assigns it to the blank
// identifier compiles unchanged and is not a missed site (the link server's
// Store.candidates, PR 148); one that uses it still is.
func TestVerifyGoChangedResultSkipsCallersThatDiscardIt(t *testing.T) {
	base := map[string]string{
		"core/core.go": "package core\n\nfunc Count() (string, int) { return \"a\", 1 }\n",
		"use/use.go":   "package use\n\nimport \"example.com/v/core\"\n\nfunc Name() string {\n\tname, _ := core.Count()\n\treturn name\n}\n",
	}
	edit := map[string]string{"core/core.go": "package core\n\nfunc Count() (string, [2]int) { return \"a\", [2]int{1, 2} }\n"}
	if m := variadicVerify(t, base, edit); m["verdict"] != "complete" || len(anySlice(m["missedSites"])) != 0 {
		t.Fatalf("a caller that discards the changed result was flagged: %v", m)
	}
	base["use/use.go"] = "package use\n\nimport \"example.com/v/core\"\n\nfunc N() int {\n\t_, n := core.Count()\n\treturn n\n}\n"
	m := variadicVerify(t, base, edit)
	if m["verdict"] == "complete" || len(anySlice(m["missedSites"])) != 1 {
		t.Fatalf("a caller that uses the changed result was not flagged: %v", m)
	}
}

func TestCallEnd(t *testing.T) {
	src := strings.Split(`r, ok := runLineTool(ctx, root, os.Args[0],
	[]string{"-test.run=^Helper$"},
	[]string{"A=1"}, "",
	Options{MaxHits: 10})
results <- result{r, ok}
go run(ctx, func() {
	work()
})
x := f(1, 2)
y := g(a,
	b`, "\n")
	at := func(n int) string {
		if n < 1 || n > len(src) {
			return ""
		}
		return src[n-1]
	}
	for line, want := range map[int]int{1: 4, 5: 5, 6: 6, 9: 9, 10: 10} {
		if got := callEnd(at, line); got != want {
			t.Errorf("callEnd(%d) = %d, want %d", line, got, want)
		}
	}
}

// A call whose arguments run over several lines gains an argument on a
// line of its own. The call was edited; the line that names the callee was
// not. An untouched call in the same function is still a missed site.
func TestVerifyCallEditedOnAContinuationLine(t *testing.T) {
	base := map[string]string{
		"core/core.go": "package core\n\nfunc F(a int) int { return a }\n",
		"use/use.go":   "package use\n\nimport \"example.com/v/core\"\n\nfunc Run() int {\n\treturn core.F(\n\t\t1,\n\t)\n}\n",
	}
	core := "package core\n\nfunc F(a int, b string) int { return a }\n"
	m := variadicVerify(t, base, map[string]string{"core/core.go": core,
		"use/use.go": "package use\n\nimport \"example.com/v/core\"\n\nfunc Run() int {\n\treturn core.F(\n\t\t1, \"x\",\n\t)\n}\n"})
	if m["verdict"] != "complete" || len(anySlice(m["missedSites"])) != 0 {
		t.Fatalf("a call edited on its second line was flagged: %v", m)
	}
	m = variadicVerify(t, base, map[string]string{"core/core.go": core,
		"use/use.go": "package use\n\nimport \"example.com/v/core\"\n\nfunc Run() int {\n\treturn core.F(\n\t\t1,\n\t)\n}\n\n// a new comment\n"})
	if m["verdict"] == "complete" || len(anySlice(m["missedSites"])) != 1 {
		t.Fatalf("an untouched call was not flagged: %v", m)
	}
}
