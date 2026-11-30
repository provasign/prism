package core

import (
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// GAP-08: a name-matched caller's relay label and the caller evidence say
// why the compiler did not resolve it, with the fix.
func TestNameMatchedSitesCarryTheirReason(t *testing.T) {
	r := &grove.ChangeImpactResult{
		Callers: []grove.SymbolRecord{
			{ID: "a", Name: "Run", FilePath: "pkg/x/a.go", Span: grove.SpanInfo{Start: 3}},
			{ID: "b", Name: "Use", FilePath: "pkg/y/b.go", Span: grove.SpanInfo{Start: 9}},
			{ID: "c", Name: "Go", FilePath: "cmd/c.go", Span: grove.SpanInfo{Start: 1}},
		},
		NameMatchedCallers: []string{"a", "b"},
	}
	reasons := map[string]string{
		"a": "its package pkg/x was type-checked partially (fix: go build ./pkg/x)",
		"b": "its package pkg/x was type-checked partially (fix: go build ./pkg/x)",
	}
	out := map[string]any{"safeToClaimComplete": true, "relaySites": []string{"pkg/x/a.go:3:Run [function]", "pkg/y/b.go:9:Use [function]", "cmd/c.go:1:Go [function]"}}
	markNameMatchedSites(out, r, reasons)
	relay := out["relaySites"].([]string)
	if !strings.Contains(relay[0], "[found by name: its package pkg/x was type-checked partially (fix: go build ./pkg/x)]") || strings.Contains(relay[2], "found by name") {
		t.Fatalf("relay labels: %v", relay)
	}
	ev, _ := out["callerEvidence"].(string)
	if !strings.Contains(ev, "1 resolved") || !strings.Contains(ev, "Callers found by name: 2 because its package pkg/x was type-checked partially") {
		t.Fatalf("callerEvidence = %q", ev)
	}
}

func TestNameMatchSummaryGroupsReasons(t *testing.T) {
	got := nameMatchSummary(map[string]string{"a": "x", "b": "y", "c": "x"})
	if got != "Callers found by name: 2 because x; 1 because y." {
		t.Fatalf("summary = %q", got)
	}
	if nameMatchSummary(nil) != "" {
		t.Fatal("empty reasons gave a summary")
	}
}

func TestPartialGoPackageDiagnostic(t *testing.T) {
	line := "go: project import example.com/fx/app type-checked partially: /repo/internal/fx/app/app.go:5:2: could not import example.com/fx/config"
	m := partialGoPackage.FindStringSubmatch(line)
	if m == nil || m[1] != "/repo/internal/fx/app/app.go" {
		t.Fatalf("match = %v", m)
	}
}
