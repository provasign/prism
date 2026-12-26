package boundary

import (
	"maps"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Node (JavaScript and TypeScript), read from the source.
//
//	serves  Express, Fastify, Koa router, Hono   app.get("/x", handler), router.post(…), fastify.route({…}),
//	                                             under the prefix the router is mounted at:
//	                                             app.use("/api", router), register(plugin, {prefix})
//	        NestJS                               @Controller("cats") with @Get(":id") on its methods
//	calls   fetch, axios, got, ky, superagent, request, needle, Angular's HttpClient,
//	        jQuery's $.ajax, $.get, $.post, $.getJSON
//
// A call's URL is read from a literal, a template literal, a
// concatenation, or a name that holds one: a variable of the file, a
// property of a configuration module it imports, an options object.
// process.env.ORDERS_URL is the target "${ORDERS_URL}".
//
// A package that serves routes is named after its package.json.

var (
	jsRoute      = regexp.MustCompile(`\b(\w+)\s*\.\s*(get|post|put|delete|patch|all|head|options)\s*\(\s*(['"` + "`" + `A-Za-z_$])`)
	jsServerNew  = regexp.MustCompile(`\b(\w+)\s*=\s*(?:await\s+)?(?:new\s+)?(?:express\s*\(|require\s*\(\s*['"](?:express|fastify)['"]\s*\)\s*\(|express\.Router\s*\(|Router\s*\(|[Ff]astify\s*\(|Hono\s*\(|KoaRouter\s*\(|Koa\s*(?:<[^()]*>)?\s*\(|restify\.createServer\s*\()`)
	jsServerArg  = regexp.MustCompile(`\(\s*(fastify|app|router|server|instance)\s*(?:[,):]|$)`)
	jsRouteObj   = regexp.MustCompile(`\b(\w+)\s*\.\s*route\s*\(\s*\{`)
	jsRouteChain = regexp.MustCompile(`\b(\w+)\s*\.\s*route\s*\(\s*(['"` + "`" + `])`)
	jsChained    = regexp.MustCompile(`^\)\s*\.\s*(get|post|put|delete|patch|all|head|options|use|param)\s*\(`)
	jsChainVerb  = regexp.MustCompile(`\.\s*(get|post|put|delete|patch|all)\s*\(`)
	jsRequire    = regexp.MustCompile(`(?:\b(?:const|let|var)\s+|,\s*)(\w+)\s*=\s*require\s*\(\s*['"]([^'"]+)['"]\s*\)`)
	jsImport     = regexp.MustCompile(`\bimport\s+(?:\*\s+as\s+)?([\w$]+)(?:\s*,\s*\{[^}]*\})?\s+from\s+['"]([^'"]+)['"]`)
	jsImportSome = regexp.MustCompile(`\bimport\s+(?:[\w$]+\s*,\s*)?\{([^}]*)\}\s+from\s+['"]([^'"]+)['"]`)
	jsRequireIn  = regexp.MustCompile(`^require\s*\(\s*['"]([^'"]+)['"]\s*\)`)
	jsFetch      = regexp.MustCompile(`(?:^|[^\w.$])fetch\s*\(`)
	jsLibCall    = regexp.MustCompile(`(?:^|[^\w.$])(\$?\w+)\s*(?:\.\s*(get|post|put|delete|patch|head|request)\s*)?(?:<[^;(]*>)?\s*\(`)
	jsJQuery     = regexp.MustCompile(`(?:^|[^\w.$])(\$|jQuery)\s*\.\s*(ajax|get|post|getJSON)\s*\(`)
	jsThisHTTP   = regexp.MustCompile(`\bthis\s*\.\s*(?:\w*[hH]ttp\w*)\s*\.\s*(get|post|put|delete|patch)\s*(?:<[^;(]*>)?\s*\(`)
	jsMethodProp = regexp.MustCompile(`\bmethod\s*:\s*['"` + "`" + `](\w+)['"` + "`" + `]`)
	jsIdent      = regexp.MustCompile(`^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*$`)
	jsEnv        = regexp.MustCompile(`^(?:process\.env|import\.meta\.env|Deno\.env|env)\.([A-Za-z_]\w*)$`)
	jsEnvItem    = regexp.MustCompile(`^(?:process\.env|import\.meta\.env)\[\s*['"](\w+)['"]\s*\]$|^(?:\w+\.)*(?:configService|config)\.get(?:OrThrow)?\s*(?:<[^()]*>)?\(\s*['"]([\w.]+)['"]`)
	jsEnvTaken   = regexp.MustCompile(`\b(?:const|let|var)\s+\{([^}]*)\}\s*=\s*(?:process\.env|import\.meta\.env)\b`)
	jsFormat     = regexp.MustCompile(`^(?:util\.)?format\s*\(`)
	nestVerb     = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Delete": "DELETE", "Patch": "PATCH", "All": "*", "Head": "HEAD", "Options": "OPTIONS"}
	jsHTTPLibs   = map[string]bool{"axios": true, "got": true, "ky": true, "superagent": true, "request": true, "request-promise": true,
		"request-promise-native": true, "needle": true, "node-fetch": true, "cross-fetch": true, "undici": true, "isomorphic-fetch": true}
	jsSends = map[string]bool{"default": true, "request": true, "fetch": true, "stream": true, "get": true, "post": true, "put": true, "patch": true, "delete": true,
		"head": true, "axios": true, "got": true, "ky": true, "needle": true, "superagent": true}
	jsAsType      = regexp.MustCompile(`!?\s+as\s+(?:string|URL|any|unknown)$`)
	jsNewURL      = regexp.MustCompile(`^new\s+URL\s*\(`)
	jsPackageName = regexp.MustCompile(`"name"\s*:\s*"((?:@[^/"]+/)?[^"]+)"`)
	jsGlobalPref  = regexp.MustCompile(`\.\s*setGlobalPrefix\s*\(`)
)

// PackageFiles lists a checkout's package.json files.
func PackageFiles(root string) []string {
	var out []string
	for _, f := range trackedFiles(root, ".json") {
		if (f == "package.json" || strings.HasSuffix(f, "/package.json")) && !strings.Contains("/"+f, "/node_modules/") {
			out = append(out, f)
		}
	}
	return out
}

// NodeFiles lists a checkout's JavaScript and TypeScript source files.
func NodeFiles(root string) []string {
	var out []string
	for _, f := range trackedFiles(root, ".js", ".ts", ".mjs", ".cjs", ".jsx", ".tsx", ".vue") {
		if ReadsNode(f) {
			out = append(out, f)
		}
	}
	return out
}

// ReadsNode reports whether the Node extractor reads a file.
func ReadsNode(file string) bool {
	ok := false
	for _, ext := range []string{".js", ".ts", ".mjs", ".cjs", ".jsx", ".tsx", ".vue"} {
		ok = ok || strings.HasSuffix(file, ext)
	}
	p := "/" + file
	return ok && !strings.HasSuffix(file, ".d.ts") && !strings.HasSuffix(file, ".min.js") && !strings.HasSuffix(file, "_pb.js") &&
		!strings.Contains(p, "/node_modules/") && !strings.Contains(p, "/dist/") && !strings.Contains(p, "/build/") &&
		!strings.Contains(p, "/vendor/") && !strings.Contains(p, "/.next/") && !strings.Contains(p, "/coverage/")
}

// jsString reads the string that starts at s[i]: '…', "…" or a template
// literal, whose ${…} holes are returned apart; see csString.
func jsString(s string, i int) (value string, holes []string, end int, ok bool) {
	if i >= len(s) || (s[i] != '"' && s[i] != '\'' && s[i] != '`') {
		return "", nil, i, false
	}
	quote := s[i]
	var b strings.Builder
	for j := i + 1; j < len(s); j++ {
		c := s[j]
		switch {
		case c == '\\' && j+1 < len(s):
			b.WriteByte(s[j+1])
			j++
		case c == quote:
			return b.String(), holes, j + 1, true
		case c == '\n' && quote != '`':
			return "", nil, i, false
		case c == '$' && quote == '`' && j+1 < len(s) && s[j+1] == '{':
			depth, k := 0, j+2
			for ; k < len(s); k++ {
				if s[k] == '"' || s[k] == '\'' || s[k] == '`' {
					if _, _, e, ok := jsString(s, k); ok {
						k = e - 1
						continue
					}
				}
				if s[k] == '{' || s[k] == '(' || s[k] == '[' {
					depth++
				} else if s[k] == ')' || s[k] == ']' {
					depth--
				} else if s[k] == '}' {
					if depth == 0 {
						break
					}
					depth--
				}
			}
			if k >= len(s) {
				return "", nil, i, false
			}
			holes = append(holes, strings.TrimSpace(s[j+2:k]))
			b.WriteString("\x00")
			j = k
		default:
			b.WriteByte(c)
		}
	}
	return "", nil, i, false
}

type jsFile struct {
	name    string
	lines   []string
	text    string
	starts  []int
	imports map[string]string // local name -> the module it is bound to, as written
	named   map[string]string // local name -> its name in that module, when it is one of the module's names
	// Read when asked for: see nodemount.go.
	funcs              []jsFunc
	routerAt, serverAt map[string][]int
	params             map[string]bool // parameters another file hands a server to
	loopList           []jsLoop
	looped             bool
	renamed            map[string]string // see exportedAs
	handsOn            [][]string        // see reExports
	serves             map[string]bool   // see servers
	extends            [][]int           // its classes that extend another, and where each ends
}

func (f *jsFile) given(param string) {
	if f.params == nil {
		f.params = map[string]bool{}
	}
	f.params[param] = true
}

func newJSFile(name string, lines []string) *jsFile {
	f := &jsFile{name: name, lines: lines, imports: map[string]string{}, named: map[string]string{}}
	var b strings.Builder
	for _, l := range lines {
		f.starts = append(f.starts, b.Len())
		if t := strings.TrimSpace(l); !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "* ") && len(l) < 2000 {
			b.WriteString(l)
		}
		b.WriteByte('\n')
	}
	f.text = b.String()
	for _, m := range jsRequire.FindAllStringSubmatch(f.text, -1) {
		f.imports[m[1]] = m[2]
	}
	for _, m := range jsImport.FindAllStringSubmatch(f.text, -1) {
		f.imports[m[1]] = m[2]
	}
	for _, re := range []*regexp.Regexp{jsImportSome, jsReqSome} {
		for _, m := range re.FindAllStringSubmatch(f.text, -1) {
			for local, original := range jsNames(m[1]) {
				f.imports[local], f.named[local] = m[2], original
			}
		}
	}
	return f
}

