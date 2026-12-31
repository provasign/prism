package core

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// Code that moves. Git shows a moved file as one deleted and one added, and a
// moved function as lines gone here and lines new there. Taken literally that
// is a removal, which makes a finished move look broken; not looking at all
// made a broken one look finished (a renamed file whose importer still names
// the old one was "clean — no changes"). So a symbol gone from one file and
// new in another is a move, and what is checked is whether its callers reach
// it where it is now.

// baseSide is one file of the diff as the base has it.
type baseSide struct {
	content []byte
	lines   []string // of content, split when first asked for
	syms    []grove.SymbolRecord
	err     error
}

// baseFile reads and parses a file at the base, once. A file the base does
// not have gives no content and no error.
func (s *verifyState) baseFile(ctx context.Context, f string) *baseSide {
	if b, ok := s.baseFiles[f]; ok {
		return b
	}
	b := &baseSide{}
	if b.content, b.err = s.git.show(ctx, f); b.err == nil && b.content != nil {
		b.content = alignLineEnds(b.content, s.fileText(f))
		if b.syms, b.err = s.h.Grove.PreviewFileSymbols(f, b.content); b.err != nil {
			b.err = fmt.Errorf("base version could not be parsed (%w)", b.err)
		}
	}
	if s.baseFiles == nil {
		s.baseFiles = map[string]*baseSide{}
	}
	s.baseFiles[f] = b
	return b
}

func (s *verifyState) baseText(ctx context.Context, f string) string {
	return string(s.baseFile(ctx, f).content)
}

// newSymbols are the symbols the diff's files declare now and the base's
// versions of those files did not.
func (s *verifyState) newSymbols(ctx context.Context) []grove.SymbolRecord {
	if s.added != nil {
		return s.added
	}
	s.added = []grove.SymbolRecord{}
	for _, f := range s.files {
		if languageOfFile(f) == "" {
			continue
		}
		now, err := s.h.Grove.FileSymbolsToCompare(ctx, f)
		if err != nil {
			continue // verifySeedChangedFile reports it
		}
		had := map[string]bool{}
		for _, b := range s.baseFile(ctx, f).syms {
			had[siteIdentity(b)+"\x00"+b.Signature] = true
		}
		for _, n := range now {
			if !had[siteIdentity(n)+"\x00"+n.Signature] {
				s.added = append(s.added, n)
			}
		}
	}
	return s.added
}

// newNamed are the new symbols of one qualified name, and newCalling the ones
// that call a name. A directory rename makes everything in it new, and each
// of its callers used to be held against all of it.
func (s *verifyState) newNamed(ctx context.Context, qualified string) []grove.SymbolRecord {
	s.indexNew(ctx)
	return s.addedByName[qualified]
}

func (s *verifyState) newCalling(ctx context.Context, name string) []grove.SymbolRecord {
	s.indexNew(ctx)
	return s.addedByCall[name]
}

func (s *verifyState) indexNew(ctx context.Context) {
	if s.addedByName != nil {
		return
	}
	s.addedByName, s.addedByCall = map[string][]grove.SymbolRecord{}, map[string][]grove.SymbolRecord{}
	for _, n := range s.newSymbols(ctx) {
		s.addedByName[displayQN(n)] = append(s.addedByName[displayQN(n)], n)
		seen := map[string]bool{}
		for _, cs := range n.CallSites {
			if leaf := leafOf(cs.Callee); !seen[leaf] {
				seen[leaf] = true
				s.addedByCall[leaf] = append(s.addedByCall[leaf], n)
			}
		}
	}
}

// verifyMove is where a symbol gone from its file is declared now.
type verifyMove struct {
	to            []grove.SymbolRecord
	samePackage   bool // callers name it as before
	sameSignature bool
}

