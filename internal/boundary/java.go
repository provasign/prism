package boundary

import (
	"cmp"
	"regexp"
	"strings"
)

// Java finds HTTP boundaries in Java code:
//
//	serves  Spring MVC and WebFlux annotated controllers; JAX-RS resources
//	calls   Feign clients; Spring HTTP interface clients (@HttpExchange);
//	        RestTemplate calls; WebClient calls
//
// read returns a file's lines, nil when it cannot be read. Routes built at
// run time (functional routing, paths from configuration) are not found;
// what was seen and not understood is reported as a gap.
func Java(syms []Symbol, refs []Ref, read func(file string) []string) Result {
	var res Result
	x := &javaFiles{read: read, lines: map[string][]string{}, consts: map[string]map[string]string{}}
	x.learn(syms)
	byName := map[[2]string]*Symbol{} // file, qualified name
	for i := range syms {
		byName[[2]string{syms[i].File, syms[i].Qualified}] = &syms[i]
	}
	for i := range syms {
		s := &syms[i]
		if s.Kind != "method" || !strings.HasSuffix(s.File, ".java") {
			continue
		}
		javaAnnotated(x, s, byName[[2]string{s.File, s.Parent}], 0, &res)
	}
	for i := range syms {
		if s := &syms[i]; (s.Kind == "class" || s.Kind == "interface") && strings.HasSuffix(s.File, ".java") {
			javaInheritedMembers(x, s, &res)
		}
	}
	for _, r := range refs {
		if strings.HasSuffix(r.File, ".java") {
			javaCall(x, r, byName, &res)
		}
	}
	if refs != nil { // not for one file's routes
		for _, f := range x.addr.files {
			x.sourceCalls(f, x.within, &res)
		}
	}
	placeServices(&res, read)
	res.sort()
	return res
}

// javaFiles reads source files once and finds their string constants.
type javaFiles struct {
	read   func(string) []string
	lines  map[string][]string
	consts map[string]map[string]string
	config map[string]map[string]string // module directory -> its Spring settings
	values map[string]map[string]string // file -> what is injected into its Strings
	texts  map[string]string
	inFile map[string][]*Symbol // file -> its methods and constructors
	addr   *javaAddr
}

func (x *javaFiles) file(f string) []string {
	if l, ok := x.lines[f]; ok {
		return l
	}
	l := x.read(f)
	x.lines[f] = l
	return l
}

var javaConst = regexp.MustCompile(`\bString\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*"((?:[^"\\]|\\.)*)"\s*;`)

// constant resolves a String constant declared in the same file.
func (x *javaFiles) constant(f, name string) (string, bool) {
	c, ok := x.consts[f]
	if !ok {
		c = map[string]string{}
		for _, line := range x.file(f) {
			for _, m := range javaConst.FindAllStringSubmatch(line, -1) {
				c[m[1]] = m[2]
			}
		}
		x.consts[f] = c
	}
	full := name
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:] // Routes.BY_ID, when Routes is declared in this file
	}
	if v, ok := c[name]; ok {
		return v, ok
	}
	// One that is put together: String ONE = ROOT + "/{id}"
	if !c0(c, name) {
		re := regexp.MustCompile(`\bfinal\b[^;=]*\bString\s+` + regexp.QuoteMeta(name) + `\s*=\s*([^;]+);`)
		if m := re.FindStringSubmatch(x.text(f)); m != nil {
			c["\x00"+name] = "" // one made of itself has none
			if v, ok := x.strings(f, strings.Join(strings.Fields(m[1]), " ")); ok && len(v) == 1 {
				c[name] = v[0]
				return v[0], true
			}
		}
	}
	id := "\x00\x00" + full
	if _, none := c[id]; none {
		return "", false
	}
	v, ok := x.elsewhere(f, full)
	if !ok {
		c[id] = ""
	}
	return v, ok
}

// within is the innermost method that holds a line.
func (x *javaFiles) within(file string, line int) (best *Symbol) {
	for _, s := range x.inFile[file] {
		if s.Line <= line && line <= s.End && (best == nil || s.Line >= best.Line) {
			best = s
		}
	}
	return best
}

// c0 reports whether a constant is being, or was, put together.
func c0(c map[string]string, name string) bool { _, ok := c["\x00"+name]; return ok }