func (f *jsFile) line(offset int) int {
	return sort.Search(len(f.starts), func(i int) bool { return f.starts[i] > offset })
}

type nodeScan struct {
	files  map[string]*jsFile
	order  []string
	read   func(string) []string
	byFile map[string][]*Symbol
	res    Result
	mount  map[jsScope][]string // what is mounted -> the paths it is mounted at
	unsure map[jsScope]bool     // mounted, at a path that is not written out
	nest   map[string]string    // package directory -> NestJS global prefix
	// helpers are the functions that pass a parameter on as a URL.
	helpers   []jsHelper
	seen      map[string]bool
	clientsOf map[string]map[string][]jsClient       // file -> its names that are clients
	exports   map[string]jsClient                    // module and name -> the client it exports so, if any
	makersAt  map[string]struct{ file, name string } // module and name -> where the function it exports so is declared
	handed    map[string]string                      // file and name -> the address its callers give it
	asking    int
	naming    map[string][]string // name -> the files, tests left out, that have it in them
	untested  []string            // the given files that are no tests
	objects   int                 // fields being followed, see field
	// axiosBase: a file sets axios.defaults.baseURL, so a path axios is
	// given is not one of the page's own server.
	axiosBase bool
}

// Node finds the HTTP routes a repository's JavaScript and TypeScript
// serve and the HTTP calls they make. files are its source files;
// packages lists its package.json files (PackageFiles).
func Node(files []string, packages func() []string, syms []Symbol, read func(file string) []string) Result {
	return NodePartial(files, nil, packages, syms, read)
}

