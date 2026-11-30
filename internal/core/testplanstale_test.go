package core

import (
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// GAP-11: callers still naming a removed or signature-changed symbol are
// linked to it for test-plan; a name declared outside the changed files is
// not (it may be an unrelated namesake).
func TestPlanStaleCallers(t *testing.T) {
	syms := []grove.SymbolRecord{
		{ID: "lib::area", Name: "area", FilePath: "lib.swift"},
		{ID: "lib::total", Name: "total", FilePath: "lib.swift", CallSites: []grove.CallSite{{Callee: "a.area", Line: 3}}},
		{ID: "t::test", Name: "testTotal", FilePath: "Tests/T.swift", CallSites: []grove.CallSite{{Callee: "helper", Line: 5}, {Callee: "total", Line: 4}}},
		{ID: "x::get", Name: "get", FilePath: "other.swift"},
		{ID: "lib::get", Name: "get", FilePath: "lib.swift"},
		{ID: "u::use", Name: "use", FilePath: "u.swift", CallSites: []grove.CallSite{{Callee: "get", Line: 1}}},
	}
	targets := []staleCallTarget{
		{sym: grove.SymbolRecord{ID: "old::helper", Name: "helper", FilePath: "lib.swift"}, removed: true},
		{sym: syms[0]},
		{sym: syms[4]},
	}
	seeds := map[string]bool{}
	gotSyms, edges := planStaleCallers(syms, nil, targets, []string{"lib.swift"}, seeds)
	has := map[[2]string]bool{}
	for _, e := range edges {
		has[[2]string{e.From, e.To}] = true
	}
	if !has[[2]string{"t::test", "old::helper"}] || !seeds["old::helper"] || len(gotSyms) != len(syms)+1 {
		t.Errorf("removed helper: edges %v seeds %v", edges, seeds)
	}
	if !has[[2]string{"lib::total", "lib::area"}] {
		t.Errorf("signature-changed area not linked from total: %v", edges)
	}
	if has[[2]string{"u::use", "lib::get"}] {
		t.Errorf("get is also declared in other.swift; its callers must not be linked: %v", edges)
	}
}
