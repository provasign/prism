package parts

import (
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Scope by both sides of each call, including unmapped locations. A newly
// added provider can change an old call without changing its evidence.
type nativeScope struct {
	Object, Input string
	From, To      []string
}

func scopeNative(t NativeTarget, ev nativeEvidence) nativeScope {
	from, to := map[string]bool{}, map[string]bool{}
	s := nativeScope{Object: t.Object, Input: t.Input}
	for _, c := range ev.Calls {
		from[c.From.File] = true
		to[c.To.File] = true
	}
	s.From, s.To = slices.Sorted(maps.Keys(from)), slices.Sorted(maps.Keys(to))
	return s
}

// Suppression of a structural call in applyCompilerCalls depends on its
// source. A foreign source hidden by an overlay would violate locality.
// Such snapshots can still use the complete verifier.
func localCalls(u *unit) bool {
	files := map[string]bool{}
	for _, f := range u.Files {
		files[f.Source.Path] = true
	}
	for _, e := range u.Links {
		if e.Type != "calls" || e.Lines == "" {
			continue
		}
		if src, ok := strings.CutPrefix(e.From, "sym:"); ok {
			file, _, _ := strings.Cut(src, "::")
			if !files[file] {
				return false
			}
		}
	}
	return true
}
func (v *validationIndex) requireLocalCalls(base state, keys map[string]string) {
	for name := range keys {
		if !localCalls(base[name]) {
			v.unsupported = true
			return
		}
	}
}

func (d deltaCheck) checkNative(dirty state, changed map[string]bool) error {
	a, b := d.old, d.next
	old, n := a.m.Native, b.m.Native
	if n == nil {
		return nil
	}
	if old == nil || len(a.index.Native) != len(old.Targets) {
		return fullValidation
	}
	// Compiler-local definitions have global order and can move an enclosing
	// call site. For these, replay the native layer over its referenced files.
	wide := old.Mapping != n.Mapping || old.LocalObject != "" || n.LocalObject != ""
	modified := map[string]bool{}
	b.index.Native = map[string]nativeScope{}
	for _, t := range n.Targets {
		s := a.index.Native[t.Name]
		if s.Object != t.Object || s.Input != t.Input {
			ev, err := b.db.evidence(t)
			if err != nil {
				return err
			}
			s = scopeNative(t, ev)
			modified[t.Name] = true
		}
		b.index.Native[t.Name] = s
	}
	for name := range a.index.Native {
		if _, ok := b.index.Native[name]; !ok {
			modified[name] = true
		}
	}
	// A native site is grouped by caller token or (source file, position)
	// for C++ templates. Include every contributing target on both sides.
	files, parts := map[string]bool{}, map[string]bool{}
	for name, p := range b.parts {
		if p.Links != a.parts[name].Links || old.Structural[name] != n.Structural[name] ||
			changed[name] && n.Structural[name] != "" {
			parts[name] = true
		}
	}
	for _, r := range []*revisionView{a, b} {
		for name, scope := range r.index.Native {
			touched := func(file string) bool { return changed[a.owners[file]] || changed[b.owners[file]] }
			if modified[name] || slices.ContainsFunc(scope.From, touched) || slices.ContainsFunc(scope.To, touched) {
				for _, file := range scope.From {
					files[file] = true
				}
			}
		}
	}
	// Local definitions are globally ordered. We may still reuse the
	// entire verified overlay if none of its inputs or outputs changed.
	if wide && len(files) == 0 && reflect.DeepEqual(old, n) {
		reuse := true
		for name := range n.Structural {
			if parts[name] {
				reuse = false
				break
			}
		}
		for _, scope := range b.index.Native {
			if slices.ContainsFunc(scope.From, func(file string) bool { return parts[b.owners[file]] }) {
				reuse = false
				break
			}
		}
		if reuse {
			return nil
		}
	}
	if wide {
		if err := d.replayNative(dirty); err != nil {
			return err
		}
		// Also certify the source locality of pre-native packs for Java replay.
		for name, id := range n.Structural {
			u := &unit{Files: b.facts[name].Files}
			if err := b.db.unpack(id, &u.Links); err != nil {
				return err
			}
			if !localCalls(u) {
				return fullValidation
			}
		}
		return nil
	}
	for file := range files {
		if name := b.owners[file]; name != "" {
			parts[name] = true
		}
	}
	for _, r := range []*revisionView{a, b} {
		for _, scope := range r.index.Native {
			for _, file := range scope.From {
				if parts[b.owners[file]] {
					files[file] = true
				}
			}
		}
	}
	return d.checkNativeCoverage(dirty, files, parts)
}

func (d deltaCheck) checkNativeCoverage(dirty state, files, parts map[string]bool) error {
	a, b := d.old, d.next
	old, n := a.m.Native, b.m.Native
	var sums [2]NativeSnapshot
	for i, r := range []*revisionView{a, b} {
		needed := map[string]bool{}
		var calls []nativeCall
		for _, t := range r.m.Native.Targets {
			scope := r.index.Native[t.Name]
			if !slices.ContainsFunc(scope.From, func(file string) bool { return files[file] }) {
				continue
			}
			ev, err := r.db.evidence(t)
			if err != nil {
				return err
			}
			for _, c := range ev.Calls {
				if files[c.From.File] {
					calls = append(calls, c)
					needed[r.owners[c.From.File]], needed[r.owners[c.To.File]] = true, true
				}
			}
		}
		if i == 1 {
			maps.Copy(needed, parts)
		}
		delete(needed, "")
		if err := r.loadFacts(d.ctx, needed, d.jobs); err != nil {
			return err
		}
		base, final := state{}, state{}
		for name := range needed {
			u := r.facts[name]
			base[name] = u
			if i == 0 || !parts[name] {
				continue
			}
			out := dirty[name]
			if out == nil {
				out = &unit{Files: u.Files}
				if err := r.db.unpack(r.parts[name].Links, &out.Links); err != nil {
					return err
				}
			}
			base[name], final[name] = out, out
			if id := n.Structural[name]; id != "" {
				orig := &unit{Files: u.Files}
				if err := r.db.unpack(id, &orig.Links); err != nil {
					return err
				}
				if !localCalls(orig) {
					return fullValidation
				}
				base[name] = orig
			}
		}
		sums[i].Mapping = n.Mapping
		merged, err := linkNative(base, calls, &sums[i])
		if err != nil {
			return err
		}
		if len(sums[i].locals) != 0 {
			// A missing local directory cannot be justified by a partial pass.
			return fullValidation
		}
		for name, u := range final {
			if !slices.Equal(u.Links, merged[name].Links) {
				return errors.New("native overlay mismatch")
			}
		}
	}
	x, y := sums[0], sums[1]
	if n.CallSites != old.CallSites-x.CallSites+y.CallSites ||
		n.UnmappedSites != old.UnmappedSites-x.UnmappedSites+y.UnmappedSites ||
		n.AmbiguousSites != old.AmbiguousSites-x.AmbiguousSites+y.AmbiguousSites {
		return errors.New("inconsistent native coverage")
	}
	return nil
}