// NodePartial is Node for some files of a repository (the changed one and
// those that refer to it, on a laptop). others lists the rest of its
// source files (NodeFiles); they are read only when a router of the given
// files is mounted by none of them, to find the prefix it is mounted at.
func NodePartial(files []string, others, packages func() []string, syms []Symbol, read func(file string) []string) Result {
	n := &nodeScan{files: map[string]*jsFile{}, read: read, byFile: map[string][]*Symbol{}, mount: map[jsScope][]string{}, unsure: map[jsScope]bool{}, nest: map[string]string{}, handed: map[string]string{}, clientsOf: map[string]map[string][]jsClient{}, naming: map[string][]string{}, exports: map[string]jsClient{}, makersAt: map[string]struct{ file, name string }{}, seen: map[string]bool{}}
	for _, file := range files {
		if !ReadsNode(file) {
			continue
		}
		if lines := read(file); lines != nil && len(lines) < 20000 {
			n.files[file] = newJSFile(file, lines)
			n.order = append(n.order, file)
		}
	}
	if len(n.order) == 0 {
		return n.res
	}
	sort.Strings(n.order)
	for i := range syms {
		if n.files[syms[i].File] != nil {
			n.byFile[syms[i].File] = append(n.byFile[syms[i].File], &syms[i])
		}
	}
	n.mounts(n.order)
	if others != nil && n.unmounted() {
		all := append([]string{}, n.order...)
		for _, file := range others() {
			if n.files[file] != nil || !ReadsNode(file) {
				continue
			}
			if lines := read(file); lines != nil && len(lines) < 20000 {
				n.files[file] = newJSFile(file, lines)
				all = append(all, file)
			}
		}
		sort.Strings(all)
		n.mounts(all)
	}
	for _, name := range n.order {
		n.axiosBase = n.axiosBase || strings.Contains(n.files[name].text, "defaults.baseURL")
	}
	for _, name := range n.order {
		f := n.files[name]
		n.routes(f)
		n.nestRoutes(f)
		n.calls(f)
	}
	n.helperCalls()
	n.namePackages(packages)
	n.res.sort()
	return n.res
}

// unmounted reports whether a given file declares routes on a server it
// did not make, or on a router, that no given file mounts.
func (n *nodeScan) unmounted() bool {
	for _, name := range n.order {
		f := n.files[name]
		servers := f.servers()
		for _, loc := range jsRoute.FindAllStringSubmatchIndex(f.text, -1) {
			recv := f.text[loc[2]:loc[3]]
			if !servers[recv] {
				continue
			}
			if _, known, _ := n.bases(f, recv, loc[0]); !known {
				return true
			}
			if len(f.made(false)[recv]) == 0 && len(n.mount[jsScope{f.name, f.owner(recv, loc[0]), recv}])+len(n.mount[jsScope{name, "", ""}]) == 0 {
				return true
			}
		}
	}
	return false
}

// with are the given files that have a name in them, tests left out.
func (n *nodeScan) with(name string) []string {
	if out, ok := n.naming[name]; ok {
		return out
	}
	if n.untested == nil {
		n.untested = []string{}
		for _, file := range n.order {
			if !IsTestPath(file) {
				n.untested = append(n.untested, file)
			}
		}
	}
	var out []string
	for _, file := range n.untested {
		if strings.Contains(n.files[file].text, name) {
			out = append(out, file)
		}
	}
	n.naming[name] = out
	return out
}

// module resolves a module name written in a file to a file of the
// repository: "./routes/users" is routes/users.js, or its index.
func (n *nodeScan) module(from *jsFile, spec string) string {
	if !strings.HasPrefix(spec, ".") {
		for _, base := range aliasBases(from.name, spec) {
			if mod := n.moduleAt(base); mod != "" {
				return mod
			}
		}
		return ""
	}
	return n.moduleAt(path.Join(path.Dir(from.name), spec))
}

func (n *nodeScan) moduleAt(base string) string {
	// TypeScript's ES modules name the file they compile to.
	if stem, ok := strings.CutSuffix(base, ".js"); ok && n.files[base] == nil {
		for _, ext := range []string{".ts", ".tsx"} {
			if n.files[stem+ext] != nil || n.read(stem+ext) != nil {
				base = stem + ext
				break
			}
		}
	}
	for _, suffix := range []string{"", ".js", ".ts", ".mjs", ".cjs", ".tsx", ".jsx", "/index.js", "/index.ts", "/index.mjs"} {
		if n.files[base+suffix] != nil {
			return base + suffix
		}
	}
	// A file that was not given (one file, on a laptop) can still be read.
	for _, suffix := range []string{".js", ".ts", "/index.js", "/index.ts", ""} {
		if !ReadsNode(base + suffix) {
			continue
		}
		if lines := n.read(base + suffix); lines != nil {
			n.files[base+suffix] = newJSFile(base+suffix, lines)
			return base + suffix
		}
	}
	return ""
}

