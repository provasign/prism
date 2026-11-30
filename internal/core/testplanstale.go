package core

import (
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// staleCallTarget is a symbol whose callers the post-edit graph no longer
// links: removed (gone from the index) or with a changed signature (a call
// that no longer fits is not resolved to it).
type staleCallTarget struct {
	sym     grove.SymbolRecord
	removed bool
}

// planStaleCallers links the callers whose call sites still name a removed or
// signature-changed symbol, so test-plan reaches their tests. A caller that
// still calls a removed function no longer compiles; one that calls a changed
// signature must change. Swift fixture, 2026-11-28 (GAP-11): the only test
// was reached through total -> area and through helper(), and both edges
// were gone after the edit, so the run-first tier was empty.
//
// A signature-changed name is linked only when every symbol of that name is
// in a changed file: a name declared elsewhere too ("get") would link
// callers of unrelated namesakes.
func planStaleCallers(syms []grove.SymbolRecord, edges []grove.Edge, targets []staleCallTarget, changedFiles []string, seeds map[string]bool) ([]grove.SymbolRecord, []grove.Edge) {
	if len(targets) == 0 {
		return syms, edges
	}
	changed := map[string]bool{}
	for _, f := range changedFiles {
		changed[f] = true
	}
	named := map[string][]grove.SymbolRecord{}
	for _, s := range syms {
		named[s.Name] = append(named[s.Name], s)
	}
	linked := map[[2]string]bool{}
	for _, e := range edges {
		if e.Type == "calls" {
			linked[[2]string{e.From, e.To}] = true
		}
	}
	for _, t := range targets {
		name := t.sym.Name
		if name == "" {
			continue
		}
		if t.removed {
			if len(named[name]) > 0 {
				continue // the name still resolves to something; not stale
			}
			syms = append(syms, t.sym)
			seeds[t.sym.ID] = true
		} else {
			onlyChanged := true
			for _, s := range named[name] {
				if !changed[normalizePath(s.FilePath)] {
					onlyChanged = false
					break
				}
			}
			if !onlyChanged {
				continue
			}
		}
		var callers []string
		for _, s := range syms {
			if s.ID == t.sym.ID {
				continue
			}
			for _, cs := range s.CallSites {
				if cs.Callee == name || strings.HasSuffix(cs.Callee, "."+name) {
					callers = append(callers, s.ID)
					break
				}
			}
		}
		sort.Strings(callers)
		for _, c := range callers {
			if linked[[2]string{c, t.sym.ID}] {
				continue
			}
			linked[[2]string{c, t.sym.ID}] = true
			edges = append(edges, grove.Edge{From: c, To: t.sym.ID, Type: "calls", Source: "stale call (names " + name + ")", Confidence: 0.5})
		}
	}
	return syms, edges
}
