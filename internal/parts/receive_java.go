package parts

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// File ownership comes from validated declaration rows, including rows that
// currently have no matching source. Never infer it from a task name or from
// the publisher's surface digest.
type javaScope struct {
	Files []string
	Slots []string
}

func scopeJava(out *javaOutput) javaScope {
	files := map[string]bool{}
	for line := range strings.Lines(string(out.Facts)) {
		if rest, ok := strings.CutPrefix(line, "D\t"); ok {
			file, _, _ := strings.Cut(rest, "\t")
			files[file] = true
		}
	}
	return javaScope{Files: slices.Sorted(maps.Keys(files)), Slots: out.Slots}
}

func (r *revisionView) javaOutput(task string) (*javaOutput, error) {
	if o := r.outputs[task]; o != nil {
		return o, nil
	}
	t, ok := r.targets[task]
	if !ok {
		return nil, errors.New("missing Java task")
	}
	o, err := r.db.javaObject(t)
	if err == nil {
		r.outputs[task] = o
	}
	return o, err
}

func (r *revisionView) javaOwners() (map[string]string, error) {
	tasks := map[string]string{}
	if len(r.index.Java) != len(r.targets) {
		return nil, fullValidation
	}
	for task, scope := range r.index.Java {
		if r.targets[task].Task == "" {
			return nil, fullValidation
		}
		for _, file := range scope.Files {
			if tasks[file] != "" {
				return nil, fullValidation
			}
			tasks[file] = task
		}
		for _, dep := range scope.Slots {
			if dep != "" && r.targets[dep].Task == "" {
				return nil, errors.New("invalid retained Java slot")
			}
		}
	}
	return tasks, nil
}

func (r *revisionView) javaInputs(name string) (base, final string) {
	final = r.parts[name].Links
	if n := r.m.Native; n != nil && n.Structural[name] != "" {
		final = n.Structural[name]
	}
	base = r.m.Java.Structural[name]
	if base == "" {
		base = final
	}
	return
}

// These are exactly the inputs used by linkJavaSelected to resolve a site.
// A blob hash change alone does not alter the mapping.
func (r *revisionView) methods(changed map[string]bool) map[string][]string {
	m := map[string][]string{}
	for name := range changed {
		if u := r.facts[name]; u != nil {
			for _, f := range u.Files {
				for _, s := range f.Symbols {
					if s.Kind == "method" {
						m[f.Source.Path] = append(m[f.Source.Path], name, s.Name, strconv.Itoa(s.Span.Start), token(s))
					}
				}
			}
		}
	}
	return m
}

func (d deltaCheck) checkJava(changed map[string]bool) error {
	a, b := d.old, d.next
	if a.m.Java == nil {
		return fullValidation
	}
	// Link changes can be independent of fact changes. A native overlay
	// sits on top of Java, so compare the pre-native layer here.
	open := map[string]bool{}
	for name := range b.parts {
		prev, old := a.javaInputs(name)
		next, now := b.javaInputs(name)
		if prev != next || old != now || changed[name] && b.m.Java.Structural[name] != "" {
			open[name] = true
		}
	}
	callers, remap := map[string]bool{}, map[string]bool{}
	sameScope := len(a.targets) == len(b.targets)
	for task := range a.targets {
		if _, ok := b.targets[task]; !ok {
			sameScope = false
			delete(b.index.Java, task)
			callers[task], remap[task] = true, true
		}
	}
	for task, t := range b.targets {
		if t == a.targets[task] {
			continue
		}
		callers[task] = true
		o, err := b.javaOutput(task)
		if err != nil {
			return err
		}
		b.index.Java[task] = scopeJava(o)
		old, next := a.index.Java[task], b.index.Java[task]
		if !slices.Equal(old.Files, next.Files) || !slices.Equal(old.Slots, next.Slots) {
			sameScope = false
		}
		if _, ok := a.targets[task]; ok {
			prior, err := a.javaOutput(task)
			if err != nil {
				return err
			}
			if changedJavaCallers(prior, o, b.owners, open) {
				continue
			}
		}
		remap[task] = true
	}
	before, err := a.javaOwners()
	if err != nil {
		return err
	}
	// Identical task names, declaration files and slots have the same
	// validated ownership and dependencies, even if call rows changed.
	after := before
	if !sameScope {
		after, err = b.javaOwners()
		if err != nil {
			return err
		}
	}
	prior, current := a.methods(changed), b.methods(changed)
	// Only files in the union can have a new, changed or removed method.
	for _, methods := range []map[string][]string{prior, current} {
		for file := range methods {
			if !slices.Equal(prior[file], current[file]) {
				if task := before[file]; task != "" {
					remap[task] = true
				}
				if task := after[file]; task != "" {
					remap[task] = true
				}
			}
		}
	}
	// Call targets are resolved through a single slot. A remapped provider
	// can affect its direct consumers even if their bytes did not change.
	replay := maps.Clone(remap)
	for _, r := range []*revisionView{a, b} {
		if len(remap) == 0 {
			break
		}
		for task, scope := range r.index.Java {
			for _, dep := range scope.Slots {
				if remap[dep] {
					replay[task] = true
					break
				}
			}
		}
	}
	for _, r := range []*revisionView{a, b} {
		for task := range replay {
			callers[task] = true
			for _, file := range r.index.Java[task].Files {
				if owner := r.owners[file]; owner != "" {
					open[owner] = true
				}
			}
		}
	}
	// Include all tasks contributing to an open part on either side.
	for name := range open {
		for _, file := range a.index.Files[name] {
			if task := before[file]; task != "" {
				callers[task] = true
			}
		}
		for _, file := range b.index.Files[name] {
			if task := after[file]; task != "" {
				callers[task] = true
			}
		}
	}
	return d.replayJava(callers, open)
}

