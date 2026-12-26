package boundary

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

// A client is seldom used where it is made. It is held in a field, handed
// to a constructor, exported by a module of its own, made by a function, or
// kept by a class others extend:
//
//	export const http: AxiosInstance = axios.create({ baseURL: env.ORDERS_URL })
//	class Orders { constructor(private readonly http: AxiosInstance) {} … this.http.get('/orders') … }
//
// So a name is a client when it is made as one, or declared as one, and its
// address is the one it is made with. unknownBase is the address of a client
// that has one nobody wrote in the code.
const unknownBase = "{}"

// jsClient is a name that is a client, from one place in a file on.
type jsClient struct {
	base, lib string
	at        int
	raw       string // the address as written where it is made
	declared  bool   // only declared as one; made elsewhere
	param     bool   // of a function or a constructor
	library   bool   // the library itself
}

var (
	jsMade        = regexp.MustCompile(`=\s*(?:await\s+)?((?:React\s*\.\s*)?[\w$]+\s*(?:\.\s*(?:create|extend)\s*)?(?:<[^;(]*>)?\()`)
	jsMadeName    = regexp.MustCompile(`(?:^|[^\w$])([\w$]+)\s*(?::\s*[\w$.<>\[\]| ]+)?\s*$`)
	jsMakes       = regexp.MustCompile(`^(?:await\s+)?([\w$]+)\s*\.\s*(?:create|extend)\s*(?:<[^;(]*>)?\(`)
	jsMakesBy     = regexp.MustCompile(`^(?:await\s+)?([\w$]+)\s*(?:<[^;(]*>)?\(`)
	jsMemo        = regexp.MustCompile(`^(?:React\s*\.\s*)?use\w*Memo\w*\s*(?:<[^;(]*>)?\(\s*\(\s*\)\s*=>\s*`)
	jsDeclared    = regexp.MustCompile(`(?:^|[^\w$])([\w$]+)\s*[?!]?\s*:\s*(AxiosInstance|KyInstance|HttpService|HttpClient)\b\s*([,)]?)`)
	jsInjected    = regexp.MustCompile(`(?:^|[^\w$])([\w$]+)\s*=\s*inject\s*\(\s*(HttpService|HttpClient)\s*()\)`)
	jsFieldCall   = regexp.MustCompile(`\bthis\s*\.\s*#?([\w$]+)\s*(?:\.\s*axiosRef\s*)?(?:\.\s*(get|post|put|delete|patch|head|request)\s*)?(?:<[^;(]*>)?\s*\(`)
	jsExportList  = regexp.MustCompile(`\bexport\s*\{([^}]*)\}([ \t]*(?:from)?)`)
	jsExtends     = regexp.MustCompile(`\bclass\s+[\w$]+\s*(?:<[^{]*?>)?\s*extends\s+([\w$]+)[^{;]*\{`)
	jsSuper       = regexp.MustCompile(`\bsuper\s*\(`)
	jsClientTypes = []string{"AxiosInstance", "KyInstance", "HttpService", "HttpClient"}
	jsBaseProps   = []string{"baseURL", "prefixUrl", "baseUrl"}
)

