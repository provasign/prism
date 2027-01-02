package parts

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/prism/v2/internal/parts/budget"
)

type Definition struct {
	Part, File, Name, Language, Kind string
	Line                             int
	ID                               string
}
type Reference struct {
	Part, From, To, Kind, Lines, Source, Reason string
	Confidence                                  float64
}
type Matches struct {
	Snapshot             string
	Declarations         []Definition
	References           []Reference
	FactsRead, LinksRead int
}

// Query matches exact simple or qualified names. An empty relation requests
// declarations only. "*" includes all incoming relationships.
func (s *Store) Query(ctx context.Context, key, name, relation string) (Matches, error) {
	var out Matches
	key, m, err := s.Snapshot(key)
	if err != nil {
		return out, err
	}
	out.Snapshot = key
	targets := map[string]bool{}
	if n := m.Native; n != nil && n.LocalObject != "" && n.LocalNames.probe(name, false) {
		locals, e := s.localDefinitions(n)
		if e != nil {
			return out, e
		}
		out.FactsRead++
		for _, d := range locals {
			if d.Name == name {
				out.Declarations = append(out.Declarations, d)
				targets[d.ID] = true
			}
		}
	}
	var candidates []Part
	for _, p := range m.Parts {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if p.Declarations.probe(name, false) {
			candidates = append(candidates, p)
		}
	}
	// Decode at most two independent packs at once. Keep only actual hits
	// and concatenate them in manifest order, regardless of completion order.
	jobs := 2
	if budget.From(ctx) != nil {
		jobs = 1
	}
	defs := make([][]Definition, len(candidates))
	err = parallel(ctx, len(candidates), jobs, func(i int) error {
		p := candidates[i]
		var files []record
		if err := s.unpack(p.Facts, &files); err != nil {
			return err
		}
		for _, f := range files {
			for _, sym := range f.Symbols {
				if sym.Name != name && sym.QualifiedName != name {
					continue
				}
				k := token(sym)
				defs[i] = append(defs[i], Definition{p.Name, sym.FilePath, sym.QualifiedName, sym.Language, string(sym.Kind), sym.Span.Start, k})
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	out.FactsRead += len(candidates)
	// A Go interface method can have both a parsed declaration (I.Run)
	// and a compiler dispatch endpoint (I#Run). Route through both IDs
	// but report the parsed declaration and its more precise line once.
	aliases := map[string]string{}
	for _, matches := range defs {
		for _, d := range matches {
			targets[d.ID] = true
		}
		for _, d := range matches {
			if d.Language == "go" && d.Kind == "method" && runsAnalyzer(m.Analyzers, "go") {
				owner, member, ok := strings.Cut(d.Name, ".")
				parsed := "sym:" + d.File + "::" + d.Name
				if ok && d.ID == "sym:"+d.File+"::"+owner+"#"+member && targets[parsed] {
					aliases[d.ID] = parsed
					continue
				}
			}
			out.Declarations = append(out.Declarations, d)
		}
	}
	if relation == "" || len(targets) == 0 {
		return out, nil
	}
	candidates = candidates[:0]
	for _, p := range m.Parts {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		hit := false
		for k := range targets {
			if p.References.probe(k, false) {
				hit = true
				break
			}
		}
		if hit {
			candidates = append(candidates, p)
		}
	}
	refs := make([][]Reference, len(candidates))
	err = parallel(ctx, len(candidates), jobs, func(i int) error {
		p := candidates[i]
		var edges []backend.Edge
		if err := s.unpack(p.Links, &edges); err != nil {
			return err
		}
		for _, e := range edges {
			if targets[e.To] && (relation == "*" || string(e.Type) == relation) {
				if id := aliases[e.To]; id != "" {
					e.To = id
				}
				refs[i] = append(refs[i], Reference{p.Name, e.From, e.To, string(e.Type), e.Lines, string(e.Source), string(e.Reason), e.Confidence})
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	out.LinksRead = len(candidates)
	for _, matches := range refs {
		out.References = append(out.References, matches...)
	}
	return out, nil
}

// Verify checks object digests, ownership, endpoint expansion and the routing
// summaries. With a directory it also compares against a fresh full build.
func (s *Store) Verify(ctx context.Context, key, dir string, opt Options) error {
	if s.view != nil && dir != "" {
		return fmt.Errorf("published snapshots support offline verification only")
	}
	budget.Phase(ctx, "verify")
	_, m, err := s.Snapshot(key)
	if err != nil {
		return err
	}
	st, err := s.load(ctx, m, opt.Jobs)
	if err != nil {
		return err
	}
	if err = s.verifyText(ctx, m, st, opt.Jobs); err != nil {
		return err
	}
	for _, p := range m.Parts {
		if err := checkPart(p, st[p.Name]); err != nil {
			return err
		}
		if s.view != nil && s.view.validation != nil {
			s.view.validation.recordFiles(p.Name, st[p.Name])
		}
	}
	_, dict, err := st.symbols()
	if err != nil {
		return err
	}
	locals, err := s.localDefinitions(m.Native)
	if err != nil {
		return err
	}
	for _, d := range locals {
		if st[d.Part] == nil || dict.decode[d.ID] != "" || dict.owner[d.ID] != "" {
			return fmt.Errorf("invalid local symbol %q", d.ID)
		}
		dict.decode[d.ID] = d.ID
		dict.owner[d.ID] = d.Part
	}
	if err = checkEdgeOwners(st, dict, nil); err != nil {
		return err
	}
	if dir != "" && opt.selection() != m.Analyzers {
		return errors.New("source verification requires the snapshot's -analyzers and -trust-build selection")
	}
	if dir == "" {
		if opt.Analyzers != "" {
			return errors.New("-analyzers requires -repo")
		}
		if opt.NativeContext != "" {
			return fmt.Errorf("-native-context requires -repo")
		}
		st, err = s.verifyNative(ctx, "", st, m.Native, nil)
		if err != nil {
			return err
		}
		if opt.JavaContext != "" {
			return fmt.Errorf("-java-context requires -repo")
		}
		if m.Java != nil {
			return s.verifyJava(ctx, opt.Jobs, m.Java, st)
		}
		return nil
	}
	dir, err = s.sourceDir(dir)
	if err != nil {
		return err
	}
	inv, err := scan(ctx, dir, opt)
	if err != nil {
		return err
	}
	// The first two formats predate automatic partitioning.
	if base := m.engineBase(); base != previousEngine && base != previousEngine752 {
		inv.autoPartition(m.Parts)
	}
	if inv.Policy != m.Policy || inv.fingerprint() != m.Inventory {
		return fmt.Errorf("source or partition settings differ from snapshot")
	}
	model, err := readJavaModel(ctx, dir, opt.JavaContext, inv)
	if err != nil {
		return err
	}
	native, err := readNativeModel(ctx, dir, opt.NativeContext, inv)
	if err != nil {
		return err
	}
	// Older snapshots key Go consumers by the complete source closure.
	if native != nil && m.Native != nil && m.Native.Context != native.ID {
		if err = native.prepareGoKeys(ctx, dir, nil, true); err != nil {
			return err
		}
	}
	st, err = s.verifyNative(ctx, dir, st, m.Native, native)
	if err != nil {
		return err
	}
	return s.compareSource(ctx, dir, inv, opt, st, m.Java, model)
}

func checkPart(p Part, u *unit) error {
	expected := summarize(p.Name, u)
	expected.Text, expected.Grams = p.Text, p.Grams
	expected.Facts, expected.Links = p.Facts, p.Links
	expected.Routing = p.Routing
	// Admission has authenticated the object ID and checks stored bytes
	// separately. Compare a deferred route with exactly the bytes that
	// readRouting would split. Counts still participate in the comparison.
	if p.Routing != "" && p.Declarations == nil && p.References == nil {
		expected.Routing = digest(append(expected.Declarations, expected.References...))
		expected.Declarations, expected.References = nil, nil
	}
	if !reflect.DeepEqual(expected, p) {
		return fmt.Errorf("inconsistent routing or counts in %q", p.Name)
	}
	if !slices.IsSortedFunc(u.Links, edgeOrder) {
		return fmt.Errorf("unsorted links in %s", p.Name)
	}
	for _, f := range u.Files {
		if f.Source.Part != p.Name || !valid(f.Source.Hash) {
			return fmt.Errorf("malformed file metadata in %s", p.Name)
		}
	}
	return nil
}

// Per-part order is checked above. No validation step consumes a globally
// sorted copy of the graph.
func checkEdgeOwners(st state, d dictionary, knownTargets map[string]bool) error {
	for name, u := range st {
		for _, e := range u.Links {
			from, err := d.expand(e.From)
			if err != nil {
				return err
			}
			if !knownTargets[e.To] {
				if _, err := d.expand(e.To); err != nil {
					return err
				}
			}
			if d.owner[from] != name {
				return fmt.Errorf("wrong edge owner %q", from)
			}
		}
	}
	return nil
}