// Collect actual referenced methods. Dependency-only tasks supply D rows
// for the referenced files (all overloads and competing matches included),
// never outgoing calls. Use precisely the same subset on both sides.
func javaDependencies(o *javaOutput, callers map[string]bool, want map[string]map[string]bool) error {
	for line := range strings.Lines(string(o.Facts)) {
		if !strings.HasPrefix(line, "C\t") {
			continue
		}
		row := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(row) != 5 {
			return errors.New("malformed Java call")
		}
		i, err := strconv.Atoi(row[4])
		if err != nil || i < -1 || i >= len(o.Slots) {
			return errors.New("invalid Java call slot")
		}
		if i < 0 || callers[o.Slots[i]] {
			continue
		}
		task := o.Slots[i]
		if want[task] == nil {
			want[task] = map[string]bool{}
		}
		want[task][row[3]] = true
	}
	return nil
}

func (d deltaCheck) replayJava(callers, open map[string]bool) error {
	a, b := d.old, d.next
	want := map[string]map[string]bool{}
	outputs := [2]map[string]*javaOutput{{}, {}}
	need := [2]map[string]bool{{}, {}}
	for i, r := range []*revisionView{a, b} {
		for task := range callers {
			if _, ok := r.targets[task]; !ok {
				continue
			}
			o, err := r.javaOutput(task)
			if err != nil {
				return err
			}
			outputs[i][task] = o
			if err = javaDependencies(o, callers, want); err != nil {
				return err
			}
			for _, file := range r.index.Java[task].Files {
				need[i][r.owners[file]] = true
			}
		}
	}
	// All these targets are identical to the accepted parent. Their slots
	// were checked above. Decode once without repeating per-row screening.
	keys := slices.Sorted(maps.Keys(want))
	providers := make([]*javaOutput, len(keys))
	if err := parallel(d.ctx, len(keys), d.jobs, func(i int) error {
		t, ok := a.targets[keys[i]]
		if !ok {
			return errors.New("missing Java provider")
		}
		o, err := a.db.javaObject(t)
		providers[i] = o
		return err
	}); err != nil {
		return err
	}
	for i, task := range keys {
		methods, o := want[task], providers[i]
		// A provider outside callers has identical rows and identical method
		// locations in both snapshots. Omit unneeded file lookups on both sides.
		var rows []byte
		files := map[string]bool{}
		for line := range bytes.Lines(o.Facts) {
			if !bytes.HasPrefix(line, []byte("D\t")) {
				continue
			}
			fields := bytes.SplitN(line, []byte("\t"), 5)
			if methods[string(fields[3])] {
				file := string(fields[1])
				files[file] = true
				need[0][a.owners[file]], need[1][b.owners[file]] = true, true
			}
		}
		for line := range bytes.Lines(o.Facts) {
			if rest, ok := bytes.CutPrefix(line, []byte("D\t")); ok {
				file, _, _ := bytes.Cut(rest, []byte("\t"))
				if files[string(file)] {
					rows = append(rows, line...)
				}
			}
		}
		dep := &javaOutput{Task: task, Facts: rows}
		outputs[0][task], outputs[1][task] = dep, dep
	}
	// Keep dependency projections identical even if a part is split or if
	// only one side must open an extra part for a structural change.
	for name := range open {
		need[1][name] = true
	}
	if err := b.loadFacts(d.ctx, need[1], d.jobs); err != nil {
		return err
	}
	for name := range need[0] {
		if u := b.facts[name]; u != nil && a.parts[name].Facts == b.parts[name].Facts {
			a.facts[name] = u
		}
	}
	if err := a.loadFacts(d.ctx, need[0], d.jobs); err != nil {
		return err
	}
	var summary [2]JavaSnapshot
	for i, r := range []*revisionView{a, b} {
		base, final := state{}, state{}
		unread := map[string]string{}
		for name := range need[i] {
			u := r.facts[name]
			if u == nil {
				continue
			}
			base[name] = u
			if i == 0 || !open[name] {
				unread[name] = "skip"
				continue
			}
			x, y := r.javaInputs(name)
			orig := &unit{Files: u.Files}
			if err := r.db.unpack(x, &orig.Links); err != nil {
				return err
			}
			if !localCalls(orig) {
				return fullValidation
			}
			base[name], final[name] = orig, orig
			if y != x {
				out := &unit{Files: u.Files}
				if err := r.db.unpack(y, &out.Links); err != nil {
					return err
				}
				final[name] = out
			}
		}
		merged, err := linkJavaSelected(base, outputs[i], &summary[i], unread)
		if err != nil {
			return err
		}
		for name, u := range final {
			if !slices.Equal(merged[name].Links, u.Links) {
				return errors.New("Java overlay mismatch")
			}
		}
	}
	prev, next := a.m.Java, b.m.Java
	x, y := summary[0], summary[1]
	if next.Methods != prev.Methods-x.Methods+y.Methods ||
		next.MatchedMethods != prev.MatchedMethods-x.MatchedMethods+y.MatchedMethods ||
		next.CallSites != prev.CallSites-x.CallSites+y.CallSites ||
		next.UnmappedSites != prev.UnmappedSites-x.UnmappedSites+y.UnmappedSites {
		return errors.New("compiler coverage mismatch")
	}
	return nil
}
