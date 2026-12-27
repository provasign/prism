package boundary

import (
	"regexp"
	"slices"
	"strings"
)

// An address is often put together away from the call that uses it:
//
//	rest.exchange(params.draftURL(id), PUT, …)
//	String draftURL(String id) { return draftHost + "/drafts/" + encode(id); }
//	UriBuilder.fromPath(config.getOrdersUrl()).path(format("/v1/orders/%s", id))
//
// javaAt evaluates such an expression where it stands. What is not known is
// "{}", and an expression of which nothing is known is "".
type javaAt struct {
	file string
	// from and to are the offsets a local variable of the code may be
	// declared between; from is 0 outside a method that is being followed.
	from, to int
	bound    map[string]string // the parameters of that method
}

const javaDeep = 7 // expressions inside one another

var (
	javaFormat   = regexp.MustCompile(`^(?:String\s*\.\s*)?format\s*\(`)
	javaCallOf   = regexp.MustCompile(`^(?:(?:this\s*\.\s*)?(\w+)\s*\.\s*)?(\w+)\s*\(`)
	javaMakeURI  = regexp.MustCompile(`^(?:(?:URI|HttpUrl)\s*\.\s*(?:create|parse|get)|new\s+(?:URI|URL|URIBuilder|GenericUrl))\s*\(`)
	javaBuilder  = regexp.MustCompile(`^(?:\w*UriComponentsBuilder|UriBuilder|HttpUrl)\s*\.\s*(?:fromHttpUrl|fromUriString|fromPath|fromUri|parse|get)\s*\(`)
	javaLink     = regexp.MustCompile(`^\s*\.\s*(\w+)\s*\(`)
	javaHole     = regexp.MustCompile(`%(?:\d+\$)?[sd]`)
	javaReturn   = regexp.MustCompile(`\breturn\s+([^;]+);`)
	javaWordOnly = regexp.MustCompile(`^\w+$`)
)

func joinURL(base, more string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(more, "/")
}

// eval evaluates an expression.
func (x *javaFiles) eval(c javaAt, expr string, depth int) string {
	expr = strings.TrimSpace(expr)
	if depth > javaDeep || expr == "" {
		return ""
	}
	terms := splitTop(expr, '+')
	if len(terms) > 1 {
		var b strings.Builder
		known := false
		for i, term := range terms {
			v := x.eval(c, term, depth+1)
			known = known || v != "" && v != "{}"
			if v == "" {
				if v = "{}"; i == 0 && javaIdent.MatchString(term) {
					v = "${" + term + "}"
				}
			}
			b.WriteString(v)
		}
		if !known {
			return ""
		}
		return b.String()
	}
	switch {
	case len(expr) >= 2 && expr[0] == '"' && expr[len(expr)-1] == '"':
		return unquote(expr[1 : len(expr)-1])
	case javaIdent.MatchString(expr):
		return x.evalName(c, expr, depth)
	case strings.HasPrefix(expr, "("):
		if args, end := javaArgs(expr, 1); len(args) == 1 {
			if end == len(expr)-1 {
				return x.eval(c, args[0], depth+1)
			}
			return x.eval(c, expr[end+1:], depth+1) // a cast
		}
		return ""
	}
	if m := javaFormat.FindStringIndex(expr); m != nil {
		args, _ := javaArgs(expr, m[1])
		if len(args) == 0 {
			return ""
		}
		f := x.eval(c, args[0], depth+1)
		i := 0
		return javaHole.ReplaceAllStringFunc(f, func(string) string {
			i++
			if i >= len(args) {
				return "{}"
			}
			if v := x.eval(c, args[i], depth+1); v != "" {
				return v
			}
			if i == 1 && strings.HasPrefix(f, "%") && javaIdent.MatchString(args[i]) {
				return "${" + args[i] + "}"
			}
			return "{}"
		})
	}
	for _, re := range []*regexp.Regexp{javaMakeURI, javaBuilder} {
		if m := re.FindStringIndex(expr); m != nil {
			args, end := javaArgs(expr, m[1])
			if len(args) == 0 {
				return ""
			}
			return x.links(c, x.eval(c, args[0], depth+1), expr[min(end+1, len(expr)):], depth)
		}
	}
	if m := javaCallOf.FindStringSubmatchIndex(expr); m != nil {
		recv := ""
		if m[2] >= 0 {
			recv = expr[m[2]:m[3]]
		}
		args, end := javaArgs(expr, m[1])
		rest := expr[min(end+1, len(expr)):]
		name := expr[m[4]:m[5]]
		if v, ok := x.evalCall(c, recv, name, args, depth); ok {
			if v == "" { // resolve("orders.url"), whose own code says no more
				v, _ = x.setting(c.file, strings.TrimSpace(expr[:min(end+1, len(expr))]))
			}
			return x.links(c, v, rest, depth)
		}
		if recv != "" { // builder.path("/x").toString(), url.trim()
			if v := x.evalName(c, recv, depth); v != "" {
				return x.links(c, v, expr[m[3]:], depth)
			}
		}
	}
	if v, ok := x.setting(c.file, expr); ok {
		return v
	}
	// props.getProperty(key), where the caller says which.
	if m := javaGetter.FindStringSubmatch(expr); m != nil {
		if v := c.bound[m[1]]; javaKey.MatchString(v) && (strings.Contains(v, ".") || x.ofSettings(c.file, expr)) {
			return "${" + v + "}"
		}
	}
	return ""
}

