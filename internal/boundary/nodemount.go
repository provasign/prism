package boundary

import (
	"path"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// A router's routes are served under the path it is mounted at, which is
// written somewhere else: in another file, in a function that is handed the
// application, on a router that is itself mounted.
//
//	app.use('/api/v1', createOrdersRouter(db))      a function that makes one
//	app.use('/api', auth, users, orders)            several at once
//	const users = createUsers(); app.use('/u', users)
//	registerRoutes(api)                             a function that fills one
//	require('./routes')(app)
//
// So a mount is recorded for what is mounted: a file's router, one of its
// functions, or a variable in one. A router nobody is seen to mount, or
// mounted at a path that is not written out, has routes whose path is not
// known: that is a gap, and never the shorter path the file alone shows.

// jsScope names what is mounted: a file's router (fn and name empty), what
// a function of it makes or fills, or a variable of a function, or of the
// file when fn is empty.
type jsScope struct{ file, fn, name string }

type jsFunc struct {
	name       string
	params     []string
	written    []string
	start, end int // offsets, from its name to its last brace
}

var (
	jsFuncDecl  = regexp.MustCompile(`\bfunction\s*\*?\s*([\w$]+)\s*(?:<[^()]*>)?\s*\(`)
	jsFuncValue = regexp.MustCompile(`\b(?:const|let|var)\s+([\w$]+)\s*(?::[^=;\n]+)?=\s*(?:async\s*)?(?:function\s*\*?\s*[\w$]*\s*)?(?:<[^()]*>\s*)?\(`)
	jsMountCall = regexp.MustCompile(`(?:\b([\w$]+)|\))\s*\.\s*(?:use|register|route)\s*\(`)
	jsMountable = regexp.MustCompile(`^(?:new\s+)?([A-Za-z_$][\w$]*)((?:\.[A-Za-z_$][\w$]*)*)\s*(?:<[^()]*>)?\s*(\(|$)`)
	jsImportFn  = regexp.MustCompile(`^import\s*\(\s*['"]([^'"]+)['"]\s*\)`)
	jsAnyCall   = regexp.MustCompile(`(?:^|[^\w$.])([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)?)\s*\(`)
	jsReqCall   = regexp.MustCompile(`\brequire\s*\(\s*['"]([^'"]+)['"]\s*\)\s*\(`)
	jsReExport  = regexp.MustCompile(`\bexport\s+(?:\{([^}]*)\}|\*)\s+from\s+['"]([^'"]+)['"]`)
	jsReqSome   = regexp.MustCompile(`\b(?:const|let|var)\s+\{([^}]*)\}\s*=\s*require\s*\(\s*['"]([^'"]+)['"]\s*\)`)
	// jsPrefixName is a name that holds a path, where a middleware could
	// stand too.
	jsPrefixName = regexp.MustCompile(`(?i)(?:path|prefix|base|url|uri|route|root|mount)$`)
	jsServerName = regexp.MustCompile(`^(?:app|api|router|server|fastify|instance|koa|\w+(?:App|Router|Server))$`)
	jsRouterMade = regexp.MustCompile(`\b([\w$]+)(?:\s*:\s*[\w$.<>\[\], ]+)?\s*=\s*(?:new\s+)?(?:[\w$]+\s*\.\s*|require\s*\(\s*['"]express['"]\s*\)\s*\.\s*)?(?:Router|KoaRouter)\s*(?:<[^()]*>)?\s*\(`)
)

// functions are the named functions of a file, by where they start.
func (f *jsFile) functions() []jsFunc {
	if f.funcs != nil {
		return f.funcs
	}
	f.funcs = []jsFunc{}
	add := func(loc []int, arrow bool) {
		args, end := callArgs(f.text, loc[1], 12, jsString)
		if end >= len(f.text) || f.text[end] != ')' {
			return
		}
		rest := f.text[end+1 : min(len(f.text), end+400)]
		open := strings.IndexByte(rest, '{')
		if arrow {
			at := strings.Index(rest, "=>")
			if at < 0 || strings.ContainsAny(rest[:at], ";)") {
				return
			}
			after := strings.TrimLeft(rest[at+2:], " \t\n")
			if !strings.HasPrefix(after, "{") {
				return // its value is one expression
			}
			open = len(rest) - len(rest[at+2:]) + strings.IndexByte(rest[at+2:], '{')
		}
		if open < 0 {
			return
		}
		fn := jsFunc{name: f.text[loc[2]:loc[3]], written: args, start: loc[2], end: jsCloses(f.text, end+1+open)}
		for _, a := range args {
			p := ""
			if m := jsParamName.FindStringSubmatch(strings.TrimSpace(a)); m != nil {
				p = m[1]
			}
			fn.params = append(fn.params, p)
		}
		f.funcs = append(f.funcs, fn)
	}
	for _, loc := range jsFuncDecl.FindAllStringSubmatchIndex(f.text, -1) {
		add(loc, false)
	}
	for _, loc := range jsFuncValue.FindAllStringSubmatchIndex(f.text, -1) {
		add(loc, !strings.Contains(f.text[loc[3]:loc[1]], "function"))
	}
	sort.SliceStable(f.funcs, func(i, j int) bool { return f.funcs[i].start < f.funcs[j].start })
	return f.funcs
}

// jsCloses is the offset of the bracket that closes the one at open.
func jsCloses(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			if _, _, e, ok := jsString(s, i); ok {
				i = e - 1
			}
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(s)
}

func (f *jsFile) function(name string) *jsFunc {
	for i, fn := range f.functions() {
		if fn.name == name {
			return &f.funcs[i]
		}
	}
	return nil
}

// around are the functions that hold an offset, the innermost first.
func (f *jsFile) around(at int) []*jsFunc {
	var out []*jsFunc
	for i := range f.functions() {
		if fn := &f.funcs[i]; fn.start <= at && at <= fn.end {
			out = append([]*jsFunc{fn}, out...)
		}
	}
	return out
}

// made are the offsets where a file makes a router (router true) or any
// application or router, by name.
func (f *jsFile) made(router bool) map[string][]int {
	if f.routerAt == nil {
		f.routerAt, f.serverAt = map[string][]int{}, map[string][]int{}
		for _, loc := range jsRouterMade.FindAllStringSubmatchIndex(f.text, -1) {
			name := f.text[loc[2]:loc[3]]
			f.routerAt[name] = append(f.routerAt[name], loc[1])
			f.serverAt[name] = append(f.serverAt[name], loc[1])
		}
		for _, loc := range jsServerNew.FindAllStringSubmatchIndex(f.text, -1) {
			name := f.text[loc[2]:loc[3]]
			f.serverAt[name] = append(f.serverAt[name], loc[1])
		}
	}
	if router {
		return f.routerAt
	}
	return f.serverAt
}

// owner is the function whose variable or parameter a name is, where it is
// used; "" for one of the file.
func (f *jsFile) owner(name string, at int) string {
	for _, fn := range f.around(at) {
		if slices.Contains(fn.params, name) {
			return fn.name
		}
		for _, made := range f.made(false)[name] {
			if fn.start <= made && made <= fn.end {
				return fn.name
			}
		}
	}
	return ""
}

// ownPrefix is the prefix a router is made with: new Router({ prefix }).
func (n *nodeScan) ownPrefix(f *jsFile, name string, at int) string {
	owner := f.owner(name, at)
	for _, made := range f.made(true)[name] {
		if f.owner(name, made) != owner {
			continue
		}
		if args, _ := callArgs(f.text, made, 1, jsString); len(args) > 0 {
			if v, ok := n.objectProp(f, args[0], "prefix", made); ok && strings.HasPrefix(v, "/") {
				return v
			}
		}
	}
	return ""
}

// bases are the paths a server's routes at an offset are under. known is
// false when it is a router and nothing says; why then says what is
// missing.
func (n *nodeScan) bases(f *jsFile, name string, at int) (paths []string, known bool, why string) {
	owner := f.owner(name, at)
	keys := []jsScope{{f.name, owner, name}}
	for _, fn := range f.around(at) {
		keys = append(keys, jsScope{f.name, fn.name, ""})
	}
	keys = append(keys, jsScope{f.name, "", ""})
	own := n.ownPrefix(f, name, at)
	unsure := false
	for _, k := range keys {
		if list := n.mount[k]; len(list) > 0 {
			out := make([]string, len(list))
			for i, p := range list {
				out[i] = joinPath(p, own)
			}
			return out, true, ""
		}
		unsure = unsure || n.unsure[k]
	}
	if unsure {
		return nil, false, "a route of a router mounted at a path that is not written out"
	}
	if p := autoloadPrefix(f.name, f.text); p != "" {
		return []string{p}, true, ""
	}
	made := false
	for _, at := range f.made(true)[name] {
		made = made || f.owner(name, at) == owner
	}
	if made && own == "" {
		return nil, false, "a route of a router that nothing here is seen to mount"
	}
	return []string{own}, true, ""
}

// exported resolves a name of a module to what it is: a function, a
// router, or something re-exported or made elsewhere. The module's own
// router when nothing more is known.
func (n *nodeScan) exported(mod, name string, depth int) []jsScope {
	g := n.files[mod]
	if g == nil || depth > 4 {
		return []jsScope{{mod, "", ""}}
	}
	if name == "" || name == "default" {
		return n.byDefault(g, depth)
	}
	if g.function(name) != nil {
		return []jsScope{{mod, name, ""}}
	}
	if len(g.made(false)[name]) > 0 {
		return []jsScope{{mod, "", name}}
	}
	if spec, ok := g.imports[name]; ok {
		if next := n.module(g, spec); next != "" && next != mod {
			return n.exported(next, g.original(name), depth+1)
		}
	}
	for _, m := range jsReExport.FindAllStringSubmatch(g.text, -1) {
		next := n.module(g, m[2])
		if next == "" || next == mod {
			continue
		}
		if m[1] == "" { // export *
			if h := n.files[next]; h.function(name) != nil || len(h.made(false)[name]) > 0 {
				return n.exported(next, name, depth+1)
			}
			continue
		}
		for local, original := range jsNames(m[1]) {
			if local == name {
				return n.exported(next, original, depth+1)
			}
		}
	}
	if s := n.valueOf(g, name, len(g.text), depth); s != nil {
		return s
	}
	return []jsScope{{mod, "", ""}}
}

var (
	jsDefault   = regexp.MustCompile(`\bmodule\s*\.\s*exports\s*=\s*|\bexport\s+default\s+`)
	jsReDefault = regexp.MustCompile(`\bexport\s+\{[^}]*\bdefault\b[^}]*\}\s+from\s+['"]([^'"]+)['"]`)
)

// byDefault is what a module exports as itself: its router, a function
// that makes one, or another module (an index file that hands one on).
func (n *nodeScan) byDefault(g *jsFile, depth int) []jsScope {
	if loc := jsDefault.FindStringIndex(g.text); loc != nil {
		if s := n.mountable(g, initializer(g.text, loc[1]), loc[0], depth+1); len(s) > 0 {
			return s
		}
	} else if m := jsReDefault.FindStringSubmatch(g.text); m != nil {
		if next := n.module(g, m[1]); next != "" && next != g.name {
			return n.exported(next, "", depth+1)
		}
	}
	return []jsScope{{g.name, "", ""}}
}

// jsArg is an argument of a mount, and the place it is written.
type jsArg struct {
	f    *jsFile
	text string
	at   int
}

// jsLoop is a loop over a list: what each element is called in it.
type jsLoop struct {
	list, each string
	start, end int
}

var (
	jsForEach = regexp.MustCompile(`\b([\w$]+)\s*\.\s*(?:forEach|map)\s*\(\s*(?:async\s*)?\(?\s*([\w$]+|\{[^}]*\})`)
	jsForOf   = regexp.MustCompile(`\bfor\s*(?:await\s*)?\(\s*(?:const|let|var)\s+([\w$]+|\{[^}]*\})\s+of\s+([\w$]+)\s*\)`)
)

func (f *jsFile) loops() []jsLoop {
	if f.looped {
		return f.loopList
	}
	f.looped = true
	for _, loc := range jsForEach.FindAllStringSubmatchIndex(f.text, -1) {
		open := loc[3] + strings.IndexByte(f.text[loc[3]:], '(')
		f.loopList = append(f.loopList, jsLoop{f.text[loc[2]:loc[3]], f.text[loc[4]:loc[5]], loc[0], jsCloses(f.text, open)})
	}
	for _, loc := range jsForOf.FindAllStringSubmatchIndex(f.text, -1) {
		end := loc[1] + 300
		if rest := strings.TrimLeft(f.text[loc[1]:], " \t\n"); strings.HasPrefix(rest, "{") {
			end = jsCloses(f.text, len(f.text)-len(rest))
		} else if semi := strings.IndexAny(rest, ";\n"); semi >= 0 {
			end = len(f.text) - len(rest) + semi
		}
		f.loopList = append(f.loopList, jsLoop{f.text[loc[4]:loc[5]], f.text[loc[2]:loc[3]], loc[0], end})
	}
	return f.loopList
}

// elements are the elements of a list, where it is written.
func (n *nodeScan) elements(f *jsFile, name string, depth int) []jsArg {
	if spec, ok := f.imports[name]; ok && depth < 3 {
		if mod := n.module(f, spec); mod != "" && mod != f.name {
			original := f.original(name)
			if original == "" {
				return nil
			}
			return n.elements(n.files[mod], original, depth+1)
		}
		return nil
	}
	loc := regexp.MustCompile(`\b(?:const|let|var)\s+` + regexp.QuoteMeta(name) + `\s*(?::[^=;]+)?=\s*\[`).FindStringIndex(f.text)
	if loc == nil {
		return nil
	}
	end := jsCloses(f.text, loc[1]-1)
	var out []jsArg
	for _, el := range splitOp(strings.TrimSuffix(f.text[loc[1]:min(end, len(f.text))], "]"), ",") {
		if el = strings.TrimSpace(el); el != "" {
			out = append(out, jsArg{f, el, loc[1]})
		}
	}
	return out
}

// eachOf gives the arguments of a mount in a loop once for each element of
// the list: routes.forEach((r) => app.use(r.path, r.router)).
func (n *nodeScan) eachOf(f *jsFile, args []string, at int) [][]jsArg {
	plain := make([]jsArg, len(args))
	for i, a := range args {
		plain[i] = jsArg{f, a, at}
	}
	for _, l := range f.loops() {
		if at < l.start || at > l.end {
			continue
		}
		fields := map[string]string{} // { path, router }
		if strings.HasPrefix(l.each, "{") {
			fields = jsNames(strings.Trim(l.each, "{}"))
		}
		uses := false
		for _, a := range args {
			first, _, _ := strings.Cut(strings.TrimSpace(a), ".")
			_, field := fields[first]
			uses = uses || first == l.each || field
		}
		if !uses {
			continue
		}
		var out [][]jsArg
		for _, el := range n.elements(f, l.list, 0) {
			row := make([]jsArg, len(args))
			for i, a := range args {
				row[i] = jsArg{f, a, at}
				first, rest, _ := strings.Cut(strings.TrimSpace(a), ".")
				prop, tail, _ := strings.Cut(rest, ".")
				if original, ok := fields[first]; ok {
					prop, tail = original, rest
				} else if first != l.each {
					continue
				} else if !strings.HasPrefix(el.text, "{") {
					row[i] = jsArg{el.f, strings.TrimSuffix(el.text+"."+rest, "."), el.at}
					continue
				}
				v, ok := rawProp(el.text, prop)
				if !ok {
					v = prop // { path: '/x', router }
				}
				row[i] = jsArg{el.f, strings.TrimSuffix(v+"."+tail, "."), el.at}
			}
			out = append(out, row)
		}
		if len(out) > 0 {
			return out
		}
	}
	return [][]jsArg{plain}
}

// jsNames reads "{ a, b as c, d: e }": local name -> the name it has there.
func jsNames(list string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "type ")
		original, local := part, part
		for _, sep := range []string{" as ", ":"} {
			if a, b, ok := strings.Cut(part, sep); ok {
				original, local = strings.TrimSpace(a), strings.TrimSpace(b)
			}
		}
		if original != "" && jsHelperName.MatchString(local) {
			out[local] = original
		}
	}
	return out
}

