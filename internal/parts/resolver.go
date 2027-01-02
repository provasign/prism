package parts

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/provasign/grove/pkg/backend"
)

// The cache is disposable and tied to exactly one local snapshot. It is
// outside the published object graph, like the file stamp cache.
const resolverFile = "resolver-v2"

type ResolverReport struct {
	Cache                    string
	Bytes, Files, Owners     int
	Fallback                 string `json:",omitempty"`
	Warning                  string `json:",omitempty"`
	payload                  []byte
	LinkPacksRead            int
	pending                  *deferredLinks
	PagesRead, FactPacksRead int
	pages                    map[string]projection
	refresh                  map[string]bool
}

type deferredLinks struct {
	store      *Store
	previous   state
	unread     map[string]string
	compiler   map[string]bool
	jobs       int
	javaBase   state
	structural map[string]string
}

// Until a stable Java model is established, include both the old overlay
// and every part in the new compiler context.
func (r *ResolverReport) deferLinks(s *Store, prev state, m Manifest, model *javaModel, native *nativeModel, jobs int) {
	p := &deferredLinks{store: s, previous: prev, unread: map[string]string{}, compiler: map[string]bool{}, jobs: jobs}
	r.pending = p
	for _, part := range m.Parts {
		p.unread[part.Name] = part.Links
	}
	if native == nil && m.Native == nil && model != nil && m.Java != nil && m.Java.Context == model.ID {
		// Separate the published graph from the candidates that javac suppressed.
		// Non-overlaid units can share storage with the published graph.
		p.structural = m.Java.Structural
		p.javaBase = make(state, len(prev))
		for name, u := range prev {
			p.javaBase[name] = u
			if p.structural[name] != "" {
				p.javaBase[name] = &unit{Files: u.Files}
			}
		}
		return
	}
	if m.Java != nil {
		for k := range m.Java.Structural {
			p.compiler[k] = true
		}
	}
	if model != nil {
		selected := map[string]bool{}
		for _, t := range model.Order {
			for _, f := range t.Files {
				selected[f] = true
			}
		}
		for k, u := range prev {
			for _, f := range u.Files {
				if selected[f.Source.Path] {
					p.compiler[k] = true
					break
				}
			}
		}
	}
	if m.Native != nil {
		for part := range m.Native.Structural {
			p.compiler[part] = true
		}
	}
	if native != nil {
		for part, u := range prev {
			for _, f := range u.Files {
				if native.Hashes[f.Source.Path] != "" {
					p.compiler[part] = true
					break
				}
			}
		}
	}
}

// A nil set requests every remaining link pack for a wider rebuild.
func (r *ResolverReport) openLinks(ctx context.Context, parts map[string]bool) error {
	p := r.pending
	if p == nil {
		return nil
	}
	var names []string
	for k := range p.unread {
		if parts == nil || parts[k] || p.compiler[k] {
			names = append(names, k)
		}
	}
	if e := parallel(ctx, len(names), p.jobs, func(i int) error {
		k := names[i]
		if err := p.store.unpack(p.unread[k], &p.previous[k].Links); err != nil {
			return err
		}
		if obj := p.structural[k]; obj != "" {
			return p.store.unpack(obj, &p.javaBase[k].Links)
		}
		return nil
	}); e != nil {
		return e
	}
	for _, k := range names {
		delete(p.unread, k)
	}
	r.LinkPacksRead += len(names)
	return nil
}

func (s *Store) readResolver(parent string) *ResolverReport {
	r := &ResolverReport{Cache: "miss"}
	if !valid(parent) {
		return r
	}
	buf, err := os.ReadFile(filepath.Join(s.dir, resolverFile))
	if err != nil || len(buf) <= 128 || string(buf[64:128]) != parent || string(buf[:64]) != digest(buf[64:]) {
		return r
	}
	r.Cache = "hit"
	r.payload = buf[128:]
	r.Bytes = len(buf)
	return r
}

func (r *ResolverReport) save(s *Store, id string) {
	buf := make([]byte, 128, len(r.payload)+128)
	copy(buf[64:], id)
	buf = append(buf, r.payload...)
	copy(buf, digest(buf[64:]))
	if err := s.atomic(resolverFile, buf); err != nil {
		r.Warning = err.Error()
	}
}

func (r *ResolverReport) prepare(ctx context.Context, st state) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	syms, _, e := st.symbols()
	if e != nil {
		return e
	}
	r.payload, e = backend.Prepare(syms)
	if e != nil {
		return e
	}
	r.Cache = "built"
	r.Bytes = len(r.payload) + 128
	return ctx.Err()
}