// links applies what is called on an address: more of its path, or what
// leaves it as it is. "" when it is something else.
func (x *javaFiles) links(c javaAt, v, rest string, depth int) string {
	for v != "" && strings.TrimSpace(rest) != "" {
		m := javaLink.FindStringSubmatchIndex(rest)
		if m == nil {
			return ""
		}
		args, end := javaArgs(rest, m[1])
		switch rest[m[2]:m[3]] {
		case "path", "pathSegment", "addPathSegment", "addPathSegments", "appendPath", "resolve":
			for _, a := range args {
				p := x.eval(c, a, depth+1)
				if p == "" {
					p = "{}"
				}
				v = joinURL(v, p)
			}
		case "toString", "toUriString", "toUri", "build", "encode", "buildAndExpand", "trim", "strip", "queryParam", "queryParams", "queryParamIfPresent",
			"addQueryParameter", "addParameter", "newBuilder", "toURL", "toASCIIString", "buildFromEncoded", "url", "uri", "expand", "fragment", "query",
			"replaceQuery", "setParameter", "replaceQueryParam", "formatted", "cloneBuilder", "normalize", "fromCurrentRequest", "scheme":
		case "concat":
			if len(args) != 1 {
				return ""
			}
			p := x.eval(c, args[0], depth+1)
			if p == "" {
				p = "{}"
			}
			v += p
		case "replace":
			// url.replace("uid", id); of "{id}" it is a variable already.
			if len(args) == 2 {
				old, by := x.eval(c, args[0], depth+1), x.eval(c, args[1], depth+1)
				if by == "" && strings.TrimSpace(args[1]) != `""` {
					by = "{}"
				}
				if len(old) > 1 && !strings.Contains(old, "{") {
					v = strings.ReplaceAll(v, old, by)
				}
			}
		case "replaceAll", "replaceFirst":
		default:
			return ""
		}
		rest = rest[min(end+1, len(rest)):]
	}
	return v
}

// evalName evaluates a variable, a field or a constant.
func (x *javaFiles) evalName(c javaAt, name string, depth int) string {
	name = strings.TrimPrefix(name, "this.")
	if v, ok := c.bound[name]; ok {
		return v
	}
	if javaWordOnly.MatchString(name) && depth < javaDeep {
		text := x.text(c.file)
		to := min(c.to, len(text))
		from := c.from
		if from == 0 {
			from = max(0, to-4000)
		}
		re := regexp.MustCompile(`(?:^|[\s(;{])(?:final\s+)?(?:String|URI|URL|var|UriBuilder|UriComponentsBuilder|URIBuilder|HttpUrl)\s+` + regexp.QuoteMeta(name) + `\s*=\s*`)
		if all := re.FindAllStringIndex(text[from:to], -1); len(all) > 0 {
			at := from + all[len(all)-1][0]
			// The end of a method between the two: another one's variable.
			if c.from > 0 || !strings.Contains(text[at:to], "\n    }\n") && !strings.Contains(text[at:to], "\n\t}\n") {
				start := from + all[len(all)-1][1]
				if end := strings.IndexByte(text[start:], ';'); end >= 0 {
					in := c
					in.to = at
					return x.eval(in, strings.Join(strings.Fields(text[start:start+end]), " "), depth+1)
				}
			}
		}
	}
	if v, ok := x.constant(c.file, name); ok {
		return v
	}
	if v, ok := x.injected(c.file, name); ok {
		return v
	}
	if v, ok := x.handed(c.file, name); ok {
		return v
	}
	return x.assigned(c.file, name, depth)
}