// movedTo finds the new place of sym, gone from file f: a symbol of the same
// name, kind and language, new in another file of the diff. One with the same
// signature is preferred, and one in the same package before that.
func (s *verifyState) movedTo(ctx context.Context, f string, sym grove.SymbolRecord) *verifyMove {
	lang := languageOfFile(f)
	if lang == "" || sym.QualifiedName == "" || sym.Kind == "document" || sym.Kind == "file" {
		return nil
	}
	var best *verifyMove
	rank := func(m *verifyMove) int {
		n := 0
		if m.sameSignature {
			n += 2
		}
		if m.samePackage {
			n++
		}
		return n
	}
	// An overload that moved as it was is not where a changed one went.
	taken := map[string]bool{}
	for _, b := range s.baseFile(ctx, f).syms {
		if b.QualifiedName == sym.QualifiedName && b.Signature != sym.Signature {
			taken[b.Signature] = true
		}
	}
	for _, c := range s.newNamed(ctx, sym.QualifiedName) {
		if taken[c.Signature] || c.FilePath == f || c.Kind != sym.Kind || c.QualifiedName != sym.QualifiedName || languageOfFile(c.FilePath) != lang {
			continue
		}
		if isTestFilePath(c.FilePath) && !isTestFilePath(f) {
			continue // a test file is not part of what other code builds against
		}
		m := &verifyMove{to: []grove.SymbolRecord{c}, samePackage: s.samePackage(ctx, f, c.FilePath, topName(sym)), sameSignature: s.sameSignature(ctx, f, sym, c)}
		switch {
		case best == nil || rank(m) > rank(best):
			best = m
		case rank(m) == rank(best):
			best.to = append(best.to, c)
		}
	}
	return best
}

// topName is the module-level name a symbol is reached by: its own, or its
// type's.
func topName(sym grove.SymbolRecord) string {
	top, _, _ := strings.Cut(displayQN(sym), ".")
	return top
}

var pyFromImport = regexp.MustCompile(`(?m)^[ \t]*from[ \t]+\S+[ \t]+import[ \t]*(\([^)]*\)|[^\n]*)`)

// pythonOffers reports whether a Python file imports name from another, under
// that name.
func pythonOffers(text, name string) bool {
	for _, m := range pyFromImport.FindAllStringSubmatch(text, -1) {
		for _, line := range strings.Split(strings.Trim(m[1], "()"), "\n") {
			line, _, _ = strings.Cut(line, "#")
			for _, item := range strings.Split(line, ",") {
				f := strings.Fields(strings.Trim(item, " \t\\"))
				if len(f) == 1 && f[0] == name || len(f) == 3 && f[1] == "as" && f[2] == name {
					return true
				}
			}
		}
	}
	return false
}

var (
	goBuildLine = regexp.MustCompile(`(?m)^//(?:go:build| ?\+build)[ \t].*$`)
	goSystems   = wordSet(`aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos`)
	goMachines  = wordSet(`386 amd64 amd64p32 arm arm64 arm64be armbe loong64 mips mips64 mips64le mips64p32 mips64p32le mipsle ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm`)
)

// goBuildLimits is what limits a Go file to some builds: its name's system
// and machine, and its build lines.
func goBuildLimits(file, text string) string {
	parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(file), ".go"), "_test"), "_")
	limits := []string{}
	if n := len(parts); n > 1 && goMachines[parts[n-1]] {
		limits = append(limits, parts[n-1])
		parts = parts[:n-1]
	}
	if n := len(parts); n > 1 && goSystems[parts[n-1]] {
		limits = append(limits, parts[n-1])
	}
	if i := strings.Index(text, "\npackage "); i >= 0 {
		text = text[:i]
	}
	for _, l := range goBuildLine.FindAllString(text, -1) {
		limits = append(limits, strings.Join(strings.Fields(l), " "))
	}
	return strings.Join(limits, "\n")
}

var (
	goPackageName = regexp.MustCompile(`(?m)^package\s+(\w+)`)
	goOwnType     = regexp.MustCompile(`(^|[^\w.])([A-Z]\w*)`)
)

