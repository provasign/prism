package boundary

import (
	"regexp"
	"strings"
)

// Settings are often gathered in an object first, and the address is a
// field of it by the time a client is made:
//
//	export function loadConfig() { return { orders: { url: env('ORDERS_URL') } } }
//	const config = loadConfig()
//	const orders = ordersClient(config.orders.url)
//
// So a field is followed to the object it is of: one written out, imported,
// returned by a function, or handed to the code by all its callers.

// setsPath reports whether a URL in a variable is given its path after it is
// made: url.pathname = path.
func (f *jsFile) setsPath(name string) bool {
	return jsHelperName.MatchString(name) && strings.Contains(f.text, "path") &&
		regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(name)+`\s*\.\s*(?:pathname|href|host|hostname)\s*\+?=[^=]`).MatchString(f.text)
}

// jsExpr is an expression and where in a file it is written.
type jsExpr struct {
	f    *jsFile
	text string
	at   int
}

const jsObjectDepth = 7

var (
	jsWraps    = regexp.MustCompile(`^(?:await\s+)?[\w$]+(?:\s*\.\s*[\w$]+)*\s*(?:<[^;(]*>)?\(\s*\{`)
	jsCallHead = regexp.MustCompile(`^(?:await\s+)?([\w$]+)\s*(?:<[^;(]*>)?\(`)
	jsOfCall   = regexp.MustCompile(`^\(?\s*(?:await\s+)?[A-Za-z_$][\w$]*\s*\(`)
	jsPath     = regexp.MustCompile(`^(?:[A-Za-z_$][\w$]*)(?:\??\.[A-Za-z_$][\w$]*)*$`)
	jsTakenOut = regexp.MustCompile(`\b(?:const|let|var)\s+\{([^{}=]*)\}\s*(?::[^=;]+)?=\s*`)
	jsSlashOff = regexp.MustCompile(`\.\s*(?:replace\s*\(\s*/[^,]*/[a-z]*\s*,\s*(?:''|"")\s*\)|trim(?:End)?\s*\(\s*\)|toString\s*\(\s*\))\s*$`)
)

// field is the value of a field used at an offset: "config.orders.url".
func (n *nodeScan) field(f *jsFile, name string, at int) (string, bool, bool) {
	if n.objects > 2 {
		return "", false, false
	}
	n.objects++
	defer func() { n.objects-- }()
	e, ok := n.walk(jsExpr{f, name, at}, nil, 0)
	if !ok || e.text == "" || e.f == f && e.text == name {
		return "", false, false
	}
	v, lit := n.value(e.f, e.text, e.at, 1)
	return v, lit, isAddress(v)
}

// walk follows an expression, and then the fields of path, to what is
// written there.
func (n *nodeScan) walk(e jsExpr, path []string, depth int) (jsExpr, bool) {
	e.text = strings.TrimSpace(jsAsType.ReplaceAllString(strings.TrimSpace(e.text), ""))
	if depth > jsObjectDepth || e.text == "" {
		return e, false
	}
	if !strings.HasPrefix(e.text, "{") {
		if loc := jsWraps.FindStringIndex(e.text); loc != nil && len(path) > 0 { // Object.freeze({ … }), schema.parse({ … })
			args, _ := callArgs(e.text, loc[1]-1, 1, jsString)
			if len(args) > 0 {
				if got, ok := n.walk(jsExpr{e.f, args[0], e.at + loc[1] - 1}, path, depth+1); ok {
					return got, true
				}
			}
		}
	}
	switch {
	case strings.HasPrefix(e.text, "{"):
		if len(path) == 0 {
			return e, true
		}
		// All of it: an argument is read up to a length.
		if i := strings.IndexByte(e.f.text[min(e.at, len(e.f.text)):], '{'); i >= 0 && strings.Trim(e.f.text[e.at:e.at+i], " \t\r\n(") == "" {
			e.at += i
			e.text = e.f.text[e.at:min(jsCloses(e.f.text, e.at)+1, len(e.f.text))]
		}
		next, ok := n.member(e, path[0], depth)
		if !ok {
			return e, false
		}
		return n.walk(next, path[1:], depth+1)
	case jsPath.MatchString(e.text):
		parts := strings.Split(strings.ReplaceAll(e.text, "?.", "."), ".")
		if parts[0] == "this" || parts[0] == "process" || parts[0] == "import" {
			return e, len(path) == 0
		}
		rest := append(append([]string{}, parts[1:]...), path...)
		if len(rest) == 0 && depth > 0 {
			return e, true
		}
		return n.named(e, parts[0], rest, depth)
	}
	// loadConfig(), loadConfig().orders.url
	m := jsCallHead.FindStringSubmatchIndex(e.text)
	if m == nil {
		return e, len(path) == 0
	}
	_, end := callArgs(e.text, m[1], 12, jsString)
	rest := ""
	if end+1 <= len(e.text) {
		rest = strings.ReplaceAll(strings.TrimSpace(e.text[end+1:]), "?.", ".")
	}
	if rest != "" {
		if !strings.HasPrefix(rest, ".") || !jsPath.MatchString(rest[1:]) {
			return e, len(path) == 0
		}
		path = append(strings.Split(rest[1:], "."), path...)
	}
	if len(path) == 0 {
		return e, true
	}
	name, g := e.text[m[2]:m[3]], e.f
	if spec, ok := g.imports[name]; ok {
		mod := n.module(g, spec)
		if mod == "" {
			return e, false
		}
		mod, name = n.exportedFunction(mod, g.original(name), 0)
		g = n.files[mod]
	}
	if g == nil || name == "" {
		return e, false
	}
	_, _, value, from := g.returns(name)
	if value == "" {
		return e, false
	}
	if inner := strings.TrimSpace(value); strings.HasPrefix(inner, "(") { // () => ({ … })
		value, from = inner[1:], from+1
	}
	return n.walk(jsExpr{g, value, from}, path, depth+1)
}

