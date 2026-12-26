package boundary

import (
	"regexp"
	"slices"
	"strings"
)

// The address of a service is often handed to a client when it is made:
//
//	export function ordersClient(url) { … fetch(`${url}/orders`) … }
//	const orders = ordersClient(env('ORDERS_URL'))
//
//	class OrdersClient { constructor(private readonly opts: Options) {} … fetch(`${this.opts.baseUrl}/orders`) … }
//	new OrdersClient({ baseUrl: process.env.ORDERS_URL })
//
// So a name that is a parameter of the code around it, or a field a
// constructor fills from one, has the value its callers give it, when they
// all give the same.

var (
	jsClassDecl = regexp.MustCompile(`\bclass\s+([\w$]+)[^{;]*\{`)
	jsCtor      = regexp.MustCompile(`\bconstructor\s*\(`)
	jsCtorField = regexp.MustCompile(`\b(?:private|public|protected|readonly)\s+(?:readonly\s+)?([\w$]+)`)
	jsOwnEnv    = regexp.MustCompile(`^(?:[\w$]+\s*\.\s*)?([\w$]+)\s*(?:<[^()]*>)?\(\s*['"]([A-Za-z_]\w*)['"]\s*(?:,\s*(.*?))?\s*\)$`)
	jsEnvByName = regexp.MustCompile(`\benv\s*\[\s*[A-Za-z_$][\w$]*\s*\]|\benv\s*\.\s*get\s*\(\s*[A-Za-z_$][\w$]*\s*\)`)
)

// jsMaker is a function or a constructor, as its callers see it.
type jsMaker struct {
	name       string // of the function, or of the class
	class      bool
	params     []string // "" for a pattern
	written    []string
	start, end int // of a function; of the class for a constructor
}

// makers are the functions and classes of a file that hold an offset, the
// innermost first.
func (f *jsFile) makers(at int) []jsMaker {
	var out []jsMaker
	for _, fn := range f.around(at) {
		out = append(out, jsMaker{name: fn.name, params: fn.params, written: fn.written, start: fn.start, end: fn.end})
	}
	for _, loc := range jsClassDecl.FindAllStringSubmatchIndex(f.text, -1) {
		end := jsCloses(f.text, loc[1]-1)
		if at < loc[0] || at > end {
			continue
		}
		m := jsMaker{name: f.text[loc[2]:loc[3]], class: true, start: loc[1], end: end}
		if c := jsCtor.FindStringIndex(f.text[loc[1]:min(end, len(f.text))]); c != nil {
			m.written, _ = callArgs(f.text, loc[1]+c[1], 12, jsString)
			for _, w := range m.written {
				p := ""
				if x := jsCtorField.FindStringSubmatch(w); x != nil {
					p = x[1]
				} else if x := jsParamName.FindStringSubmatch(strings.TrimSpace(w)); x != nil {
					p = x[1]
				}
				m.params = append(m.params, p)
			}
		}
		out = append(out, m)
	}
	return out
}

// given is the address the callers of the code around an offset give a
// name used there: "url", "options.baseUrl", "this.baseUrl".
func (n *nodeScan) given(f *jsFile, name string, at int) (string, bool) {
	if n.asking > 2 {
		return "", false
	}
	id := f.name + "\x00" + name
	field := strings.HasPrefix(name, "this.")
	name = strings.TrimPrefix(name, "this.")
	first, prop, _ := strings.Cut(name, ".")
	for _, m := range f.makers(at) {
		if field != m.class {
			continue
		}
		arg, want := slices.Index(m.params, first), prop
		if arg < 0 {
			for i, w := range m.written { // { baseUrl, fetch } = {}
				if w = strings.TrimSpace(w); strings.HasPrefix(w, "{") {
					body, _ := callArgs(w, 1, 20, jsString)
					if original, ok := jsNames(strings.Join(body, ","))[first]; ok {
						arg, want = i, original
					}
				}
			}
		}
		if m.class && (arg < 0 || jsCtorField.FindString(m.written[arg]) == "") {
			// this.baseUrl = options.baseUrl
			set := regexp.MustCompile(`\bthis\s*\.\s*` + regexp.QuoteMeta(first) + `\s*=\s*`).FindStringIndex(f.text[m.start:min(m.end, len(f.text))])
			if set == nil {
				return "", false
			}
			expr := strings.TrimSpace(initializer(f.text, m.start+set[1]))
			return n.givenAs(f, expr, m, id)
		}
		if arg < 0 {
			continue
		}
		return n.fromCallers(f, m, arg, want, id)
	}
	return "", false
}

