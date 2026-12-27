package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

// The two shapes that made prism arch fail on a dependency Go says does not
// exist: a method passed as a function, and an io.Writer another package
// implements. Indexed for real, so that the engine's reasons are the ones
// the view reads.
func TestCallbackAndInterfaceAreNoDependency(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.26\n",
		"low/low.go": `package low

import "io"

func Scan(protos func() []string) int { return len(protos()) }

func Log(w io.Writer) { w.Write([]byte("x")) }
`,
		"high/high.go": `package high

import (
	"io"

	"example.com/m/low"
)

var _ io.Writer = sink{}

type lists struct{}

func (lists) Protos() []string { return nil }

type sink struct{}

func (sink) Write(p []byte) (int, error) { return len(p), nil }

func Run() int {
	low.Log(sink{})
	return low.Scan(lists{}.Protos)
}
`,
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	h := NewHandler(config.Default(), dir, gc)
	if _, err := h.Invoke("prism_index", map[string]any{}); err != nil {
		t.Fatal(err)
	}

	out, err := h.Invoke("prism_arch_check", map[string]any{"deny": []any{"low -> high"}, "strict": true})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["status"] != "pass" {
		t.Fatalf("status %v: %+v %+v", m["status"], m["violations"], m["needsReview"])
	}
	named := mustJSON(t, m["runtimeOnly"])
	if len(named) != 1 || named[0]["edge"].(map[string]any)["weight"].(float64) != 2 {
		t.Fatalf("the callback and the interface call are to be named: %+v", named)
	}
	out, err = h.Invoke("prism_cycles", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if n := out.(map[string]any)["count"]; n != 0 {
		t.Fatalf("%v cycles in a module that compiles", n)
	}
	// The other direction is a dependency, and still fails.
	out, err = h.Invoke("prism_arch_check", map[string]any{"deny": []any{"high -> low"}})
	if err != nil {
		t.Fatal(err)
	}
	if s := out.(map[string]any)["status"]; s != "fail" {
		t.Fatalf("high -> low: %v", s)
	}
	if out, err = h.Invoke("prism_map", map[string]any{"from": "low", "to": "high"}); err != nil {
		t.Fatal(err)
	} else if e := out.(map[string]any); e["edge"] != nil || e["runtimeCalls"] == nil {
		t.Fatalf("expansion %+v", e)
	}
}
