package view

import (
	"regexp"
	"strings"
)

// PickOverloads narrows the same-named members of a supertype to those an
// implementation can override: one member, or none to choose from, is kept
// as is; with several (Java, C#, TypeScript, Kotlin overloads), the ones
// whose parameter types match impl's, else the ones of the same arity, else
// all of them. Ambiguity keeps more, never fewer: a caller walk that drops
// the right overload would call reachable code unreachable.
func PickOverloads(name, impl string, members []string) []int {
	all := make([]int, len(members))
	for i := range all {
		all[i] = i
	}
	if len(members) < 2 {
		return all
	}
	want, ok := ParamTypes(impl, name)
	if !ok {
		return all
	}
	var exact, arity []int
	for i, m := range members {
		got, ok := ParamTypes(m, name)
		if !ok {
			continue
		}
		if len(got) != len(want) {
			continue
		}
		arity = append(arity, i)
		if sameParams(want, got) {
			exact = append(exact, i)
		}
	}
	switch {
	case len(exact) > 0:
		return exact
	case len(arity) > 0:
		return arity
	}
	return all
}

func sameParams(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] && a[i] != "*" && b[i] != "*" {
			return false
		}
	}
	return true
}

var (
	annotationRE = regexp.MustCompile(`@[\w.]+(\([^)]*\))?`)
	genericRE    = regexp.MustCompile(`<[^<>]*>`)
	modifierRE   = regexp.MustCompile(`\b(final|readonly|const|ref|out|in|params|vararg|inout|mut)\s+`)
)

// ParamTypes returns the normalized parameter types of the member name in a
// signature: qualifiers, generic arguments, names and modifiers removed,
// varargs as [], and a single-letter type variable as "*". ok is false when
// the parameter list cannot be found.
func ParamTypes(sig, name string) ([]string, bool) {
	inner, ok := paramList(sig, name)
	if !ok {
		return nil, false
	}
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return []string{}, true
	}
	goSig := strings.HasPrefix(strings.TrimSpace(sig), "func")
	var out []string
	for _, p := range splitTop(inner) {
		t := paramType(p, goSig)
		if t == "" {
			return nil, false
		}
		out = append(out, t)
	}
	return out, true
}

// paramList is the text between the parentheses that follow name.
func paramList(sig, name string) (string, bool) {
	i := strings.Index(sig, name+"(")
	if i < 0 {
		i = strings.Index(sig, "(")
		if i < 0 {
			return "", false
		}
	} else {
		i += len(name)
	}
	depth := 0
	for j := i; j < len(sig); j++ {
		switch sig[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return sig[i+1 : j], true
			}
		}
	}
	return "", false
}

// splitTop splits on commas outside brackets.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '<', '{':
			depth++
		case ')', ']', '>', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

func paramType(p string, goSig bool) string {
	p = annotationRE.ReplaceAllString(p, "")
	if i := strings.Index(p, "="); i >= 0 { // a default value
		p = p[:i]
	}
	for genericRE.MatchString(p) {
		p = genericRE.ReplaceAllString(p, "")
	}
	p = strings.TrimSpace(modifierRE.ReplaceAllString(" "+p, " "))
	var t string
	if i := strings.Index(p, ":"); i >= 0 { // name: Type (TS, Kotlin, Swift, Python)
		t = strings.TrimSpace(p[i+1:])
	} else {
		fields := strings.Fields(p)
		switch len(fields) {
		case 0:
			return ""
		case 1:
			t = fields[0]
		default:
			if goSig { // name Type
				t = strings.Join(fields[1:], "")
			} else { // Type name (Java, C#, C++)
				t = strings.Join(fields[:len(fields)-1], "")
			}
		}
	}
	t = strings.ReplaceAll(t, " ", "")
	t = strings.TrimSuffix(t, "?")
	if strings.HasSuffix(t, "...") {
		t = strings.TrimSuffix(t, "...") + "[]"
	}
	prefix := ""
	for len(t) > 0 && strings.ContainsRune("[]*&", rune(t[0])) {
		prefix += t[:1]
		t = t[1:]
	}
	if !goSig {
		prefix = strings.Trim(prefix, "*&") // C++ pointers and references
	}
	suffix := ""
	for strings.HasSuffix(t, "[]") {
		suffix += "[]"
		t = strings.TrimSuffix(t, "[]")
	}
	if j := strings.LastIndexAny(t, ".:"); j >= 0 {
		t = t[j+1:]
	}
	if len(t) == 1 && t[0] >= 'A' && t[0] <= 'Z' {
		return "*"
	}
	return prefix + t + suffix
}