// original is what an imported name is called in its module, "" for the
// module itself.
func (f *jsFile) original(local string) string { return f.named[local] }

// valueOf resolves a variable that holds what a call returned.
func (n *nodeScan) valueOf(f *jsFile, name string, at, depth int) []jsScope {
	re := regexp.MustCompile(`\b(?:const|let|var)\s+` + regexp.QuoteMeta(name) + `\s*(?::[^=;\n]+)?=\s*`)
	init := ""
	for _, loc := range re.FindAllStringIndex(f.text, -1) {
		if init == "" || loc[1] <= at {
			init = initializer(f.text, loc[1])
		}
	}
	if init == "" || init == name {
		return nil
	}
	return n.mountable(f, init, at, depth+1)
}

// mountable resolves an argument of a mount to what is mounted; nil for a
// middleware, or what is not of this repository.
func (n *nodeScan) mountable(f *jsFile, arg string, at, depth int) []jsScope {
	arg = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), "await "))
	if depth > 4 {
		return nil
	}
	for _, re := range []*regexp.Regexp{jsRequireIn, jsImportFn} {
		if m := re.FindStringSubmatch(arg); m != nil {
			mod := n.module(f, m[1])
			if mod == "" || mod == f.name {
				return nil
			}
			name := ""
			if rest := jsMember.FindStringSubmatch(arg[len(m[0]):]); rest != nil {
				name = rest[1]
			}
			return n.exported(mod, name, depth+1)
		}
	}
	m := jsMountable.FindStringSubmatch(arg)
	if m == nil {
		return nil
	}
	first, members := m[1], strings.Split(strings.TrimPrefix(m[2], "."), ".")
	if len(members[0]) == 0 || members[0] == "routes" || members[0] == "middleware" { // koa: router.routes()
		members = nil
	}
	if spec, ok := f.imports[first]; ok {
		mod := n.module(f, spec)
		if mod == "" || mod == f.name {
			return nil
		}
		name := f.original(first)
		if name == "" && len(members) > 0 {
			name = members[0]
		}
		return n.exported(mod, name, depth+1)
	}
	if len(f.made(false)[first]) > 0 {
		return []jsScope{{f.name, f.owner(first, at), first}}
	}
	if f.function(first) != nil {
		return []jsScope{{f.name, first, ""}}
	}
	return n.valueOf(f, first, at, depth)
}

