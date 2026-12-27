package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func verdictOf(t *testing.T, h *Handler, base string) (string, string) {
	t.Helper()
	raw, err := h.Invoke("prism_verify", map[string]any{"base": base})
	if err != nil {
		t.Fatal(err)
	}
	out := raw.(map[string]any)
	return fmt.Sprint(out["verdict"]), fmt.Sprint(out["missedSites"], out["unverifiedSeeds"])
}

// What a gate cannot look at is named, and does not stop it from judging the
// rest: a submodule on another commit, a repository inside this one, a file
// in a language that is not parsed, code an ignore file takes out.
func TestVerifyNamesWhatItCannotSee(t *testing.T) {
	sub := t.TempDir()
	gitIn(t, sub, "init", "-q")
	writeIn(t, sub, "x.go", "package x\n")
	gitIn(t, sub, "add", "-A")
	gitIn(t, sub, "commit", "-qm", "one")
	h, dir := apiDiffSetup(t, map[string]string{
		"a.go": "package m\n\nfunc F(a int) {}\n", "b/b.go": "package b\n\nimport \"example.com/m\"\n\nfunc G() { m.F(1) }\n",
		"r/a.rb": "def f\nend\n", "sub/keep.txt": "",
	}, nil)
	gitIn(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "vend")
	gitIn(t, dir, "commit", "-qm", "submodule")
	writeIn(t, dir, "vend/x.go", "package x\n\nfunc Dirty() {}\n")
	if v, said := verdictOf(t, h, "HEAD"); v != "clean" {
		t.Fatalf("edits inside a submodule are its own: %s %s", v, said)
	}
	gitIn(t, filepath.Join(dir, "vend"), "commit", "-qam", "two")
	gitIn(t, dir, "config", "diff.ignoreSubmodules", "all")
	if v, said := verdictOf(t, h, "HEAD"); v != "review" || !strings.Contains(said, "submodule vend points at another commit") {
		t.Fatalf("submodule alone: %s %s", v, said)
	}
	if res, err := h.APIDiff(t.Context(), "HEAD"); err != nil || res.Verdict != "unverified" {
		t.Fatalf("api-diff, submodule alone: %v %+v", err, res)
	}
	writeIn(t, dir, "a.go", "package m\n\nfunc F(a, b int) {}\n")
	if v, said := verdictOf(t, h, "HEAD"); v != "incomplete" || !strings.Contains(said, "b/b.go") {
		t.Fatalf("with a missed caller: %s %s", v, said)
	}
	writeIn(t, dir, ".groveignore", "b/\n")
	if v, said := verdictOf(t, h, "HEAD"); v == "complete" || !strings.Contains(said, ".groveignore now leaves out 1 tracked source file(s)") {
		t.Fatalf("the caller was ignored away: %s %s", v, said)
	}
	gitIn(t, dir, "checkout", "-q", "a.go")
	writeIn(t, dir, "sub/.gitignore", "/only-here/\n*.log\n")
	if err := os.Remove(filepath.Join(dir, ".groveignore")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "submodule", "update", "-q", "--force")
	if v, said := verdictOf(t, h, "HEAD"); v != "complete" {
		t.Fatalf("an ignore file that hides nothing: %s %s", v, said)
	}
	gitIn(t, dir, "rm", "-q", "-f", "r/a.rb")
	if v, said := verdictOf(t, h, "HEAD"); v != "review" || !strings.Contains(said, "1 changed file(s) in Ruby, which Prism does not parse") {
		t.Fatalf("Ruby: %s %s", v, said)
	}
	gitIn(t, dir, "reset", "-q", "--hard")
	gitIn(t, dir, "init", "-q", "nested")
	writeIn(t, dir, "nested/n.go", "package n\n")
	if v, said := verdictOf(t, h, "HEAD"); v == "clean" || v == "complete" || !strings.Contains(said, "untracked repository nested") {
		t.Fatalf("nested repository: %s %s", v, said)
	}
}

