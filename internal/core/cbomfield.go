package core

import (
	"regexp"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// Java values kept in an object's field: an algorithm name a constructor
// stores (this.algorithmName = algorithmName) and a getter or the field
// itself hands to a JCA call later. The field's values are every value
// written to it: its initializer, what each constructor or setter that
// assigns it from a parameter is given by its callers (subclasses'
// super(...) calls included), and the arguments of an enum's constants.
// Each value is named where it is written.

var (
	reJavaFieldRead  = regexp.MustCompile(`^(?:this\.)?([\p{L}_$][\p{L}\p{N}_$]*)$`)
	reJavaGetterCall = regexp.MustCompile(`^(?:this\.|super\.)?([\p{L}_$][\p{L}\p{N}_$]*)\(\s*\)$`)
	reJavaObjGetter  = regexp.MustCompile(`^([\p{L}_$][\p{L}\p{N}_$]*)\.([\p{L}_$][\p{L}\p{N}_$]*)\(\s*\)$`)
	reJavaReturn     = regexp.MustCompile(`^\s*return\s+(?:this\.)?([\p{L}_$][\p{L}\p{N}_$]*)\s*;\s*$`)
	reJavaExtends    = regexp.MustCompile(`\bextends\s+([\p{L}_$][\p{L}\p{N}_$.]*)`)
	reJavaEnumConst  = regexp.MustCompile(`^\s*([\p{Lu}_$][\p{Lu}\p{N}_$]*)\s*\(`)
	reJavaConstRef   = regexp.MustCompile(`^(?:[\p{L}_$][\p{L}\p{N}_$]*\.)*([\p{L}_$][\p{L}\p{N}_$]*)\.([\p{Lu}_$][\p{Lu}\p{N}_$]*)$`)
)

// javaClass is the class symbol named name, declared in file when one is
// there, else anywhere in the repository.
func (f *cbomFlow) javaClass(file, name string) (grove.IndexSymbol, bool) {
	isClass := func(s grove.IndexSymbol) bool {
		return s.Name == name && (s.Kind == "class" || s.Kind == "enum") && langOfPath(s.FilePath) == "java"
	}
	for _, s := range f.symbols(file) {
		if isClass(s) {
			return s, true
		}
	}
	if f.r == nil {
		return grove.IndexSymbol{}, false
	}
	syms, _ := f.r.SymbolsNamed(f.b.ctx, []string{name})
	var found grove.IndexSymbol
	n := 0
	for _, s := range syms {
		if isClass(s) {
			found, n = s, n+1
		}
	}
	return found, n == 1
}

// javaSuper is the class a class extends, when the repository declares it.
func (f *cbomFlow) javaSuper(cls grove.IndexSymbol) (grove.IndexSymbol, bool) {
	lines := f.source(cls.FilePath)
	var decl strings.Builder
	for ln := cls.Span.Start; ln <= cls.Span.End && ln <= len(lines) && ln < cls.Span.Start+6; ln++ {
		l := string(lines[ln-1])
		if i := strings.IndexByte(l, '{'); i >= 0 {
			decl.WriteString(l[:i])
			break
		}
		decl.WriteString(l + " ")
	}
	m := reJavaExtends.FindStringSubmatch(decl.String())
	if m == nil {
		return grove.IndexSymbol{}, false
	}
	name := m[1][strings.LastIndexByte(m[1], '.')+1:]
	return f.javaClass(cls.FilePath, name)
}

// javaMembers is the members of class cls named name of one of kinds,
// searched up the class's superclasses; owner is the class declaring them.
func (f *cbomFlow) javaMembers(cls grove.IndexSymbol, name string, kinds ...string) (members []grove.IndexSymbol, owner grove.IndexSymbol) {
	for range 8 {
		for _, s := range f.symbols(cls.FilePath) {
			if s.ParentSymbol != cls.Name || s.Name != name {
				continue
			}
			for _, k := range kinds {
				if string(s.Kind) == k {
					members = append(members, s)
				}
			}
		}
		if len(members) > 0 {
			return members, cls
		}
		sup, ok := f.javaSuper(cls)
		if !ok {
			break
		}
		cls = sup
	}
	return nil, grove.IndexSymbol{}
}

// javaBody is a symbol's source lines.
func (f *cbomFlow) javaBody(s grove.IndexSymbol) []string {
	lines := f.source(s.FilePath)
	var out []string
	for ln := s.Span.Start; ln <= s.Span.End && ln <= len(lines); ln++ {
		out = append(out, string(lines[ln-1]))
	}
	return out
}

// javaGetterField is the field a method returns as its whole body.
func (f *cbomFlow) javaGetterField(m grove.IndexSymbol) (string, bool) {
	body := strings.Join(f.javaBody(m), "\n")
	open, shut := strings.IndexByte(body, '{'), strings.LastIndexByte(body, '}')
	if open < 0 || shut <= open {
		return "", false
	}
	var stmts []string
	for _, l := range strings.Split(body[open+1:shut], "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "//") && !strings.HasPrefix(l, "*") && !strings.HasPrefix(l, "/*") {
			stmts = append(stmts, l)
		}
	}
	if len(stmts) != 1 {
		return "", false
	}
	m2 := reJavaReturn.FindStringSubmatch(stmts[0])
	if m2 == nil {
		return "", false
	}
	return m2[1], true
}

