package core

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// overloadCallerTags maps each caller of an overloaded declaration to the
// overload(s) it calls ("value(String)"), so an agent migrating overloads
// (gson: JsonWriter.value -> stringValue/booleanValue/numberValue) reads the
// classification from the answer instead of breaking the build to find it.
// Each overload is queried on its own (one overload's answer holds only the
// calls the compiler resolved to it). Any overload that does not resolve
// cleanly to exactly its declaration leaves the answer untagged: a partial
// tagging would read as complete.
func (h *Handler) overloadCallerTags(ctx context.Context, r *grove.ChangeImpactResult) (map[string][]string, *overloadLines) {
	if h.Grove == nil || r == nil {
		return nil, nil
	}
	groups := map[string][]grove.SymbolRecord{}
	for _, d := range r.Declarations {
		groups[d.FilePath+"\x00"+displayQN(d)] = append(groups[d.FilePath+"\x00"+displayQN(d)], d)
	}
	var overloads []grove.SymbolRecord
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		sigs := map[string]bool{}
		for _, d := range g {
			sigs[d.Signature] = true
		}
		if len(sigs) == len(g) {
			overloads = append(overloads, g...)
		}
	}
	const maxOverloads = 16
	if len(overloads) < 2 || len(overloads) > maxOverloads {
		return nil, nil
	}
	tags := map[string][]string{}
	callers := map[string]grove.SymbolRecord{}
	compiled := map[string]map[string][]string{} // caller -> overload -> compiler call positions ("line:col")
	for _, d := range overloads {
		params, ok := signatureParamTypes(d.Signature, d.Language)
		if !ok {
			return nil, nil
		}
		label := d.Name + "(" + strings.Join(params, ", ") + ")"
		one, err := h.Grove.ChangeImpactScoped(ctx, displayQN(d)+"("+strings.Join(params, ",")+")", d.FilePath)
		if err != nil || one == nil || len(one.Declarations) != 1 || one.Declarations[0].Span.Start != d.Span.Start {
			return nil, nil
		}
		for _, c := range one.Callers {
			k := overloadCallerKey(c.FilePath, c.Span.Start, displayQN(c))
			tags[k] = append(tags[k], label)
			callers[k] = c
			if ls := one.CallerLines[c.ID]; len(ls) > 0 {
				if compiled[k] == nil {
					compiled[k] = map[string][]string{}
				}
				compiled[k][label] = ls
			}
		}
	}
	for k := range tags {
		sort.Strings(tags[k])
	}
	arity := map[int]bool{}
	for _, d := range overloads {
		if params, ok := signatureParamTypes(d.Signature, d.Language); ok {
			arity[len(params)] = true
		}
	}
	return tags, overloadCallLines(overloads[0].Name, arity, tags, callers, compiled)
}

// overloadLines places each call of an overloaded name under the overload
// it calls. Where the compiler supplied positions (javac: line:col of the
// called name) every call is placed exactly, a caller that calls several
// overloads included. Without them (other languages) a caller resolved to
// one overload gives its call-site lines; one that calls several gives
// "mixed" lines naming its overloads. Where the compiler ran, a caller it
// resolved no call for is a name guess: it is kept OUT of the list (an
// agent scripts the list as an edit map; the gson probe renamed a guessed
// line and broke the build) and named in a separate note.
type overloadLines struct {
	exact map[string]map[string][]string // overload -> file -> positions
	mixed map[string]map[int]string      // file -> line -> "a | b"
	calls int
	// unresolved: "file:line" calls of the same name javac resolved to none
	// of the overloads, where it resolved the rest.
	unresolved []string
	// fromCompiler: every listed position came from the compiler.
	fromCompiler bool
}