var jsMember = regexp.MustCompile(`^\s*\.\s*([A-Za-z_$][\w$]*)`)

// prefixes reads a mount's first argument: the paths it gives, whether it
// is one that is not written out, or neither (a middleware, a router).
func (n *nodeScan) prefixes(f *jsFile, arg string, at int) (paths []string, unknown bool) {
	arg = strings.TrimSpace(arg)
	if strings.HasPrefix(arg, "[") {
		list, _ := callArgs(arg, 1, 20, jsString)
		for _, el := range list {
			p, u := n.prefixes(f, el, at)
			paths, unknown = append(paths, p...), unknown || u
		}
		return paths, unknown
	}
	if v, holes, end, ok := jsString(arg, 0); ok && strings.TrimSpace(arg[end:]) == "" && len(holes) == 0 {
		return []string{v}, false
	}
	quoted := arg != "" && strings.ContainsAny(arg[:1], "'\"`")
	if !quoted && !jsIdent.MatchString(arg) {
		return nil, false
	}
	v, literal := n.value(f, arg, at, 0)
	if literal && strings.HasPrefix(v, "/") && !strings.Contains(v, "{}") && !strings.Contains(v, "${") {
		return []string{v}, false
	}
	return nil, quoted || jsPrefixName.MatchString(arg)
}

