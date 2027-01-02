package parts

import (
	"bytes"
	"errors"
)

type javaEvidencePlan struct {
	callers, needed map[string]bool
	unread          map[string]string
	previous        map[string]*javaOutput
}

// A task may span many parts, and a part may contain many tasks. Include
// every caller task intersecting an open part, even when its own bytecode
// was reused. The classpath slot on a C row names a direct dependency.
func javaEvidenceTasks(m *javaModel, base state, unread map[string]string, previous map[string]*javaOutput) javaEvidencePlan {
	files := map[string]bool{}
	for name, u := range base {
		if unread[name] == "" {
			for _, f := range u.Files {
				files[f.Source.Path] = true
			}
		}
	}
	callers, needed := map[string]bool{}, map[string]bool{}
	for _, t := range m.Order {
		for _, file := range t.Files {
			if !files[file] {
				continue
			}
			callers[t.Task], needed[t.Task] = true, true
			for _, cp := range t.Classpath {
				if cp.Task != "" {
					needed[cp.Task] = true
				}
			}
			break
		}
	}
	return javaEvidencePlan{callers: callers, needed: needed, unread: unread, previous: previous}
}

// A source has exactly one compiler owner. Keep every declaration for
// dependency files so overloaded and ambiguous locations stay ambiguous.
// Calls originating in dependency-only tasks do not enter either count.
func (p javaEvidencePlan) linkJavaEvidence(base state, outputs map[string]*javaOutput, old, j *JavaSnapshot) (state, error) {
	if p.needed == nil {
		return linkJava(base, outputs, j)
	}
	changed := false
	before, after := map[string]*javaOutput{}, map[string]*javaOutput{}
	for name := range p.needed {
		out := outputs[name]
		if !p.callers[name] {
			var rows []byte
			for line := range bytes.Lines(out.Facts) {
				if bytes.HasPrefix(line, []byte("D\t")) {
					rows = append(rows, line...)
				}
			}
			out = &javaOutput{Task: name, Facts: rows}
		}
		after[name], before[name] = out, out
		if p.callers[name] && p.previous[name] != nil {
			before[name] = p.previous[name]
			changed = true
		}
	}
	// openJavaChanges proved that every declaration and classpath slot is
	// unchanged and opened every changed caller. Therefore counts outside
	// these tasks cancel, including calls that could not be mapped.
	var prior, current JavaSnapshot
	merged, err := linkJavaSelected(base, after, &current, p.unread)
	if err != nil {
		return nil, err
	}
	prior = current
	if changed {
		prior = JavaSnapshot{}
		if _, err := linkJavaSelected(base, before, &prior, p.unread); err != nil {
			return nil, err
		}
	}
	if prior.CallSites > old.CallSites || prior.UnmappedSites > old.UnmappedSites ||
		prior.Methods != current.Methods || prior.MatchedMethods != current.MatchedMethods {
		return nil, errors.New("inconsistent prior Java coverage")
	}
	j.Methods, j.MatchedMethods = old.Methods, old.MatchedMethods
	j.CallSites = old.CallSites - prior.CallSites + current.CallSites
	j.UnmappedSites = old.UnmappedSites - prior.UnmappedSites + current.UnmappedSites
	return merged, nil
}
