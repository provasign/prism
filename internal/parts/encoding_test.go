package parts

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

// Separate processes are essential. Gob shares its type table across encoders.
func TestPackOrderAcrossProcesses(t *testing.T) {
	const env = "PRISM_PARTS_TEST_PACK_ORDER"
	if order := os.Getenv(env); order != "" {
		store, _ := setup(t)
		must(t, os.MkdirAll(store.dir, 0700))
		must(t, preparePackTypes())
		values := []any{
			[]record{{Source: source{Path: "A.java"}}},
			[]backend.Edge{{From: "A", To: "B", Type: "calls"}},
			&javaOutput{Task: "main", Facts: []byte("binding")},
			[]Definition{{}},
		}
		keys := make([]string, len(values))
		indices := []int{0, 1, 2, 3}
		if order == "reverse" {
			slices.Reverse(indices)
		}
		for _, i := range indices {
			var err error
			keys[i], err = store.pack(values[i])
			must(t, err)
		}
		fmt.Println(keys)
		return
	}
	run := func(order string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPackOrderAcrossProcesses$")
		cmd.Env = append(os.Environ(), env+"="+order)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("pack helper failed: %v\n%s", err, out)
		}
		return out
	}
	if a, b := run("forward"), run("reverse"); !bytes.Equal(a, b) {
		t.Fatalf("object names depend on write order\n%s\n%s", a, b)
	}
}