// value resolves a string expression used at an offset of the file. A
// part that is not known is "{}", except a leading one, which is kept as
// "${name}": it is what names the other side. literal says some part was
// written out.
func (n *nodeScan) value(f *jsFile, expr string, at, depth int) (out string, literal bool) {
	expr = strings.TrimSpace(expr)
	expr = strings.TrimSpace(strings.TrimPrefix(expr, "await "))
	expr = strings.TrimSpace(strings.TrimSuffix(jsAsType.ReplaceAllString(expr, ""), "!")) // TypeScript's own
	for strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		if args, end := callArgs(expr, 1, 1, jsString); len(args) == 1 && end == len(expr)-1 {
			expr = strings.TrimSpace(args[0])
		} else {
			break
		}
	}
	// a || 'default', a ?? 'default': the first that is written out.
	for _, op := range []string{"||", "??"} {
		if alts := splitOp(expr, op); len(alts) > 1 {
			first := ""
			for i, alt := range alts {
				v, lit := n.value(f, alt, at, depth+1)
				if lit {
					// process.env.ORDERS_URL || "http://localhost:3000": what
					// a developer starts by hand names no service.
					if name, ok := settingName(first); ok && localURL(v) {
						return settingAt(name, v), false
					}
					return v, true
				}
				if i == 0 {
					first = v
				}
			}
			return first, false
		}
	}
	if jsFormat.MatchString(expr) {
		// util.format("http://carts%s/carts", domain)
		if args, _ := callArgs(expr, strings.IndexByte(expr, '(')+1, 1, jsString); len(args) > 0 {
			if v, _, _, ok := jsString(args[0], 0); ok {
				if i := strings.Index(v, "://"); i >= 0 {
					rest := v[i+3:]
					host, tail, _ := strings.Cut(rest, "/")
					host = strings.NewReplacer("%s", "", "%d", "").Replace(host)
					v = v[:i+3] + host
					if tail != "" || strings.HasSuffix(rest, "/") {
						v += "/" + tail
					}
				}
				return strings.NewReplacer("%s", "{}", "%d", "{}").Replace(v), true
			}
		}
	}
	if m := jsEnvItem.FindStringSubmatch(expr); m != nil {
		return "${" + m[1] + m[2] + "}", false
	}
	if loc := jsNewURL.FindStringIndex(expr); loc != nil {
		// new URL('/orders', base).toString()
		args, _ := callArgs(expr, loc[1], 2, jsString)
		switch len(args) {
		case 1:
			return n.value(f, args[0], at, depth+1)
		case 2:
			p, lit := n.value(f, args[0], at, depth+1)
			base, baseLit := n.value(f, args[1], at, depth+1)
			if strings.Contains(p, "://") || base == "" || base == "{}" {
				return p, lit
			}
			if p == "" {
				p = "{}"
			}
			return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(p, "/"), lit || baseLit
		}
	}
	if v, lit, ok := n.ownEnv(f, expr, at, depth); ok {
		return v, lit
	}
	if v, lit, ok := n.returned(f, expr, depth); ok {
		return v, lit
	}
	if s := jsSlashOff.ReplaceAllString(expr, ""); s != expr && !f.setsPath(s) && s != "" && !startsString(s[0]) && depth < 5 && len(plusTerms(s, jsString)) == 1 {
		return n.value(f, s, at, depth+1) // env('ORDERS_URL').replace(/\/$/, '')
	}
	if jsOfCall.MatchString(expr) && strings.Contains(expr, ").") {
		if v, lit, ok := n.field(f, expr, at); ok { // loadConfig().ordersUrl
			return v, lit
		}
	}
	var b strings.Builder
	for i, term := range plusTerms(expr, jsString) {
		if v, holes, end, ok := jsString(term, 0); ok && strings.TrimSpace(term[end:]) == "" || ok && strings.HasPrefix(strings.TrimSpace(term[end:]), ".") {
			literal = literal || strings.Trim(v, "\x00") != ""
			for h, hole := range holes {
				sub := "{}"
				if i == 0 && h == 0 && strings.HasPrefix(v, "\x00") && depth < 4 && strings.HasSuffix(strings.TrimSpace(hole), ")") {
					if hv, _ := n.value(f, hole, at, depth+1); isAddress(hv) {
						sub = hv // `${env('ORDERS_URL')}/orders`
					}
				}
				if jsIdent.MatchString(hole) && depth < 4 {
					hv, lit := n.variable(f, hole, at, depth+1)
					switch {
					case lit:
						sub, literal = hv, true
					case i == 0 && h == 0 && strings.HasPrefix(v, "\x00") && hv != "":
						sub = hv
					case i == 0 && h == 0 && (strings.HasPrefix(v, "http://\x00") || strings.HasPrefix(v, "https://\x00")) && strings.HasPrefix(hv, "${"):
						sub = hv // `http://${process.env.ORDERS_HOST}/orders`
					case i == 0 && strings.HasPrefix(hv, "${") && strings.HasPrefix(v, "${") && strings.IndexByte(v, '}') == strings.IndexByte(v, 0)-1:
						sub = hv // `${ordersUrl}${prefix}/orders`, see SplitURL
					}
				}
				v = strings.Replace(v, "\x00", sub, 1)
			}
			b.WriteString(v)
			continue
		}
		if m := jsEnvItem.FindStringSubmatch(term); m != nil && i == 0 {
			b.WriteString("${" + m[1] + m[2] + "}")
			continue
		}
		if jsIdent.MatchString(term) && depth < 4 {
			v, lit := n.variable(f, term, at, depth+1)
			if lit {
				b.WriteString(v)
				literal = true
				continue
			}
			if so := b.String(); v != "" && (i == 0 || strings.HasPrefix(v, "${") && strings.HasPrefix(so, "${") && strings.IndexByte(so, '}') == len(so)-1) {
				b.WriteString(v)
				continue
			}
		}
		b.WriteString("{}")
	}
	return b.String(), literal
}

// initializer reads the expression that starts at s[i], as callArgs
// does, and also ends it at the end of a line: JavaScript needs no
// semicolon. A line that ends in an operator, or is followed by one,
// goes on.
func initializer(s string, i int) string {
	args, _ := callArgs(s, i, 1, jsString)
	if len(args) == 0 {
		return ""
	}
	expr := args[0]
	depth := 0
	for j := 0; j < len(expr); j++ {
		c := expr[j]
		if c == '"' || c == '\'' || c == '`' {
			if _, _, e, ok := jsString(expr, j); ok {
				j = e - 1
				continue
			}
		}
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '\n':
			if depth != 0 {
				continue
			}
			before, after := strings.TrimSpace(expr[:j]), strings.TrimSpace(expr[j:])
			if before == "" || strings.ContainsAny(before[len(before)-1:], "+|&?:=,.(") {
				continue
			}
			if after != "" && strings.ContainsAny(after[:1], "+|&?:.") {
				continue
			}
			return before
		}
	}
	return strings.TrimSpace(expr)
}

// splitOp splits an expression at a top-level operator.
func splitOp(expr, op string) []string {
	var out []string
	depth, start := 0, 0
	for j := 0; j < len(expr); j++ {
		c := expr[j]
		if c == '"' || c == '\'' || c == '`' {
			if _, _, e, ok := jsString(expr, j); ok {
				j = e - 1
				continue
			}
		}
		switch {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case depth == 0 && strings.HasPrefix(expr[j:], op):
			out = append(out, strings.TrimSpace(expr[start:j]))
			start = j + len(op)
			j += len(op) - 1
		}
	}
	return append(out, strings.TrimSpace(expr[start:]))
}

// variable is what a name holds where it is used. Configuration that is
// not written out is kept by name, and false: process.env.ORDERS_URL is
// "${ORDERS_URL}", a property of an imported module "${config.ordersUrl}".
// Any other name that is not known is "".
func (n *nodeScan) variable(f *jsFile, name string, at, depth int) (string, bool) {
	v, lit := n.held(f, name, at, depth)
	if !lit && (v == "" || strings.HasPrefix(v, "{}")) || v == "${"+name+"}" {
		if got, ok := n.given(f, name, at); ok {
			return got, !strings.HasPrefix(got, "${")
		}
		if got, lit, ok := n.field(f, name, at); ok {
			return got, lit
		}
	}
	return v, lit
}

