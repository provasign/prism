package cli

// prism_query --format text printed FIVE FILE PATHS while the MCP surface
// delivered the full assembled context — the files_only branch fired on the
// query payload ("files" present, "symbols" absent) and the entire "content"
// field was silently discarded (measured 2026-08-26: 21KB context reduced to
// 228 bytes of paths). Bash-only consumers — exactly who the steering's bash
// table routes here — got paths from a tool whose whole output is context.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/provasign/prism/v2/internal/core"
	"testing"
)

func TestQueryTextPrintsContentNotJustFiles(t *testing.T) {
	var m map[string]any
	json.Unmarshal([]byte(`{"content":"**Context for: x**\nline of source\n",
		"files":["a.java","b.java"],"deliveredTokens":42,"symbolCount":3,
		"delivery":"source","textBackend":"rg","textMatches":[{"file":"a.java",
		"hits":[{"line":103,"text":"# ORCHID_DEEP_ONLY","before":["line 102"],"after":["line 104"]}]}]}`), &m)
	got := captureStdout(func() { fmt.Print(core.RenderFallbackText("prism_query", m)) })
	if !strings.Contains(got, "line of source") {
		t.Fatalf("query content discarded; got %q", got)
	}
	for _, want := range []string{"a.java:\n", "103: # ORCHID_DEEP_ONLY", "102- line 102", "104- line 104"} {
		if !strings.Contains(got, want) {
			t.Fatalf("query text match %q discarded; got %q", want, got)
		}
	}
}

func TestReadTextKeepsHeader(t *testing.T) {
	var m map[string]any
	json.Unmarshal([]byte(`{"file":"a.java","strategy":"verbatim","content":"1\tpackage x;\n"}`), &m)
	got := captureStdout(func() { fmt.Print(core.RenderFallbackText("prism_read", m)) })
	if !strings.Contains(got, "a.java") {
		t.Fatalf("read header lost: %q", got)
	}
	if !strings.Contains(got, "package x;") {
		t.Fatalf("read content lost: %q", got)
	}
}

func TestFilesOnlyDeliveryStillPrintsPaths(t *testing.T) {
	var m map[string]any
	json.Unmarshal([]byte(`{"files":["a.java","b.java"]}`), &m)
	got := captureStdout(func() { fmt.Print(core.RenderFallbackText("prism_search", m)) })
	if !strings.Contains(got, "a.java") || !strings.Contains(got, "b.java") {
		t.Fatalf("files_only regressed: %q", got)
	}
}
