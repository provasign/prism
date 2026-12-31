package core

import (
	"context"
	"fmt"
	"sort"

	"github.com/provasign/prism/v2/internal/grove"
)

// The base graph owns relationships, not after-side coordinates. Resolve each
// surviving site in changed files before comparing it with an after-side diff.
type baseSiteProjector struct {
	s       *verifyState
	deleted map[string]bool
	files   map[string][]grove.SymbolRecord
	errors  map[string]error
	// By a changed symbol's name: callers of the base that are gone, and
	// what is new and makes the call they made (similarCalls).
	gone, similar map[string][]string
}

// requiredSite is a place a contract change obliges to change.
type requiredSite struct {
	sym grove.SymbolRecord
	// was names the base's function this one was, when the diff renamed it
	// or moved it to another file; stale are then the lines that still make
	// the call as it was.
	was   string
	stale []int
}

func newBaseSiteProjector(s *verifyState, deleted []string) *baseSiteProjector {
	p := &baseSiteProjector{s: s, deleted: map[string]bool{}, files: map[string][]grove.SymbolRecord{}, errors: map[string]error{}, gone: map[string][]string{}, similar: map[string][]string{}}
	for _, f := range deleted {
		p.deleted[f] = true
	}
	return p
}

func siteIdentity(s grove.SymbolRecord) string {
	return s.FilePath + "\x00" + s.Kind + "\x00" + displayQN(s)
}

func (p *baseSiteProjector) project(ctx context.Context, base *grove.ChangeImpactResult, sd verifySeed) ([]requiredSite, []string) {
	name, oldName := sd.sym.Name, sd.sym.Name
	if sd.before != nil {
		oldName = sd.before.Name
	}
	callers := map[string]bool{}
	for _, s := range base.Callers {
		callers[siteIdentity(s)] = true
	}
	for _, group := range [][]grove.SymbolRecord{base.Supers, base.Family, base.DeclaringTypes} {
		for _, s := range group {
			delete(callers, siteIdentity(s))
		}
	}
	supers := map[string]bool{}
	for _, s := range base.Supers {
		supers[siteIdentity(s)] = true
	}
	var sites []requiredSite
	var gaps []string
	for _, old := range impactSites(base, false) {
		calls := callers[siteIdentity(old)]
		if !calls && (len(sd.movedTo) > 0 || sd.goneOwner != "" && len(supers) > 0 && (supers[siteIdentity(old)] || !p.names(old, sd.goneOwner))) {
			// The symbol is as it was elsewhere, or went with its type: its
			// interface and the other implementations owe nothing. A type
			// that still names the one that went does.
			continue
		}
		if p.deleted[old.FilePath] {
			if calls {
				sites = append(sites, p.relocated(ctx, old, oldName)...)
			}
			continue
		}
		if _, changed := p.s.changed[old.FilePath]; !changed {
			sites = append(sites, requiredSite{sym: old})
			continue
		}
		current, loaded := p.files[old.FilePath]
		if !loaded {
			var err error
			current, err = p.s.h.Grove.FileSymbolsToCompare(ctx, old.FilePath)
			p.files[old.FilePath], p.errors[old.FilePath] = current, err
		}
		if err := p.errors[old.FilePath]; err != nil {
			gaps = append(gaps, fmt.Sprintf("%s: base site could not be mapped to current source: %v", displayQN(old), err))
			continue
		}
		var matches []grove.SymbolRecord
		for _, s := range current {
			if siteIdentity(s) == siteIdentity(old) {
				matches = append(matches, s)
			}
		}
		if len(matches) > 1 {
			var exact []grove.SymbolRecord
			for _, s := range matches {
				if s.Signature == old.Signature {
					exact = append(exact, s)
				}
			}
			if len(exact) == 1 {
				matches = exact
			}
		}
		if len(matches) == 0 {
			if calls {
				sites = append(sites, p.relocated(ctx, old, oldName)...)
			}
			continue
		}
		if len(matches) != 1 {
			gaps = append(gaps, displayQN(old)+": ambiguous surviving base site; review overloads")
			continue
		}
		s := matches[0]
		if calls && len(old.CallSites) > 0 {
			// Removing/replacing the call satisfies this caller's old obligation.
			hasCall := false
			for _, cs := range s.CallSites {
				if callsName(cs, name) {
					hasCall = true
					break
				}
			}
			if !hasCall {
				continue
			}
		}
		sites = append(sites, requiredSite{sym: s})
	}
	return sites, gaps
}

// names reports whether the file of a site still names a type.
func (p *baseSiteProjector) names(site grove.SymbolRecord, typeName string) bool {
	return wordIndex(p.s.fileText(site.FilePath), leafOf(typeName)) >= 0
}

// relocated finds what a caller of the base became when its file no longer
// has it: the same function under another name, or in another file. It was
// dropped as "removed or renamed" before, so renaming a caller in the diff
// that broke it hid the broken call. When neither is found and something new
// makes the same call, similarCalls names it.
func (p *baseSiteProjector) relocated(ctx context.Context, old grove.SymbolRecord, name string) (sites []requiredSite) {
	was := displayQN(old) + " (" + old.FilePath + ")"
	if now, ok := p.s.renamed[siteIdentity(old)]; ok {
		return []requiredSite{{sym: now, was: was, stale: p.s.staleCalls(ctx, old, now, name)}}
	}
	lang := languageOfFile(old.FilePath)
	// The same function in another file; else one of its name in a type or
	// module that was renamed.
	var namesake []requiredSite
	for _, now := range p.s.newNamed(ctx, displayQN(old)) {
		if languageOfFile(now.FilePath) == lang && now.FilePath != old.FilePath && now.Kind == old.Kind {
			sites = append(sites, requiredSite{sym: now, was: was, stale: p.s.staleCalls(ctx, old, now, name)})
		}
	}
	if len(sites) > 0 {
		return sites
	}
	for _, now := range p.s.newCalling(ctx, name) {
		if languageOfFile(now.FilePath) != lang {
			continue
		}
		stale := p.s.staleCalls(ctx, old, now, name)
		switch {
		case len(stale) == 0:
		case now.Kind == old.Kind && now.Name == old.Name:
			namesake = append(namesake, requiredSite{sym: now, was: was, stale: stale})
		default:
			p.similar[name] = append(p.similar[name], fmt.Sprintf("%s (%s:%d)", displayQN(now), now.FilePath, now.Span.Start))
		}
	}
	if len(sites) == 0 {
		sites = namesake
	}
	if len(sites) == 0 && len(p.similar[name]) > 0 {
		p.gone[name] = append(p.gone[name], was)
	}
	return sites
}

// similarCalls says which callers of the base are gone while new code makes
// the call they made. Whether it is their code in a new shape is not known,
// so it is said and not judged.
func (p *baseSiteProjector) similarCalls() []string {
	var out []string
	for name, gone := range p.gone {
		gone, now := uniqueSorted(gone), uniqueSorted(p.similar[name])
		out = append(out, fmt.Sprintf("%s: %d function(s) that called it are gone (%s), and new code makes the same call: %s — check that it still fits",
			name, len(gone), namesUpTo(gone, 3), namesUpTo(now, 5)))
	}
	sort.Strings(out)
	return out
}