// sameSignature compares a moved symbol's signature with the one it had. In
// Go a type of the package itself is written without the package's name, so
// `func F(b *Bundle)` of package a and `func F(b *a.Bundle)` of package b
// take the same thing, and so do they when Bundle moved with F.
func (s *verifyState) sameSignature(ctx context.Context, f string, was, now grove.SymbolRecord) bool {
	if was.Signature == now.Signature {
		return true
	}
	if languageOfFile(f) != "go" || was.Signature == "" {
		return false
	}
	oldPkg, newPkg := goPackageName.FindStringSubmatch(s.baseText(ctx, f)), goPackageName.FindStringSubmatch(s.fileText(now.FilePath))
	if oldPkg == nil || newPkg == nil {
		return false
	}
	cameAlong := map[string]bool{} // types new in the package it is in now
	for _, n := range s.newSymbols(ctx) {
		if !isCallableKind(n.Kind) && filepath.Dir(n.FilePath) == filepath.Dir(now.FilePath) {
			cameAlong[n.Name] = true
		}
	}
	full := func(sig, name string, pkgOf func(typeName string) string) string {
		qualify := func(part string) string {
			return goOwnType.ReplaceAllStringFunc(part, func(m string) string {
				g := goOwnType.FindStringSubmatch(m)
				return g[1] + pkgOf(g[2]) + "." + g[2]
			})
		}
		head, rest, ok := strings.Cut(sig, name)
		if !ok {
			return qualify(sig)
		}
		return qualify(head) + name + qualify(rest)
	}
	return full(was.Signature, was.Name, func(string) string { return oldPkg[1] }) ==
		full(now.Signature, now.Name, func(t string) string {
			if cameAlong[t] {
				return oldPkg[1]
			}
			return newPkg[1]
		})
}

