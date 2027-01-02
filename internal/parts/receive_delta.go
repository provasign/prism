package parts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/provasign/prism/v2/internal/parts/budget"
)

// Derived from the last successful verification, never from a publisher's
// account of what changed. One disposable file per receiver, outside the
// public object namespace. Bump the version if the validation rules change.
const validationFile = "validation-v2"

var fullValidation = errors.New("cannot prove local validation scope")

type validationIndex struct {
	Snapshot    string
	Files       map[string][]string
	Java        map[string]javaScope
	Native      map[string]nativeScope
	unsupported bool
}

func (v *validationIndex) recordFiles(name string, u *unit) {
	paths := make([]string, 0, len(u.Files))
	for _, f := range u.Files {
		path := f.Source.Path
		// File ownership then implies global ID and token uniqueness. Exclude
		// ambiguous delimiters and the namespaces of synthetic file/local IDs.
		if strings.Contains(path, "::") || strings.HasSuffix(path, ":") || strings.HasPrefix(path, "local:") {
			v.unsupported = true
		}
		for _, sym := range f.Symbols {
			if !strings.HasPrefix(token(sym), "sym:"+path+"::") {
				v.unsupported = true
			}
		}
		paths = append(paths, path)
	}
	v.Files[name] = paths
}

func (db *Store) saveValidation(v *validationIndex) {
	if v == nil || v.unsupported {
		return
	}
	b, err := json.Marshal(v)
	if err == nil && len(b) <= maxObject {
		_ = db.atomic(validationFile, append([]byte(digest(b)), b...))
	}
}
func (db *Store) validationFor(id string) *validationIndex {
	if id == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(db.dir, validationFile))
	var v validationIndex
	if err != nil || len(b) < 64 || len(b) > maxObject+64 || digest(b[64:]) != string(b[:64]) ||
		json.Unmarshal(b[64:], &v) != nil || v.Snapshot != id || v.Files == nil || v.Java == nil {
		return nil
	}
	return &v
}

// Check each retained object. Only a digest-only pass can use a seal.
// Inventory already read the manifest and pages.
func (s *Store) checkCandidate(ctx context.Context, prior, m Manifest, refs map[string]string, jobs int) error {
	v := s.view
	if before := v.base.validationFor(m.Parent); before != nil && prior.Engine == m.Engine {
		budget.Phase(ctx, "verify")
		if err := checkPartDirectory(m); err != nil {
			return err
		}
		after := &validationIndex{Snapshot: v.pin, Files: maps.Clone(before.Files), Java: maps.Clone(before.Java), Native: maps.Clone(before.Native)}
		d := deltaCheck{ctx: ctx, jobs: jobs, old: newRevision(v.base, prior, before), next: newRevision(s, m, after)}
		checked := map[string]bool{}
		v.base.view.storage.graphReads = checked
		err := d.check()
		// All graph workers have joined. The integrity sweep reads a frozen
		// set of digest checks against this same locked, installed store.
		v.base.view.storage.graphReads = nil
		if !errors.Is(err, fullValidation) {
			if err != nil {
				return err
			}
			ids := make([]string, 0, len(refs))
			for id, kind := range refs {
				if v.reuse[id] != "" && kind != "page" && !checked[id] {
					ids = append(ids, id)
				}
			}
			if err := parallel(ctx, len(ids), jobs, func(i int) error { return v.base.checkStored(ids[i]) }); err != nil {
				return err
			}
			v.validation = after
			return nil
		}
	}
	v.validation = &validationIndex{Snapshot: v.pin, Files: map[string][]string{}, Java: map[string]javaScope{}, Native: map[string]nativeScope{}}
	return s.Verify(ctx, v.pin, "", Options{Jobs: jobs})
}

type revisionView struct {
	db      *Store
	m       Manifest
	index   *validationIndex
	parts   map[string]Part
	owners  map[string]string
	facts   state
	outputs map[string]*javaOutput
	targets map[string]JavaTarget
}

func newRevision(db *Store, m Manifest, v *validationIndex) *revisionView {
	r := &revisionView{db: db, m: m, index: v, parts: map[string]Part{}, facts: state{}, outputs: map[string]*javaOutput{}, targets: map[string]JavaTarget{}}
	for _, p := range m.Parts {
		r.parts[p.Name] = p
	}
	if m.Java != nil {
		for _, t := range m.Java.Targets {
			r.targets[t.Task] = t
		}
	}
	return r
}
func (r *revisionView) locateFiles() error {
	if r.owners != nil {
		return nil
	}
	r.owners = map[string]string{}
	if len(r.parts) != len(r.index.Files) || r.index.unsupported {
		return fullValidation
	}
	for name, p := range r.parts {
		files := r.index.Files[name]
		if len(files) != p.Files {
			return fullValidation
		}
		for _, file := range files {
			if r.owners[file] != "" {
				return fmt.Errorf("duplicate file %s", file)
			}
			r.owners[file] = name
		}
	}
	return nil
}

