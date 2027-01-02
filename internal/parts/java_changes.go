package parts

import (
	"context"
	"slices"
	"strings"
)

// The scoped resolver has proved identical file ownership, stable tokens,
// method spans and names. With a matching model, unchanged compiler rows
// then map to the same endpoints. Compare call rows even for unedited
// consumers because javac can rebind them after a visibility change.
func (r *ResolverReport) openJavaChanges(ctx context.Context, next state, old map[string]JavaTarget, outputs map[string]*javaOutput, rebuilt []string) (map[string]*javaOutput, error) {
	p := r.pending
	previous := map[string]*javaOutput{}
	changed := map[string]bool{}
	parts := map[string]string{}
	for k, u := range next {
		for _, f := range u.Files {
			parts[f.Source.Path] = k
		}
	}
	for _, name := range rebuilt {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		prev, err := p.store.javaObject(old[name])
		if err != nil {
			return nil, err
		}
		previous[name] = prev
		if !changedJavaCallers(prev, outputs[name], parts, changed) {
			// New or ambiguous declarations can affect any task. Complete
			// the candidate graph before applying the fresh compiler overlay.
			changed = nil
			break
		}
	}
	// Structural edits are already present in next. Only fill previously
	// deferred units, never overwrite the resolver's updated owners.
	var fill []string
	for name := range p.unread {
		if changed == nil || changed[name] {
			fill = append(fill, name)
		}
	}
	if err := r.openLinks(ctx, changed); err != nil {
		return nil, err
	}
	for _, name := range fill {
		next[name].Links = p.javaBase[name].Links
	}
	if changed == nil || len(p.unread) == 0 {
		return nil, nil
	}
	return previous, nil
}

type javaRows struct {
	declarations map[string]string
	calls        map[string][]string
}

func splitJavaRows(out *javaOutput) (javaRows, bool) {
	r := javaRows{map[string]string{}, map[string][]string{}}
	for line := range strings.Lines(string(out.Facts)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) != 5 {
			return r, false
		}
		switch fields[0] {
		case "D":
			if r.declarations[fields[3]] != "" {
				return r, false
			}
			r.declarations[fields[3]] = line
		case "C":
			r.calls[fields[1]] = append(r.calls[fields[1]], line)
		default:
			return r, false
		}
	}
	for id := range r.calls {
		if r.declarations[id] == "" {
			return r, false
		}
	}
	return r, true
}

func changedJavaCallers(before, after *javaOutput, parts map[string]string, changed map[string]bool) bool {
	if !slices.Equal(before.Slots, after.Slots) {
		return false
	}
	a, ok := splitJavaRows(before)
	if !ok {
		return false
	}
	b, ok := splitJavaRows(after)
	if !ok || len(a.declarations) != len(b.declarations) {
		return false
	}
	for id, row := range a.declarations {
		if row != b.declarations[id] {
			return false
		}
		if !slices.Equal(a.calls[id], b.calls[id]) {
			file, _, _ := strings.Cut(row[2:], "\t")
			part := parts[file]
			if part == "" {
				return false
			}
			changed[part] = true
		}
	}
	return true
}