// assigned is what a field is set to, when one place sets it:
//
//	this.ordersUrl = config.getOrdersUrl();
func (x *javaFiles) assigned(file, name string, depth int) string {
	if depth > javaDeep-2 || x.addr == nil {
		return ""
	}
	id := "=" + file + "\x00" + name
	if v, ok := x.addr.handed[id]; ok {
		return v
	}
	x.addr.handed[id] = "" // one that is made of itself has none
	v := x.assignedOnce(file, name, depth)
	x.addr.handed[id] = v
	return v
}

func (x *javaFiles) assignedOnce(file, name string, depth int) string {
	text := x.text(file)
	var all [][]int
	for _, m := range regexp.MustCompile(`(?:\b(?:this|[A-Z]\w*)\s*\.\s*|[\n{;]\s*)`+regexp.QuoteMeta(name)+`\s*=\s*([^=;][^;]*);`).FindAllStringSubmatchIndex(text, -1) {
		if to := strings.TrimSpace(text[m[2]:m[3]]); to != "null" && to != `""` {
			all = append(all, m)
		}
	}
	if len(all) != 1 {
		return ""
	}
	expr := strings.Join(strings.Fields(text[all[0][2]:all[0][3]]), " ")
	if expr == name {
		return ""
	}
	return x.eval(javaAt{file: file, to: all[0][0]}, expr, depth+2)
}

// javaDecl is a method as declared.
type javaDecl struct {
	file       string
	params     []string // their names
	open, stop int      // its body
}

// javaParams splits the parameters of a declaration: Map<K, V> m is one.
func javaParams(text string, i int) ([]string, int) {
	parts, end := javaArgs(text, i)
	var out []string
	open := 0
	for _, p := range parts {
		if open > 0 {
			out[len(out)-1] += ", " + p
		} else {
			out = append(out, p)
		}
		open += strings.Count(p, "<") - strings.Count(p, ">")
	}
	return out, end
}

// methodsNamed are the methods of a file with a name and so many
// parameters.
func (x *javaFiles) methodsNamed(file, name string, n int) []javaDecl {
	text := x.text(file)
	var out []javaDecl
	for _, loc := range regexp.MustCompile(`[\w>\]]\s+`+regexp.QuoteMeta(name)+`\s*\(`).FindAllStringIndex(text, -1) {
		params, end := javaParams(text, loc[1])
		if len(params) == 1 && params[0] == "" {
			params = nil
		}
		if len(params) != n || end >= len(text) {
			continue
		}
		after := text[end+1:]
		open := strings.IndexByte(after, '{')
		if open < 0 {
			continue
		}
		if between := strings.TrimSpace(after[:open]); between != "" && !strings.HasPrefix(between, "throws") || strings.Contains(after[:open], ";") {
			continue
		}
		_, stop := javaArgs(text, end+1+open+1)
		d := javaDecl{file: file, open: end + 1 + open + 1, stop: min(stop, len(text))}
		for _, p := range params {
			name := "" // send(String a, ) is being typed
			if f := strings.Fields(p); len(f) > 0 {
				name = f[len(f)-1]
			}
			d.params = append(d.params, name)
		}
		out = append(out, d)
	}
	return out
}

// classOf is the file of the class a receiver is of: "" receiver, the
// class itself; a class's name; a field, parameter or variable.
func (x *javaFiles) classOf(file, recv string) string {
	if recv == "" || recv == "this" {
		return file
	}
	if x.addr == nil {
		return ""
	}
	typ := recv
	if len(x.addr.classes[recv]) == 0 {
		m := regexp.MustCompile(`\b([A-Z]\w*)(?:<[^;()]*>)?\s+` + regexp.QuoteMeta(recv) + `\s*[;=,)]`).FindStringSubmatch(x.text(file))
		if m == nil {
			return ""
		}
		typ = m[1]
	}
	if files := x.addr.classes[typ]; len(files) == 1 {
		return files[0]
	}
	return ""
}

