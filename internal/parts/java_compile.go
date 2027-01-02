package parts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/prism/v2/internal/parts/budget"
)

// Only binding evidence and metadata can enter a snapshot. Class files
// belong to the build machine, including for ordinary Java dependencies.
type javaOutput struct {
	Task, Input, Surface string
	Slots                []string
	Facts                []byte
}

type javaWorkspace struct {
	cache          *Store
	hits           int
	rematerialized []string
	model          *javaModel
	root           *os.Root
	tmp            string
	// Output directories are numbered, never derived from untrusted task names.
	materialized map[string]string
	compiler     backend.JavaCompiler
}

// Prepare the embedded helper alongside dependency I/O. Only one worker
// writes the class directories and only one JVM runs. Both finish before
// the compiler observes any inputs.
func (w *javaWorkspace) prepare(ctx context.Context, task javaTask, jobs int, load func(string) (*javaOutput, error)) error {
	deps := func() error {
		for _, cp := range task.Classpath {
			if cp.Task == "" || w.materialized[cp.Task] != "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			out, err := load(cp.Task)
			if err != nil {
				return err
			}
			if dir := w.cachedClasses(out); dir != "" {
				w.materialized[cp.Task] = dir
				w.hits++
			}
		}
		return nil
	}
	if w.compiler.Ready || jobs == 1 || len(task.Classpath) == 0 {
		if err := w.compiler.Bootstrap(ctx); err != nil {
			return err
		}
		if err := deps(); err != nil {
			return err
		}
	} else if err := parallel(ctx, 2, 2, func(i int) error {
		if i == 0 {
			return w.compiler.Bootstrap(ctx)
		}
		return deps()
	}); err != nil {
		return err
	}
	// Finish bootstrap before recursing. A replica promoted to a builder
	// has evidence but initially has no local dependency classes.
	for _, cp := range task.Classpath {
		if cp.Task == "" || w.materialized[cp.Task] != "" {
			continue
		}
		dep := w.model.tasks[cp.Task]
		old, err := load(cp.Task)
		if err != nil {
			return err
		}
		if err = w.prepare(ctx, dep, 1, load); err != nil {
			return err
		}
		out, err := w.compile(ctx, dep, old.Input)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(out, old) {
			return fmt.Errorf("rebuilt dependency %s no longer matches cached evidence", cp.Task)
		}
		w.rematerialized = append(w.rematerialized, cp.Task)
	}
	return nil
}

func (w *javaWorkspace) compile(ctx context.Context, t javaTask, key string) (*javaOutput, error) {
	dir, err := os.MkdirTemp(w.tmp, "task-")
	if err != nil {
		return nil, err
	}
	src := filepath.Join(dir, "src")
	for _, name := range t.Files {
		b, e := content(w.root, name)
		if e != nil {
			return nil, e
		}
		if digest(b) != w.model.Hashes[name] {
			return nil, fmt.Errorf("source changed: %s", name)
		}
		path := filepath.Join(src, name)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			return nil, err
		}
	}
	out := &javaOutput{Task: t.Task, Input: key}
	var cp []string
	for _, item := range t.Classpath {
		name := item.Jar
		if item.Task != "" {
			name = w.materialized[item.Task]
			if name == "" {
				return nil, fmt.Errorf("missing class directory for %s", item.Task)
			}
		}
		out.Slots = append(out.Slots, item.Task)
		if item.Module {
			name = "M\t" + name
		}
		cp = append(cp, name)
	}
	classes := filepath.Join(dir, "classes")
	if t.BinarySupport != nil {
		if err := t.BinarySupport.visit(w.model.support[t.Task], classes); err != nil {
			return nil, err
		}
		// Named modules see their own CLASS_OUTPUT. Ordinary tasks need
		// the same directory on their class path after exported slots.
		if !slices.ContainsFunc(t.Files, func(f string) bool { return filepath.Base(f) == "module-info.java" }) {
			cp = append(cp, classes)
		}
	}
	api, facts, err := w.compiler.Analyze(ctx, dir, t.Files, cp, t.Release, t.Flags)
	if err != nil {
		if w.model.supportKeys[t.Task] != "" && ctx.Err() == nil {
			return nil, errors.New("javac failed with binary support, verify matching task outputs and toolchain")
		}
		return nil, err
	}
	out.Surface = digest(api)
	out.Facts = facts
	w.materialized[t.Task] = classes
	if w.model.supportKeys[t.Task] != "" {
		if err = w.model.pruneSupportCalls(out); err != nil {
			return nil, err
		}
		// Propagate changed support types, while a body-only change to
		// admitted source can still reuse downstream call evidence.
		out.Surface = javaDigest([]string{"transient/v1", w.model.supportKeys[t.Task], out.Surface})
	}
	return out, w.cacheClasses(t, out, classes)
}