// javaField is the values of a Java argument read from a field: the
// field itself (algorithmName, this.algorithmName), a getter of it
// (getAlgorithmName()), or a getter called on the caller's parameter
// (algorithm.getName(), where each caller passes an enum constant).
// tried is false when the argument is none of these.
func (f *cbomFlow) javaField(caller grove.IndexSymbol, text string, depth int, seen map[string]bool) (vals []cbomValue, ok, tried bool) {
	if depth >= cbomFlowDepth+3 {
		return nil, false, false
	}
	cls, haveClass := f.javaClass(caller.FilePath, caller.ParentSymbol)
	if m := reJavaObjGetter.FindStringSubmatch(text); m != nil {
		i, isParam := f.paramIndex(caller, m[1])
		if !isParam {
			return nil, false, false
		}
		any := false
		ok = true
		for _, c := range f.callsInto(caller.ID) {
			if f.b.noTests && isTestFilePath(c.File) {
				continue
			}
			any = true
			args, aok := f.callArgs(c, caller.Name)
			if !aok || i >= len(args) {
				ok = false
				continue
			}
			v, vok := f.javaObjectGetter(c, args[i], m[2], depth+1, seen)
			vals = append(vals, v...)
			ok = ok && vok
		}
		return vals, ok && any, true
	}
	if !haveClass {
		return nil, false, false
	}
	field := ""
	if m := reJavaGetterCall.FindStringSubmatch(text); m != nil {
		getters, _ := f.javaMembers(cls, m[1], "method")
		if len(getters) != 1 {
			return nil, false, false
		}
		fd, gok := f.javaGetterField(getters[0])
		if !gok {
			return nil, false, false
		}
		field = fd
		if owner, ok := f.javaClass(getters[0].FilePath, getters[0].ParentSymbol); ok {
			cls = owner
		}
	} else if m := reJavaFieldRead.FindStringSubmatch(text); m != nil {
		if _, isParam := f.paramIndex(caller, m[1]); isParam && !strings.HasPrefix(text, "this.") {
			return nil, false, false
		}
		field = m[1]
	} else {
		return nil, false, false
	}
	fields, owner := f.javaMembers(cls, field, "field")
	if len(fields) != 1 {
		return nil, false, false
	}
	vals, ok = f.javaFieldValues(owner, fields[0], "", depth+1, seen)
	return vals, ok, true
}

// javaFieldValues is every value written to field fd of class cls; for an
// enum, only constant's when constant is not "".
func (f *cbomFlow) javaFieldValues(cls, fd grove.IndexSymbol, constant string, depth int, seen map[string]bool) ([]cbomValue, bool) {
	key := "field\x00" + fd.ID + "\x00" + constant
	if seen[key] || depth >= cbomFlowDepth+3 {
		return nil, false
	}
	seen[key] = true
	lines := f.source(fd.FilePath)
	var out []cbomValue
	complete, any := true, false
	value := func(text, file string, line int, from string) bool {
		text = strings.TrimSpace(text)
		col := 1
		if line >= 1 && line <= len(lines) && file == fd.FilePath {
			if i := strings.Index(string(lines[line-1]), text); i >= 0 {
				col = len([]rune(string(lines[line-1])[:i])) + 1
			}
		}
		at := &cbomPos{file, line, col}
		if v, ok := cbomLiteral(text, "java"); ok {
			out = append(out, cbomValue{text: v, at: at, from: from, derived: true})
			return true
		}
		if reIdent.MatchString(text) || reDotted.MatchString(text) {
			if v, ok := f.constant(text, file, "java"); ok {
				out = append(out, cbomValue{text: v, at: at, from: from, derived: true})
				return true
			}
		}
		return false
	}
	// The initializer.
	if fd.Span.Start >= 1 && fd.Span.Start <= len(lines) {
		l := string(lines[fd.Span.Start-1])
		if m := regexp.MustCompile(`\b` + regexp.QuoteMeta(fd.Name) + `\s*=\s*(.+?);`).FindStringSubmatch(l); m != nil {
			any = true
			complete = value(m[1], fd.FilePath, fd.Span.Start, cls.Name) && complete
		}
	}
	assign := regexp.MustCompile(`(?:^|[^\p{L}\p{N}_$.]|\bthis\.)` + regexp.QuoteMeta(fd.Name) + `\s*=\s*([^=;][^;]*);`)
	enumIdx := -1
	for _, s := range f.symbols(fd.FilePath) {
		if s.ParentSymbol != cls.Name || (s.Kind != "method" && s.Kind != "constructor") {
			continue
		}
		for k, l := range f.javaBody(s) {
			m := assign.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			rhs := strings.TrimSpace(m[1])
			any = true
			if i, ok := f.paramIndex(s, rhs); ok {
				if s.Kind == "constructor" && cls.Kind == "enum" {
					enumIdx = i
					continue
				}
				v, ok := f.paramValues(s, i, depth, seen)
				out = append(out, v...)
				complete = complete && ok
				continue
			}
			complete = value(rhs, s.FilePath, s.Span.Start+k, s.Name) && complete
		}
	}
	if enumIdx >= 0 {
		found := false
		clsLines := f.source(cls.FilePath)
		for ln := cls.Span.Start + 1; ln <= cls.Span.End && ln <= len(clsLines); ln++ {
			l := string(clsLines[ln-1])
			m := reJavaEnumConst.FindStringSubmatch(l)
			if m == nil || (constant != "" && m[1] != constant) {
				continue
			}
			args, ok := f.callArgs(grove.ResolvedCall{File: cls.FilePath, Line: ln, Col: strings.Index(l, m[1]) + 1}, m[1])
			if !ok || enumIdx >= len(args) {
				complete = false
				continue
			}
			found = true
			a := args[enumIdx]
			if !value(a.text, cls.FilePath, a.line, cls.Name+"."+m[1]) {
				complete = false
			}
		}
		complete = complete && found
	}
	return out, complete && any
}

