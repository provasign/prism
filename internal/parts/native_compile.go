package parts

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/prism/v2/internal/parts/budget"
)

//go:embed internal/compiler/typescript.cjs
var tsProgram string

type nativeLoc = backend.CallLocation
type nativeCall = backend.CompilerCall
type nativeEvidence struct {
	Input string
	Calls []nativeCall
}

func (m *nativeModel) compile(ctx context.Context, root *os.Root, t nativeTask) (nativeEvidence, error) {
	result := nativeEvidence{Input: m.Inputs[t.Name]}
	if m.compiler == nil {
		m.compiler = &backend.ExplicitCompiler{
			OpenArchive: m.openArchive, Node: m.Node, TypeScript: m.TS, Program: tsProgram,
			Tools: m.compilers, RunNode: budget.Node, RunLLVM: budget.LLVM,
		}
	}
	tasks := m.closure(t)
	files := map[string]string{}
	for _, dep := range tasks {
		if dep.Language == "go" && dep.Name != t.Name && m.compiler.HasPackage(dep.Package) {
			continue
		}
		for _, f := range slices.Concat(dep.Files, dep.Headers) {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			b, e := content(root, f)
			if e != nil {
				return result, e
			}
			if digest(b) != m.Hashes[f] || !utf8.Valid(b) {
				return result, fmt.Errorf("changed or non UTF-8 source: %s", f)
			}
			files[f] = string(b)
		}
	}
	configs := map[string]string{}
	for _, dep := range tasks {
		if dep.Project == "" {
			continue
		}
		for name, hash := range dep.Inputs {
			b, err := content(root, name)
			if err != nil {
				return result, err
			}
			if digest(b) != hash {
				return result, fmt.Errorf("project input changed: %s", name)
			}
			configs[name] = string(b)
		}
	}
	calls, err := m.compiler.Analyze(ctx, tasks, files, configs)
	result.Calls = calls
	return result, err
}

func (s *Store) evidence(t NativeTarget) (nativeEvidence, error) {
	b, e := s.read(t.Object)
	if e != nil {
		return nativeEvidence{}, e
	}
	var a nativeEvidence
	if s.view != nil && s.view.checking {
		if canonicalJSON(b, &a) != nil || a.Input != t.Input {
			return a, errors.New("invalid public native evidence")
		}
		return a, s.view.validateNative(a)
	}
	if e = json.Unmarshal(b, &a); e != nil || a.Input != t.Input {
		return a, fmt.Errorf("invalid compiler evidence: %s", t.Name)
	}
	return a, nil
}

func (s *Store) compileNative(ctx context.Context, dir string, m *nativeModel, old *NativeSnapshot, base state) (state, *NativeSnapshot, *NativeUpdate, error) {
	defer func() { m.compiler = nil }()
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, nil, nil, e
	}
	defer root.Close()
	prior := map[string]NativeTarget{}
	if old != nil {
		for _, t := range old.Targets {
			prior[t.Name] = t
		}
	}
	n := &NativeSnapshot{Context: m.ID, Mapping: 1}
	rebuilt := map[string]bool{}
	var calls []nativeCall
	for _, task := range m.Tasks {
		if e := ctx.Err(); e != nil {
			return nil, nil, nil, e
		}
		obj := prior[task.Name]
		var facts nativeEvidence
		if obj.Input == m.Inputs[task.Name] {
			facts, e = s.evidence(obj)
		} else {
			budget.Phase(ctx, task.Language)
			facts, e = m.compile(ctx, root, task)
			if e == nil {
				b, _ := json.Marshal(facts)
				obj = NativeTarget{Name: task.Name, Language: task.Language, Files: len(task.Files), Input: facts.Input}
				obj.Object, e = s.put(b)
				rebuilt[task.Name] = true
			}
		}
		if e != nil {
			return nil, nil, nil, fmt.Errorf("compiler target %s: %w", task.Name, e)
		}
		calls = append(calls, facts.Calls...)
		if task.Language == "go" {
			k := m.goKeys[task.Name]
			obj.Go = &k
		}
		n.Targets = append(n.Targets, obj)
		n.CoveredFiles += obj.Files
	}
	merged, e := linkNative(base, calls, n)
	if e != nil {
		return nil, nil, nil, e
	}
	if len(n.locals) > 0 {
		n.LocalObject, e = s.pack(n.locals)
		if e != nil {
			return nil, nil, nil, e
		}
		n.locals = nil
	}
	for k, u := range base {
		if slices.Equal(u.Links, merged[k].Links) {
			continue
		}
		if n.Structural == nil {
			n.Structural = map[string]string{}
		}
		n.Structural[k], e = s.pack(u.Links)
		if e != nil {
			return nil, nil, nil, e
		}
	}
	report := n.report(rebuilt)
	report.ExcludedTargets = m.excludedTargets
	return merged, n, report, nil
}