// clientsByName are the names of a file that are clients, each with every
// place it is made or declared.
func (n *nodeScan) clientsByName(f *jsFile) map[string][]jsClient {
	if out, ok := n.clientsOf[f.name]; ok {
		return out
	}
	out := map[string][]jsClient{}
	n.clientsOf[f.name] = out // what is read of it so far, to one that asks meanwhile
	names := make([]string, 0, len(f.imports))
	for name := range f.imports {
		names = append(names, name)
	}
	sort.Strings(names) // modules that import each other read the same each time
	for _, name := range names {
		spec := f.imports[name]
		// Of what a library exports by name, only some sends a request:
		// not undici's ProxyAgent, nor axios's AxiosError.
		if original := f.named[name]; jsHTTPLibs[spec] {
			if original == "" || jsSends[original] {
				out[name] = []jsClient{{lib: spec, library: true}}
			}
			continue
		}
		if mod := n.module(f, spec); mod != "" && mod != f.name {
			if c, ok := n.exportedClient(mod, f.original(name), 0); ok {
				out[name] = []jsClient{{lib: c.lib, base: c.base}}
			}
		}
	}
	var declared [][]int
	if slices.ContainsFunc(jsClientTypes, func(t string) bool { return strings.Contains(f.text, t) }) {
		declared = append(jsDeclared.FindAllStringSubmatchIndex(f.text, -1), jsInjected.FindAllStringSubmatchIndex(f.text, -1)...)
	}
	for _, loc := range declared {
		c := jsClient{at: loc[0], declared: true, param: loc[6] < loc[7]}
		switch f.text[loc[4]:loc[5]] {
		case "AxiosInstance":
			c.lib, c.base = "axios", unknownBase
		case "KyInstance":
			c.lib, c.base = "ky", unknownBase
		case "HttpService": // of @nestjs/axios
			if !strings.Contains(f.text, "@nestjs/") {
				continue
			}
			c.lib, c.base = "axios", unknownBase
		case "HttpClient":
			if !strings.Contains(f.text, "@angular/common/http") {
				continue
			}
			c.lib = "angular"
		}
		name := f.text[loc[2]:loc[3]]
		out[name] = append(out[name], c)
	}
	for _, loc := range jsMade.FindAllStringSubmatchIndex(f.text, -1) {
		// Its name last: most of what is assigned is no client.
		c, ok := n.clientMade(f, f.text[loc[2]:], loc[2], 0)
		if !ok {
			continue
		}
		from := max(0, loc[0]-160)
		if m := jsMadeName.FindStringSubmatchIndex(f.text[from:loc[0]]); m != nil {
			name := f.text[from+m[2] : from+m[3]]
			c.at = from + m[2]
			out[name] = append(out[name], c)
		}
	}
	return out
}

// clientMade reads an expression that makes a client: axios.create({ … }),
// or a call of a function that returns one.
func (n *nodeScan) clientMade(f *jsFile, expr string, at, depth int) (jsClient, bool) {
	if depth > 4 {
		return jsClient{}, false
	}
	// useMemo(() => axios.create({ … }), [])
	if loc := jsMemo.FindStringIndex(expr); loc != nil {
		body, _ := callArgs(expr, loc[1], 1, jsString)
		if len(body) == 0 {
			return jsClient{}, false
		}
		inner, in := body[0], loc[1]
		if strings.HasPrefix(inner, "{") {
			all := jsReturn.FindAllStringIndex(inner, -1)
			if len(all) == 0 {
				return jsClient{}, false
			}
			in = strings.Index(expr[loc[1]:], inner) + loc[1] + all[len(all)-1][1]
			inner = initializer(inner, all[len(all)-1][1])
		}
		if c, ok := n.clientMade(f, inner, at+in, depth+1); ok {
			return c, true
		}
		if jsHelperName.MatchString(inner) {
			if c, ok := n.client(f, inner, at+in, false); ok && !c.library {
				return c, true
			}
		}
		return jsClient{}, false
	}
	if m := jsMakes.FindStringSubmatchIndex(expr); m != nil {
		parent, ok := n.client(f, expr[m[2]:m[3]], at, false)
		if !ok {
			return jsClient{}, false
		}
		c := jsClient{lib: parent.lib, base: parent.base}
		args, _ := callArgs(expr, m[1], 1, jsString)
		if len(args) == 0 || args[0] == "" {
			return c, true
		}
		if config := strings.TrimSpace(args[0]); !strings.HasPrefix(config, "{") {
			c.base, c.raw = unknownBase, config+".baseURL"
			if v, _ := n.variable(f, c.raw, at, 1); isAddress(v) && jsIdent.MatchString(config) {
				c.base = v
			}
			return c, true
		}
		for _, key := range jsBaseProps {
			raw, written := rawProp(args[0], key)
			if v, ok := n.objectProp(f, args[0], key, at); ok {
				c.base, c.raw = v, raw
			} else if written {
				c.base, c.raw = unknownBase, raw
			}
			if c.raw == "" && regexp.MustCompile(`[{,]\s*`+key+`\s*[,}]`).MatchString(args[0]) {
				c.raw = key // { baseURL }
				if c.base == "" {
					c.base = unknownBase
				}
			}
		}
		return c, true
	}
	m := jsMakesBy.FindStringSubmatchIndex(expr)
	if m == nil {
		return jsClient{}, false
	}
	name, g := expr[m[2]:m[3]], f
	if spec, ok := f.imports[name]; ok {
		if jsHTTPLibs[spec] {
			return jsClient{}, false // const r = axios(…): a request's answer
		}
		mod := n.module(f, spec)
		if mod == "" {
			return jsClient{}, false
		}
		id := mod + "\x00" + f.original(name)
		maker, seen := n.makersAt[id]
		if !seen {
			maker.file, maker.name = n.exportedFunction(mod, f.original(name), 0)
			n.makersAt[id] = maker
		}
		mod, name = maker.file, maker.name
		g = n.files[mod]
	}
	if g == nil || name == "" {
		return jsClient{}, false
	}
	params, written, value, from := g.returns(name)
	if value == "" {
		return jsClient{}, false
	}
	c, ok := n.clientMade(g, value, from, depth+1)
	if !ok {
		if !jsHelperName.MatchString(value) {
			return jsClient{}, false
		}
		if c, ok = n.client(g, value, from, false); !ok || c.library {
			return jsClient{}, false
		}
	}
	// The address this call gives the function, not what its calls agree on.
	args, _ := callArgs(expr, m[1], 12, jsString)
	if v, isParam := n.argument(f, args, params, written, c.raw, at); isParam {
		c.base = v
	}
	c.raw, c.declared, c.param = "", false, false
	return c, true
}