var jsTrim = regexp.MustCompile(`\.\s*(?:replace|replaceAll|trim|trimEnd|toString)\s*\(.*\)\s*$`)

// givenAs reads what a constructor puts in a field: a parameter, a
// property of one, either with a slash trimmed off.
func (n *nodeScan) givenAs(f *jsFile, expr string, m jsMaker, id string) (string, bool) {
	expr = strings.TrimSpace(jsTrim.ReplaceAllString(expr, ""))
	for _, op := range []string{"??", "||"} {
		expr = splitOp(expr, op)[0]
	}
	if !jsIdent.MatchString(expr) {
		if v, _ := n.value(f, expr, m.start, 1); isAddress(v) {
			return v, true
		}
		return "", false
	}
	first, prop, _ := strings.Cut(strings.Replace(expr, "?.", ".", 1), ".")
	if arg := slices.Index(m.params, first); arg >= 0 {
		return n.fromCallers(f, m, arg, prop, id)
	}
	if v, _ := n.variable(f, expr, m.start, 1); isAddress(v) {
		return v, true
	}
	return "", false
}

// isAddress reports whether a value read from code says where a request
// goes: a setting, or a URL whose host is written out.
func isAddress(v string) bool {
	if strings.HasPrefix(v, "${") {
		return true
	}
	i := strings.Index(v, "://")
	return i > 0 && !strings.HasPrefix(v[i+3:], "{}") && !localURL(v)
}

// fromCallers is what every call of a maker gives one of its arguments, or
// a property of it.
func (n *nodeScan) fromCallers(f *jsFile, m jsMaker, arg int, prop, id string) (string, bool) {
	if v, ok := n.handed[id]; ok {
		return v, v != ""
	}
	n.handed[id] = "" // one that is given itself has none
	call := `(?:^|[^\w$])` + regexp.QuoteMeta(m.name) + `\s*(?:<[^;()]*>)?\s*\(`
	if m.class {
		call = `\bnew\s+(?:[\w$]+\s*\.\s*)?` + regexp.QuoteMeta(m.name) + `\s*(?:<[^;()]*>)?\s*\(`
	}
	re := regexp.MustCompile(call)
	val := ""
	n.asking++
	defer func() { n.asking-- }()
	for _, name := range n.order {
		g := n.files[name]
		if IsTestPath(name) || !strings.Contains(g.text, m.name) {
			continue
		}
		if spec, imported := g.imports[m.name]; g != f && (!imported || !n.leadsTo(g, spec, m.name, f.name)) && !m.class {
			continue
		}
		for _, loc := range re.FindAllStringIndex(g.text, -1) {
			if strings.HasSuffix(strings.TrimRight(g.text[:loc[0]+1], " \t"), "function") {
				continue
			}
			args, _ := callArgs(g.text, loc[1], 12, jsString)
			if len(args) <= arg || args[arg] == "" {
				continue
			}
			v := ""
			if prop == "" {
				v, _ = n.value(g, args[arg], loc[0], 0)
			} else if strings.HasPrefix(strings.TrimSpace(args[arg]), "{") {
				v, _ = n.objectProp(g, args[arg], prop, loc[0])
			} else if jsIdent.MatchString(strings.TrimSpace(args[arg])) {
				v, _ = n.variable(g, strings.TrimSpace(args[arg])+"."+prop, loc[0], 0)
			}
			if !isAddress(v) {
				continue
			}
			if val != "" && v != val {
				return "", false // two of them, to two places
			}
			val = v
		}
	}
	n.handed[id] = val
	return val, val != ""
}