// annotation splits `GetMapping(path = "/x")` into its name and arguments.
func annotation(a string) (name, args string) {
	a = strings.TrimPrefix(strings.TrimSpace(a), "@")
	if i := strings.IndexByte(a, '('); i >= 0 && strings.HasSuffix(a, ")") {
		name, args = a[:i], a[i+1:len(a)-1]
	} else {
		name = a
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:] // written fully qualified
	}
	return strings.TrimSpace(name), args
}

// splitTop splits on sep outside quotes, braces and parentheses.
func splitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '{' || c == '(' || c == '[':
			depth++
		case c == '}' || c == ')' || c == ']':
			depth--
		case c == sep && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" || len(out) > 0 {
		out = append(out, rest)
	}
	return out
}

// attributes reads an annotation's arguments: "value" holds a positional one.
func attributes(args string) map[string]string {
	out := map[string]string{}
	for _, part := range splitTop(args, ',') {
		if part == "" {
			continue
		}
		if kv := splitTop(part, '='); len(kv) == 2 && javaIdent.MatchString(kv[0]) {
			out[kv[0]] = kv[1]
			continue
		}
		out["value"] = part
	}
	return out
}

var javaIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// strings evaluates an expression that names one or more strings: a
// literal, a constant of this file, a "+" of those, or an array of them.
// ok is false when a part is not known here.
func (x *javaFiles) strings(file, expr string) (out []string, ok bool) {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "{") && strings.HasSuffix(expr, "}") {
		for _, el := range splitTop(expr[1:len(expr)-1], ',') {
			if el == "" {
				continue
			}
			v, ok := x.strings(file, el)
			if !ok {
				return nil, false
			}
			out = append(out, v...)
		}
		return out, true
	}
	var b strings.Builder
	for _, term := range splitTop(expr, '+') {
		switch {
		case len(term) >= 2 && term[0] == '"' && term[len(term)-1] == '"':
			b.WriteString(unquote(term[1 : len(term)-1]))
		case javaIdent.MatchString(term):
			v, ok := x.constant(file, term)
			if !ok {
				return nil, false
			}
			b.WriteString(v)
		default:
			return nil, false
		}
	}
	return []string{b.String()}, true
}

func unquote(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\/`, `/`).Replace(s)
}

// Spring's mapping annotations and the method each one fixes.
var springMapping = map[string]string{
	"RequestMapping": "", "GetMapping": "GET", "PostMapping": "POST", "PutMapping": "PUT",
	"DeleteMapping": "DELETE", "PatchMapping": "PATCH",
	// HTTP interface clients (Spring 6).
	"HttpExchange": "", "GetExchange": "GET", "PostExchange": "POST", "PutExchange": "PUT",
	"DeleteExchange": "DELETE", "PatchExchange": "PATCH",
}

var jaxrsVerb = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true}

var requestMethod = regexp.MustCompile(`\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)

// mapping is one mapping annotation, read.
type mapping struct {
	name    string // the annotation's name
	paths   []string
	methods []string
	client  bool // an HTTP interface annotation
	ok      bool // false: a path it names is not known in this file
}

func (x *javaFiles) springMapping(file string, annotations []string) (m mapping, found bool) {
	for _, a := range annotations {
		name, args := annotation(a)
		fixed, is := springMapping[name]
		if !is {
			continue
		}
		at := attributes(args)
		m = mapping{name: name, ok: true, client: strings.HasSuffix(name, "Exchange")}
		expr := at["path"]
		if expr == "" {
			expr = at["value"]
		}
		if expr == "" {
			expr = at["url"] // HttpExchange
		}
		if expr != "" {
			m.paths, m.ok = x.strings(file, expr)
			for i := range m.paths {
				var known bool
				if m.paths[i], known = x.settings(file, m.paths[i]); !known {
					m.ok = false
				}
			}
		}
		if len(m.paths) == 0 {
			m.paths = []string{""}
		}
		switch {
		case fixed != "":
			m.methods = []string{fixed}
		case at["method"] != "":
			m.methods = requestMethod.FindAllString(at["method"], -1)
		}
		if len(m.methods) == 0 {
			m.methods = []string{"*"}
		}
		return m, true
	}
	return m, false
}

var springSetting = regexp.MustCompile(`\$\{([^{}:]+)(?::([^{}]*))?\}`)