// Line ends are not a contract, nor is taking an argument out of a call an
// untouched call. A file taken out of git is gone from the API.
func TestVerifyLineEndsAndArguments(t *testing.T) {
	iface := "package m\n\n// I is one.\ntype I interface {\n\tDo(\n\t\ta int,\n\t) error\n}\n\nfunc F(\n\ta int,\n\tb int,\n) {}\n\nfunc G() {\n\tF(\n\t\t1,\n\t\t2,\n\t)\n}\n"
	h, dir := apiDiffSetup(t, map[string]string{"a.go": iface, "p.py": "def pub():\n    return 1\n"}, nil)
	writeIn(t, dir, "a.go", strings.ReplaceAll(iface+"\n// a comment\n", "\n", "\r\n"))
	if v, said := verdictOf(t, h, "HEAD"); v != "complete" {
		t.Errorf("other line ends: %s %s", v, said)
	}
	if res, err := h.APIDiff(t.Context(), "HEAD"); err != nil || res.Verdict != "compatible" {
		t.Errorf("other line ends: %v %+v", err, res)
	}
	writeIn(t, dir, "a.go", strings.NewReplacer("\tb int,\n", "", "\t\t2,\n", "").Replace(iface))
	if v, said := verdictOf(t, h, "HEAD"); v != "complete" {
		t.Errorf("an argument taken out of the call: %s %s", v, said)
	}
	gitIn(t, dir, "checkout", "-q", "a.go")
	gitIn(t, dir, "rm", "-q", "--cached", "p.py")
	if res, err := h.APIDiff(t.Context(), "HEAD"); err != nil || res.Verdict != "breaking" || res.Breaking[0].Symbol != "pub" {
		t.Errorf("git rm --cached: %v %+v", err, res)
	}
}

// A Go function moved into a file for one system is not where it was for the
// others; a Python function its old module still imports is.
func TestMovesThatDependOnTheFile(t *testing.T) {
	h, dir := apiDiffSetup(t, map[string]string{"a.go": "package m\n\nfunc F() {}\n\nfunc G() {}\n"}, nil)
	writeIn(t, dir, "a.go", "package m\n\nfunc G() {}\n")
	for file, head := range map[string]string{"f_windows.go": "", "f.go": "//go:build ignore\n\n"} {
		writeIn(t, dir, file, head+"package m\n\nfunc F() {}\n")
		gitIn(t, dir, "add", "-A", ".", ":(exclude).grove")
		if res, err := h.APIDiff(t.Context(), "HEAD"); err != nil || res.Verdict != "breaking" {
			t.Errorf("%s: %v %+v", file, err, res)
		}
		gitIn(t, dir, "rm", "-q", "-f", file)
	}
	for text, want := range map[string]bool{
		"from c import f\n": true, "from .c import (\n    e,\n    f,  # kept\n)\n": true, "from c import x as f\n": true,
		"from c import f as x\n": false, "import f\n": false, "from c import ff\n": false,
	} {
		if pythonOffers(text, "f") != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}

// Renaming a directory costs about what is in it, not its square.
func TestVerifyDirectoryRenameIsNotQuadratic(t *testing.T) {
	const files, funcs = 60, 30
	base := map[string]string{"old/__init__.py": ""}
	for i := 0; i < files; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, "from old.m%d import f%d_0\n", (i+1)%files, (i+1)%files)
		for j := 0; j < funcs; j++ {
			fmt.Fprintf(&b, "\n\ndef f%d_%d(a):\n    return f%d_%d(a)\n", i, j, i, (j+1)%funcs)
		}
		base[fmt.Sprintf("old/m%d.py", i)] = b.String()
	}
	h, dir := apiDiffSetup(t, base, nil)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "mv", "old", "new")
	start := time.Now()
	verdictOf(t, h, "HEAD")
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("%d functions took %s", files*funcs, took)
	} else {
		t.Logf("%d functions took %s", files*funcs, took)
	}
}