// javaObjectGetter is the values getter returns on the object an argument
// arg written at call c is: an enum constant (HmacAlgorithms.HMAC_SHA_256)
// or the caller's own parameter, whose callers are followed in turn.
func (f *cbomFlow) javaObjectGetter(c grove.ResolvedCall, arg cbomArg, getter string, depth int, seen map[string]bool) ([]cbomValue, bool) {
	if depth >= cbomFlowDepth+3 {
		return nil, false
	}
	if caller, ok := f.symbolByID(c.From); ok && reIdent.MatchString(arg.text) {
		if i, ok := f.paramIndex(caller, arg.text); ok {
			var out []cbomValue
			complete, any := true, false
			for _, cc := range f.callsInto(caller.ID) {
				if f.b.noTests && isTestFilePath(cc.File) {
					continue
				}
				any = true
				args, aok := f.callArgs(cc, caller.Name)
				if !aok || i >= len(args) {
					complete = false
					continue
				}
				v, vok := f.javaObjectGetter(cc, args[i], getter, depth+1, seen)
				out = append(out, v...)
				complete = complete && vok
			}
			return out, complete && any
		}
	}
	m := reJavaConstRef.FindStringSubmatch(arg.text)
	if m == nil {
		return nil, false
	}
	cls, ok := f.javaClass(c.File, m[1])
	if !ok || cls.Kind != "enum" {
		return nil, false
	}
	getters, _ := f.javaMembers(cls, getter, "method")
	if len(getters) != 1 {
		return nil, false
	}
	field, ok := f.javaGetterField(getters[0])
	if !ok {
		return nil, false
	}
	fields, owner := f.javaMembers(cls, field, "field")
	if len(fields) != 1 {
		return nil, false
	}
	return f.javaFieldValues(owner, fields[0], m[2], depth+1, seen)
}

// javaSiteValues is the values a Java site's own argument n (0-based)
// has when it is read from a field: the index records an argument's
// value only when it is a constant or the function's parameter.
func (b *cbomBuild) javaSiteValues(i, n int) ([]cbomValue, bool) {
	w := b.work[i]
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	fn, ok := b.flow.symbolAt(w.site.File, w.site.From, w.site.Line)
	if !ok {
		return nil, false
	}
	text := strings.TrimSpace(b.siteArg(i, n))
	if text == "" {
		return nil, false
	}
	if idx, isParam := b.flow.paramIndex(fn, text); isParam {
		return b.flow.paramValues(fn, idx, 0, map[string]bool{})
	}
	vals, ok, tried := b.flow.javaField(fn, text, 0, map[string]bool{})
	if !tried {
		return nil, false
	}
	return vals, ok
}

// javaSelfCalls is the calls of a Java method its own class makes on
// itself (getDigest(name), this.getDigest(name)), from the parser's call
// sites. The compiler's calls leave out a call an overriding method could
// take; a method that has no others is reached through these.
func (f *cbomFlow) javaSelfCalls(fn grove.IndexSymbol) []grove.ResolvedCall {
	var out []grove.ResolvedCall
	for _, s := range f.symbols(fn.FilePath) {
		if s.ParentSymbol != fn.ParentSymbol || s.ID == fn.ID {
			continue
		}
		for _, cs := range s.CallSites {
			if (cs.Callee == fn.Name || cs.Callee == "this."+fn.Name) && cs.Col > 0 {
				col := cs.Col
				if cs.Callee != fn.Name {
					col += len("this.")
				}
				out = append(out, grove.ResolvedCall{From: s.ID, To: fn.ID, File: s.FilePath, Line: cs.Line, Col: col})
			}
		}
	}
	return out
}
