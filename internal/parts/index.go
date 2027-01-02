package parts

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/prism/v2/internal/parts/budget"
)

const structuralEngine = backend.Version

type Result struct {
	Analyzers           string   `json:",omitempty"`
	Incomplete, Partial []string `json:",omitempty"`
	// Notes says why, for the builder's own log. It can quote paths and
	// compiler messages, so it is never part of a result or a snapshot.
	Notes                                         []string      `json:"-"`
	Native                                        *NativeUpdate `json:",omitempty"`
	Snapshot                                      string
	Mode                                          string
	Files, Symbols, Edges, Parts, Parsed, Deleted int
	FactsChanged, LinksChanged, Removed, Skipped  []string
	TextChanged                                   []string
	Excluded                                      int
	Checked                                       bool
	ElapsedMillis                                 int64
	Java                                          *JavaUpdate     `json:",omitempty"`
	Resolver                                      *ResolverReport `json:",omitempty"`
}

func (s *Store) load(ctx context.Context, m Manifest, jobs int) (state, error) {
	return s.loadParts(ctx, m, jobs, true)
}

func (s *Store) loadParts(ctx context.Context, m Manifest, jobs int, links bool) (state, error) {
	units := make([]unit, len(m.Parts))
	err := parallel(ctx, len(units), jobs, func(i int) error {
		p := m.Parts[i]
		if err := s.unpack(p.Facts, &units[i].Files); err != nil {
			return err
		}
		if !links {
			return nil
		}
		return s.unpack(p.Links, &units[i].Links)
	})
	if err != nil {
		return nil, err
	}
	out := state{}
	for i, p := range m.Parts {
		out[p.Name] = &units[i]
	}
	return out, nil
}

// Grove's synthetic JS/TS module has no declaration span. Anchor it at
// the start of its file for one-based public locations.
func anchorModule(symbols []backend.Symbol) {
	for i := range symbols {
		s := &symbols[i]
		if s.Kind == "module" && s.Name == "<module>" && s.Span.Start == 0 && s.Span.End == 0 &&
			(s.Language == "typescript" || s.Language == "javascript") {
			s.Span.Start, s.Span.End = 1, 1
		}
	}
}

