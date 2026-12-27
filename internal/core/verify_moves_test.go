package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type verifyMoveCase struct {
	name        string
	base, edits map[string]string // an empty edit deletes the file
	verdict     string
	missed      []string // file:line of each missed site
	unverified  string   // text one of the unverified lines has
}

const (
	pyLib  = "def do(a):\n    return a\n"
	pyApp  = "from pkg.lib import do\n\n\ndef run():\n    return do(1)\n"
	goLib  = "package lib\n\nfunc Do(a int) int { return a }\n"
	goLib2 = "package lib\n\nfunc Do(a, b int) int { return a + b }\n"
	goApp  = "package app\n\nimport \"example.com/m/lib\"\n\nfunc Run() int {\n\treturn lib.Do(1)\n}\n"
)

func verifyMoveCases() []verifyMoveCase {
	js := func(from string) string {
		return "import { doIt } from \"" + from + "\"\n\nexport function run() {\n  return doIt(1)\n}\n"
	}
	java := func(pkg, params string) string {
		return "package " + pkg + ";\n\npublic class Lib {\n    public static int doIt(" + params + ") {\n        return 1;\n    }\n}\n"
	}
	return []verifyMoveCase{
		{name: "python move, import updated",
			base:  map[string]string{"pkg/__init__.py": "", "pkg/lib.py": pyLib, "pkg/app.py": pyApp},
			edits: map[string]string{"pkg/lib.py": "", "pkg/lib2.py": pyLib, "pkg/app.py": strings.Replace(pyApp, "pkg.lib", "pkg.lib2", 1)},
			// "review" is what any contract change in Python gets.
			verdict: "review", unverified: "dynamic-language callers"},
		{name: "python move, import left behind",
			base:    map[string]string{"pkg/__init__.py": "", "pkg/lib.py": pyLib, "pkg/app.py": pyApp},
			edits:   map[string]string{"pkg/lib.py": "", "pkg/lib2.py": pyLib},
			verdict: "incomplete", missed: []string{"pkg/app.py:5"}},
		{name: "python function moved between files, import left behind",
			base:    map[string]string{"pkg/__init__.py": "", "pkg/lib.py": "def keep():\n    return 1\n\n\n" + pyLib, "pkg/app.py": pyApp},
			edits:   map[string]string{"pkg/lib.py": "def keep():\n    return 1\n", "pkg/lib2.py": pyLib},
			verdict: "incomplete", missed: []string{"pkg/app.py:5"}},
		{name: "python function moved, its old module still imports it",
			base:    map[string]string{"pkg/__init__.py": "", "pkg/lib.py": pyLib, "pkg/app.py": pyApp},
			edits:   map[string]string{"pkg/lib.py": "from pkg.lib2 import do\n", "pkg/lib2.py": pyLib},
			verdict: "complete"},
		{name: "python function moved behind its package, which names the new place",
			base:    map[string]string{"pkg/__init__.py": "from pkg.lib import do\n", "pkg/lib.py": pyLib, "app.py": strings.Replace(pyApp, "pkg.lib", "pkg", 1)},
			edits:   map[string]string{"pkg/__init__.py": "from pkg.lib2 import do\n", "pkg/lib.py": "", "pkg/lib2.py": pyLib},
			verdict: "review", unverified: "dynamic-language callers"},
		{name: "typescript move, import updated",
			base:    map[string]string{"src/lib.ts": "export function doIt(a: number) { return a }\n", "src/app.ts": js("./lib")},
			edits:   map[string]string{"src/lib.ts": "", "src/lib2.ts": "export function doIt(a: number) { return a }\n", "src/app.ts": js("./lib2")},
			verdict: "complete"},
		{name: "typescript move, import left behind",
			base:    map[string]string{"src/lib.ts": "export function doIt(a: number) { return a }\n", "src/app.ts": js("./lib")},
			edits:   map[string]string{"src/lib.ts": "", "src/lib2.ts": "export function doIt(a: number) { return a }\n"},
			verdict: "incomplete", missed: []string{"src/app.ts:4"}},
		{name: "go file renamed in its package",
			base:    map[string]string{"lib/lib.go": goLib, "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": "", "lib/new.go": goLib},
			verdict: "complete"},
		{name: "go file renamed and its function changed",
			base:    map[string]string{"lib/lib.go": goLib, "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": "", "lib/new.go": goLib2},
			verdict: "incomplete", missed: []string{"app/app.go:6"}},
		{name: "go move to another package, caller left behind",
			base:    map[string]string{"lib/lib.go": goLib, "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": "", "other/lib.go": strings.Replace(goLib, "package lib", "package other", 1)},
			verdict: "incomplete", missed: []string{"app/app.go:6"}},
		{name: "java file moved to another module in its package",
			base: map[string]string{"one/src/main/java/x/Lib.java": java("x", "int a"),
				"one/src/main/java/x/App.java": "package x;\n\npublic class App {\n    int run() {\n        return Lib.doIt(1);\n    }\n}\n"},
			edits:   map[string]string{"one/src/main/java/x/Lib.java": "", "two/src/main/java/x/Lib.java": java("x", "int a")},
			verdict: "complete"},
		{name: "caller renamed in the diff that removes what it calls",
			base:    map[string]string{"lib/lib.go": goLib + "\nfunc Keep() {}\n", "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": "package lib\n\nfunc Keep() {}\n", "app/app.go": strings.Replace(goApp, "Run()", "Run2()", 1)},
			verdict: "incomplete", missed: []string{"app/app.go:6"}},
		{name: "caller's file moved in the diff that changes what it calls",
			base:    map[string]string{"lib/lib.go": goLib, "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": goLib2, "app/app.go": "", "app/app2.go": "\n" + goApp},
			verdict: "incomplete", missed: []string{"app/app2.go:7"}},
		{name: "caller's file moved and its call updated",
			base:    map[string]string{"lib/lib.go": goLib, "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": goLib2, "app/app.go": "", "app/app2.go": strings.Replace(goApp, "Do(1)", "Do(1, 2)", 1)},
			verdict: "complete"},
		{name: "caller rewritten under another name in another file",
			base: map[string]string{"lib/lib.go": goLib + "\nfunc Keep() {}\n", "app/app.go": goApp},
			edits: map[string]string{"lib/lib.go": "package lib\n\nfunc Keep() {}\n", "app/app.go": "",
				"app/other.go": "package app\n\nimport \"example.com/m/lib\"\n\ntype T struct{}\n\nfunc (T) Start() (int, error) {\n\treturn lib.Do(1), nil\n}\n"},
			verdict: "review", unverified: "Do: 1 function(s) that called it are gone (Run (app/app.go)), and new code makes the same call: T.Start (app/other.go:7)"},
		{name: "go move that has to name the old package's type",
			base: map[string]string{"lib/lib.go": "package lib\n\ntype Conf struct{}\n\nfunc Do(c *Conf) int { return 1 }\n\nfunc run() int { return Do(nil) }\n", "app/app.go": strings.Replace(goApp, "Do(1)", "Do(nil)", 1)},
			edits: map[string]string{"lib/lib.go": "package lib\n\ntype Conf struct{}\n", "bundle/b.go": "package bundle\n\nimport \"example.com/m/lib\"\n\nfunc Do(c *lib.Conf) int { return 1 }\n\nfunc run() int { return Do(nil) }\n",
				"app/app.go": strings.NewReplacer("m/lib", "m/bundle", "lib.Do(1)", "bundle.Do(nil)").Replace(goApp)},
			verdict: "complete"},
		{name: "go move together with its type, and a caller that moved too",
			base:    map[string]string{"lib/lib.go": "package lib\n\ntype Conf struct{}\n\nfunc Do(c *Conf) int { return 1 }\n\nfunc Run() int { return Do(nil) }\n\nfunc Stay() {}\n"},
			edits:   map[string]string{"lib/lib.go": "package lib\n\nfunc Stay() {}\n", "bundle/b.go": "package bundle\n\ntype Conf struct{}\n\nfunc Do(c *Conf) int { return 1 }\n\nfunc Run() int { return Do(nil) }\n"},
			verdict: "review", unverified: "struct Conf (Conf moved from lib/lib.go to bundle/b.go)"},
		{name: "java helper and its callers in a class that was renamed",
			base: map[string]string{"x/Times.java": "package x;\n\npublic class Times {\n    static int check(int a) {\n        return a;\n    }\n\n    int read(int a) {\n        return check(a);\n    }\n}\n"},
			edits: map[string]string{"x/Times.java": "",
				"x/Clock.java": "package x;\n\npublic class Clock {\n    static int check(int a) {\n        return a;\n    }\n\n    int read(int a) {\n        return check(a);\n    }\n}\n"},
			verdict: "review", unverified: "class Times"},
		{name: "one implementation of an interface deleted",
			base: map[string]string{"s/s.go": "package s\n\ntype Shape interface{ Area() int }\n\nfunc Total(x Shape) int { return x.Area() }\n",
				"s/a.go": "package s\n\ntype A struct{}\n\nfunc (A) Area() int { return 1 }\n", "s/b.go": "package s\n\ntype B struct{}\n\nfunc (B) Area() int { return 2 }\n"},
			edits:   map[string]string{"s/b.go": ""},
			verdict: "review", unverified: "struct B (B removed with file s/b.go)"},
		{name: "one implementation deleted, and used by its own name",
			base: map[string]string{"s/s.go": "package s\n\ntype Shape interface{ Area() int }\n\nfunc Total(x Shape) int { return x.Area() }\n\nfunc One(b B) int { return b.Area() }\n",
				"s/b.go": "package s\n\ntype B struct{}\n\nfunc (B) Area() int { return 2 }\n", "s/a.go": "package s\n\ntype A struct{}\n\nfunc (A) Area() int { return 1 }\n"},
			edits:   map[string]string{"s/b.go": ""},
			verdict: "incomplete", missed: []string{"s/s.go:7"}, unverified: "struct B"},
		{name: "a method an interface asks for removed, its type kept",
			base: map[string]string{"s/s.go": "package s\n\ntype Shape interface{ Area() int }\n\nfunc Total(x Shape) int { return x.Area() }\n",
				"s/b.go": "package s\n\ntype B struct{}\n\nfunc (B) Area() int { return 2 }\n"},
			edits:   map[string]string{"s/b.go": "package s\n\ntype B struct{}\n"},
			verdict: "incomplete", missed: []string{"s/s.go:3"}},
		{name: "java implementation deleted, a subclass left behind",
			base: map[string]string{"x/Shape.java": "package x;\n\npublic interface Shape {\n    int area();\n}\n",
				"x/Total.java": "package x;\n\npublic class Total {\n    int total(Shape s) {\n        return s.area();\n    }\n}\n",
				"x/B.java":     "package x;\n\npublic class B implements Shape {\n    public int area() {\n        return 1;\n    }\n}\n",
				"x/C.java":     "package x;\n\npublic class C extends B {\n    public int area() {\n        return 2;\n    }\n}\n"},
			edits:   map[string]string{"x/B.java": ""},
			verdict: "incomplete", missed: []string{"x/C.java:4"}, unverified: "class B"},
		{name: "caller deleted with its file",
			base:    map[string]string{"lib/lib.go": goLib + "\nfunc Keep() {}\n", "app/app.go": goApp},
			edits:   map[string]string{"lib/lib.go": "package lib\n\nfunc Keep() {}\n", "app/app.go": ""},
			verdict: "complete"},
	}
}