// held is what the file, or a module it imports, gives a name.
func (n *nodeScan) held(f *jsFile, name string, at, depth int) (string, bool) {
	name = strings.TrimPrefix(name, "this.")
	if m := jsEnv.FindStringSubmatch(name); m != nil {
		return "${" + m[1] + "}", false
	}
	unknown := ""
	if obj, _, member := strings.Cut(name, "."); member {
		if _, imported := f.imports[obj]; imported {
			unknown = "${" + name + "}"
		}
	}
	if depth > 4 {
		return unknown, false
	}
	if obj, prop, member := strings.Cut(name, "."); member && !strings.Contains(prop, ".") {
		// A property of a module the file imports, or of an object of the file.
		if spec, ok := f.imports[obj]; ok {
			if mod := n.module(f, spec); mod != "" {
				if v, lit := n.static(n.files[mod], obj, prop, depth); v != "" {
					return v, lit
				}
				if v, lit, found := n.property(n.files[mod], prop, depth); found {
					return orUnknown(v, unknown), lit
				}
			}
			return unknown, false
		}
		if v, lit := n.static(f, obj, prop, depth); v != "" {
			return v, lit
		}
		if v, lit, found := n.property(f, prop, depth); found {
			return orUnknown(v, unknown), lit
		}
		if v, ok := n.settingNamed(f, prop, depth); ok {
			return v, false
		}
		return unknown, false
	} else if member {
		// config.api.prefix: the property inside the one that holds it.
		path := strings.Split(name, ".")
		g := f
		if spec, ok := f.imports[path[0]]; ok {
			mod := n.module(f, spec)
			if mod == "" {
				return unknown, false
			}
			g = n.files[mod]
		}
		if v, lit, found := n.nested(g, path[1:], depth); found {
			return orUnknown(v, unknown), lit
		}
		return unknown, false
	}
	// A name imported from a module: its value there.
	if spec, ok := f.imports[name]; ok {
		if mod := n.module(f, spec); mod != "" && n.files[mod] != f {
			if v, lit := n.variable(n.files[mod], name, len(n.files[mod].text), depth+1); lit {
				return v, true
			}
		}
		return unknown, false
	}
	// const { ORDERS_URL = '' } = process.env
	for _, m := range jsEnvTaken.FindAllStringSubmatch(f.text, -1) {
		for _, part := range strings.Split(m[1], ",") {
			part, def, _ := strings.Cut(part, "=")
			key, local, renamed := strings.Cut(strings.TrimSpace(part), ":")
			if !renamed {
				local = key
			}
			if strings.TrimSpace(local) != name {
				continue
			}
			if d := strings.Trim(strings.TrimSpace(def), "'\"`"); d != "" && !localURL(d) {
				return d, true
			}
			return "${" + strings.TrimSpace(key) + "}", false
		}
	}
	// A variable, or a field of a class: private base = "/api/users".
	re := regexp.MustCompile(`\b(?:const|let|var|private|public|protected|readonly|static)\s+(?:readonly\s+)?` + regexp.QuoteMeta(name) + `\s*(?::[^=;]+)?=\s*`)
	locs := re.FindAllStringIndex(f.text, -1)
	best := -1
	for i, loc := range locs {
		if loc[1] <= at {
			best = i
		}
	}
	if best < 0 && len(locs) > 0 {
		best = 0
	}
	if best < 0 {
		return unknown, false
	}
	init := initializer(f.text, locs[best][1])
	if init == "" {
		return unknown, false
	}
	v, lit := n.value(f, init, locs[best][0], depth)
	return orUnknown(v, unknown), lit
}

func orUnknown(v, unknown string) string {
	if v == "" || strings.Trim(v, "{}/") == "" {
		return unknown
	}
	return v
}

// settingNamed is what the one other file of a package that takes a
// property from the environment takes it from: config.ordersUrl, where
// config is what a function returned.
func (n *nodeScan) settingNamed(f *jsFile, prop string, depth int) (string, bool) {
	if !addressName.MatchString(prop) || depth > 1 {
		return "", false
	}
	val := ""
	for _, name := range n.order {
		g := n.files[name]
		if g == f || !strings.Contains(g.text, prop) || !strings.Contains(g.text, "env") || sourceRoot(name) != sourceRoot(f.name) && !strings.HasPrefix(dirOf(name)+"/", dirOf(dirOf(f.name))+"/") {
			continue
		}
		v, _, found := n.property(g, prop, depth)
		if _, setting := settingName(v); !found || !setting {
			continue
		}
		if val != "" && v != val {
			return "", false
		}
		val = v
	}
	return val, val != ""
}

// nested is the value of a property written inside the objects its path
// names: api: { prefix: "/api" }.
func (n *nodeScan) nested(f *jsFile, path []string, depth int) (v string, literal, found bool) {
	from, to := 0, len(f.text)
	for _, p := range path[:len(path)-1] {
		loc := regexp.MustCompile(`(?:^|[\s{,])` + regexp.QuoteMeta(p) + `\s*:\s*\{`).FindStringIndex(f.text[from:to])
		if loc == nil {
			return "", false, false
		}
		open := from + loc[1] - 1
		from, to = open+1, min(jsCloses(f.text, open), to)
	}
	last := path[len(path)-1]
	loc := regexp.MustCompile(`(?:^|[\s{,])` + regexp.QuoteMeta(last) + `\s*:\s*`).FindStringIndex(f.text[from:to])
	if loc == nil {
		return "", false, false
	}
	init := initializer(f.text, from+loc[1])
	if init == "" {
		return "", false, false
	}
	v, literal = n.value(f, init, from, depth+1)
	return v, literal, true
}

// property is the value given to a property name in a file:
// `cartsUrl: "http://carts"`, `exports.cartsUrl = …`.
func (n *nodeScan) property(f *jsFile, prop string, depth int) (v string, literal, found bool) {
	re := regexp.MustCompile(`(?:^|[\s{,.])` + regexp.QuoteMeta(prop) + `\s*[:=]\s*`)
	for _, loc := range re.FindAllStringIndex(f.text, -1) {
		if loc[1] < len(f.text) && f.text[loc[1]] == '=' { // ==
			continue
		}
		init := initializer(f.text, loc[1])
		if init == "" {
			continue
		}
		v, literal = n.value(f, init, loc[0], depth+1)
		return v, literal, true
	}
	return "", false, false
}

// --- what a file serves ------------------------------------------------

// servers are the names of a file that hold an application or a router.
func (f *jsFile) servers() map[string]bool {
	if f.serves == nil {
		f.serves = map[string]bool{}
		for name := range f.made(false) {
			f.serves[name] = true
		}
		for _, m := range jsServerArg.FindAllStringSubmatch(f.text, -1) {
			f.serves[m[1]] = true
		}
	}
	out := maps.Clone(f.serves)
	for name := range f.params {
		out[name] = true
	}
	return out
}

// objectProp is the value of a property of an object literal.
func (n *nodeScan) objectProp(f *jsFile, object, key string, at int) (string, bool) {
	object = strings.TrimSpace(object)
	if !strings.HasPrefix(object, "{") {
		return "", false
	}
	re := regexp.MustCompile(`(?:^|[\s{,])` + regexp.QuoteMeta(key) + `\s*:\s*`)
	loc := re.FindStringIndex(object)
	if loc == nil {
		// Shorthand: { url, method }.
		if regexp.MustCompile(`(?:^|[\s{,])` + regexp.QuoteMeta(key) + `\s*[,}]`).MatchString(object) {
			v, lit := n.variable(f, key, at, 1)
			return v, lit || strings.HasPrefix(v, "${")
		}
		return "", false
	}
	args, _ := callArgs(object, loc[1], 1, jsString)
	if len(args) == 0 {
		return "", false
	}
	v, lit := n.value(f, args[0], at, 1)
	return v, lit || strings.HasPrefix(v, "${")
}