// evalCall evaluates a call of one of the repository's own methods. ok is
// false for one that is not, or only gives a field nothing is known of:
// the setting's name is then the getter's.
func (x *javaFiles) evalCall(c javaAt, recv, name string, args []string, depth int) (string, bool) {
	file := x.classOf(c.file, recv)
	if file == "" || depth >= javaDeep {
		return "", false
	}
	if len(args) == 1 && args[0] == "" {
		args = nil
	}
	decls := x.methodsNamed(file, name, len(args))
	if len(decls) != 1 {
		return "", false
	}
	d := decls[0]
	in := javaAt{file: d.file, from: d.open, to: d.stop, bound: map[string]string{}}
	for i, p := range d.params {
		v := x.eval(c, args[i], depth+1)
		if v == "" {
			v = "{}"
		}
		in.bound[p] = v
	}
	val := ""
	returns := javaReturn.FindAllStringSubmatchIndex(x.text(d.file)[d.open:d.stop], -1)
	for _, r := range returns {
		at := in
		at.to = d.open + r[0]
		expr := strings.Join(strings.Fields(x.text(d.file)[d.open+r[2]:d.open+r[3]]), " ")
		v := x.eval(at, expr, depth+1)
		if v == "" && len(returns) == 1 && javaIdent.MatchString(expr) {
			return "", false
		}
		if v == "" || v == "{}" || val != "" && v != val {
			return "", true
		}
		val = v
	}
	return val, len(returns) > 0
}

// built is the URL of a request whose expression stands at a line.
func (x *javaFiles) built(file, expr string, line int) (target, path string, ok bool) {
	return x.builtAt(javaAt{file: file, to: x.offset(file, line+1)}, expr)
}

func (x *javaFiles) builtAt(c javaAt, expr string) (target, path string, ok bool) {
	v := x.eval(c, strings.Join(strings.Fields(expr), " "), 0)
	if i := strings.Index(v, "://"); i >= 0 {
		host, rest, _ := strings.Cut(v[i+3:], "/")
		switch {
		case host == "{}" && c.bound != nil:
			v = "/" + rest // "https://" + host + path: the path is known
		case strings.Contains(host, "{}"):
			return "", "", false
		}
	}
	v = strings.TrimPrefix(v, "{}")
	target, path = SplitURL(v)
	if target == "" && !fixedSegment(NormalPath(path)) {
		return "", "", false
	}
	if path == "" {
		path = "/"
	}
	return target, path, true
}

// offset is where a line starts in a file's text.
func (x *javaFiles) offset(file string, line int) int {
	text := x.text(file)
	at := 0
	for n := 1; n < line; n++ {
		i := strings.IndexByte(text[at:], '\n')
		if i < 0 {
			return len(text)
		}
		at += i + 1
	}
	return at
}

// address is the URL of a request: as written there, or put together
// elsewhere.
func (x *javaFiles) address(file, expr string, line int) (target, path string, ok bool) {
	if target, path, ok = x.built(file, expr, line); ok {
		return target, path, ok
	}
	return x.url(file, x.local(file, expr, line))
}

// wholeURL reports whether every one of some calls says where it goes.
func (x *javaFiles) wholeURL(calls []Endpoint) bool {
	return !slices.ContainsFunc(calls, func(e Endpoint) bool { return e.Target == "" })
}

// viaHelper reads a request whose URL is a parameter of the method around
// it, the application's own way of sending one:
//
//	static String post(String url, String body) { … new HttpPost(url) … }
//
// or the end of it: baseUrl + path. Each call of that method is a request,
// to the URL its arguments make.
//
// verb is the expression the request's method is, when it is not written
// there: a parameter as well.
func (x *javaFiles) viaHelper(e Endpoint, expr, verb string, enclosing func(file string, line int) *Symbol, depth int) (out []Endpoint, ok bool) {
	in, decl := x.helperOf(e, enclosing)
	if decl == nil || depth > 2 {
		return nil, false
	}
	// The end of the statement, so that a variable it uses is seen.
	inside := javaAt{file: e.File, from: decl.open, to: x.offset(e.File, e.Line+1)}
	inside.bound = map[string]string{}
	for i, p := range decl.params {
		inside.bound[p] = "/\x01" + itoa(i) + "\x01"
	}
	shape := x.eval(inside, strings.Join(strings.Fields(expr), " "), 0)
	if !strings.Contains(shape, "\x01") {
		return nil, false
	}
	x.callsOf(e, in, decl, enclosing, func(f string, line int, args []string, from *Symbol) {
		got := e
		got.File, got.Line, got.From, got.Symbol = f, line, from.Qualified, from.Key
		more := "" // the method, as this caller has it from its own
		if i := slices.Index(decl.params, verb); i >= 0 {
			if v, ok := x.verb(f, args[i]); ok {
				got.Method = v
			} else {
				more = args[i]
			}
		}
		given := inside
		given.bound = map[string]string{}
		for i, p := range decl.params {
			v := ""
			if strings.Contains(shape, "\x01"+itoa(i)+"\x01") {
				v = x.eval(javaAt{file: f, to: x.offset(f, line+1)}, args[i], 0)
			}
			if v == "" {
				v = "{}"
			}
			given.bound[p] = v
		}
		target, p, read := x.builtAt(given, expr)
		if !read || !fixedSegment(NormalPath(p)) {
			// It hands on what it is given itself.
			for i, a := range args {
				if !javaIdent.MatchString(a) || !strings.Contains(shape, "\x01"+itoa(i)+"\x01") {
					continue
				}
				if more, ok := x.viaHelper(got, a, more, enclosing, depth+1); ok && x.wholeURL(more) {
					out = append(out, more...)
					return
				}
			}
			if !read {
				return
			}
		}
		got.Target, got.Path, got.Key = target, p, Key(got.Method, p)
		out = append(out, got)
	})
	return out, len(out) > 0
}

