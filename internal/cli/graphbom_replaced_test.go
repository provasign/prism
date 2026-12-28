package cli

import (
	"testing"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/graphui"
)

// The graph names a replaced module as the code imports it.
func TestGraphFindsAReplacedModule(t *testing.T) {
	d := sbomData(core.SBOMReport{Components: []core.SBOMComponent{{Ecosystem: "go", Name: "fork.example/x", Version: "v1.0.0", Replaces: []string{"old.example/x"}}}}, nil)
	for _, name := range []string{"fork.example/x", "old.example/x"} {
		if d.Libraries[graphui.LibraryKey("go", name, "v1.0.0")] == nil {
			t.Errorf("%s is not found", name)
		}
	}
}