// exportedFunction is where a function a module exports is declared, and its
// name there.
func (n *nodeScan) exportedFunction(mod, name string, depth int) (string, string) {
	g := n.files[mod]
	if g == nil || depth > 4 {
		return mod, name
	}
	if name == "" || name == "default" {
		loc := jsDefault.FindStringIndex(g.text)
		if loc == nil {
			if m := jsReDefault.FindStringSubmatch(g.text); m != nil {
				if next := n.module(g, m[1]); next != "" && next != mod {
					return n.exportedFunction(next, "", depth+1)
				}
			}
			return mod, ""
		}
		expr := initializer(g.text, loc[1])
		if m := jsFuncDecl.FindStringSubmatch(expr); m != nil {
			return mod, m[1]
		}
		if !jsHelperName.MatchString(expr) {
			return mod, ""
		}
		name = expr
	}
	name = g.exportedAs(name)
	if spec, ok := g.imports[name]; ok {
		if next := n.module(g, spec); next != "" && next != mod {
			return n.exportedFunction(next, g.original(name), depth+1)
		}
	}
	for _, word := range []string{"function ", "const ", "let ", "var "} {
		if strings.Contains(g.text, word+name) {
			return mod, name
		}
	}
	for _, m := range g.reExports() {
		original := name
		if m[1] != "" {
			o, ok := jsNames(m[1])[name]
			if !ok {
				continue
			}
			original = o
		}
		if next := n.module(g, m[2]); next != "" && next != mod {
			if in, as := n.exportedFunction(next, original, depth+1); as != "" {
				return in, as
			}
		}
	}
	return mod, ""
}

// exportedAs is the name a module has for what it exports under another:
// export { instance as http }.
func (f *jsFile) exportedAs(name string) string {
	if f.renamed == nil {
		f.renamed = map[string]string{}
		if strings.Contains(f.text, "export") && strings.Contains(f.text, " as ") {
			for _, m := range jsExportList.FindAllStringSubmatch(f.text, -1) {
				if strings.HasPrefix(strings.TrimSpace(m[2]), "from") {
					continue // of another module
				}
				for as, original := range jsNames(m[1]) {
					f.renamed[as] = original
				}
			}
		}
	}
	if original, ok := f.renamed[name]; ok {
		return original
	}
	return name
}

// reExports are the lines that hand on what other modules export.
func (f *jsFile) reExports() [][]string {
	if f.handsOn == nil {
		f.handsOn = [][]string{}
		if strings.Contains(f.text, "export") && strings.Contains(f.text, "from") {
			f.handsOn = append(f.handsOn, jsReExport.FindAllStringSubmatch(f.text, -1)...)
		}
	}
	return f.handsOn
}

