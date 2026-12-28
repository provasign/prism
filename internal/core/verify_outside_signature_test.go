package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// verifyEdit commits base, writes edit over it and verifies the difference.
func verifyEdit(t *testing.T, base, edit map[string]string) map[string]any {
	t.Helper()
	h := evidenceHandler(t, base)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = h.Root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	for f, text := range edit {
		if err := os.WriteFile(filepath.Join(h.Root, f), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := h.Invoke("prism_verify", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	return raw.(map[string]any)
}

// Changes that no text of a signature shows, and that callers depend on.
// None of them may be called complete.
func TestVerifyChangesOutsideTheSignature(t *testing.T) {
	for name, tc := range map[string]struct{ base, edit map[string]string }{
		"an export taken away": {
			map[string]string{"a.ts": "export function f(x: number) { return x }\n", "b.ts": "import { f } from './a'\nf(1)\n"},
			map[string]string{"a.ts": "function f(x: number) { return x }\n"}},
		"a property that becomes a method": {
			map[string]string{"a.py": "class A:\n    @property\n    def x(self): return 1\n", "b.py": "from a import A\ndef u(a: A): return a.x\n"},
			map[string]string{"a.py": "class A:\n    def x(self): return 1\n"}},
		"a static method that is none": {
			map[string]string{"a.py": "class A:\n    @staticmethod\n    def f(x): return x\n", "b.py": "from a import A\ndef u(): return A.f(1)\n"},
			map[string]string{"a.py": "class A:\n    def f(x): return x\n"}},
		"a setter taken away, over several lines": {
			map[string]string{"A.cs": "class A {\n    public int X\n    {\n        get;\n        set;\n    }\n}\n", "B.cs": "class B { void U(A a) { a.X = 1; } }\n"},
			map[string]string{"A.cs": "class A {\n    public int X\n    {\n        get;\n    }\n}\n"}},
		"an operator": {
			map[string]string{"A.cs": "class A {\n    public static A operator +(A x, int y) { return x; }\n}\n", "B.cs": "class B { A U(A a) { return a + 1; } }\n"},
			map[string]string{"A.cs": "class A {\n    public static A operator +(A x, string y) { return x; }\n}\n"}},
		"the type of an event": {
			map[string]string{"A.cs": "class A {\n    public event Action<int> E;\n}\n"},
			map[string]string{"A.cs": "class A {\n    public event Action<string> E;\n}\n"}},
		"the type of a field": {
			map[string]string{"A.cs": "class A {\n    // a; b\n    public string Name = null;\n}\n"},
			map[string]string{"A.cs": "class A {\n    // a; b\n    public object Name = null;\n}\n"}},
		"a field that is private now": {
			map[string]string{"A.cs": "class A {\n    public int N;\n}\n"},
			map[string]string{"A.cs": "class A {\n    private int N;\n}\n"}},
		"obsolete as an error": {
			map[string]string{"A.cs": "class A {\n    public void F(int x) { }\n}\n", "B.cs": "class B { void U(A a) { a.F(1); } }\n"},
			map[string]string{"A.cs": "class A {\n    [Obsolete(\"use G\", true)]\n    public void F(int x) { }\n}\n"}},
		"no longer optional": {
			map[string]string{"A.cs": "class A {\n    public void F(int x, [Optional] int y) { }\n}\n", "B.cs": "class B { void U(A a) { a.F(1); } }\n"},
			map[string]string{"A.cs": "class A {\n    public void F(int x, int y) { }\n}\n"}},
		"what Java sees": {
			map[string]string{"A.kt": "object A {\n    @JvmStatic fun f(x: Int) {}\n}\n", "B.java": "public class B { void run() { A.f(1); } }\n"},
			map[string]string{"A.kt": "object A {\n    fun f(x: Int) {}\n}\n"}},
		"a method the standard library looks for": {
			map[string]string{"go.mod": "module x.y/z\n\ngo 1.22\n", "a.go": "package z\n\ntype T struct{}\n\nfunc (T) MarshalJSON() ([]byte, error) { return nil, nil }\n"},
			map[string]string{"a.go": "package z\n\ntype T struct{}\n\nfunc (T) MarshalJSON() (string, error) { return \"\", nil }\n"}},
		"a call that nobody could resolve": {
			map[string]string{"Cargo.toml": "[package\n", "src/lib.rs": "pub mod b;\n\npub fn f(x: i32) -> i32 { x }\n", "src/b.rs": "pub fn run() -> i32 { crate::f(1) }\n"},
			map[string]string{"src/lib.rs": "pub mod b;\n\npub fn f(x: i32, y: i32) -> i32 { x + y }\n"}},
		"results in another order": {
			map[string]string{"go.mod": "module x.y/z\n\ngo 1.22\n", "a.go": "package z\n\nfunc Size() (w, h int) { return 1, 2 }\n\nfunc U() int { w, h := Size(); return w - h }\n"},
			map[string]string{"a.go": "package z\n\nfunc Size() (h, w int) { return 2, 1 }\n\nfunc U() int { w, h := Size(); return w - h }\n"}},
		"parameters in another order": {
			map[string]string{"go.mod": "module x.y/z\n\ngo 1.22\n", "a.go": "package z\n\nfunc Copy(dst, src string) {}\n\nfunc U() { Copy(\"d\", \"s\") }\n"},
			map[string]string{"a.go": "package z\n\nfunc Copy(src, dst string) {}\n\nfunc U() { Copy(\"d\", \"s\") }\n"}},
	} {
		if m := verifyEdit(t, tc.base, tc.edit); m["verdict"] == "complete" || m["verdict"] == "clean" {
			t.Errorf("%s: %v\n%v", name, m["verdict"], m)
		}
	}
	// And those that are no change to anybody.
	same := verifyEdit(t, map[string]string{
		"A.cs": "class A {\n    int _x = 1;\n    [Obsolete(\"use G\")]\n    public void F(int x) { }\n}\n",
		"A.kt": "class A {\n    @JvmStatic fun f(x: Int) {}\n}\n",
	}, map[string]string{
		"A.cs": "class A {\n    int? _x = 1;\n    [Obsolete(\"use H\")]\n    public void F(int x) { }\n}\n",
		"A.kt": "class A {\n    @JvmStatic fun f(x: Int) { println(x) }\n}\n",
	})
	if same["verdict"] != "complete" {
		t.Errorf("no contract changed: %v", same)
	}
	m := verifyEdit(t, map[string]string{"A.cs": "class A {\n    public int X { get { return _x; } }\n    int _x;\n}\n"},
		map[string]string{"A.cs": "class A {\n    public int X\n    {\n        get => _x + 1;\n    }\n    int _x;\n}\n"})
	if strings.Contains(fmt.Sprint(m["unverifiedSeeds"]), "A.X") {
		t.Errorf("only the body of a property changed: %v", m)
	}
}