// arity holds the overloads' parameter counts: a same-named call with
// another count (an annotation's value()) is a different method.
func overloadCallLines(name string, arity map[int]bool, tags map[string][]string, callers map[string]grove.SymbolRecord, compiled map[string]map[string][]string) *overloadLines {
	out := &overloadLines{exact: map[string]map[string][]string{}, mixed: map[string]map[int]string{}, fromCompiler: true}
	// placed dedupes per overload, file and position: one line can hold
	// calls to two overloads (w.value("x"); w.value(2L);) and javac
	// resolves both. claimedLines is any overload's line, which keeps a
	// placed line out of the mixed group.
	placed := map[string]bool{}
	claimedLines := map[string]bool{}
	place := func(label, file, pos string) {
		key := label + "\x00" + file + "\x00" + pos
		if placed[key] {
			return
		}
		placed[key] = true
		line, _, _ := strings.Cut(pos, ":")
		claimedLines[file+":"+line] = true
		if out.exact[label] == nil {
			out.exact[label] = map[string][]string{}
		}
		out.exact[label][file] = append(out.exact[label][file], pos)
		out.calls++
	}
	lineSet := func(c grove.SymbolRecord) []int {
		var lines []int
		seen := map[int]bool{}
		for _, cs := range c.CallSites {
			callee := cs.Callee
			if i := strings.LastIndexByte(callee, '.'); i >= 0 {
				callee = callee[i+1:]
			}
			if callee == name && cs.Line > 0 && !seen[cs.Line] && (cs.Argc == 0 && arity[0] || arity[cs.Argc]) {
				seen[cs.Line] = true
				lines = append(lines, cs.Line)
			}
		}
		return lines
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		byLabel := compiled[k]
		labels := make([]string, 0, len(byLabel))
		for l := range byLabel {
			labels = append(labels, l)
		}
		sort.Strings(labels)
		for _, l := range labels {
			for _, pos := range byLabel[l] {
				place(l, callers[k].FilePath, pos)
			}
		}
	}
	compilerRan := len(compiled) > 0
	seenUnresolved := map[string]bool{}
	for _, k := range keys {
		if len(compiled[k]) > 0 {
			continue
		}
		c := callers[k]
		if compilerRan {
			for _, ln := range lineSet(c) {
				pos := c.FilePath + ":" + strconv.Itoa(ln)
				if !claimedLines[pos] && !seenUnresolved[pos] {
					seenUnresolved[pos] = true
					out.unresolved = append(out.unresolved, pos)
				}
			}
			continue
		}
		out.fromCompiler = false
		if t := tags[k]; len(t) == 1 {
			for _, ln := range lineSet(c) {
				place(t[0], c.FilePath, strconv.Itoa(ln))
			}
		}
	}
	if !compilerRan {
		for _, k := range keys {
			t := tags[k]
			if len(t) < 2 {
				continue
			}
			c := callers[k]
			for _, ln := range lineSet(c) {
				if claimedLines[c.FilePath+":"+strconv.Itoa(ln)] {
					continue
				}
				if out.mixed[c.FilePath] == nil {
					out.mixed[c.FilePath] = map[int]string{}
				}
				out.mixed[c.FilePath][ln] = strings.Join(t, " | ")
				out.calls++
			}
		}
	}
	sort.Strings(out.unresolved)
	if out.calls == 0 {
		return nil
	}
	return out
}

