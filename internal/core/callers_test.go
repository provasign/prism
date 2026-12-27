package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

// GAP-03: transitive callers walk resolved incoming calls level by level,
// and path finds the chain between two symbols.
func TestCallersAndPath(t *testing.T) {
	dir := t.TempDir()
	planWrite(t, dir, "go.mod", "module example.com/p\n\ngo 1.26\n")
	planWrite(t, dir, "a.go", "package p\n\nfunc Leaf() {}\n\nfunc Mid() { Leaf() }\n\nfunc Top() { Mid() }\n\nfunc Other() {}\n")
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	out, err := h.Invoke("prism_callers", map[string]any{"name": "Leaf"})
	if err != nil {
		t.Fatal(err)
	}
	text := renderCallersText(out.(map[string]any))
	if !strings.Contains(text, "<- Mid") || !strings.Contains(text, "   <- Top") {
		t.Fatalf("callers tree:\n%s", text)
	}
	out, err = h.Invoke("prism_callers", map[string]any{"name": "Leaf", "depth": 1})
	if err != nil || strings.Contains(renderCallersText(out.(map[string]any)), "Top") {
		t.Fatalf("depth 1 went deeper: %v", err)
	}
	out, err = h.Invoke("prism_call_path", map[string]any{"from": "Top", "to": "Leaf"})
	if err != nil {
		t.Fatal(err)
	}
	if p := renderCallPathText(out.(map[string]any)); !strings.Contains(p, "2 hop(s)") || !strings.Contains(p, "-> Mid") {
		t.Fatalf("path:\n%s", p)
	}
	out, _ = h.Invoke("prism_call_path", map[string]any{"from": "Other", "to": "Leaf"})
	if p := renderCallPathText(out.(map[string]any)); !strings.Contains(p, "no resolved call path") {
		t.Fatalf("no-path:\n%s", p)
	}
}

// GAP-04: missing-implementations for a member the interface does not
// declare yet lists every implementer, and which already have the method.
func TestMissingImplementationsPlannedMember(t *testing.T) {
	dir := t.TempDir()
	planWrite(t, dir, "go.mod", "module example.com/p\n\ngo 1.26\n")
	planWrite(t, dir, "s.go", "package p\n\ntype Shape interface{ Area() float64 }\n\ntype Sq struct{}\n\nfunc (Sq) Area() float64 { return 1 }\n\ntype Circle struct{}\n\nfunc (Circle) Area() float64 { return 3 }\n\nfunc (Circle) Perimeter() float64 { return 6 }\n\nvar _ Shape = Sq{}\nvar _ Shape = Circle{}\n")
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	out, err := h.Invoke("prism_missing_implementations", map[string]any{"query": "Shape.Perimeter", "signature": "Perimeter() float64"})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	missing := anyMaps(m["missing"])
	have := anyMaps(m["alreadyHave"])
	if m["planned"] != true || len(missing) != 1 || missing[0]["name"] != "Sq" || len(have) != 1 || have[0]["signatureMatches"] != true {
		t.Fatalf("planned member: %v", m)
	}
}

// An implementation reached only through its interface: Go records the
// method's overrides edge to the interface type, and calls land on the
// interface's method. callers and path must cross that dispatch, or the
// implementation reads as unreachable (age: EncryptedSSHIdentity.Unwrap,
// reached only through age.Identity.Unwrap, showed 0 callers).
func TestCallersThroughGoInterface(t *testing.T) {
	dir := t.TempDir()
	planWrite(t, dir, "go.mod", "module example.com/p\n\ngo 1.26\n")
	planWrite(t, dir, "p.go", "package p\n\ntype Stanza struct{}\n\ntype Identity interface {\n\tUnwrap(s []*Stanza) ([]byte, error)\n}\n\nfunc Decrypt(id Identity) { id.Unwrap(nil) }\n")
	planWrite(t, dir, "impl/impl.go", "package impl\n\nimport \"example.com/p\"\n\ntype SSH struct{}\n\nfunc (SSH) Unwrap(s []*p.Stanza) ([]byte, error) { return nil, nil }\n")
	planWrite(t, dir, "cmd/tool/main.go", "package main\n\nimport (\n\t\"example.com/p\"\n\t\"example.com/p/impl\"\n)\n\nfunc main() { p.Decrypt(impl.SSH{}) }\n")
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	out, err := h.Invoke("prism_callers", map[string]any{"name": "SSH.Unwrap"})
	if err != nil {
		t.Fatal(err)
	}
	text := renderCallersText(out.(map[string]any))
	if !strings.Contains(text, "<- Decrypt") || !strings.Contains(text, "via ") || !strings.Contains(text, "<- main") {
		t.Fatalf("callers through the interface:\n%s", text)
	}
	out, err = h.Invoke("prism_call_path", map[string]any{"from": "main", "to": "SSH.Unwrap"})
	if err != nil {
		t.Fatal(err)
	}
	if p := renderCallPathText(out.(map[string]any)); !strings.Contains(p, "-> Decrypt") {
		t.Fatalf("path through the interface:\n%s", p)
	}
}