func (s *Store) javaObject(t JavaTarget) (*javaOutput, error) {
	var out javaOutput
	if e := s.unpack(t.Object, &out); e != nil {
		return nil, e
	}
	if out.Task != t.Task || out.Input != t.Input || out.Surface != t.Surface {
		return nil, fmt.Errorf("compiler cache metadata mismatch for %s", t.Task)
	}
	return &out, nil
}

func (s *Store) checkJavaObjects(j *JavaSnapshot) error {
	for _, t := range j.Targets {
		if _, e := s.read(t.Object); e != nil {
			return e
		}
	}
	for _, key := range j.Structural {
		if _, e := s.read(key); e != nil {
			return e
		}
	}
	return nil
}

func (s *Store) compileJava(ctx context.Context, dir string, m *javaModel, old *JavaSnapshot, base state, scoped *ResolverReport) (state, *JavaSnapshot, *JavaUpdate, error) {
	tmp, e := os.MkdirTemp("", "parts-javac-")
	if e != nil {
		return nil, nil, nil, e
	}
	defer os.RemoveAll(tmp)
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, nil, nil, e
	}
	defer root.Close()
	w := javaWorkspace{compiler: backend.JavaCompiler{Home: m.Home, Dir: tmp, Helper: javaSource, Run: budget.Java}, model: m, root: root, tmp: tmp, materialized: map[string]string{}, cache: s.javaCache()}
	cached := map[string]JavaTarget{}
	if old != nil {
		for _, t := range old.Targets {
			cached[t.Task] = t
		}
	}
	done := map[string]JavaTarget{}
	outputs := map[string]*javaOutput{}
	jobs := 1
	if scoped != nil {
		jobs = scoped.pending.jobs
	}
	load := func(name string) (*javaOutput, error) {
		if outputs[name] != nil {
			return outputs[name], nil
		}
		out, err := s.javaObject(done[name])
		if err == nil {
			outputs[name] = out
		}
		return out, err
	}
	j := &JavaSnapshot{Context: m.ID, Toolchain: m.Toolchain, JavaFiles: m.JavaFiles}
	update := &JavaUpdate{}
	for _, task := range m.Order {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		key := m.key(task, done)
		target := cached[task.Task]
		if target.Input == key {
			update.Reused = append(update.Reused, task.Task)
		} else {
			if err := w.prepare(ctx, task, jobs, load); err != nil {
				return nil, nil, nil, fmt.Errorf("prepare %s: %w", task.Task, err)
			}
			out, e := w.compile(ctx, task, key)
			if e != nil {
				return nil, nil, nil, fmt.Errorf("compile %s: %w", task.Task, e)
			}
			obj, err := s.pack(out)
			if err != nil {
				return nil, nil, nil, err
			}
			target = JavaTarget{Task: task.Task, Input: key, Surface: out.Surface, Object: obj, Files: len(task.Files)}
			outputs[task.Task] = out
			update.Recompiled = append(update.Recompiled, task.Task)
			update.CompiledFiles += target.Files
		}
		j.Targets = append(j.Targets, target)
		j.CoveredFiles += target.Files
		done[task.Task] = target
	}
	var plan javaEvidencePlan
	if scoped != nil {
		previous, e := scoped.openJavaChanges(ctx, base, cached, outputs, update.Recompiled)
		if e != nil {
			return nil, nil, nil, e
		}
		unread := scoped.pending.unread
		if previous != nil {
			plan = javaEvidenceTasks(m, base, unread, previous)
		}
		for name, id := range old.Structural {
			if unread[name] != "" {
				if j.Structural == nil {
					j.Structural = map[string]string{}
				}
				j.Structural[name] = id
			}
		}
	}
	for _, t := range j.Targets {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		if plan.needed == nil || plan.needed[t.Task] {
			if _, err := load(t.Task); err != nil {
				return nil, nil, nil, err
			}
		} else if outputs[t.Task] == nil {
			// Still check the object digest even when no class or row is needed.
			if _, err := s.read(t.Object); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	merged, err := plan.linkJavaEvidence(base, outputs, old, j)
	if err != nil {
		return nil, nil, nil, err
	}
	for name, u := range base {
		if !slices.Equal(u.Links, merged[name].Links) {
			if j.Structural == nil {
				j.Structural = map[string]string{}
			}
			obj, e := s.pack(u.Links)
			if e != nil {
				return nil, nil, nil, e
			}
			j.Structural[name] = obj
		}
	}
	update.CoveredFiles, update.JavaFiles = j.CoveredFiles, j.JavaFiles
	update.ClassCacheHits = w.hits
	update.Rematerialized = w.rematerialized
	for _, name := range w.rematerialized {
		update.RematerializedFiles += len(m.tasks[name].Files)
	}
	update.CallSites, update.UnmappedSites = j.CallSites, j.UnmappedSites
	return merged, j, update, nil
}

func (s *Store) structuralState(j *JavaSnapshot, stored state) (state, error) {
	if j == nil {
		return stored, nil
	}
	return s.restoreLinks(j.Structural, stored)
}
func (s *Store) restoreLinks(keys map[string]string, stored state) (state, error) {
	out := state{}
	for name, u := range stored {
		out[name] = u
		if obj := keys[name]; obj != "" {
			orig := &unit{Files: u.Files}
			if e := s.unpack(obj, &orig.Links); e != nil {
				return nil, e
			}
			out[name] = orig
		}
	}
	return out, nil
}

// Offline verification replays the merge from the two independent inputs.
func (s *Store) verifyJava(ctx context.Context, jobs int, j *JavaSnapshot, stored state) error {
	base := make(state, len(stored))
	var names []string
	for name, u := range stored {
		base[name] = u
		if j.Structural[name] != "" {
			base[name] = &unit{Files: u.Files}
			names = append(names, name)
		}
	}
	if err := parallel(ctx, len(names), jobs, func(i int) error {
		name := names[i]
		return s.unpack(j.Structural[name], &base[name].Links)
	}); err != nil {
		return err
	}
	if s.view != nil && s.view.validation != nil {
		s.view.validation.requireLocalCalls(base, j.Structural)
	}
	rows := make([]*javaOutput, len(j.Targets))
	if err := parallel(ctx, len(rows), jobs, func(i int) error {
		o, err := s.javaObject(j.Targets[i])
		rows[i] = o
		return err
	}); err != nil {
		return err
	}
	outputs := map[string]*javaOutput{}
	for i, t := range j.Targets {
		outputs[t.Task] = rows[i]
		if s.view != nil && s.view.validation != nil {
			s.view.validation.Java[t.Task] = scopeJava(rows[i])
		}
	}
	summary := &JavaSnapshot{}
	merged, e := linkJava(base, outputs, summary)
	if e != nil {
		return e
	}
	if j.CallSites != summary.CallSites || j.UnmappedSites != summary.UnmappedSites || j.Methods != summary.Methods || j.MatchedMethods != summary.MatchedMethods {
		return errors.New("compiler coverage mismatch")
	}
	return compare(stored, merged)
}

func (s *Store) compareSource(ctx context.Context, dir string, inv inventory, opt Options, actual state, j *JavaSnapshot, model *javaModel) error {
	if j == nil && model == nil {
		return check(ctx, dir, inv, opt, actual)
	}
	if model == nil || j == nil || model.ID != j.Context {
		return errors.New("source verification requires the snapshot's matching -java-context, JDK and classpath")
	}
	if err := s.verifyJava(ctx, opt.Jobs, j, actual); err != nil {
		return err
	}
	full, e := build(ctx, dir, inv, nil, opt, new(Result))
	if e != nil {
		return e
	}
	// The clean reference has neither access to previous target entries nor
	// write access to this store (important for verify on read-only replicas).
	tmp, e := os.MkdirTemp("", "parts-check-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	fresh, e := Open(tmp)
	if e != nil {
		return e
	}
	reference, metadata, _, e := fresh.compileJava(ctx, dir, model, nil, full, nil)
	if e != nil {
		return e
	}
	if err := s.compareCompiler(j, fresh, metadata); err != nil {
		return err
	}
	return compare(actual, reference)
}

// Object IDs validate bytes in each store. Across processes, gob can encode
// the very same value with different type numbers. Compare the decoded
// content of any differing object before checking the remaining metadata.
func (s *Store) compareCompiler(have *JavaSnapshot, fresh *Store, want *JavaSnapshot) error {
	if len(have.Targets) != len(want.Targets) || len(have.Structural) != len(want.Structural) {
		return errors.New("compiler object count mismatch")
	}
	normalized := *want
	normalized.Targets = slices.Clone(want.Targets)
	for i, t := range have.Targets {
		other := &normalized.Targets[i]
		if t.Object == other.Object {
			continue
		}
		a, e := s.javaObject(t)
		if e != nil {
			return e
		}
		b, e := fresh.javaObject(*other)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(a, b) {
			return fmt.Errorf("compiler output differs for %s", t.Task)
		}
		other.Object = t.Object
	}
	for part, id := range have.Structural {
		key := want.Structural[part]
		if id == key {
			continue
		}
		var a, b unit
		if e := s.unpack(id, &a.Links); e != nil {
			return e
		}
		if e := fresh.unpack(key, &b.Links); e != nil {
			return e
		}
		if !slices.Equal(a.Links, b.Links) {
			return fmt.Errorf("structural candidates differ for %s", part)
		}
	}
	normalized.Structural = have.Structural
	if !reflect.DeepEqual(&normalized, have) {
		return errors.New("stored compiler metadata differs from clean build")
	}
	return nil
}