// named follows a name: a variable of the file, one taken out of an object,
// an import, or a parameter.
func (n *nodeScan) named(e jsExpr, name string, path []string, depth int) (jsExpr, bool) {
	f := e.f
	if spec, ok := f.imports[name]; ok {
		mod := n.module(f, spec)
		if mod == "" {
			return e, false
		}
		g, as := n.files[mod], f.original(name)
		if as == "" || as == "default" {
			loc := jsDefault.FindStringIndex(g.text)
			if loc == nil {
				return e, false
			}
			return n.walk(jsExpr{g, initializer(g.text, loc[1]), loc[1]}, path, depth+1)
		}
		if g == f {
			return e, false
		}
		return n.named(jsExpr{g, "", len(g.text)}, g.exportedAs(as), path, depth+1)
	}
	if depth > jsObjectDepth {
		return e, false
	}
	// A parameter first: it hides a name of the file.
	for _, m := range f.makers(e.at) {
		if m.class {
			continue
		}
		arg, prop := -1, ""
		for i, p := range m.params {
			if p == name {
				arg = i
			}
		}
		if arg < 0 {
			arg, prop = destructured(m.written, name)
		}
		if arg < 0 {
			continue
		}
		if prop != "" {
			path = append([]string{prop}, path...)
		}
		if v, ok := n.agreed(f, m, arg, "field\x00"+f.name+"\x00"+m.name+"\x00"+name+"\x00"+strings.Join(path, "."), func(g *jsFile, a string, at int) string {
			got, ok := n.walk(jsExpr{g, a, at}, path, depth+1)
			if !ok {
				return ""
			}
			v, _ := n.value(got.f, got.text, got.at, 1)
			return v
		}); ok {
			return jsExpr{f, "'" + v + "'", e.at}, true
		}
		return e, false
	}
	re := regexp.MustCompile(`\b(?:const|let|var)\s+` + regexp.QuoteMeta(name) + `\s*(?::[^=;]+)?=\s*`)
	best := -1
	for _, loc := range re.FindAllStringIndex(f.text, -1) {
		if best < 0 || loc[1] <= e.at {
			best = loc[1]
		}
	}
	if best >= 0 {
		return n.walk(jsExpr{f, initializer(f.text, best), best}, path, depth+1)
	}
	for _, loc := range jsTakenOut.FindAllStringSubmatchIndex(f.text, -1) {
		if original, ok := jsNames(f.text[loc[2]:loc[3]])[name]; ok {
			return n.walk(jsExpr{f, initializer(f.text, loc[1]), loc[1]}, append([]string{original}, path...), depth+1)
		}
	}
	return e, false
}

// member is a field of an object that is written out, its own and not one
// of an object in it.
func (n *nodeScan) member(e jsExpr, key string, depth int) (jsExpr, bool) {
	const gap = `[{,](?:\s|//[^\n]*\n|/\*[^*]*\*/)*`
	body, own := e.text, ownProps(e.text)
	if loc := regexp.MustCompile(gap + `['"]?` + regexp.QuoteMeta(key) + `['"]?\s*:`).FindStringIndex(own); loc != nil {
		// What is nested is blank in own, so its start is looked for in body.
		from := loc[1] + len(body[loc[1]:]) - len(strings.TrimLeft(body[loc[1]:], " \t\r\n"))
		args, _ := callArgs(body, from, 1, jsString)
		if len(args) == 0 {
			return e, false
		}
		return jsExpr{e.f, args[0], e.at + from}, true
	}
	if loc := regexp.MustCompile(gap + regexp.QuoteMeta(key) + `\s*[,}]`).FindStringIndex(own); loc != nil {
		return n.named(e, key, nil, depth+1)
	}
	if loc := regexp.MustCompile(gap + `get\s+` + regexp.QuoteMeta(key) + `\b`).FindStringIndex(own); loc != nil {
		if r := jsReturn.FindStringIndex(body[loc[1]:]); r != nil {
			from := loc[1] + r[1]
			return jsExpr{e.f, initializer(body, from), e.at + from}, true
		}
	}
	// { ...base, port: 1 }
	for _, m := range jsSpread.FindAllStringSubmatch(own, -1) {
		if got, ok := n.walk(jsExpr{e.f, m[1], e.at}, []string{key}, depth+1); ok {
			return got, true
		}
	}
	return e, false
}