func (r *revisionView) loadFacts(ctx context.Context, names map[string]bool, jobs int) error {
	var load []string
	for name := range names {
		if r.parts[name].Name != "" && r.facts[name] == nil {
			load = append(load, name)
			r.facts[name] = &unit{}
		}
	}
	return parallel(ctx, len(load), jobs, func(i int) error {
		k := load[i]
		return r.db.unpack(r.parts[k].Facts, &r.facts[k].Files)
	})
}

type deltaCheck struct {
	ctx       context.Context
	jobs      int
	old, next *revisionView
}

func (d deltaCheck) check() error {
	a, b := d.old, d.next
	if len(a.index.Files) != len(a.parts) {
		return fullValidation
	}
	changed := map[string]bool{}
	ownershipChanged := false
	for name, part := range a.parts {
		if len(a.index.Files[name]) != part.Files {
			return fullValidation
		}
		if _, ok := b.parts[name]; !ok {
			changed[name] = true
			ownershipChanged = true
			delete(b.index.Files, name)
		}
	}
	var dirty Manifest
	for _, p := range b.m.Parts {
		old := a.parts[p.Name]
		// inventory deliberately omits the inline masks for external routing.
		// Their digest and the counts fix the exact masks and split point.
		check := p
		if p.Routing != "" {
			check.Declarations = nil
			check.References = nil
		}
		if !reflect.DeepEqual(check, old) {
			dirty.Parts = append(dirty.Parts, p)
		}
		if old.Facts != p.Facts {
			changed[p.Name] = true
		}
	}
	st, err := b.db.load(d.ctx, dirty, d.jobs)
	if err != nil {
		return err
	}
	if err = b.db.verifyText(d.ctx, dirty, st, d.jobs); err != nil {
		return err
	}
	for _, p := range dirty.Parts {
		u := st[p.Name]
		if err := checkPart(p, u); err != nil {
			return err
		}
		b.facts[p.Name] = &unit{Files: u.Files}
		if changed[p.Name] {
			b.index.recordFiles(p.Name, u)
			if !slices.Equal(a.index.Files[p.Name], b.index.Files[p.Name]) {
				ownershipChanged = true
			}
		}
	}
	if b.index.unsupported {
		return fullValidation
	}
	// A validated file directory proves uniqueness until some part's
	// membership changes. Compiler replay needs both maps, but they can
	// share one when the old and new ownership relation is identical.
	compiler := b.m.Java != nil || b.m.Native != nil
	if compiler || ownershipChanged {
		if err = b.locateFiles(); err != nil {
			return err
		}
	}
	if compiler {
		if !ownershipChanged {
			a.owners = b.owners
		} else if err = a.locateFiles(); err != nil {
			return fullValidation
		}
	}
	if err = a.loadFacts(d.ctx, changed, d.jobs); err != nil {
		return err
	}
	if err = d.checkGraph(st); err != nil {
		return err
	}
	if err = d.checkNative(st, changed); err != nil {
		return err
	}
	if b.m.Java != nil {
		return d.checkJava(changed)
	}
	return d.ctx.Err()
}