// argument is what a call gives a name that is one of the parameters of
// what it calls, or a property of one: "url", "options.baseUrl".
func (n *nodeScan) argument(f *jsFile, args, params, written []string, raw string, at int) (string, bool) {
	raw = strings.TrimSpace(jsTrim.ReplaceAllString(raw, ""))
	if raw == "" || !jsIdent.MatchString(raw) {
		return "", false
	}
	first, prop, _ := strings.Cut(raw, ".")
	i := slices.Index(params, first)
	if i < 0 {
		i, prop = destructured(written, first)
	}
	if i < 0 {
		return "", false
	}
	v := ""
	if i < len(args) {
		v = n.argumentValue(f, args[i], prop, at)
	}
	if !isAddress(v) {
		v = unknownBase
	}
	return v, true
}

// destructured finds the parameter that is a pattern with a name in it, and
// what the property is called: ({ baseUrl: url }) for "url".
func destructured(written []string, name string) (int, string) {
	for i, w := range written {
		if w = strings.TrimSpace(w); strings.HasPrefix(w, "{") {
			if original, ok := patternNames(w)[name]; ok {
				return i, original
			}
		}
	}
	return -1, ""
}

// patternNames are the names a pattern takes out of an object, with what
// the object calls them: { path, method: verb = 'GET' }.
func patternNames(pattern string) map[string]string {
	body, _ := callArgs(pattern, 1, 20, jsString)
	for i, part := range body {
		body[i], _, _ = strings.Cut(part, "=")
	}
	return jsNames(strings.Join(body, ","))
}

// argumentValue is an argument of a call, or a property of it.
func (n *nodeScan) argumentValue(g *jsFile, arg, prop string, at int) string {
	arg = strings.TrimSpace(arg)
	v := ""
	switch {
	case prop == "":
		v, _ = n.value(g, arg, at, 0)
	case strings.HasPrefix(arg, "{"):
		v, _ = n.objectProp(g, arg, prop, at)
	case jsIdent.MatchString(arg):
		v, _ = n.variable(g, arg+"."+prop, at, 0)
	}
	return v
}

// returns is what a function gives back when it has one return, or is an
// arrow whose value is one expression.
func (f *jsFile) returns(name string) (params, written []string, value string, at int) {
	if fn := f.function(name); fn != nil {
		end := min(fn.end, len(f.text))
		all := jsReturn.FindAllStringIndex(f.text[fn.start:end], -1)
		if len(all) == 0 {
			return nil, nil, "", 0
		}
		at = fn.start + all[len(all)-1][1] // those before it are of functions in it: interceptors
		return fn.params, fn.written, initializer(f.text, at), at
	}
	for _, loc := range jsFuncValue.FindAllStringSubmatchIndex(f.text, -1) {
		if f.text[loc[2]:loc[3]] != name {
			continue
		}
		args, end := callArgs(f.text, loc[1], 12, jsString)
		rest := f.text[min(end+1, len(f.text)):min(len(f.text), end+200)]
		arrow := strings.Index(rest, "=>")
		if arrow < 0 || strings.ContainsAny(rest[:arrow], ";)") {
			continue
		}
		for _, a := range args {
			p := ""
			if m := jsParamName.FindStringSubmatch(strings.TrimSpace(a)); m != nil {
				p = m[1]
			}
			params = append(params, p)
		}
		at = end + 1 + arrow + 2
		return params, args, initializer(f.text, at), at
	}
	return nil, nil, "", 0
}

// client is the client a name is at an offset; field when it is written
// this.name.
func (n *nodeScan) client(f *jsFile, name string, at int, field bool) (jsClient, bool) {
	var best, first *jsClient
	list := n.clientsByName(f)[name]
	for i := range list {
		c := &list[i]
		if c.library && field {
			continue
		}
		// A field's declaration says less than where it is made.
		if c.declared && !c.param && slices.ContainsFunc(list, func(o jsClient) bool { return !o.declared && !o.library }) {
			continue
		}
		if first == nil {
			first = c
		}
		if c.at <= at && (best == nil || c.at >= best.at) {
			best = c
		}
	}
	if best == nil {
		best = first // made below: a constructor after the methods
	}
	if best == nil {
		if field {
			return n.inherited(f, name, at)
		}
		return jsClient{}, false
	}
	c := *best
	if c.declared && c.base == unknownBase {
		if v, ok := n.clientGiven(f, name, at, field); ok {
			c.base = v
		}
	}
	return c, true
}