// settings fills the "${name:default}" of a mapping's path in from the
// module's Spring configuration, else with the default: a generated
// controller is mapped at "${openapi.orders.base-path:/v2}". ok is false
// when one is not known here.
func (x *javaFiles) settings(file, path string) (string, bool) {
	for n := 0; n < 8 && strings.Contains(path, "${"); n++ { // a default may hold another
		loc := springSetting.FindStringSubmatchIndex(path)
		if loc == nil {
			return path, false
		}
		name, value := path[loc[2]:loc[3]], ""
		known := loc[4] >= 0
		if known {
			value = path[loc[4]:loc[5]]
		}
		if v, ok := x.moduleSettings(file)[strings.TrimSpace(name)]; ok {
			value, known = v, true
		}
		if !known {
			return path, false
		}
		path = path[:loc[0]] + value + path[loc[1]:]
	}
	return path, !strings.Contains(path, "${")
}

func (x *javaFiles) moduleSettings(file string) map[string]string {
	dir, ok := moduleOf(file)
	if !ok {
		return nil
	}
	if s, ok := x.config[dir]; ok {
		return s
	}
	if x.config == nil {
		x.config = map[string]map[string]string{}
	}
	x.config[dir] = springSettings(dir, x.read)
	return x.config[dir]
}

func isMapping(annotations []string) bool {
	for _, a := range annotations {
		name, args := annotation(a)
		if _, spring := springMapping[name]; spring || name == "Path" || jaxrsVerb[name] && args == "" {
			return true
		}
	}
	return false
}

// withInherited is s with the mapping it takes from a library's supertype,
// when it has none of its own: an annotation on the class or the method
// itself is the one a framework reads.
func withInherited(s *Symbol) *Symbol {
	if s == nil || len(s.Inherited) == 0 || isMapping(s.Annotations) {
		return s
	}
	for _, in := range s.Inherited {
		if in.Member == "" && isMapping(in.Annotations) {
			c := *s
			c.Annotations = append(append([]string{}, s.Annotations...), in.Annotations...)
			return &c
		}
	}
	return s
}

// answersRequests reports whether an implementation of a mapped Spring
// interface is a controller, and not a client or a service that has the
// interface's methods.
func answersRequests(class *Symbol) bool {
	if class == nil || class.Kind != "class" {
		return false
	}
	for _, a := range class.Annotations {
		if name, _ := annotation(a); strings.HasSuffix(name, "Controller") {
			return true
		}
	}
	return false
}

// javaInheritedMembers handles the mapped methods a type has from a
// library and does not write: every call of a Feign client that only
// extends the interface, and the default methods of a controller's.
func javaInheritedMembers(x *javaFiles, s *Symbol, res *Result) {
	client := s.Kind == "interface" && hasAnnotation(s, "FeignClient")
	if !client && !answersRequests(s) {
		return
	}
	for _, in := range s.Inherited {
		if in.Member == "" || !isMapping(in.Annotations) {
			continue
		}
		m := *s
		m.Kind, m.Name, m.Annotations, m.Inherited = "method", in.Member, in.Annotations, nil
		javaAnnotated(x, &m, s, x.declarationLine(s), res)
	}
}

// declarationLine is the line a declaration starts at, its annotations
// passed over.
func (x *javaFiles) declarationLine(s *Symbol) int {
	lines := x.file(s.File)
	depth := 0
	for n := s.Line; n >= 1 && n <= s.End && n <= len(lines); n++ {
		t := strings.TrimSpace(lines[n-1])
		if depth == 0 && t != "" && t[0] != '@' && !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "*") && !strings.HasPrefix(t, "/*") {
			return n
		}
		depth += strings.Count(t, "(") - strings.Count(t, ")") // an annotation over several lines
	}
	return s.Line
}