func (n *nodeScan) routes(f *jsFile) {
	servers := f.servers()
	clients := n.clientsByName(f)
	if len(servers) == 0 {
		return
	}
	record := func(recv, method, pathExpr string, rest []string, at int) {
		if len(clients[recv]) > 0 || !servers[recv] {
			return
		}
		v, lit := n.value(f, pathExpr, at, 0)
		line := f.line(at)
		if _, _, end, isString := jsString(strings.TrimSpace(pathExpr), 0); !lit && !(isString && v == "" && end > 0) {
			n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: line, Why: "a route that is not written in this file"})
			return
		}
		if v != "" && !strings.HasPrefix(v, "/") && v != "*" {
			return // app.get("env"): a setting, not a route
		}
		if method == "ALL" {
			method = "*"
		}
		bases, known, why := n.bases(f, recv, at)
		if !known {
			n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: line, Why: why})
			return
		}
		h := n.handler(f, rest, line)
		for _, base := range bases {
			n.serve(f, method, joinPath(base, v), "node", line, h, h == nil || h == n.enclosing(f.name, line))
		}
	}
	for _, loc := range jsRoute.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := callArgs(f.text, loc[1]-1, 6, jsString) // from the opening quote
		if len(args) >= 2 {                                // one argument: a lookup (app.get("env")), not a route
			record(f.text[loc[2]:loc[3]], strings.ToUpper(f.text[loc[4]:loc[5]]), args[0], args[1:], loc[0])
		}
		// router.get("/a", a).post("/b", b)
		if !servers[f.text[loc[2]:loc[3]]] {
			continue
		}
		open := strings.LastIndexByte(f.text[:loc[1]], '(')
		for end := jsCloses(f.text, open); end < len(f.text); {
			m := jsChained.FindStringSubmatchIndex(f.text[end:min(len(f.text), end+400)])
			if m == nil {
				break
			}
			at, call := end+m[2], end+m[1]
			if verb := f.text[at : end+m[3]]; verb != "use" && verb != "param" && verb != "route" {
				if args, _ := callArgs(f.text, call, 6, jsString); len(args) >= 2 {
					record(f.text[loc[2]:loc[3]], strings.ToUpper(verb), args[0], args[1:], at)
				}
			}
			end = jsCloses(f.text, call-1)
		}
	}
	// fastify.route({ method: "GET", url: "/x", handler })
	for _, loc := range jsRouteObj.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := callArgs(f.text, loc[1]-1, 1, jsString)
		if len(args) == 0 {
			continue
		}
		url, ok := n.objectProp(f, args[0], "url", loc[0])
		if !ok {
			if url, ok = n.objectProp(f, args[0], "path", loc[0]); !ok {
				continue
			}
		}
		method := "*"
		if m := jsMethodProp.FindStringSubmatch(args[0]); m != nil {
			method = strings.ToUpper(m[1])
		}
		var rest []string
		if h, ok := rawProp(args[0], "handler"); ok {
			rest = []string{h}
		}
		record(f.text[loc[2]:loc[3]], method, "'"+url+"'", rest, loc[0])
	}
	// router.route("/x").get(a).post(b)
	for _, loc := range jsRouteChain.FindAllStringSubmatchIndex(f.text, -1) {
		args, end := callArgs(f.text, loc[1]-1, 1, jsString)
		if len(args) == 0 {
			continue
		}
		chain := f.text[end:]
		if stop := strings.Index(chain, ";"); stop >= 0 {
			chain = chain[:stop]
		} else if len(chain) > 600 {
			chain = chain[:600]
		}
		for _, m := range jsChainVerb.FindAllStringSubmatchIndex(chain, -1) {
			rest, _ := callArgs(chain, m[1], 4, jsString)
			record(f.text[loc[2]:loc[3]], strings.ToUpper(chain[m[2]:m[3]]), args[0], rest, loc[0])
		}
	}
}

// rawProp is a property of an object literal, as written.
func rawProp(object, key string) (string, bool) {
	loc := regexp.MustCompile(`(?:^|[\s{,])` + regexp.QuoteMeta(key) + `\s*:\s*`).FindStringIndex(object)
	if loc == nil {
		return "", false
	}
	args, _ := callArgs(object, loc[1], 1, jsString)
	if len(args) == 0 {
		return "", false
	}
	return args[0], true
}

// autoloadPrefix is the prefix @fastify/autoload gives a plugin: its
// directories below routes/.
func autoloadPrefix(file, text string) string {
	i := strings.LastIndex("/"+file, "/routes/")
	if i < 0 || !(strings.Contains(text, "fastify") || strings.Contains(text, "Fastify")) {
		return ""
	}
	dir := path.Dir(("/" + file)[i+len("/routes/"):])
	if dir == "." {
		return ""
	}
	return "/" + dir
}

// handler is the function a route names, else the one that declares it.
func (n *nodeScan) handler(f *jsFile, args []string, line int) *Symbol {
	for i := len(args) - 1; i >= 0; i-- {
		a := strings.TrimSpace(args[i])
		if !jsIdent.MatchString(a) {
			continue
		}
		name := a
		if j := strings.LastIndexByte(a, '.'); j >= 0 {
			name = a[j+1:]
		}
		if s := n.function(f.name, name); s != nil {
			return s
		}
		// users.list, where users is a module of the repository.
		if spec, ok := f.imports[strings.SplitN(a, ".", 2)[0]]; ok {
			if mod := n.module(f, spec); mod != "" {
				if s := n.function(mod, name); s != nil {
					return s
				}
			}
		}
	}
	return n.enclosing(f.name, line)
}

func (n *nodeScan) function(file, name string) *Symbol {
	var found *Symbol
	for _, s := range n.byFile[file] {
		if (s.Kind == "function" || s.Kind == "method") && s.Name == name {
			if found != nil {
				return nil
			}
			found = s
		}
	}
	return found
}

func (n *nodeScan) enclosing(file string, line int) *Symbol {
	var best *Symbol
	for _, s := range n.byFile[file] {
		if (s.Kind == "function" || s.Kind == "method") && s.Line <= line && line <= s.End && (best == nil || s.Line >= best.Line) {
			best = s
		}
	}
	return best
}