// leadsTo reports whether an import of a name is of a file, directly or
// handed on by an index file.
func (n *nodeScan) leadsTo(g *jsFile, spec, name, file string) bool {
	mod := n.module(g, spec)
	if mod == file {
		return true
	}
	if mod == "" {
		return false
	}
	for _, k := range n.exported(mod, g.original(name), 0) {
		if k.file == file {
			return true
		}
	}
	return strings.Contains(n.files[mod].text, "from") && slices.ContainsFunc(jsReExport.FindAllStringSubmatch(n.files[mod].text, -1), func(m []string) bool {
		return n.module(n.files[mod], m[2]) == file
	})
}

// declares reports whether a file declares a class.
func (f *jsFile) declares(class string) bool {
	return strings.Contains(f.text, "class "+class) && slices.ContainsFunc(jsClassDecl.FindAllStringSubmatch(f.text, -1), func(m []string) bool { return m[1] == class })
}

// static is a class's own field: OrdersService.ORDERS_URL.
func (n *nodeScan) static(f *jsFile, class, prop string, depth int) (string, bool) {
	if !f.declares(class) {
		return "", false
	}
	return n.held(f, prop, len(f.text), depth+1)
}

var (
	jsOwnCall = regexp.MustCompile(`^(?:this\s*\.\s*)?([A-Za-z_$][\w$]*)\s*\(`)
	jsReturn  = regexp.MustCompile(`\breturn\s+`)
)

// returned is what a function of the same file makes of an address:
// this.itemUrl(id), when all it does is return one.
func (n *nodeScan) returned(f *jsFile, expr string, depth int) (string, bool, bool) {
	m := jsOwnCall.FindStringSubmatchIndex(expr)
	if m == nil || depth > 3 {
		return "", false, false
	}
	if _, end := callArgs(expr, m[1], 12, jsString); end != len(expr)-1 {
		return "", false, false
	}
	name := expr[m[2]:m[3]]
	for _, s := range n.byFile[f.name] {
		if s.Name != name || s.Kind != "function" && s.Kind != "method" {
			continue
		}
		_, _, end := n.jsParams(f, s)
		stop := len(f.text)
		if s.End < len(f.starts) {
			stop = f.starts[s.End]
		}
		if end <= 0 || end >= stop {
			continue
		}
		returns := jsReturn.FindAllStringIndex(f.text[end:stop], -1)
		if len(returns) != 1 {
			return "", false, false
		}
		at := end + returns[0][1]
		v, lit := n.value(f, initializer(f.text, at), at, depth+1)
		// The address a test's own server listens on names no service.
		return v, lit, v != "" && v != "{}" && !localURL(v) && !strings.Contains(v, "://{}")
	}
	return "", false, false
}

// ownEnv reads a call of the application's own function for a setting:
// env('ORDERS_URL'), required("ORDERS_URL").
func (n *nodeScan) ownEnv(f *jsFile, expr string, at, depth int) (string, bool, bool) {
	m := jsOwnEnv.FindStringSubmatch(expr)
	if m == nil {
		return "", false, false
	}
	g := f
	if spec, ok := f.imports[m[1]]; ok {
		if mod := n.module(f, spec); mod != "" {
			g = n.files[mod]
		} else {
			return "", false, false
		}
	}
	decl := regexp.MustCompile(`\b(?:function\s+` + regexp.QuoteMeta(m[1]) + `\s*[(<]|(?:const|let|var)\s+` + regexp.QuoteMeta(m[1]) + `\s*[=:])`).FindStringIndex(g.text)
	if decl == nil {
		return "", false, false
	}
	body := g.text[decl[1]:min(len(g.text), decl[1]+600)]
	if next := strings.Index(body, "\nexport "); next > 0 {
		body = body[:next]
	}
	if !jsEnvByName.MatchString(body) {
		return "", false, false
	}
	if m[3] != "" && depth < 4 {
		if v, lit := n.value(f, m[3], at, depth+1); lit {
			if localURL(v) {
				return settingAt(m[2], v), false, true
			}
			return v, true, true
		}
	}
	return "${" + m[2] + "}", false, true
}