func build(ctx context.Context, dir string, inv inventory, prev state, opt Options, r *Result) (state, error) {
	old := map[string]record{}
	for _, u := range prev {
		for _, f := range u.Files {
			old[f.Source.Path] = f
		}
	}
	next := state{}
	changed := map[string]bool{}
	var fresh []*record
	// Allocate slices before saving pointers to individual records.
	for _, src := range inv.Files {
		if next[src.Part] == nil {
			next[src.Part] = &unit{}
		}
		u := next[src.Part]
		u.Files = append(u.Files, record{Source: src})
	}
	delta := len(prev) > 0
	moved := false
	for _, u := range next {
		for i := range u.Files {
			f := &u.Files[i]
			src := f.Source
			prior, ok := old[src.Path]
			if ok && prior.Source.Part != src.Part {
				moved = true
			}
			if ok && src.Hash == prior.Source.Hash {
				f.Symbols = prior.Symbols
				f.JavaPackageHint = prior.JavaPackageHint
				continue
			}
			fresh = append(fresh, f)
			changed[src.Path] = true
			if !ok || moduleMarker(path.Base(src.Path)) || len(prior.Symbols) == 0 {
				delta = false
			}
		}
	}
	r.Parsed = len(fresh)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	jobs := opt.Jobs
	if jobs <= 0 {
		jobs = 4
	}
	// Discovery and partition ownership stay with the store. Grove is given
	// only previously screened bytes, rechecked under this checkout root.
	batch := backend.Batch{
		Count: len(fresh), Workers: jobs,
		Path: func(i int) string { return fresh[i].Source.Path },
		Read: func(i int) ([]byte, error) {
			src := fresh[i].Source
			data, err := content(root, src.Path)
			if err != nil {
				return nil, err
			}
			if digest(data) != src.Hash {
				return nil, fmt.Errorf("input changed during extraction: %s", src.Path)
			}
			return data, nil
		},
	}
	batch.Prepare = func(out []backend.Extraction) (*backend.Resolution, error) {
		for i, result := range out {
			f := fresh[i]
			if result.Err != nil {
				return nil, fmt.Errorf("parse %s: %w", f.Source.Path, result.Err)
			}
			f.Symbols = result.Symbols
			anchorModule(f.Symbols)
			f.JavaPackageHint = result.JavaPackageHint
			if old[f.Source.Path].JavaPackageHint != f.JavaPackageHint || !editPolicy().SameDeclarations(old[f.Source.Path].Symbols, f.Symbols) {
				delta = false
			}
		}
		if r.Resolver != nil && len(prev) > 0 && !moved && len(inv.Files) == len(old) && len(fresh) > 0 {
			if ok, err := r.Resolver.scoped(ctx, prev, next, old, fresh); err != nil {
				return nil, err
			} else if ok {
				r.Mode = "scoped"
				return nil, nil
			}
		}
		for _, src := range inv.Files {
			delete(old, src.Path)
		}
		r.Deleted = len(old)
		// A moved owner or withdrawn declaration may affect untouched files.
		delta = delta && !moved && len(old) == 0 && len(changed) > 0
		if r.Resolver != nil && r.Resolver.pending != nil {
			if err := r.Resolver.hydrate(ctx, prev, next, nil, nil); err != nil {
				return nil, err
			}
			if err := r.Resolver.openLinks(ctx, nil); err != nil {
				return nil, err
			}
		}
		syms, dict, err := next.symbols()
		if err != nil {
			return nil, err
		}
		plan := &backend.Resolution{Symbols: syms, Files: len(inv.Files)}
		if opt.Analyzers != "" {
			dict, err = next.nativePlan(ctx, root, inv, opt, plan, r)
			if err != nil {
				return nil, err
			}
		}
		if delta {
			before, ids, err := prev.symbols()
			if err != nil {
				return nil, err
			}
			edges, err := prev.edges(ids)
			if err != nil {
				return nil, err
			}
			plan.Delta = &backend.Baseline{Symbols: before, Edges: edges, Changed: changed}
		}
		plan.Store = func(g *backend.CodeGraph, meta *backend.DeltaMeta) error {
			r.Mode = "full"
			if meta != nil {
				r.Mode = "delta"
			}
			edges := g.EdgesSnapshot()
			if runsAnalyzer(opt.Analyzers, "go") {
				if err := next.registerGoMethods(edges, dict); err != nil {
					return err
				}
			}
			return next.install(edges, dict)
		}
		return plan, nil
	}
	if err := backend.IndexBatch(ctx, batch); err != nil {
		return nil, err
	}
	return next, nil
}

func summarize(name string, u *unit) Part {
	p := Part{Name: name, Files: len(u.Files), Edges: len(u.Links)}
	for _, f := range u.Files {
		p.Symbols += len(f.Symbols)
	}
	p.Declarations = newFilter(p.Symbols * 2)
	p.References = newFilter(len(u.Links))
	for _, f := range u.Files {
		for _, s := range f.Symbols {
			p.Declarations.probe(s.Name, true)
			p.Declarations.probe(s.QualifiedName, true)
		}
	}
	for _, e := range u.Links {
		p.References.probe(e.To, true)
	}
	return p
}

func summarizeResult(m Manifest, r *Result) {
	r.Analyzers = m.Analyzers
	r.Incomplete, r.Partial = m.Incomplete, m.Partial
	r.Parts = len(m.Parts)
	for _, p := range m.Parts {
		r.Files += p.Files
		r.Symbols += p.Symbols
		r.Edges += p.Edges
	}
}