// render lays the positions out per overload and file:
//
//	value(String) — 120 call(s)
//	  gson/.../EnumTypeAdapter.java: 127:9
func (o *overloadLines) render() []string {
	var lines []string
	labels := make([]string, 0, len(o.exact))
	for l := range o.exact {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	for _, l := range labels {
		n := 0
		files := make([]string, 0, len(o.exact[l]))
		for f, ps := range o.exact[l] {
			files = append(files, f)
			n += len(ps)
		}
		sort.Strings(files)
		lines = append(lines, l+" — "+strconv.Itoa(n)+" call(s)")
		for _, f := range files {
			ps := append([]string(nil), o.exact[l][f]...)
			sort.Slice(ps, func(a, b int) bool { return positionLess(ps[a], ps[b]) })
			lines = append(lines, "  "+f+": "+strings.Join(ps, ", "))
		}
	}
	if len(o.mixed) > 0 {
		lines = append(lines, "mixed — a function that calls several overloads; read these lines to tell which:")
		files := make([]string, 0, len(o.mixed))
		for f := range o.mixed {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			ls := make([]int, 0, len(o.mixed[f]))
			for ln := range o.mixed[f] {
				ls = append(ls, ln)
			}
			sort.Ints(ls)
			parts := make([]string, 0, len(ls))
			for _, ln := range ls {
				parts = append(parts, strconv.Itoa(ln)+" ("+o.mixed[f][ln]+")")
			}
			lines = append(lines, "  "+f+": "+strings.Join(parts, ", "))
		}
	}
	return lines
}

// positionLess orders "line" / "line:col" positions numerically.
func positionLess(a, b string) bool {
	la, ca, _ := strings.Cut(a, ":")
	lb, cb, _ := strings.Cut(b, ":")
	na, _ := strconv.Atoi(la)
	nb, _ := strconv.Atoi(lb)
	if na != nb {
		return na < nb
	}
	x, _ := strconv.Atoi(ca)
	y, _ := strconv.Atoi(cb)
	return x < y
}

func overloadCallerKey(file string, line int, qn string) string {
	return file + "\x00" + strconv.Itoa(line) + "\x00" + qn
}

// callerCallPositions gives each caller the positions of its calls into the
// change set: the compiler's (line:col of the called name, javac / go/types
// / tsc / rust-analyzer) when it supplied them, else every parser call site
// that names a declaration, marked byName. A rename's edit list then names
// tokens, not lines, and says which it can trust.
func callerCallPositions(r *grove.ChangeImpactResult, methodTarget bool) map[string]callerPositions {
	if r == nil || len(r.Callers) == 0 {
		return nil
	}
	names := map[string]map[int]bool{}   // callable name -> arities (-1: unknown)
	sigs := map[string][]*fitSignature{} // callable name -> parameter lists (nil: unreadable)
	for _, group := range [][]grove.SymbolRecord{r.Declarations, r.Family} {
		for _, d := range group {
			if d.Kind != "method" && d.Kind != "function" && d.Kind != "constructor" {
				continue
			}
			if names[d.Name] == nil {
				names[d.Name] = map[int]bool{}
			}
			if signatureFitLanguage(d.Language) {
				var fs *fitSignature
				if sig, ok := parseFitSignature(d.Signature, d.Language); ok {
					fs = &sig
				}
				sigs[d.Name] = append(sigs[d.Name], fs)
			}
			if params, ok := signatureParamTypes(d.Signature, d.Language); ok {
				names[d.Name][len(params)] = true
			} else {
				names[d.Name][-1] = true
			}
		}
	}
	out := map[string]callerPositions{}
	for _, c := range r.Callers {
		k := overloadCallerKey(c.FilePath, c.Span.Start, displayQN(c))
		if ps := r.CallerLines[c.ID]; len(ps) > 0 {
			out[k] = callerPositions{positions: ps}
			continue
		}
		var ps, misfit, other []string
		seen := map[string]bool{}
		var resolved map[string]bool // positions grove's resolver tied to the change set
		if rl := r.ResolvedCallerLines[c.ID]; len(rl) > 0 {
			resolved = map[string]bool{}
			for _, p := range rl {
				resolved[p] = true
			}
		}
		for _, cs := range c.CallSites {
			callee := cs.Callee
			if i := strings.LastIndexByte(callee, '.'); i >= 0 {
				callee = callee[i+1:]
			}
			arities := names[callee]
			if arities == nil || cs.Line <= 0 {
				continue
			}
			if methodTarget && bareCallCannotBeMethod(c.Language, cs.Callee) {
				continue
			}
			pos := strconv.Itoa(cs.Line)
			if cs.Col > 0 {
				pos += ":" + strconv.Itoa(cs.Col)
			}
			if seen[pos] {
				continue
			}
			seen[pos] = true
			if resolved != nil && !resolved[pos] {
				// grove typed this call's receiver as another class, or
				// left it unresolved: resp.get_data() vs req.get_data().
				other = append(other, pos)
				continue
			}
			fits := true
			if list, checked := sigs[callee]; checked && signatureFitLanguage(c.Language) {
				// Defaults and keyword arguments make a count wrong here, so
				// the call's own arguments are checked against each signature.
				if args, ok := callArgsAt(c.RawText, c.Span.Start, cs.Line, cs.Col, callee, c.Language); ok {
					fits = false
					for _, sig := range list {
						if sig == nil || callFits(args, *sig) {
							fits = true
							break
						}
					}
				}
			} else if !(arities[-1] || arities[cs.Argc] || cs.Argc == 0) {
				fits = false
			}
			if fits {
				ps = append(ps, pos)
			} else {
				misfit = append(misfit, pos)
			}
		}
		if len(ps) == 0 && len(misfit) == 0 && len(other) == 0 {
			// No call site carries the name (a class body's
			// property(get_data, set_data) reference): the resolver's own
			// positions are the sites.
			ps = append(ps, r.ResolvedCallerLines[c.ID]...)
		} else {
			// Resolver positions on lines with no call site are non-call
			// references grove tied to the change set (`inst._zod.parse =
			// ...`, `const base = inst._zod.parse`): sites as well.
			lineOf := func(p string) string { l, _, _ := strings.Cut(p, ":"); return l }
			callLine := map[string]bool{}
			for p := range seen {
				callLine[lineOf(p)] = true
			}
			for _, p := range r.ResolvedCallerLines[c.ID] {
				if !callLine[lineOf(p)] {
					ps = append(ps, p)
				}
			}
		}
		if len(ps) > 0 || len(misfit) > 0 || len(other) > 0 {
			for _, l := range [][]string{ps, misfit, other} {
				sort.Slice(l, func(a, b int) bool { return positionLess(l[a], l[b]) })
			}
			out[k] = callerPositions{positions: ps, misfit: misfit, other: other, byName: true}
		}
	}
	return out
}

// memberCallPositions gives each declaration or family member the positions
// of its own calls into the change set (super().m() in an override, a
// recursive call), from the compiler or grove's resolver only: a member is
// in the set already, and a same-named call in it that nothing resolved is
// not evidence of anything.
func memberCallPositions(r *grove.ChangeImpactResult) map[string]callerPositions {
	out := map[string]callerPositions{}
	for _, group := range [][]grove.SymbolRecord{r.Declarations, r.Family} {
		for _, m := range group {
			k := overloadCallerKey(m.FilePath, m.Span.Start, displayQN(m))
			if ps := r.CallerLines[m.ID]; len(ps) > 0 {
				out[k] = callerPositions{positions: ps}
			} else if ps := r.ResolvedCallerLines[m.ID]; len(ps) > 0 {
				out[k] = callerPositions{positions: ps, byName: true}
			}
		}
	}
	return out
}

type callerPositions struct {
	positions []string
	misfit    []string // name-matched calls whose arguments the signature cannot take
	other     []string // same-named calls the resolver did not tie to the change set
	byName    bool
}

func (p callerPositions) label() string {
	var parts []string
	switch {
	case len(p.positions) > 0 && p.byName:
		parts = append(parts, "by name at "+strings.Join(p.positions, ", "))
	case len(p.positions) > 0:
		parts = append(parts, "at "+strings.Join(p.positions, ", "))
	default:
		parts = append(parts, "by name")
	}
	if len(p.misfit) > 0 {
		parts = append(parts, "not fitting the signature: "+strings.Join(p.misfit, ", "))
	}
	if len(p.other) > 0 {
		parts = append(parts, "same name, other receiver: "+strings.Join(p.other, ", "))
	}
	if len(p.positions) == 0 && len(parts) > 1 {
		return parts[0] + ", " + strings.Join(parts[1:], "; ")
	}
	return strings.Join(parts, "; ")
}

// lines is the set of source lines the positions fall on.
func (p callerPositions) lines() map[int]bool {
	out := map[int]bool{}
	for _, pos := range p.positions {
		l, _, _ := strings.Cut(pos, ":")
		if n, err := strconv.Atoi(l); err == nil {
			out[n] = true
		}
	}
	return out
}