// Recover the exact input to the Go/TS overlay. When javac also ran, its
// selected edges are still present until its own overlay is unwound.
func (s *Store) beforeNative(n *NativeSnapshot, st state) (state, error) {
	if n == nil {
		return st, nil
	}
	return s.restoreLinks(n.Structural, st)
}

func (s *Store) verifyNative(ctx context.Context, dir string, st state, n *NativeSnapshot, m *nativeModel) (state, error) {
	if m != nil {
		defer func() { m.compiler = nil }()
	}
	if n == nil && m == nil {
		return st, nil
	}
	if n == nil || dir != "" && (m == nil || n.Context != m.ID || len(n.Targets) != len(m.Tasks)) {
		return nil, errors.New("source verification requires matching -native-context")
	}
	base, e := s.beforeNative(n, st)
	if e != nil {
		return nil, e
	}
	if s.view != nil && s.view.validation != nil {
		s.view.validation.requireLocalCalls(base, n.Structural)
	}
	var root *os.Root
	if dir != "" {
		root, e = os.OpenRoot(dir)
		if e != nil {
			return nil, e
		}
		defer root.Close()
	}
	var calls []nativeCall
	for i, t := range n.Targets {
		facts, err := s.evidence(t)
		if err != nil {
			return nil, err
		}
		if s.view != nil && s.view.validation != nil {
			s.view.validation.Native[t.Name] = scopeNative(t, facts)
		}
		if root != nil {
			task := m.Tasks[i]
			if k, ok := m.goKeys[task.Name]; ok && k.Declarations != "" && (t.Go == nil || *t.Go != k) {
				return nil, fmt.Errorf("Go declaration keys differ from source for %s", task.Name)
			}
			if task.Name != t.Name || task.Language != t.Language || len(task.Files) != t.Files || t.Input != m.Inputs[task.Name] {
				return nil, errors.New("inconsistent native target metadata")
			}
			clean, err := m.compile(ctx, root, task)
			if err != nil {
				return nil, err
			}
			if !slices.Equal(clean.Calls, facts.Calls) {
				return nil, fmt.Errorf("compiler bindings differ from fresh %s check", task.Name)
			}
		}
		calls = append(calls, facts.Calls...)
	}
	summary := &NativeSnapshot{Mapping: n.Mapping}
	merged, e := linkNative(base, calls, summary)
	if e != nil {
		return nil, e
	}
	if n.CallSites != summary.CallSites || n.UnmappedSites != summary.UnmappedSites || n.AmbiguousSites != summary.AmbiguousSites {
		return nil, errors.New("inconsistent native coverage")
	}
	locals, err := s.localDefinitions(n)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(locals, summary.locals) || !slices.Equal(n.LocalNames, summary.LocalNames) {
		return nil, errors.New("inconsistent compiler-local definitions")
	}
	if e = compare(st, merged); e != nil {
		return nil, e
	}
	return base, nil
}