func (s *Store) persist(ctx context.Context, m *Manifest, old Manifest, prev, next state, r *Result) error {
	root, err := os.OpenRoot(m.Repository)
	if err != nil {
		return err
	}
	defer root.Close()
	byName := map[string]Part{}
	for _, p := range old.Parts {
		if next[p.Name] == nil {
			r.Removed = append(r.Removed, p.Name)
		}
		byName[p.Name] = p
	}
	for _, k := range slices.Sorted(maps.Keys(next)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		u := next[k]
		prior := prev[k]
		sameFiles := prior != nil && slices.EqualFunc(u.Files, prior.Files, func(a, b record) bool { return a.Source == b.Source })
		sameLinks := prior != nil && slices.Equal(u.Links, prior.Links)
		p := byName[k]
		if r.Resolver != nil && r.Resolver.pending != nil && r.Resolver.pending.unread[k] != "" {
			if !sameFiles || !sameLinks || len(u.Links) != 0 {
				return fmt.Errorf("unread link pack changed: %s", k)
			}
		}
		if !sameFiles || !sameLinks {
			p = summarize(k, u)
		}
		var err error
		if sameFiles {
			p.Facts = byName[k].Facts
			p.Text, p.Grams = byName[k].Text, byName[k].Grams
		} else {
			p.Text, p.Grams, err = s.writeText(ctx, root, u.Files)
			if err != nil {
				return err
			}
			r.TextChanged = append(r.TextChanged, k)
			p.Facts, err = s.pack(u.Files)
			if err != nil {
				return err
			}
			r.FactsChanged = append(r.FactsChanged, k)
		}
		if sameLinks {
			p.Links = byName[k].Links
		} else {
			p.Links, err = s.pack(u.Links)
			if err != nil {
				return err
			}
			r.LinksChanged = append(r.LinksChanged, k)
		}
		// Large filters are content-addressed too, keeping revisions small.
		// Tiny filters stay inline to avoid one open per small module.
		if p.Routing == "" && len(p.Declarations)+len(p.References) > 1024 {
			p.Routing, err = s.put(append(slices.Clone(p.Declarations), p.References...))
			if err != nil {
				return err
			}
		}
		if p.Routing != "" {
			p.Declarations = nil
			p.References = nil
		}
		m.Parts = append(m.Parts, p)
	}
	return nil
}

func compare(a, b state) error {
	if len(a) != len(b) {
		return errors.New("partition count differs from clean build")
	}
	for k, u := range a {
		v := b[k]
		if v == nil {
			return fmt.Errorf("unexpected partition %s", k)
		}
		if !slices.Equal(u.Links, v.Links) {
			return fmt.Errorf("links in %s differ from clean build (%d vs %d)", k, len(u.Links), len(v.Links))
		}
		if len(u.Files) != len(v.Files) {
			return fmt.Errorf("file count differs in %s", k)
		}
		for i, f := range u.Files {
			// Gob normalizes empty slices to nil. Compare their lossless
			// serialized forms when the Go representations differ.
			if reflect.DeepEqual(f, v.Files[i]) {
				continue
			}
			var left, right bytes.Buffer
			if err := gob.NewEncoder(&left).Encode(f); err != nil {
				return err
			}
			if err := gob.NewEncoder(&right).Encode(v.Files[i]); err != nil {
				return err
			}
			if !bytes.Equal(left.Bytes(), right.Bytes()) {
				return fmt.Errorf("extraction differs for %s", f.Source.Path)
			}
		}
	}
	return nil
}

func check(ctx context.Context, dir string, inv inventory, opt Options, actual state) error {
	full, err := build(ctx, dir, inv, nil, opt, new(Result))
	if err != nil {
		return err
	}
	return compare(actual, full)
}

func (s *Store) sourceDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	if within(abs, s.dir) || within(s.dir, abs) {
		return "", errors.New("store and repository must be separate directory trees")
	}
	return abs, nil
}