// declaredPackage reads the package or namespace a source file declares, in
// the languages where that and not the file's place is what importers name.
var declaredPackage = map[string]*regexp.Regexp{
	"java":   regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`),
	"kotlin": regexp.MustCompile("(?m)^\\s*package\\s+([\\w.`]+)"),
	"scala":  regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)`),
	"csharp": regexp.MustCompile(`(?m)^\s*namespace\s+([\w.]+)`),
	"php":    regexp.MustCompile(`(?m)^\s*(?:<\?php\s+)?namespace\s+([\w\\]+)`),
}

// samePackage reports whether what file f declared at the base and what file
// g declares now are named the same way by the code that uses them. In Go and
// Java the directory decides it; a Python or TypeScript importer names the
// file, so it is never true there.
func (s *verifyState) samePackage(ctx context.Context, f, g, name string) bool {
	lang := languageOfFile(f)
	if lang == "go" && goBuildLimits(f, s.baseText(ctx, f)) != goBuildLimits(g, s.fileText(g)) {
		return false // built for other systems than it was
	}
	if lang == "go" || lang == "java" {
		if filepath.ToSlash(filepath.Dir(f)) == filepath.ToSlash(filepath.Dir(g)) {
			return true
		}
	}
	if lang == "python" && g != f && pythonOffers(s.fileText(f), name) {
		return true // the old file imports it, so importers find it there
	}
	re := declaredPackage[lang]
	if re == nil {
		return false
	}
	names := func(text string) string {
		var all []string
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			all = append(all, m[1])
		}
		return strings.Join(uniqueSorted(all), " ")
	}
	was, is := names(string(s.baseFile(ctx, f).content)), names(s.fileText(g))
	return was != "" && was == is
}

// verifySeedGone records what became of a symbol that is no longer in f:
// moved inside its package (nothing to update), moved elsewhere (its callers
// must reach the new place), moved with another signature, or removed.
func (s *verifyState) verifySeedGone(ctx context.Context, f string, sym grove.SymbolRecord, why string) {
	m := s.movedTo(ctx, f, sym)
	if m == nil || (!m.sameSignature && len(m.to) > 1) {
		n := len(s.seeds)
		s.verifyAddSeed(sym, &sym, displayQN(sym)+" "+why)
		if len(s.seeds) > n {
			s.seeds[n].gone, s.seeds[n].goneOwner = true, s.goneOwner(ctx, sym)
		}
		return
	}
	to := m.to[0]
	switch {
	case m.sameSignature && m.samePackage:
		if s.moves == nil {
			s.moves = map[[2]string]int{}
		}
		s.moves[[2]string{f, to.FilePath}]++
	case m.sameSignature:
		n := len(s.seeds)
		s.verifyAddSeed(sym, &sym, displayQN(sym)+" moved from "+f+" to "+to.FilePath)
		if len(s.seeds) > n {
			s.seeds[n].gone, s.seeds[n].movedTo = true, m.to
		}
	default:
		s.verifyAddSeed(to, &sym, "signature of "+displayQN(to)+" changed, and it moved from "+f+" to "+to.FilePath)
	}
}

// moveNotes says which files gave symbols to another file of their package.
func (s *verifyState) moveNotes() []string {
	var out []string
	for m, n := range s.moves {
		out = append(out, fmt.Sprintf("%d symbol(s) moved from %s to %s in the same package: callers name them as before", n, m[0], m[1]))
	}
	sort.Strings(out)
	return out
}

// verifyGraph is the graph as it is now, and the calls in it that are
// resolved: by caller, the called name at "name\x00line". A guess (a name that
// matches, a method of any type that has one) is not among them.
type verifyGraph struct {
	symbols  []grove.SymbolRecord
	edges    []grove.Edge
	err      error
	resolved map[string]map[string]bool
}

func (s *verifyState) currentGraph(ctx context.Context) *verifyGraph {
	if s.graph != nil {
		return s.graph
	}
	g := &verifyGraph{resolved: map[string]map[string]bool{}}
	s.graph = g
	if g.symbols, g.edges, g.err = s.h.Grove.SnapshotGraph(ctx); g.err != nil {
		return g
	}
	for _, e := range g.edges {
		if e.Type != "calls" || e.Confidence < precisionTier || e.Lines == "" {
			continue
		}
		calls := g.resolved[e.From]
		if calls == nil {
			calls = map[string]bool{}
			g.resolved[e.From] = calls
		}
		name := memberNameOfID(e.To)
		for _, at := range strings.Split(e.Lines, ",") {
			line, _, _ := strings.Cut(strings.TrimSpace(at), ":")
			calls[name+"\x00"+line] = true
		}
	}
	return g
}

// hasTarget reports whether the call to name on a line of caller is resolved
// to a declaration that is there now. For a symbol that was removed that is
// the whole question: the call broke, or it did not.
func (s *verifyState) hasTarget(ctx context.Context, caller grove.SymbolRecord, name string, line int) bool {
	return s.currentGraph(ctx).resolved[caller.ID][name+"\x00"+strconv.Itoa(line)]
}

// goneOwner is the type sym was a member of when no type of that name is
// left, else "".
func (s *verifyState) goneOwner(ctx context.Context, sym grove.SymbolRecord) string {
	owner, ok := strings.CutSuffix(displayQN(sym), "."+sym.Name)
	if !ok || owner == "" {
		return ""
	}
	cands, err := s.h.Grove.Resolve(ctx, owner)
	if err != nil {
		return ""
	}
	for _, c := range cands {
		if c.Name == owner || leafOf(c.Name) == leafOf(owner) {
			return ""
		}
	}
	return owner
}

// owesNothing is the set of callers whose call is good as it is, though the
// base's graph ties them to a symbol that changed place or went: they reach
// a moved symbol where it is now, or they called an interface that lost one
// of its implementations and still has its method. A caller whose import
// names the old place, or that used the deleted type itself, is not in it.
func (s *verifyState) owesNothing(ctx context.Context, sd verifySeed, base *grove.ChangeImpactResult) map[string]bool {
	now := map[string]bool{}
	if sd.goneOwner != "" && base != nil {
		for _, group := range [][]grove.SymbolRecord{base.Supers, base.Family} {
			for _, m := range group {
				if siteIdentity(m) == siteIdentity(sd.sym) {
					continue
				}
				impact, err := s.h.changeImpactFor(ctx, m)
				if err != nil {
					continue // it went too
				}
				for _, d := range impact.Declarations {
					// Resolved calls only: a call left without its target
					// is tied by name to whatever else has that name.
					in, err := s.h.Grove.Edges(ctx, d.ID, "in", []string{"calls"})
					if err != nil {
						continue
					}
					for _, e := range in {
						if e.Confidence >= precisionTier {
							now[e.File+"\x00"+e.Kind+"\x00"+e.Name] = true
						}
					}
				}
			}
		}
	}
	for _, to := range sd.movedTo {
		impact, err := s.h.changeImpactFor(ctx, to)
		if err != nil {
			s.unverifiedSeeds = append(s.unverifiedSeeds, displayQN(to)+": its callers at "+to.FilePath+" could not be listed: "+err.Error())
			continue
		}
		for _, c := range impact.Callers {
			now[siteIdentity(c)] = true
		}
	}
	return now
}

// staleCalls are the lines of now, the function that old became under another
// name or in another file, that still make a call to name exactly as old made
// it. All of a moved function's lines are new to the diff, so "was the line
// touched" says nothing there; "does it read as before" does.
func (s *verifyState) staleCalls(ctx context.Context, old, now grove.SymbolRecord, name string) []int {
	calls := func(cs grove.CallSite) bool { return callsName(cs, name) }
	if !slices.ContainsFunc(now.CallSites, calls) || !slices.ContainsFunc(old.CallSites, calls) {
		return nil
	}
	base := s.baseFile(ctx, old.FilePath)
	if base.lines == nil {
		base.lines = strings.Split(string(base.content), "\n")
	}
	baseLine := func(n int) string {
		if n < 1 || n > len(base.lines) {
			return ""
		}
		return base.lines[n-1]
	}
	nowLine := func(n int) string { return s.sourceLine(now.FilePath, n) }
	lang := languageOfFile(now.FilePath)
	hash := lang == "python" || lang == "ruby"
	before := map[string]bool{}
	for _, cs := range old.CallSites {
		if callsName(cs, name) {
			before[callText(baseLine, cs, name, hash)] = true
		}
	}
	var lines []int
	for _, cs := range now.CallSites {
		if callsName(cs, name) && before[callText(nowLine, cs, name, hash)] {
			lines = append(lines, cs.Line)
		}
	}
	return lines
}

func callsName(cs grove.CallSite, name string) bool {
	return cs.Callee == name || strings.HasSuffix(cs.Callee, "."+name)
}

// callText is a call's source, receiver and arguments, spacing aside. What
// is around the call on its line is not part of it.
func callText(lineAt func(n int) string, cs grove.CallSite, name string, hash bool) string {
	first := lineAt(cs.Line)
	at := cs.Col - 1
	if at < 0 || at >= len(first) || !strings.HasPrefix(first[at:], name) {
		if at = wordIndex(first, name); at < 0 {
			return strings.Join(strings.Fields(first), "")
		}
	}
	start := at
	for start > 0 && (isIdentByte(first[start-1]) || strings.IndexByte(".:>-$", first[start-1]) >= 0) {
		start--
	}
	text := first[at:]
	for n := cs.Line + 1; n < cs.Line+4*callEndLines; n++ {
		text += "\n" + lineAt(n)
	}
	end := len(name)
	if open := strings.IndexByte(text, '('); open >= 0 && strings.TrimSpace(text[len(name):open]) == "" {
		if end = open + bracketed(text[open:], hash); end >= len(text) {
			end = len(first) - at // it does not close nearby
		}
	}
	return strings.Join(strings.Fields(first[start:at]+text[:end]), "")
}