func (n *nodeScan) serve(f *jsFile, method, p, framework string, line int, h *Symbol, inline bool) {
	e := Endpoint{Role: Serves, Method: method, Path: NormalDisplay(p), Key: Key(method, p), Framework: framework, File: f.name, Line: line, Inline: inline}
	if h != nil {
		e.From, e.Symbol = h.Qualified, h.Key
	}
	if id := e.Key + "\x00" + e.File + "\x00" + itoa(line); !n.seen[id] {
		n.seen[id] = true
		n.res.Endpoints = append(n.res.Endpoints, e)
	}
}

// decorators are the decorators on a symbol: `Get(":id")`.
func jsDecorators(lines []string, s *Symbol) []string {
	start := s.Line
	for start > 1 && strings.HasPrefix(strings.TrimSpace(lines[start-2]), "@") {
		start--
	}
	var out []string
	for n := start; n <= len(lines) && n <= s.End; n++ {
		t := strings.TrimSpace(lines[n-1])
		if !strings.HasPrefix(t, "@") {
			break
		}
		out = append(out, t[1:])
	}
	return out
}

func decorator(d string) (name string, args []string) {
	name = d
	if i := strings.IndexByte(d, '('); i >= 0 {
		name = d[:i]
		args, _ = callArgs(d, i+1, 4, jsString)
	}
	return strings.TrimSpace(name), args
}

// nestRoutes: @Controller("cats") on a class, @Get(":id") on its methods.
func (n *nodeScan) nestRoutes(f *jsFile) {
	if !strings.Contains(f.text, "@Controller") {
		return
	}
	global := n.nestPrefix(f)
	for _, class := range n.byFile[f.name] {
		if class.Kind != "class" || class.Line < 1 || class.Line > len(f.lines) {
			continue
		}
		prefix, controller := "", false
		for _, d := range jsDecorators(f.lines, class) {
			if name, args := decorator(d); name == "Controller" {
				controller = true
				if len(args) > 0 && args[0] != "" {
					if v, ok := n.objectProp(f, args[0], "path", f.starts[class.Line-1]); ok {
						prefix = v
					} else {
						prefix, _ = n.value(f, args[0], f.starts[class.Line-1], 0)
					}
				}
			}
		}
		if !controller {
			continue
		}
		for _, m := range n.byFile[f.name] {
			if m.Kind != "method" || m.Parent != class.Qualified || m.Line < 1 || m.Line > len(f.lines) {
				continue
			}
			for _, d := range jsDecorators(f.lines, m) {
				name, args := decorator(d)
				verb, ok := nestVerb[name]
				if !ok {
					continue
				}
				sub := ""
				if len(args) > 0 && args[0] != "" {
					v, lit := n.value(f, args[0], f.starts[m.Line-1], 0)
					if !lit {
						n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: m.Line, Why: "a route that is not written in this file"})
						continue
					}
					sub = v
				}
				n.serve(f, verb, joinPath(joinPath(global, prefix), sub), "nestjs", m.Line, m, false)
			}
		}
	}
}

// nestPrefix is the global prefix of the application a file belongs to:
// app.setGlobalPrefix("api") in a file of the same package.
func (n *nodeScan) nestPrefix(f *jsFile) string {
	if len(n.nest) == 0 {
		n.nest[""] = ""
		for _, name := range n.order {
			g := n.files[name]
			if loc := jsGlobalPref.FindStringIndex(g.text); loc != nil {
				if args, _ := callArgs(g.text, loc[1], 1, jsString); len(args) > 0 {
					if v, lit := n.value(g, args[0], loc[0], 0); lit {
						n.nest[sourceRoot(name)] = v
					}
				}
			}
		}
	}
	return n.nest[sourceRoot(f.name)]
}

// sourceRoot is what precedes src/ in a path: the package a file is in.
func sourceRoot(file string) string {
	if i := strings.LastIndex("/"+file, "/src/"); i >= 0 {
		return ("/" + file)[:i]
	}
	return "/" + dirOf(file)
}

// --- what a file calls -------------------------------------------------

func (n *nodeScan) call(f *jsFile, method, url string, literal bool, framework string, at int) {
	line := f.line(at)
	if strings.HasPrefix(url, "data:") || strings.HasPrefix(url, "blob:") {
		return // no request leaves the page
	}
	if i := strings.IndexAny(url, "?#"); i >= 0 {
		url = url[:i]
	}
	// "http://catalogue" + req.url: the host is known, the path is not.
	if i := strings.Index(url, "://"); i >= 0 {
		if authority, _, _ := strings.Cut(url[i+3:], "/"); strings.Contains(authority, "{}") {
			n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: line, Why: "a URL built at run time"})
			return
		}
	}
	relative := strings.HasPrefix(url, "/") && !(framework == "axios" && n.axiosBase)
	// A leading part that is not known is where the call goes, not a
	// segment of its path: `${baseUrl}/users`.
	if rest, ok := strings.CutPrefix(url, "{}"); ok {
		url = "/" + strings.TrimLeft(rest, "/")
	}
	target, p := SplitURL(url)
	if p == "" {
		p = "/"
	}
	normal := NormalPath(p)
	switch {
	case !literal && target == "":
		n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: line, Why: "a URL built at run time"})
		return
	case !fixedSegment(normal) && !(normal == "/" && target != ""):
		n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: line, Why: "a URL built at run time"})
		return
	}
	e := Endpoint{Role: Calls, Method: method, Path: NormalDisplay(p), Key: Key(method, p), Target: target, Framework: framework, File: f.name, Line: line, Relative: relative && target == ""}
	if in := n.enclosing(f.name, line); in != nil {
		e.From, e.Symbol = in.Qualified, in.Key
	}
	if id := "c" + e.Key + "\x00" + e.File + "\x00" + itoa(line); !n.seen[id] {
		n.seen[id] = true
		n.res.Endpoints = append(n.res.Endpoints, e)
	}
}

// request reads a call's arguments: (url[, options]) or (options).
func (n *nodeScan) request(f *jsFile, args []string, verb, base, framework string, at int) {
	n.requestOf(f, args, verb, base, framework, at, true)
}