// Dispatch depends on method sets and parameter anchors. Permit an explicit
// access modifier change on static Java methods if the remaining header
// and member-write evidence pass Grove's normal body edit guard.
// The parent catalog passed full dictionary validation. Grove proves
// stable token equality for every changed symbol. Check all new blob IDs
// for collisions but only encode endpoints returned by the resolver.
func (st state) scopeDictionary(scope backend.Scope, fresh []*record) (dictionary, error) {
	want := make(map[string]bool, len(scope.Owners)+len(scope.Edges))
	for _, id := range scope.Owners {
		want[id] = true
	}
	for _, e := range scope.Edges {
		want[e.From] = true
		want[e.To] = true
	}
	for _, f := range fresh {
		for i := range f.Symbols {
			want[f.Symbols[i].ID] = true
		}
	}
	d := dictionary{owner: make(map[string]string, len(want)), encode: make(map[string]string, len(want))}
	for name, u := range st {
		for _, f := range u.Files {
			if key := "file:" + f.Source.Path; want[key] {
				if d.owner[key] != "" {
					return d, fmt.Errorf("duplicate file %s", key)
				}
				d.owner[key] = name
			}
			for i := range f.Symbols {
				s := &f.Symbols[i]
				if !want[s.ID] {
					continue
				}
				if d.owner[s.ID] != "" {
					return d, fmt.Errorf("invalid or duplicate symbol %q", s.ID)
				}
				d.owner[s.ID] = name
				d.encode[s.ID] = token(*s)
			}
		}
	}
	return d, nil
}

func (r *ResolverReport) scoped(ctx context.Context, prev, next state, old map[string]record, fresh []*record) (bool, error) {
	if len(r.payload) == 0 {
		r.Fallback = "no catalog for parent"
		return false, nil
	}
	changed, names := map[string]bool{}, map[string]bool{}
	for _, f := range fresh {
		file := f.Source.Path
		if old[file].JavaPackageHint != f.JavaPackageHint {
			r.Fallback = "changed Java package"
			return false, nil
		}
		api, ok := editPolicy().EligibleEdit(old[file].Symbols, f.Symbols, names)
		if !ok {
			r.Fallback = "change outside supported method or function edits: " + file
			return false, nil
		}
		changed[file] = api
	}
	if e := ctx.Err(); e != nil {
		return false, e
	}
	syms, e := next.orderedSymbols()
	if e != nil {
		return false, e
	}
	scope, e := backend.Recompute(r.payload, syms, changed, names, func(files map[string]bool) error {
		if len(r.pages) == 0 {
			return nil
		}
		if err := r.hydrate(ctx, prev, next, files, names); err != nil {
			return err
		}
		// Pointers held by the dispatch table refer to this sorted slice.
		// Restore omitted inputs in place without changing the ordinal order.
		byID := map[string]*backend.Symbol{}
		for k, u := range next {
			if _, thin := r.pages[k]; thin {
				continue
			}
			for _, f := range u.Files {
				for i := range f.Symbols {
					s := &f.Symbols[i]
					byID[s.ID] = s
				}
			}
		}
		for i := range syms {
			if full := byID[syms[i].ID]; full != nil {
				imports := syms[i].Imports
				syms[i] = *full
				syms[i].Imports = imports
			}
		}
		return nil
	})
	if e != nil {
		r.Fallback = e.Error()
		return false, nil
	}
	if e = ctx.Err(); e != nil {
		return false, e
	}
	dict, e := next.scopeDictionary(scope, fresh)
	if e != nil {
		return false, e
	}
	touched := map[string]bool{}
	replace := map[string]bool{}
	for _, id := range scope.Owners {
		if dict.owner[id] == "" {
			return false, fmt.Errorf("missing resolver owner %q", id)
		}
		touched[dict.owner[id]] = true
		replace[dict.stable(id)] = true
	}
	for _, f := range fresh {
		touched[f.Source.Part] = true
	}
	if e = r.openLinks(ctx, touched); e != nil {
		return false, e
	}
	// Complete every guard before installing any rows. A fallback must
	// always start with empty outgoing links.
	for k := range touched {
		for _, edge := range prev[k].Links {
			if replace[edge.From] && (backend.Marker(edge.Type) || edge.Reason == "func-field" || edge.Reason == "cross-artifact" || edge.Reason == "decorator") {
				r.Fallback = "global call evidence"
				return false, nil
			}
		}
	}
	for k, u := range prev {
		if !touched[k] {
			next[k].Links = u.Links
			continue
		}
		for _, edge := range u.Links {
			if (edge.Type == "calls" || edge.Reason == "member-ref") && replace[edge.From] {
				continue
			}
			next[k].Links = append(next[k].Links, edge)
		}
	}
	for _, edge := range scope.Edges {
		k := dict.owner[edge.From]
		if !touched[k] || (edge.Type != "calls" && edge.Reason != "member-ref") || !replace[dict.stable(edge.From)] {
			return false, fmt.Errorf("unexpected scoped edge %s", edge.From)
		}
		edge.From = dict.stable(edge.From)
		edge.To = dict.stable(edge.To)
		next[k].Links = append(next[k].Links, edge)
	}
	for k := range touched {
		slices.SortFunc(next[k].Links, edgeOrder)
	}
	r.Files, r.Owners = scope.Files, len(scope.Owners)
	return true, nil
}