// mounts reads where the files mount routers, again until nothing changes:
// a router may be mounted on one that is itself mounted.
func (n *nodeScan) mounts(files []string) {
	for pass := 0; pass < 6; pass++ {
		next, unsure := map[jsScope][]string{}, map[jsScope]bool{}
		for _, name := range files {
			n.mountsIn(n.files[name], next, unsure)
		}
		same := reflect.DeepEqual(next, n.mount) && reflect.DeepEqual(unsure, n.unsure)
		n.mount, n.unsure = next, unsure
		if same {
			return
		}
	}
}

// mountRow reads the arguments of one mount: use("/api", auth, router),
// use(router), use(mount("/api", router)), register(plugin, { prefix }).
func (n *nodeScan) mountRow(args []jsArg, record func(k jsScope, paths []string, unknown bool)) {
	first := args[0]
	if m := jsKoaMount.FindStringIndex(first.text); m != nil {
		if inner, _ := callArgs(first.text, m[1], 3, jsString); len(inner) > 0 {
			row := make([]jsArg, len(inner))
			for i, a := range inner {
				row[i] = jsArg{first.f, a, first.at}
			}
			n.mountRow(row, record)
			return
		}
	}
	paths, unknown := n.prefixes(first.f, first.text, first.at)
	targets := args
	switch {
	case len(paths) > 0 || unknown:
		targets = args[1:]
	case len(args) == 2 && strings.HasPrefix(args[1].text, "{"):
		if p, ok := n.objectProp(args[1].f, args[1].text, "prefix", args[1].at); ok {
			paths = []string{p}
		} else if _, ok := rawProp(args[1].text, "prefix"); ok {
			unknown = true
		}
		targets = args[:1]
	}
	if len(paths) == 0 {
		paths = []string{""}
	}
	for _, a := range targets {
		for _, k := range n.mountable(a.f, a.text, a.at, 0) {
			record(k, paths, unknown)
		}
	}
}