// Files and declarations are unique within each part (symbols), and file
// namespaces cannot collide across parts (recordFiles + accepted ownership
// or a fresh locateFiles pass when membership changes).
func (d deltaCheck) checkGraph(st state) error {
	a, b := d.old, d.next
	_, dict, err := st.symbols()
	if err != nil {
		return err
	}
	removed := map[string]bool{}
	for _, u := range a.facts {
		for _, f := range u.Files {
			for _, s := range f.Symbols {
				if k := token(s); dict.decode[k] == "" {
					removed[k] = true
				}
			}
		}
	}
	// Compiler locals live in a separate namespace and can change without
	// changing the caller's facts. A move also invalidates From ownership.
	old, err := a.db.localDefinitions(a.m.Native)
	if err != nil {
		return err
	}
	locals, err := b.db.localDefinitions(b.m.Native)
	if err != nil {
		return err
	}
	for _, x := range locals {
		if !strings.HasPrefix(x.ID, "local:") {
			return fullValidation
		}
		if b.parts[x.Part].Name == "" || dict.decode[x.ID] != "" || dict.owner[x.ID] != "" {
			return errors.New("invalid compiler local")
		}
		dict.decode[x.ID] = x.ID
		dict.owner[x.ID] = x.Part
	}
	for _, x := range old {
		if !strings.HasPrefix(x.ID, "local:") {
			return fullValidation
		}
		if dict.owner[x.ID] != x.Part && st[x.Part] == nil && b.parts[x.Part].Name != "" {
			return fullValidation
		}
		if dict.decode[x.ID] == "" {
			removed[x.ID] = true
		}
	}
	// Only To can refer to a different part. The accepted reference filter
	// has no false negatives. Resolve positives against the actual links.
	if len(removed) > 0 {
		var retained []Part
		for _, p := range b.m.Parts {
			if st[p.Name] == nil {
				retained = append(retained, p)
			}
		}
		// Bulk withdrawals scan links directly. Only a smaller withdrawal
		// needs the retained reference masks. Read each through its digest.
		probe := len(removed) <= 256
		err = parallel(d.ctx, len(retained), d.jobs, func(i int) error {
			p := retained[i]
			if probe {
				if err := b.db.readRouting(&p); err != nil {
					return err
				}
				hit := false
				for key := range removed {
					if p.References.probe(key, false) {
						hit = true
						break
					}
				}
				if !hit {
					return nil
				}
			}
			u := unit{}
			if err := b.db.unpack(p.Links, &u.Links); err != nil {
				return err
			}
			for _, edge := range u.Links {
				if removed[edge.To] {
					return errors.New("dangling endpoint in retained links")
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	// Load declaration providers only for external targets that did not
	// already occur in this part's accepted links.
	needed := map[string]bool{}
	knownTargets := map[string]bool{}
	for name, u := range st {
		var accepted map[string]bool
		for _, e := range u.Links {
			if dict.decode[e.To] != "" || knownTargets[e.To] || strings.HasPrefix(e.To, "raw:") {
				continue
			}
			if removed[e.To] {
				return errors.New("removed endpoint in changed links")
			}
			if id := a.parts[name].Links; id != "" && id == b.parts[name].Links {
				knownTargets[e.To] = true
				continue
			}
			if accepted == nil {
				accepted = map[string]bool{}
				if id := a.parts[name].Links; id != "" {
					prior := unit{}
					if err := a.db.unpack(id, &prior.Links); err != nil {
						return err
					}
					for _, link := range prior.Links {
						accepted[link.To] = true
					}
				}
			}
			if accepted[e.To] {
				// Only use this shortcut for To. Do not authorize it as a source.
				knownTargets[e.To] = true
				continue
			}
			file, _, _ := strings.Cut(strings.TrimPrefix(e.To, "sym:"), "::")
			if err := b.locateFiles(); err != nil {
				return err
			}
			if owner := b.owners[file]; owner != "" {
				needed[owner] = true
			}
		}
	}
	if err := b.loadFacts(d.ctx, needed, d.jobs); err != nil {
		return err
	}
	for name := range needed {
		for _, f := range b.facts[name].Files {
			for _, s := range f.Symbols {
				dict.decode[token(s)] = s.ID
			}
		}
	}
	return checkEdgeOwners(st, dict, knownTargets)
}

// Native mapping depends on both caller and provider spans, including
// missing/ambiguous matches. Replay the evidence over precisely those files
// and every supplied pre-native link pack. The native verifier also checks
// local definitions, conflicting sites and aggregate coverage.
func (d deltaCheck) replayNative(dirty state) error {
	b := d.next
	n := b.m.Native
	if n == nil {
		return nil
	}
	touched := map[string]bool{}
	for name := range n.Structural {
		touched[name] = true
	}
	for _, t := range n.Targets {
		ev, err := b.db.evidence(t)
		if err != nil {
			return err
		}
		for _, c := range ev.Calls {
			touched[b.owners[c.From.File]] = true
			touched[b.owners[c.To.File]] = true
		}
	}
	delete(touched, "")
	if err := b.loadFacts(d.ctx, touched, d.jobs); err != nil {
		return err
	}
	stored := state{}
	for name := range touched {
		if dirty[name] != nil {
			stored[name] = dirty[name]
			continue
		}
		u := &unit{Files: b.facts[name].Files}
		if err := b.db.unpack(b.parts[name].Links, &u.Links); err != nil {
			return err
		}
		stored[name] = u
	}
	_, err := b.db.verifyNative(d.ctx, "", stored, n, nil)
	return err
}