// Gob assigns process-wide type numbers on first use. A full build can
// encounter compiler evidence before edges, while a repartition may skip
// that evidence entirely. Give pack types a consistent order in fresh CLI
// processes so an undo can reuse their bytes. Readers still accept older
// encodings. Other gob users in an embedding process may affect numbering.
var preparePackTypes = sync.OnceValue(func() error {
	enc := gob.NewEncoder(io.Discard)
	for _, v := range []any{[]record{}, []backend.Edge{}, javaOutput{}, []Definition{}, []textFile{}} {
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	return nil
})

// Index keeps the previous snapshot readable throughout the build. An
// interrupted run can leave unreferenced objects, never a partial CURRENT.
func (s *Store) Index(ctx context.Context, dir string, opt Options) (r Result, err error) {
	return s.index(ctx, dir, opt, nil)
}

// Only an isolated CI work store can supply a verified private parent from
// another checkout. Ordinary builder stores remain bound to their path.
func (s *Store) index(ctx context.Context, dir string, opt Options, ciParent *string) (r Result, err error) {
	start := time.Now()
	defer func() { r.ElapsedMillis = time.Since(start).Milliseconds() }()
	if err = preparePackTypes(); err != nil {
		return r, fmt.Errorf("prepare pack encoding: %w", err)
	}
	dir, err = s.sourceDir(dir)
	if err != nil {
		return r, err
	}
	unlock, err := s.lock()
	if err != nil {
		return r, err
	}
	defer unlock()
	startRef := gitRef(ctx, dir)
	defer func() {
		if err == nil && r.Snapshot != "" {
			s.recordWorkspace(ctx, dir, r.Snapshot, startRef)
		}
	}()
	parent, err := s.head()
	if err != nil {
		return r, err
	}
	var old Manifest
	if ciParent != nil && parent != *ciParent {
		return r, errors.New("unexpected CI builder parent")
	}
	if parent != "" {
		_, old, err = s.Snapshot(parent)
		if err != nil {
			return r, err
		}
		if old.Repository != dir && ciParent == nil {
			return r, errors.New("store belongs to another repository")
		}
	}
	if err := opt.checkAnalyzers(); err != nil {
		return r, err
	}
	if old.Analyzers != "" && old.Analyzers != opt.selection() {
		return r, errors.New("this store requires the previous -analyzers and -trust-build selection")
	}
	// Preserve the parent pointer and require its models. The new engine
	// must start with clean facts, resolver pages and compiler evidence.
	migrating := old.needsEngineUpgrade()
	if migrating {
		if old.Native != nil && opt.NativeContext == "" {
			return r, errors.New("engine upgrade requires -native-context")
		}
		if old.Java != nil && opt.JavaContext == "" {
			return r, errors.New("engine upgrade requires -java-context")
		}
		old = Manifest{}
	}
	var hints cache
	budget.Phase(ctx, "scan")
	if parent != "" && !opt.Check && !migrating && ciParent == nil {
		hints = s.loadCache()
	}
	var screened *screenedHashes
	if parent != "" && !opt.Check && !migrating && ciParent != nil {
		screened, err = s.ciScreened(ctx, old, opt.Jobs)
		if err != nil {
			return r, err
		}
	}
	inv, err := scanSelected(ctx, dir, opt, hints, nil, screened)
	if err != nil {
		return r, err
	}
	if opt.Analyzers != "" {
		inv.autoPartition(nil)
	} else {
		inv.autoPartition(old.Parts)
	}
	r.Skipped = inv.Skipped
	r.Excluded = inv.excluded
	m := Manifest{Format: format, Policy: inv.Policy, Engine: structuralEngine, Repository: dir, Parent: parent, Inventory: inv.fingerprint()}
	m.Analyzers = opt.selection()
	m.Engine = m.currentEngine()
	if inv.Settings != digest(nil) {
		m.Settings = inv.Settings
	}
	model, err := readJavaModel(ctx, dir, opt.JavaContext, inv)
	if err != nil {
		return r, err
	}
	if old.Java != nil && model == nil {
		return r, errors.New("this store requires -java-context, refusing to drop compiler bindings")
	}
	if opt.Resolver && opt.Analyzers == "" {
		if migrating {
			r.Resolver = s.readResolver("")
		} else {
			r.Resolver = s.readResolver(parent)
		}
		defer func() {
			if r.Resolver != nil {
				r.Resolver.payload = nil
				r.Resolver.pending = nil
				r.Resolver.pages = nil
				r.Resolver.refresh = nil
			}
		}()
	}
	native, err := readNativeModel(ctx, dir, opt.NativeContext, inv)
	if err != nil {
		return r, err
	}
	if err = native.prepareGoKeys(ctx, dir, old.Native, opt.Check); err != nil {
		return r, err
	}
	if old.Native != nil && native == nil {
		return r, errors.New("store requires -native-context to preserve compiler bindings")
	}
	job := indexJob{store: s, dir: dir, opt: opt, old: old, manifest: m, inv: inv, model: model, native: native, ci: ciParent != nil}
	// A trusted build also depends on files and tools outside the inventory:
	// installed packages, generated code, withheld sources. Run it again and
	// compare what it found.
	if !opt.TrustBuild && old.Inventory == m.Inventory && (model == nil || old.Java != nil && old.Java.Context == model.ID) && (native == nil || old.Native != nil && old.Native.Mapping == 1 && old.Native.Context == native.ID) {
		return job.reuse(ctx, r)
	}
	if opt.Analyzers != "" {
		// Compiler-declared symbols can change in untouched consumers. Never
		// feed those back as parser facts, or reuse a stale declaration page.
		job.prior, job.old = old, Manifest{}
	}
	return job.rebuild(ctx, r)
}

// indexJob carries the screened inputs for one locked index update.
type indexJob struct {
	store         *Store
	dir           string
	opt           Options
	old, manifest Manifest
	prior         Manifest // the previous snapshot when old may not be reused
	inv           inventory
	model         *javaModel
	native        *nativeModel
	ci            bool
}

func (j indexJob) reuse(ctx context.Context, r Result) (Result, error) {
	s, dir, opt, old, parent, model := j.store, j.dir, j.opt, j.old, j.manifest.Parent, j.model
	var err error
	if old.Native != nil {
		if _, err = s.localDefinitions(old.Native); err != nil {
			return r, err
		}
		for _, t := range old.Native.Targets {
			if _, err = s.evidence(t); err != nil {
				return r, err
			}
		}
		for _, k := range old.Native.Structural {
			if _, err = s.read(k); err != nil {
				return r, err
			}
		}
		r.Native = old.Native.report(nil)
		r.Native.ExcludedTargets = j.native.excludedTargets
	}
	if old.Java != nil {
		r.Java = old.Java.reused()
		r.Java.ExcludedTasks = model.excludedTasks
		r.Java.SupportTasks = len(model.supportKeys)
		if err = s.checkJavaObjects(old.Java); err != nil {
			return r, err
		}
	}
	r.Mode = "reuse"
	r.Snapshot = parent
	summarizeResult(old, &r)
	if opt.Check {
		if err = s.Verify(ctx, parent, dir, opt); err != nil {
			return r, err
		}
		r.Checked = true
	}
	if r.Resolver != nil && len(r.Resolver.payload) == 0 {
		st, e := s.loadParts(ctx, old, opt.Jobs, false)
		if e != nil {
			return r, e
		}
		if e = r.Resolver.prepare(ctx, st); e != nil {
			return r, e
		}
		r.Resolver.writePages(ctx, s, old, st, opt.Jobs)
		r.Resolver.save(s, parent)
	}
	s.saveCache(j.inv, parent, dir)
	return r, nil
}

func (j indexJob) rebuild(ctx context.Context, r Result) (Result, error) {
	s, dir, opt, old, m := j.store, j.dir, j.opt, j.old, j.manifest
	inv, model, native := j.inv, j.model, j.native
	var err error
	budget.Phase(ctx, "load")
	deferLinks := r.Resolver != nil && len(r.Resolver.payload) > 0 && old.Inventory != m.Inventory
	var prev state
	if deferLinks {
		prev, err = r.Resolver.readPages(ctx, s, old, inv, opt.Jobs)
	} else {
		prev, err = s.load(ctx, old, opt.Jobs)
		if r.Resolver != nil {
			r.Resolver.FactPacksRead = len(old.Parts)
		}
	}
	if err != nil {
		return r, err
	}
	if deferLinks {
		r.Resolver.deferLinks(s, prev, old, model, native, opt.Jobs)
	}
	preJava, err := s.beforeNative(old.Native, prev)
	if err != nil {
		return r, err
	}
	var structural state
	if deferLinks && r.Resolver.pending.javaBase != nil {
		structural = r.Resolver.pending.javaBase
	} else {
		structural, err = s.structuralState(old.Java, preJava)
		if err != nil {
			return r, err
		}
	}
	next := structural
	budget.Phase(ctx, "resolve")
	if old.Inventory != m.Inventory {
		next, err = build(ctx, dir, inv, structural, opt, &r)
		if err != nil {
			return r, err
		}
		m.Incomplete, m.Partial = r.Incomplete, r.Partial
	} else {
		r.Mode = "rebind"
	}
	if model != nil {
		budget.Phase(ctx, "compiler")
		m.Engine = javaEngine
		var scoped *ResolverReport
		if r.Mode == "scoped" && r.Resolver.pending != nil && r.Resolver.pending.javaBase != nil {
			scoped = r.Resolver
		}
		next, m.Java, r.Java, err = s.compileJava(ctx, dir, model, old.Java, next, scoped)
		if err != nil {
			return r, err
		}
		r.Java.ExcludedTasks = model.excludedTasks
		r.Java.SupportTasks = len(model.supportKeys)
	}
	if native != nil {
		m.Engine += typedEngine
		next, m.Native, r.Native, err = s.compileNative(ctx, dir, native, old.Native, next)
		if err != nil {
			return r, err
		}
	}
	budget.Phase(ctx, "persist")
	if err = s.persist(ctx, &m, old, prev, next, &r); err != nil {
		return r, err
	}
	// Serialize store objects before the optional derived cache. Gob assigns
	// process-local type numbers in the order types first reach an encoder.
	if r.Resolver != nil && ((r.Mode != "scoped" && r.Mode != "rebind") || len(r.Resolver.payload) == 0) {
		if err = r.Resolver.prepare(ctx, next); err != nil {
			return r, err
		}
	}
	if opt.Check {
		budget.Phase(ctx, "check")
		// Verify the bytes readers would see, not just the in-memory graph.
		// A serialization bug must fail before advancing the visible revision.
		stored, loadErr := s.load(ctx, m, opt.Jobs)
		if loadErr != nil {
			return r, loadErr
		}
		if err = s.verifyText(ctx, m, stored, opt.Jobs); err != nil {
			return r, err
		}
		stored, err = s.verifyNative(ctx, dir, stored, m.Native, native)
		if err != nil {
			return r, err
		}
		if err = s.compareSource(ctx, dir, inv, opt, stored, m.Java, model); err != nil {
			return r, err
		}
		r.Checked = true
	}
	return j.publish(ctx, m, next, r)
}

func (j indexJob) publish(ctx context.Context, m Manifest, next state, r Result) (Result, error) {
	s, dir, opt := j.store, j.dir, j.opt
	model, native := j.model, j.native
	budget.Phase(ctx, "rescan")
	// Reject edits made during this build, including adds, deletions, changes
	// to ignore rules and saves with preserved timestamps.
	var hints cache
	if !opt.Check {
		hints = j.inv.hints()
	}
	final, err := scanCached(ctx, dir, opt, hints)
	if err != nil {
		return r, err
	}
	final.autoPartition(j.old.Parts)
	if final.fingerprint() != m.Inventory {
		return r, errors.New("repository changed during indexing, retry")
	}
	if model != nil {
		again, e := readJavaModel(ctx, dir, opt.JavaContext, final)
		if e != nil {
			return r, e
		}
		if again.ID != model.ID {
			return r, errors.New("Java compile inputs changed during indexing, retry")
		}
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	summarizeResult(m, &r)
	if native != nil {
		again, e := readNativeModel(ctx, dir, opt.NativeContext, final)
		if e != nil {
			return r, e
		}
		if e = again.prepareGoKeys(ctx, dir, m.Native, false); e != nil {
			return r, e
		}
		if again.ID != native.ID {
			return r, errors.New("native compiler inputs changed during indexing")
		}
	}
	if opt.TrustBuild && m.sameContent(j.prior) {
		r.Mode, r.Snapshot = "reuse", m.Parent
		s.saveCache(final, m.Parent, dir)
		return r, nil
	}
	saveCaches := func(id string) {
		s.saveCache(final, id, dir)
		if r.Resolver != nil {
			r.Resolver.writePages(ctx, s, m, next, opt.Jobs)
			r.Resolver.save(s, id)
		}
	}
	if budget.From(ctx) != nil && !j.ci {
		// Run the memory-intensive cache work before the commit barrier.
		// A failed attempt can leave disposable hints keyed to an unpublished ID.
		budget.Phase(ctx, "cache")
		r.Snapshot, err = s.publish(m, func(id string) error {
			if err := context.Cause(ctx); err != nil {
				return err
			}
			saveCaches(id)
			return budget.Commit(ctx)
		})
	} else {
		r.Snapshot, err = s.publish(m, nil)
		if err == nil {
			saveCaches(r.Snapshot)
		}
	}
	return r, err
}