func checkVerifyMove(t *testing.T, h *Handler, base string, c verifyMoveCase) {
	t.Helper()
	raw, err := h.Invoke("prism_verify", map[string]any{"base": base})
	if err != nil {
		t.Fatal(err)
	}
	out := raw.(map[string]any)
	var missed []string
	for _, m := range anyMaps(out["missedSites"]) {
		missed = append(missed, fmt.Sprintf("%v:%v", m["file"], m["line"]))
	}
	if out["verdict"] != c.verdict || strings.Join(missed, " ") != strings.Join(c.missed, " ") ||
		!strings.Contains(fmt.Sprint(out["unverifiedSeeds"]), c.unverified) {
		t.Errorf("against %s: %v, missed %v; want %s, missed %v\nunverified: %v\nmissed sites: %v", base,
			out["verdict"], missed, c.verdict, c.missed, out["unverifiedSeeds"], out["missedSites"])
	}
}

// Every case is judged the same in the working tree, staged (where git shows
// a rename) and committed.
func TestVerifyMoves(t *testing.T) {
	for _, c := range verifyMoveCases() {
		t.Run(c.name, func(t *testing.T) {
			h, dir := apiDiffSetup(t, c.base, nil)
			for rel, content := range c.edits {
				if content == "" {
					if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
						t.Fatal(err)
					}
					continue
				}
				writeIn(t, dir, rel, content)
			}
			checkVerifyMove(t, h, "HEAD", c)
			gitIn(t, dir, "add", "-A", ".", ":(exclude).grove")
			checkVerifyMove(t, h, "HEAD", c)
			gitIn(t, dir, "commit", "-qm", "edit")
			checkVerifyMove(t, h, "HEAD~1", c)
			checkVerifyMove(t, h, "HEAD~1..HEAD", c)
		})
	}
}