// javaAnnotated handles a method that carries a mapping annotation, or
// takes one from a library's interface: a served route, or a declared
// client call. at is the line to record, 0 for the annotation's.
func javaAnnotated(x *javaFiles, s, parent *Symbol, at int, res *Result) {
	own := s
	s, parent = withInherited(s), withInherited(parent)
	if s != own && (parent == nil || parent.Kind != "class" && !hasAnnotation(parent, "FeignClient")) {
		return // an interface that narrows the library's serves nothing
	}
	if jaxrs(x, s, parent, at, res) {
		return
	}
	m, found := x.springMapping(s.File, s.Annotations)
	if !found || s != own && !answersRequests(parent) && !(parent != nil && hasAnnotation(parent, "FeignClient")) {
		return
	}
	if !m.ok {
		res.Gaps = append(res.Gaps, Gap{s.File, s.Line, "the path of " + s.Qualified + " is not a literal or a constant of this file"})
		return
	}
	role, framework, target := Serves, "spring-mvc", ""
	line := at
	if line == 0 {
		line = x.annotationLine(s, m.name)
	}
	prefixes := []string{""}
	if parent != nil {
		if pm, ok := x.springMapping(s.File, parent.Annotations); ok {
			if !pm.ok {
				res.Gaps = append(res.Gaps, Gap{s.File, s.Line, "the path of " + parent.Qualified + " is not a literal or a constant of this file"})
				return
			}
			prefixes = pm.paths
			m.client = m.client || pm.client
		}
		for _, a := range parent.Annotations {
			if name, args := annotation(a); name == "FeignClient" {
				at := attributes(args)
				role, framework = Calls, "feign"
				for _, k := range []string{"name", "value", "contextId", "url"} {
					if v, ok := x.strings(s.File, at[k]); ok && len(v) == 1 && v[0] != "" {
						target = v[0]
						break
					}
				}
				if v, ok := x.strings(s.File, at["path"]); ok && len(v) == 1 {
					for i := range prefixes {
						prefixes[i] = joinPath(v[0], prefixes[i])
					}
				}
			}
		}
	}
	if m.client && role == Serves {
		role, framework = Calls, "spring-http-interface"
	}
	for _, prefix := range prefixes {
		for _, p := range m.paths {
			full := joinPath(prefix, p)
			tgt := target
			if role == Calls {
				if t, rest := SplitURL(full); t != "" {
					full = rest
					if tgt == "" {
						tgt = t
					}
				}
			}
			for _, method := range m.methods {
				res.Endpoints = append(res.Endpoints, Endpoint{Role: role, Method: method, Path: full, Key: Key(method, full),
					Target: tgt, Framework: framework, File: s.File, Line: line, From: s.Qualified, Symbol: s.Key})
			}
		}
	}
}

// jaxrs handles a JAX-RS resource method: a verb annotation, with @Path on
// the class, the method, or both.
func jaxrs(x *javaFiles, s, parent *Symbol, line int, res *Result) bool {
	verb, path, hasPath := "", "", false
	at := ""
	for _, a := range s.Annotations {
		name, args := annotation(a)
		switch {
		case jaxrsVerb[name] && args == "":
			verb = name
			if at == "" {
				at = name
			}
		case name == "Path":
			at = name
			v, ok := x.strings(s.File, attributes(args)["value"])
			if !ok || len(v) != 1 {
				res.Gaps = append(res.Gaps, Gap{s.File, s.Line, "the @Path of " + s.Qualified + " is not a literal or a constant of this file"})
				return true
			}
			path, hasPath = v[0], true
		}
	}
	if verb == "" {
		return false
	}
	prefix, classPath := "", false
	if parent != nil {
		for _, a := range parent.Annotations {
			if name, args := annotation(a); name == "Path" {
				v, ok := x.strings(s.File, attributes(args)["value"])
				if !ok || len(v) != 1 {
					res.Gaps = append(res.Gaps, Gap{s.File, s.Line, "the @Path of " + parent.Qualified + " is not a literal or a constant of this file"})
					return true
				}
				prefix, classPath = v[0], true
			}
		}
	}
	if !hasPath && !classPath {
		return false // a verb annotation of something else
	}
	full := joinPath(prefix, path)
	if line == 0 {
		line = x.annotationLine(s, at)
	}
	res.Endpoints = append(res.Endpoints, Endpoint{Role: Serves, Method: verb, Path: full, Key: Key(verb, full),
		Framework: "jax-rs", File: s.File, Line: line, From: s.Qualified, Symbol: s.Key})
	return true
}

// annotationLine is the line of s's annotation name: the line that says
// what the route is. A symbol's span starts at its first annotation.
func (x *javaFiles) annotationLine(s *Symbol, name string) int {
	lines := x.file(s.File)
	for n := s.Line; n >= 1 && n <= s.End && n <= len(lines); n++ {
		t := strings.TrimSpace(lines[n-1])
		if !strings.HasPrefix(t, "@") {
			continue
		}
		if got, _ := annotation(strings.SplitN(t[1:], "(", 2)[0]); got == name {
			return n
		}
	}
	return x.declarationLine(s) // the annotation is in a library
}