func TestMemberNameOfID(t *testing.T) {
	for id, want := range map[string]string{
		"agessh/encrypted_keys.go::EncryptedSSHIdentity.Unwrap@3fd4": "Unwrap",
		"a.go::Leaf@1": "Leaf",
		"Leaf":         "Leaf",
	} {
		if got := memberNameOfID(id); got != want {
			t.Errorf("memberNameOfID(%q) = %q, want %q", id, got, want)
		}
	}
}

// A method used as a value is called later through it: the function that
// takes the value reaches the method (spiffe: watcher.Close takes
// w.client.Close and passes it to closeBase, which calls it).
func TestCallersThroughMethodValue(t *testing.T) {
	dir := t.TempDir()
	planWrite(t, dir, "go.mod", "module example.com/p\n\ngo 1.26\n")
	planWrite(t, dir, "p.go", "package p\n\ntype Client struct{}\n\nfunc (c *Client) Close() error { return nil }\n\ntype Watcher struct{ c *Client }\n\nfunc closeBase(closer func() error) error { return closer() }\n\nfunc (w *Watcher) Close() error {\n\tcloser := w.c.Close\n\treturn closeBase(closer)\n}\n\nfunc Run() { (&Watcher{}).Close() }\n")
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	out, err := h.Invoke("prism_callers", map[string]any{"name": "Client.Close"})
	if err != nil {
		t.Fatal(err)
	}
	text := renderCallersText(out.(map[string]any))
	if !strings.Contains(text, "<- Watcher.Close") || !strings.Contains(text, "[as a value]") || !strings.Contains(text, "<- Run") {
		t.Fatalf("callers through a method value:\n%s", text)
	}
}

// cobra's pattern: a package-level command whose RunE closure calls the
// function; init reads the command. The walk reaches init through the
// variable.
func TestCallersThroughPackageInitializer(t *testing.T) {
	dir := t.TempDir()
	planWrite(t, dir, "go.mod", "module example.com/p\n\ngo 1.26\n")
	planWrite(t, dir, "p.go", "package p\n\ntype Command struct{ RunE func() error }\n\nfunc client() error { return nil }\n\nvar stashCmd = &Command{RunE: func() error { return client() }}\n\nvar all []*Command\n\nfunc init() { all = append(all, stashCmd) }\n")
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	out, err := h.Invoke("prism_callers", map[string]any{"name": "client"})
	if err != nil {
		t.Fatal(err)
	}
	text := renderCallersText(out.(map[string]any))
	if !strings.Contains(text, "<- stashCmd") || !strings.Contains(text, "<- init") || !strings.Contains(text, "[reads it]") {
		t.Fatalf("callers through a package initializer:\n%s", text)
	}
}

// callers and path read the files as they are now, and say which limit ended
// a list.
func TestCallersFreshAndLimits(t *testing.T) {
	var chain, wide strings.Builder
	chain.WriteString("package app\n\nfunc F0() {}\n")
	for i := 1; i <= 9; i++ {
		fmt.Fprintf(&chain, "\nfunc F%d() { F%d() }\n", i, i-1)
	}
	wide.WriteString("package app\n\nfunc To() {}\n\nfunc AFrom() { W2299() }\n")
	for i := 0; i < 2300; i++ {
		fmt.Fprintf(&wide, "\nfunc W%d() { To() }\n", i)
	}
	h := evidenceHandler(t, map[string]string{"go.mod": "module example.com/app\n\ngo 1.22\n", "chain.go": chain.String(), "wide.go": wide.String()})
	text := func(tool string, args map[string]any) string {
		t.Helper()
		out, err := h.Invoke(tool, args)
		if err != nil {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		if tool == "prism_callers" {
			return renderCallersText(out.(map[string]any))
		}
		return renderCallPathText(out.(map[string]any))
	}
	if got := text("prism_call_path", map[string]any{"from": "AFrom", "to": "To"}); !strings.Contains(got, "2 hop(s)") {
		t.Errorf("a path past 2,000 callers:\n%s", got)
	}
	if got := text("prism_callers", map[string]any{"name": "F0", "depth": 20}); !strings.Contains(got, "--depth 20 was asked for: stopped at depth 6") {
		t.Errorf("depth clamp not said:\n%s", got)
	}
	if got := text("prism_callers", map[string]any{"name": "F0", "depth": 6}); !strings.Contains(got, "stopped at depth 6, the most this walks") {
		t.Errorf("depth limit not said:\n%s", got)
	}
	if got := text("prism_callers", map[string]any{"name": "F6", "depth": 6}); strings.Contains(got, "stopped") {
		t.Errorf("a walk that ended was called stopped:\n%s", got)
	}
	writeIn(t, h.Root, "chain.go", chain.String()+"\nfunc Fresh() { F9() }\n")
	if got := text("prism_callers", map[string]any{"name": "F9"}); !strings.Contains(got, "<- Fresh") {
		t.Errorf("a caller just written is missing:\n%s", got)
	}
	writeIn(t, h.Root, "chain.go", chain.String()+"\nfunc Newer() { F9() }\n")
	if got := text("prism_call_path", map[string]any{"from": "Newer", "to": "F9"}); !strings.Contains(got, "1 hop(s)") {
		t.Errorf("a path just written is missing:\n%s", got)
	}
}