// requestOf is request; helpers says whether a URL that is a parameter of
// the function around the call is left for helperCalls.
func (n *nodeScan) requestOf(f *jsFile, args []string, verb, base, framework string, at int, helpers bool) {
	if len(args) == 0 || args[0] == "" {
		return
	}
	method := verb
	options := ""
	asIs := func() { n.requestOf(f, args, verb, base, framework, at, false) }
	first := strings.TrimSpace(args[0])
	url, literal := "", false
	object := func(expr string) string {
		expr = strings.TrimSpace(expr)
		if strings.HasPrefix(expr, "{") {
			return expr
		}
		if jsIdent.MatchString(expr) && !strings.Contains(expr, ".") {
			// A name that holds an options object, declared above the call.
			re := regexp.MustCompile(`\b(?:const|let|var)\s+` + regexp.QuoteMeta(expr) + `\s*(?::[^=;]+)?=\s*\{`)
			best := -1
			for _, loc := range re.FindAllStringIndex(f.text, -1) {
				if loc[1] <= at {
					best = loc[1] - 1
				}
			}
			if best >= 0 {
				if obj, _ := callArgs(f.text, best, 1, jsString); len(obj) > 0 {
					return obj[0]
				}
			}
		}
		return ""
	}
	if obj := object(first); obj != "" {
		options = obj
		found := false
		for _, key := range []string{"url", "uri"} {
			if raw, ok := rawProp(obj, key); ok && helpers && n.helper(f, raw, obj, "", verb, base, framework, at, asIs) {
				return
			}
			if v, ok := n.objectProp(f, obj, key, at); ok {
				url, found = v, true
				literal = !strings.HasPrefix(v, "${") || strings.Contains(v, "/")
				if raw, ok := rawProp(obj, key); ok {
					_, literal = n.value(f, raw, at, 0)
				}
				break
			}
		}
		if !found {
			return // not a request
		}
		if b, ok := n.objectProp(f, obj, "baseURL", at); ok {
			base = b
		}
	} else {
		if len(args) > 1 {
			options = object(args[1])
		}
		given := ""
		if len(args) > 1 {
			given = args[1]
		}
		if helpers && n.helper(f, first, options, given, verb, base, framework, at, asIs) {
			return
		}
		url, literal = n.value(f, first, at, 0)
	}
	if m := jsMethodProp.FindStringSubmatch(options); m != nil && (verb == "" || verb == "REQUEST") {
		method = strings.ToUpper(m[1])
	}
	if framework == "jquery" {
		if raw, ok := rawProp(ownProps(options), "type"); ok && method == "" { // its older name for method
			method = strings.ToUpper(strings.Trim(strings.TrimSpace(raw), "'\"`"))
			if !httpVerb(method) {
				n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: f.line(at), Why: "a request whose method is not written out"})
				return
			}
		}
		if strings.HasPrefix(url, "../") {
			n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: f.line(at), Why: "a URL relative to the page"})
			return
		}
		// "accounts/current" is asked for beside the page, which is the
		// application's root for nearly every page that does so.
		if url = strings.TrimPrefix(url, "./"); url != "" && url[0] != '/' && url[0] != '{' && url[0] != '$' && !strings.Contains(url, "://") {
			url = "/" + url
		}
	}
	open := method == "" || method == "REQUEST"
	if open {
		method = "GET"
	}
	if base != "" && !strings.Contains(url, "://") && !strings.HasPrefix(url, "${") && !(base == unknownBase && strings.HasPrefix(url, "{}")) {
		url = strings.TrimRight(base, "/") + "/" + strings.TrimLeft(url, "/")
		literal = true
	}
	if open && helpers && n.methodHelper(f, options, args, framework, at, func(m string) { n.call(f, m, url, literal, framework, at) }) {
		return
	}
	n.call(f, method, url, literal, framework, at)
}

// ownProps blanks what is nested in an object literal, so that a property
// found in it is the object's own.
func ownProps(object string) string {
	b := []byte(object)
	depth := 0
	for i := 0; i < len(b); i++ {
		if c := b[i]; c == '"' || c == '\'' || c == '`' {
			_, _, end, _ := jsString(object, i)
			if depth > 1 {
				for j := i; j < min(end, len(b)); j++ {
					b[j] = ' '
				}
			}
			i = max(i, end-1)
			continue
		}
		switch b[i] {
		case '{', '(', '[':
			depth++
			if depth > 1 {
				b[i] = ' '
			}
			continue
		case '}', ')', ']':
			depth--
			if depth > 0 {
				b[i] = ' '
			}
			continue
		}
		if depth > 1 && b[i] != '\n' {
			b[i] = ' '
		}
	}
	return string(b)
}

func httpVerb(v string) bool {
	switch v {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func (n *nodeScan) calls(f *jsFile) {
	if strings.Contains(f.text, "fetch") {
		for _, loc := range jsFetch.FindAllStringIndex(f.text, -1) {
			args, _ := callArgs(f.text, loc[1], 2, jsString)
			n.request(f, args, "", "", "fetch", loc[1]-1)
		}
	}
	n.clientCalls(f)
	if strings.Contains(f.text, "$.") || strings.Contains(f.text, "jQuery") {
		for _, loc := range jsJQuery.FindAllStringSubmatchIndex(f.text, -1) {
			if from := f.imports[f.text[loc[2]:loc[3]]]; from != "" && from != "jquery" {
				continue
			}
			verb := map[string]string{"get": "GET", "getJSON": "GET", "post": "POST"}[f.text[loc[4]:loc[5]]]
			args, _ := callArgs(f.text, loc[1], 2, jsString)
			n.request(f, args, verb, "", "jquery", loc[1]-1)
		}
	}
}

// --- the package's name -------------------------------------------------

// namePackages gives each served route the name of the package it is in.
func (n *nodeScan) namePackages(packages func() []string) {
	serves := false
	for _, e := range n.res.Endpoints {
		serves = serves || e.Role == Serves
	}
	if !serves || packages == nil {
		return
	}
	byDir := map[string]string{}
	for _, p := range packages() {
		byDir[dirOf(p)] = p
	}
	names := map[string]string{}
	named := map[string]Service{}
	for i := range n.res.Endpoints {
		e := &n.res.Endpoints[i]
		if e.Role != Serves {
			continue
		}
		for dir := dirOf(e.File); ; dir = dirOf(dir) {
			if p, ok := byDir[dir]; ok {
				name, read := names[p]
				if !read {
					if m := jsPackageName.FindStringSubmatch(strings.Join(n.read(p), "\n")); m != nil {
						name = strings.ToLower(m[1])
						if i := strings.IndexByte(name, '/'); i >= 0 && strings.HasPrefix(name, "@") {
							name = name[i+1:]
						}
					}
					names[p] = name
				}
				if serviceName.MatchString(name) {
					e.Service = name
					named[dir] = Service{Name: name, Dir: dir, File: p, Line: 1}
				}
				break
			}
			if dir == "" {
				break
			}
		}
	}
	for _, svc := range named {
		n.res.Services = append(n.res.Services, svc)
	}
	sort.Slice(n.res.Services, func(i, j int) bool { return n.res.Services[i].Name < n.res.Services[j].Name })
}