// RestTemplate methods and the HTTP method each one sends; "" is read from
// the call's HttpMethod argument.
var restTemplateMethod = map[string]string{
	"getForObject": "GET", "getForEntity": "GET", "headForHeaders": "HEAD",
	"postForObject": "POST", "postForEntity": "POST", "postForLocation": "POST",
	"put": "PUT", "delete": "DELETE", "patchForObject": "PATCH", "optionsForAllow": "OPTIONS",
	"exchange": "", "execute": "",
}

const (
	restTemplateKey = "jvm:org.springframework.web.client#RestTemplate."
	webClientURIKey = "jvm:org.springframework.web.reactive.function.client#WebClient.UriSpec.uri"
	restClientURI   = "jvm:org.springframework.web.client#RestClient.UriSpec.uri"
)

var (
	webClientVerb = regexp.MustCompile(`\.\s*(get|post|put|delete|patch|head|options)\s*\(\s*\)`)
	webClientBase = regexp.MustCompile(`(?:WebClient|RestClient)\s*\.\s*create\s*\(\s*("(?:[^"\\]|\\.)*"|[A-Za-z_][A-Za-z0-9_.]*)\s*\)|\.\s*(?:baseUrl|rootUri)\s*\(\s*("(?:[^"\\]|\\.)*"|[A-Za-z_][A-Za-z0-9_.]*(?:\(\s*(?:"[^"]*")?\s*\))?)\s*\)`)
	exchangeVerb  = regexp.MustCompile(`\.\s*(?:exchange|execute)\s*\(.*?,\s*([a-z]\w*)\s*,`)
	httpMethodArg = regexp.MustCompile(`HttpMethod\s*\.\s*(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)
)

// javaCall handles a resolved reference to an HTTP client method.
func javaCall(x *javaFiles, r Ref, byName map[[2]string]*Symbol, res *Result) {
	var method, framework, call string
	switch {
	case strings.HasPrefix(r.Key, restTemplateKey):
		call = r.Key[len(restTemplateKey):]
		m, ok := restTemplateMethod[call]
		if !ok {
			return
		}
		method, framework = m, "resttemplate"
	case r.Key == webClientURIKey:
		call, framework = "uri", "webclient"
	case r.Key == restClientURI:
		call, framework = "uri", "restclient"
	default:
		return
	}
	lines := x.file(r.File)
	if r.Line < 1 || r.Line > len(lines) {
		return
	}
	stmt := statement(lines, r.Line)
	arg, ok := firstArgument(stmt, call)
	if !ok {
		res.Gaps = append(res.Gaps, Gap{r.File, r.Line, "the call to " + call + " could not be read"})
		return
	}
	target, path, ok := x.address(r.File, arg, r.Line)
	if !ok || target != "" && !fixedSegment(NormalPath(path)) {
		e := Endpoint{Role: Calls, Method: cmp.Or(method, "*"), Framework: framework, File: r.File, Line: r.Line}
		if m := webClientVerb.FindStringSubmatch(stmt); m != nil && framework != "resttemplate" {
			e.Method = strings.ToUpper(m[1])
		} else if m := httpMethodArg.FindStringSubmatch(stmt); m != nil && method == "" {
			e.Method = m[1]
		}
		verb := ""
		if m := exchangeVerb.FindStringSubmatch(stmt); m != nil && e.Method == "*" {
			verb = m[1]
		}
		if calls, found := x.viaHelper(e, arg, verb, x.within, 0); found {
			res.Endpoints = append(res.Endpoints, calls...)
			return
		}
	}
	if !ok {
		res.Gaps = append(res.Gaps, Gap{r.File, r.Line, "the URL of the " + framework + " call is built at run time"})
		return
	}
	if framework != "resttemplate" {
		if m := webClientVerb.FindStringSubmatch(stmt); m != nil {
			method = strings.ToUpper(m[1])
		}
	} else if method == "" {
		if m := httpMethodArg.FindStringSubmatch(stmt); m != nil {
			method = m[1]
		}
	}
	if target == "" {
		kind := map[string]string{"resttemplate": "RestTemplate", "webclient": "WebClient", "restclient": "RestClient"}[framework]
		recv := javaReceiver
		if framework == "resttemplate" {
			recv = regexp.MustCompile(`(\w+)\s*\.\s*` + call + `\s*\(`)
		}
		name := ""
		if m := recv.FindStringSubmatch(stmt); m != nil {
			name = m[1]
		}
		if base := x.receiverBase(r.File, name, kind); base != "" {
			var under string
			target, under = SplitURL(base)
			path = joinPath(strings.TrimRight(under, "/"), path)
		}
	}
	e := Endpoint{Role: Calls, Method: method, Path: path, Key: Key(method, path), Target: target, Framework: framework,
		File: r.File, Line: r.Line, From: r.From}
	if s := byName[[2]string{r.File, r.From}]; s != nil {
		e.Symbol = s.Key
	}
	if e.Method == "" {
		e.Method = "*"
	}
	res.Endpoints = append(res.Endpoints, e)
}

// statement returns the source from the start of line up to the end of the
// statement it begins or belongs to, joined: a fluent call is often split
// over lines. At most twelve lines, back to the line that starts it.
func statement(lines []string, line int) string {
	start := line
	for start > 1 && line-start < 6 {
		prev := uncommented(lines[start-2])
		if prev == "" || strings.HasSuffix(prev, ";") || strings.HasSuffix(prev, "{") || strings.HasSuffix(prev, "}") {
			break
		}
		start--
	}
	var b strings.Builder
	for i := start; i <= len(lines) && i < start+12; i++ {
		t := uncommented(lines[i-1])
		b.WriteString(t)
		b.WriteByte(' ')
		if i >= line && strings.HasSuffix(t, ";") {
			break
		}
	}
	return b.String()
}

// uncommented is a line without a comment that ends it.
func uncommented(line string) string {
	for i := 0; ; {
		j := strings.Index(line[i:], "//")
		if j < 0 {
			return strings.TrimSpace(line)
		}
		if i += j; strings.Count(strings.ReplaceAll(line[:i], `\"`, ""), `"`)%2 == 0 {
			return strings.TrimSpace(line[:i])
		}
		i += 2 // inside a string: "http://"
	}
}

// firstArgument returns the first argument of the call to name in stmt.
func firstArgument(stmt, name string) (string, bool) {
	re := regexp.MustCompile(`\.\s*` + regexp.QuoteMeta(name) + `\s*\(`)
	loc := re.FindStringIndex(stmt)
	if loc == nil {
		return "", false
	}
	rest := stmt[loc[1]:]
	depth, inStr := 0, false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		switch {
		case inStr:
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '(' || c == '{' || c == '[':
			depth++
		case c == ')' || c == '}' || c == ']':
			if depth == 0 {
				return strings.TrimSpace(rest[:i]), rest[:i] != ""
			}
			depth--
		case c == ',' && depth == 0:
			return strings.TrimSpace(rest[:i]), true
		}
	}
	return "", false
}

// url reads a URL expression: literals and constants are taken as written;
// a leading variable names the target ("${baseUrl}"); a variable later in
// the path stands for one path variable.
func (x *javaFiles) url(file, expr string) (target, path string, ok bool) {
	terms := splitTop(expr, '+')
	if len(terms) == 0 {
		return "", "", false
	}
	var b strings.Builder
	literal, given := false, false // given: a setting, or what a field is handed
	for i, term := range terms {
		switch {
		case len(term) >= 2 && term[0] == '"' && term[len(term)-1] == '"':
			b.WriteString(unquote(term[1 : len(term)-1]))
			literal = true
		case javaIdent.MatchString(term):
			if v, ok := x.constant(file, term); ok {
				b.WriteString(v)
				literal = true
			} else if i == 0 {
				v, read := x.injected(file, term)
				if !read {
					v, read = x.handed(file, term)
				}
				literal, given = literal || read && !strings.HasSuffix(v, "}"), read
				if !read {
					v = "${" + term + "}"
				}
				b.WriteString(v)
			} else {
				b.WriteString("{}")
			}
		default:
			if i == 0 {
				v, read := x.setting(file, term)
				if !read {
					return "", "", false
				}
				b.WriteString(v)
				literal, given = !strings.HasSuffix(v, "}"), true
				continue
			}
			b.WriteString("{}")
		}
	}
	if !literal && !given {
		return "", "", false // only variables: nothing here says where it goes
	}
	target, path = SplitURL(b.String())
	if path == "" {
		path = "/"
	}
	return target, path, true
}

// local is the expression a variable was given where it is used:
//
//	String uri = balancesUri + "/" + account;
//	restTemplate.exchange(uri, HttpMethod.GET, …)
func (x *javaFiles) local(file, expr string, line int) string {
	expr = strings.TrimSpace(expr)
	for step := 0; step < 3 && javaIdent.MatchString(expr) && !strings.Contains(expr, "."); step++ {
		re := regexp.MustCompile(`\b(?:String|URI|var)\s+` + regexp.QuoteMeta(expr) + `\s*=\s*(.*)$`)
		lines, found := x.file(file), ""
		for n := min(line-1, len(lines)); n >= 1 && n > line-40; n-- {
			if m := re.FindStringSubmatch(lines[n-1]); m != nil {
				var b strings.Builder
				b.WriteString(m[1])
				for k := n; k < len(lines) && k < n+6 && !strings.Contains(b.String(), ";"); k++ {
					b.WriteString(" " + strings.TrimSpace(lines[k]))
				}
				found, _, _ = strings.Cut(b.String(), ";")
				line = n
				break
			}
		}
		if found == "" {
			return expr
		}
		expr = strings.TrimSpace(found)
	}
	if m := javaURICreate.FindStringSubmatch(expr); m != nil {
		return m[1]
	}
	return expr
}

var javaURICreate = regexp.MustCompile(`^(?:URI\s*\.\s*create|new\s+URI)\s*\((.*)\)$`)

var (
	javaValue  = regexp.MustCompile(`@Value\s*\(\s*"((?:[^"\\]|\\.)*)"\s*\)\s*(?:(?:private|protected|public|final|static)\s+)*String\s+(\w+)`)
	javaTaken  = regexp.MustCompile(`\b(?:this\s*\.\s*)?(\w+)\s*=\s*(\w+)\s*;`)
	javaGetEnv = regexp.MustCompile(`\bString\s+(\w+)\s*=\s*(?:System\s*\.\s*getenv|(?:\w+\s*\.\s*)*getProperty)\s*\(\s*"([\w.-]+)"`)
)

// injected is what Spring, or the environment, puts in a String of a file,
// with the settings it holds: "http://${ORDERS_ADDR}/orders" of
// @Value("http://${ORDERS_ADDR}/orders") String ordersUri, also when a
// constructor hands it on to a field.
func (x *javaFiles) injected(file, name string) (string, bool) {
	name = name[strings.LastIndexByte(name, '.')+1:]
	if x.values == nil {
		x.values = map[string]map[string]string{}
	}
	held, ok := x.values[file]
	if !ok {
		held = map[string]string{}
		text := strings.Join(x.file(file), "\n")
		for _, m := range javaValue.FindAllStringSubmatch(text, -1) {
			v := unquote(m[1])
			// "${orders.url:http://localhost:8080}/api": see localURL.
			v = springSetting.ReplaceAllStringFunc(v, func(p string) string {
				s := springSetting.FindStringSubmatch(p)
				switch {
				case s[2] == "":
					return "${" + s[1] + "}"
				case localURL(s[2]):
					return settingAt(s[1], s[2])
				}
				return s[2]
			})
			held[m[2]] = v
		}
		for _, m := range javaGetEnv.FindAllStringSubmatch(text, -1) {
			held[m[1]] = "${" + m[2] + "}"
		}
		if len(held) > 0 {
			for _, m := range javaTaken.FindAllStringSubmatch(text, -1) {
				if v, ok := held[m[2]]; ok && held[m[1]] == "" {
					held[m[1]] = v
				}
			}
		}
		x.values[file] = held
	}
	v, ok := held[name]
	return v, ok
}

// clientBase is the base URL of the file's WebClient or RestClient, when
// the file sets exactly one.
func (x *javaFiles) clientBase(file string) string {
	found := map[string]bool{}
	for _, m := range webClientBase.FindAllStringSubmatch(strings.Join(x.file(file), "\n"), -1) {
		expr := m[1]
		if expr == "" {
			expr = m[2]
		}
		if t, p, ok := x.url(file, x.local(file, expr, len(x.file(file)))); ok && t != "" {
			if !strings.HasPrefix(t, "${") {
				t = "http://" + t
			}
			found[t+strings.TrimRight(p, "/")] = true
		}
	}
	if len(found) != 1 {
		return ""
	}
	for t := range found {
		return t
	}
	return ""
}