var jsKoaMount = regexp.MustCompile(`^mount\s*\(`)

func (n *nodeScan) mountsIn(f *jsFile, mount map[jsScope][]string, unsure map[jsScope]bool) {
	record := func(k jsScope, bases []string, prefix string) {
		for _, b := range bases {
			if p := joinPath(b, prefix); !slices.Contains(mount[k], p) && len(mount[k]) < 8 {
				mount[k] = append(mount[k], p)
			}
		}
	}
	servers := f.servers()
	var inside [][2]int // the arguments of mounts
	if strings.Contains(f.text, ".use") || strings.Contains(f.text, ".register") || strings.Contains(f.text, ".route") {
		recv := ""
		for _, loc := range jsMountCall.FindAllStringSubmatchIndex(f.text, -1) {
			if loc[2] >= 0 {
				recv = f.text[loc[2]:loc[3]] // else app.use(…).use(…): the same one
			}
			args, end := callArgs(f.text, loc[1], 12, jsString)
			if len(args) == 0 || !servers[recv] && !jsServerName.MatchString(recv) {
				continue // reports.register(app) is a function of a module
			}
			inside = append(inside, [2]int{loc[1], end})
			bases, known, _ := n.bases(f, recv, loc[0])
			self := jsScope{f.name, f.owner(recv, loc[0]), recv}
			for _, row := range n.eachOf(f, args, loc[0]) {
				n.mountRow(row, func(k jsScope, paths []string, unknown bool) {
					switch {
					case k == self:
					case unknown || !known:
						unsure[k] = true
					default:
						for _, p := range paths {
							record(k, bases, p)
						}
					}
				})
			}
		}
	}
	// A function given a server registers on it.
	if len(servers) == 0 {
		return
	}
	given := func(open int, targets func() []jsScope) {
		for _, span := range inside {
			if span[0] <= open && open <= span[1] {
				return
			}
		}
		args, _ := callArgs(f.text, open, 12, jsString)
		for i, a := range args {
			if !servers[a] {
				continue
			}
			for _, k := range targets() {
				g := n.files[k.file]
				if k.name != "" || g == nil {
					continue
				}
				if k.fn != "" {
					fn := g.function(k.fn)
					if fn == nil || i >= len(fn.params) || !registersOn(g.text[fn.start:min(fn.end, len(g.text))], fn.params[i]) {
						continue
					}
					k.name = fn.params[i]
					g.given(k.name)
				}
				if bases, known, _ := n.bases(f, a, open); known {
					record(k, bases, "")
				} else {
					unsure[k] = true
				}
			}
		}
	}
	for _, loc := range jsReqCall.FindAllStringSubmatchIndex(f.text, -1) {
		spec := f.text[loc[2]:loc[3]]
		given(loc[1], func() []jsScope {
			if mod := n.module(f, spec); mod != "" && mod != f.name {
				return []jsScope{{mod, "", ""}}
			}
			return nil
		})
	}
	for _, loc := range jsAnyCall.FindAllStringSubmatchIndex(f.text, -1) {
		callee := f.text[loc[2]:loc[3]]
		if callee == "require" || callee == "function" || strings.HasSuffix(strings.TrimRight(f.text[:loc[2]], " \t"), "function") {
			continue
		}
		if recv, _, member := strings.Cut(callee, "."); member && servers[recv] {
			continue
		}
		given(loc[1], func() []jsScope { return n.mountable(f, callee, loc[0], 0) })
	}
}

// registersOn reports whether a function's text calls a server's methods
// on a name.
func registersOn(text, name string) bool {
	if name == "" {
		return false
	}
	return regexp.MustCompile(`(?:^|[^\w$.])` + regexp.QuoteMeta(name) + `\s*\.\s*(?:get|post|put|delete|patch|all|use|route|register)\s*\(|[(,]\s*` + regexp.QuoteMeta(name) + `\s*[,)]`).MatchString(text)
}

// module aliases: "@/routes/users" is src/routes/users of the package.
func aliasBases(from, spec string) []string {
	rest := ""
	for _, a := range []string{"@/", "~/"} {
		if r, ok := strings.CutPrefix(spec, a); ok {
			rest = r
		}
	}
	if rest == "" {
		return nil
	}
	root := strings.TrimPrefix(sourceRoot(from), "/")
	return []string{path.Join(root, "src", rest), path.Join(root, rest)}
}