// clientGiven is the address of the client the callers of the code around
// an offset hand it: new Orders(axios.create({ baseURL: … })).
func (n *nodeScan) clientGiven(f *jsFile, name string, at int, field bool) (string, bool) {
	if n.asking > 2 {
		return "", false
	}
	for _, m := range f.makers(at) {
		if field != m.class {
			continue
		}
		arg := slices.Index(m.params, name)
		if arg < 0 && field { // this.http = client
			body := f.text[m.start:min(m.end, len(f.text))]
			if set := regexp.MustCompile(`\bthis\s*\.\s*` + regexp.QuoteMeta(name) + `\s*=\s*([\w$]+)\s*[;\n]`).FindStringSubmatch(body); set != nil {
				arg = slices.Index(m.params, set[1])
			}
		}
		if arg < 0 {
			continue
		}
		return n.agreed(f, m, arg, "client\x00"+f.name+"\x00"+m.name+"\x00"+name, func(g *jsFile, a string, at int) string {
			a = strings.TrimSpace(a)
			c, ok := n.clientMade(g, a, at, 0)
			if !ok && jsHelperName.MatchString(strings.TrimPrefix(a, "this.")) {
				c, ok = n.client(g, strings.TrimPrefix(a, "this."), at, strings.HasPrefix(a, "this."))
			}
			if !ok {
				return ""
			}
			return c.base
		})
	}
	return "", false
}

// inherited is a client a class has from the one it extends.
func (n *nodeScan) inherited(f *jsFile, name string, at int) (jsClient, bool) {
	if n.asking > 2 {
		return jsClient{}, false
	}
	if f.extends == nil {
		f.extends = [][]int{}
		if strings.Contains(f.text, " extends ") {
			for _, loc := range jsExtends.FindAllStringSubmatchIndex(f.text, -1) {
				f.extends = append(f.extends, append(loc, jsCloses(f.text, loc[1]-1)))
			}
		}
	}
	for _, loc := range f.extends {
		end := loc[len(loc)-1]
		if at < loc[0] || at > end {
			continue
		}
		parent, g := f.text[loc[2]:loc[3]], f
		if spec, ok := f.imports[parent]; ok {
			parent = f.original(parent)
			if g = n.files[n.module(f, spec)]; g != nil && !g.declares(parent) {
				g = n.declaring(g, parent, 0)
			}
		}
		if g == nil || !g.declares(parent) {
			return jsClient{}, false
		}
		class := regexp.MustCompile(`\bclass\s+` + regexp.QuoteMeta(parent) + `\b[^{;]*\{`).FindStringIndex(g.text)
		if class == nil || g == f && class[0] == loc[0] {
			return jsClient{}, false
		}
		n.asking++
		c, ok := n.client(g, name, jsCloses(g.text, class[1]-1), true)
		n.asking--
		if !ok {
			return jsClient{}, false
		}
		// What this class gives the constructor it extends.
		if s := jsSuper.FindStringIndex(f.text[loc[1]:min(end, len(f.text))]); s != nil {
			args, _ := callArgs(f.text, loc[1]+s[1], 12, jsString)
			for _, m := range g.makers(class[1]) {
				if m.class && m.name == parent {
					raw := c.raw
					if field, ok := strings.CutPrefix(raw, "this."); ok {
						raw = field
					}
					if v, isParam := n.argument(f, args, m.params, m.written, raw, loc[1]+s[0]); isParam {
						c.base = v
					}
				}
			}
		}
		return c, true
	}
	return jsClient{}, false
}