var javaVerbName = regexp.MustCompile(`^(?:"(\w+)"|(?:\w+\s*\.\s*)*(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)(?:\s*\.\s*(?:name|toString)\s*\(\s*\))?)$`)

// verb reads an expression as an HTTP method: "POST", HttpMethod.POST, or
// a constant that is one.
func (x *javaFiles) verb(file, expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	if m := javaVerbName.FindStringSubmatch(expr); m != nil {
		v := strings.ToUpper(m[1] + m[2])
		return v, httpVerb(v)
	}
	if v, ok := x.strings(file, expr); ok && len(v) == 1 {
		return strings.ToUpper(v[0]), httpVerb(strings.ToUpper(v[0]))
	}
	return "", false
}

// verbsGiven are the methods the callers of the method around a request
// give it, when the request's own is that parameter.
func (x *javaFiles) verbsGiven(e Endpoint, verb string, enclosing func(file string, line int) *Symbol) []string {
	in, decl := x.helperOf(e, enclosing)
	if decl == nil {
		return nil
	}
	i := slices.Index(decl.params, verb)
	if i < 0 {
		return nil
	}
	var out []string
	x.callsOf(e, in, decl, enclosing, func(f string, _ int, args []string, _ *Symbol) {
		if v, ok := x.verb(f, args[i]); ok && !slices.Contains(out, v) {
			out = append(out, v)
		}
	})
	slices.Sort(out)
	return out
}

// helperOf is the method around a request, when it takes parameters.
func (x *javaFiles) helperOf(e Endpoint, enclosing func(file string, line int) *Symbol) (*Symbol, *javaDecl) {
	in := enclosing(e.File, e.Line)
	if in == nil || in.Kind != "method" || x.addr == nil {
		return nil, nil
	}
	at := x.offset(e.File, e.Line)
	text := x.text(e.File)
	var decl *javaDecl
	head := regexp.MustCompile(`[\w>\]]\s+` + regexp.QuoteMeta(in.Name) + `\s*\(`)
	for _, loc := range head.FindAllStringIndex(text[:min(at, len(text))], -1) {
		params, _ := javaParams(text, loc[1])
		for _, d := range x.methodsNamed(e.File, in.Name, len(params)) {
			if d.open <= at && at <= d.stop {
				decl = &d
			}
		}
	}
	if decl == nil || len(decl.params) == 0 {
		return nil, nil
	}
	return in, decl
}

// callsOf visits the calls of a method that sends a request.
func (x *javaFiles) callsOf(e Endpoint, in *Symbol, decl *javaDecl, enclosing func(file string, line int) *Symbol, visit func(file string, line int, args []string, from *Symbol)) {
	call := regexp.MustCompile(`(?:(\w+)\s*(?:\(\s*\))?\s*\.\s*)?\b` + regexp.QuoteMeta(in.Name) + `\s*\(`)
	for _, f := range x.addr.files {
		src := x.text(f)
		if !strings.Contains(src, in.Name) {
			continue
		}
		for _, loc := range call.FindAllStringSubmatchIndex(src, -1) {
			recv := ""
			if loc[2] >= 0 {
				recv = src[loc[2]:loc[3]]
			}
			args, _ := javaArgs(src, loc[1])
			if len(args) != len(decl.params) || x.classOf(f, recv) != e.File {
				continue
			}
			line := 1 + strings.Count(src[:loc[0]], "\n")
			from := enclosing(f, line)
			if from == nil || from.Key == in.Key && f == e.File || f == e.File && from.Name == in.Name && from.Line == line {
				continue
			}
			visit(f, line, args, from)
		}
	}
}