func linkNative(st state, calls []nativeCall, n *NativeSnapshot) (state, error) {
	wanted := map[string]bool{}
	for _, c := range calls {
		wanted[c.From.File] = true
		wanted[c.To.File] = true
	}
	files := map[string]record{}
	for _, u := range st {
		for _, r := range u.Files {
			if wanted[r.Source.Path] {
				files[r.Source.Path] = r
			}
		}
	}
	ids := map[nativeLoc]string{}
	locate := func(loc nativeLoc) string {
		if cached, ok := ids[loc]; ok {
			return cached
		}
		var id string
		record, exists := files[loc.File]
		if !exists {
			return ""
		}
		name := loc.Name
		if n.Mapping > 0 {
			name = sourceName(loc)
		}
		ambiguous := false
		for _, s := range record.Symbols {
			if (s.Kind == "function" || s.Kind == "method" || n.Mapping > 0 && s.Kind == "constructor") && s.Name == name && s.Span.Start <= loc.Line && s.Span.End >= loc.Line {
				if loc.LocalColumn > 0 && s.Span.Start != loc.Line {
					continue
				}
				if id != "" {
					ambiguous = true
					id = ""
					break
				}
				id = token(s)
			}
		}
		if n.Mapping > 0 && id == "" && !ambiguous && loc.LocalColumn > 0 && loc.Line > 0 {
			if def, ok := localDefinition(record.Source.Part, loc); ok {
				id = def.ID
				n.locals = append(n.locals, def)
			}
		}
		ids[loc] = id
		return id
	}
	// A template can produce several calls at one source position. Only
	// replace the structural candidates when all observed instances agree.
	type site struct{ file, pos string }
	ambiguous := map[site]bool{}
	if n.Mapping > 0 {
		selected := map[site]javaPair{}
		for _, c := range calls {
			if !cppLocation(c.From.File) {
				continue
			}
			at := site{c.From.File, c.Pos}
			pair := javaPair{From: locate(c.From), To: locate(c.To)}
			if other, ok := selected[at]; ok && other != pair {
				ambiguous[at] = true
			}
			selected[at] = pair
		}
		n.AmbiguousSites = len(ambiguous)
	}
	covered := map[string]map[string]string{}
	byPart := map[string]map[javaPair][]string{}
	for _, c := range calls {
		if ambiguous[site{c.From.File, c.Pos}] {
			continue
		}
		from, to := locate(c.From), locate(c.To)
		if from == "" || to == "" {
			n.UnmappedSites++
			continue
		}
		if covered[from] == nil {
			covered[from] = map[string]string{}
		}
		if other := covered[from][c.Pos]; other != "" {
			if other != to {
				return nil, fmt.Errorf("conflicting compiler calls %s %s", from, c.Pos)
			}
			continue
		}
		covered[from][c.Pos] = to
		if strings.HasPrefix(from, "local:") {
			// The structural extractor may attribute a nested call to its
			// enclosing declaration. Move only that exact site.
			for _, sym := range files[c.From.File].Symbols {
				if sym.Span.Start > c.From.Line || sym.Span.End < c.From.Line {
					continue
				}
				k := token(sym)
				if covered[k] == nil {
					covered[k] = map[string]string{}
				}
				covered[k][c.Pos] = to
			}
		}
		n.CallSites++
		part := files[c.From.File].Source.Part
		if byPart[part] == nil {
			byPart[part] = map[javaPair][]string{}
		}
		pair := javaPair{From: from, To: to}
		byPart[part][pair] = append(byPart[part][pair], c.Pos)
	}
	if len(n.locals) > 0 {
		n.LocalSymbols = len(n.locals)
		n.LocalNames = newFilter(n.LocalSymbols)
		for _, def := range n.locals {
			n.LocalNames.probe(def.Name, true)
		}
	}
	return applyCompilerCalls(st, covered, byPart), nil
}