// api-diff on a renamed file: the package's API is what it was. A file it
// could not compare is not "compatible".
func TestAPIDiffRenamedFile(t *testing.T) {
	lib := "package lib\n\n// Store keeps things.\ntype Store interface {\n\tGet(k string) string\n}\n\nfunc Do(a int) int { return a }\n"
	h, dir := apiDiffSetup(t, map[string]string{"lib/lib.go": lib, "lib/other.go": "package lib\n\nfunc Other() {}\n"}, nil)
	gitIn(t, dir, "mv", "lib/lib.go", "lib/new.go")
	res, err := h.APIDiff(t.Context(), "HEAD")
	if err != nil || res.Verdict != "compatible" || len(res.Added)+len(res.Breaking) != 0 {
		t.Fatalf("renamed: %v %+v", err, res)
	}
	writeIn(t, dir, "lib/new.go", strings.Replace(lib, "Do(a int)", "Do(a, b int)", 1))
	res, err = h.APIDiff(t.Context(), "HEAD")
	if err != nil || res.Verdict != "breaking" || len(res.Breaking) != 1 || res.Breaking[0].Kind != "signature" || res.Breaking[0].File != "lib/new.go" || len(res.Added) != 0 {
		t.Fatalf("renamed and changed: %v %+v", err, res)
	}
	gitIn(t, dir, "mv", "lib/new.go", "new.go")
	writeIn(t, dir, "new.go", strings.Replace(lib, "package lib", "package m", 1))
	res, err = h.APIDiff(t.Context(), "HEAD")
	if err != nil || res.Verdict != "breaking" || res.Breaking[0].Kind != "removed" {
		t.Fatalf("moved to another package: %v %+v", err, res)
	}
	gitIn(t, dir, "reset", "-q", "--hard")
	outside := filepath.Join(t.TempDir(), "x.go")
	if err := os.WriteFile(outside, []byte("package lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "lib", "other.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "lib", "other.go")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	res, err = h.APIDiff(t.Context(), "HEAD")
	if err != nil || res.Verdict != "unverified" || len(res.Unverified) == 0 {
		t.Fatalf("a file that cannot be read: %v %+v", err, res)
	}
}