// declaring is the file an index hands a class on from.
func (n *nodeScan) declaring(g *jsFile, class string, depth int) *jsFile {
	if g == nil || depth > 3 {
		return nil
	}
	if g.declares(class) {
		return g
	}
	for _, m := range g.reExports() {
		if m[1] != "" {
			if _, ok := jsNames(m[1])[class]; !ok {
				continue
			}
		}
		if next := n.module(g, m[2]); next != "" && next != g.name {
			if h := n.declaring(n.files[next], class, depth+1); h != nil {
				return h
			}
		}
	}
	return nil
}

// exportedClient is the client a module exports under a name.
func (n *nodeScan) exportedClient(mod, name string, depth int) (jsClient, bool) {
	id := mod + "\x00" + name
	if c, ok := n.exports[id]; ok {
		return c, c.lib != ""
	}
	n.exports[id] = jsClient{} // modules that import each other
	c, ok := n.exportsClient(mod, name, depth)
	if !ok {
		c = jsClient{}
	}
	n.exports[id] = c
	return c, ok
}

func (n *nodeScan) exportsClient(mod, name string, depth int) (jsClient, bool) {
	g := n.files[mod]
	if g == nil || depth > 4 {
		return jsClient{}, false
	}
	if name == "" || name == "default" {
		for _, loc := range jsDefault.FindAllStringIndex(g.text, -1) {
			expr := initializer(g.text, loc[1])
			if c, ok := n.clientMade(g, expr, loc[1], 0); ok {
				return c, true
			}
			if jsHelperName.MatchString(expr) {
				if c, ok := n.client(g, expr, loc[1], false); ok && !c.library && !c.param {
					return c, true
				}
			}
		}
	} else if c, ok := n.client(g, g.exportedAs(name), len(g.text), false); ok && !c.library && !c.param {
		return c, true
	}
	for _, m := range g.reExports() {
		original := name
		if m[1] != "" {
			o, ok := jsNames(m[1])[name]
			if !ok {
				continue
			}
			original = o
		} else if name == "" || name == "default" {
			continue // export * leaves the default out
		}
		if next := n.module(g, m[2]); next != "" && next != mod {
			if c, ok := n.exportedClient(next, original, depth+1); ok {
				return c, true
			}
		}
	}
	return jsClient{}, false
}

// clientCalls reads the requests a file sends through its clients.
func (n *nodeScan) clientCalls(f *jsFile) {
	clients := n.clientsByName(f)
	done := map[int]bool{} // by where the arguments start
	send := func(c jsClient, loc []int) {
		if done[loc[1]] {
			return
		}
		done[loc[1]] = true
		verb := ""
		if loc[4] >= 0 {
			verb = strings.ToUpper(f.text[loc[4]:loc[5]])
		} else if c.lib == "angular" {
			return
		}
		args, _ := callArgs(f.text, loc[1], 2, jsString)
		n.request(f, args, verb, c.base, c.lib, loc[1]-1)
	}
	if strings.Contains(f.text, "this") {
		for _, loc := range jsFieldCall.FindAllStringSubmatchIndex(f.text, -1) {
			if c, ok := n.client(f, f.text[loc[2]:loc[3]], loc[0], true); ok {
				send(c, loc)
			}
		}
	}
	if len(clients) > 0 {
		for _, loc := range jsLibCall.FindAllStringSubmatchIndex(f.text, -1) {
			recv := f.text[loc[2]:loc[3]]
			if spec := f.imports[recv]; spec == "node-fetch" || spec == "cross-fetch" || spec == "isomorphic-fetch" {
				continue // read as fetch
			}
			c, ok := n.client(f, recv, loc[2], false)
			if !ok || strings.HasSuffix(strings.TrimRight(f.text[:loc[2]], " \t"), "new") {
				continue
			}
			send(c, loc)
		}
	}
	// Angular: this.http.get<User[]>(url)
	if strings.Contains(f.text, "HttpClient") {
		for _, loc := range jsThisHTTP.FindAllStringSubmatchIndex(f.text, -1) {
			if !done[loc[1]] {
				done[loc[1]] = true
				args, _ := callArgs(f.text, loc[1], 1, jsString)
				n.request(f, args, strings.ToUpper(f.text[loc[2]:loc[3]]), "", "angular", loc[1]-1)
			}
		}
	}
}
