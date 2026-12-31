package boundary

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Go: net/http (with 1.22 patterns), gorilla/mux, chi, gin, echo, fiber and
// httprouter on the serving side; net/http and resty on the calling one.

var (
	goVerbRoute = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|Any|Get|Post|Put|Delete|Patch|Head|Options|All)\s*\(`)
	goHandle    = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*(HandleFunc|HandlerFunc|Handle|Handler|MethodFunc|Method)\s*\(`)
	goRouterLib = regexp.MustCompile(`go-chi/chi|gin-gonic/gin|labstack/echo|gofiber/fiber|julienschmidt/httprouter|gorilla/mux|bmizerany/pat|kataras/iris`)
	goPath      = regexp.MustCompile(`\.\s*(Path|PathPrefix)\s*\(`)
	goMethods   = regexp.MustCompile(`\.\s*Methods\s*\(`)
	goVerbName  = regexp.MustCompile(`(?:http\.Method|["'` + "`" + `])(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|Get|Post|Put|Delete|Patch|Head|Options)\b`)
	goFuncDecl  = regexp.MustCompile(`(?m)^func\s+(?:\([^)]*\)\s*)?(\w+)\s*(?:\[[^\]]*\])?\(`)
	goRouterArg = regexp.MustCompile(`(\w+)\s+\*?(?:\w+\.)?(?:\w*Router\w*|\w*RouterGroup|\w*RouteRegist(?:er|rar)|IRoutes|Engine|\w*Mux|Group|Echo|App)$`)
	goClosure   = regexp.MustCompile(`\b(\w+)\s*:?=\s*func\s*\(`)
	goImports   = regexp.MustCompile(`(?m)^\s*(?:import\s+)?(?:(\w+)\s+)?"([\w.\-/]+)"\s*$`)
	goGroupVar  = regexp.MustCompile(`\b(\w+)\s*:?=\s*([A-Za-z_][\w.]*)\s*\.\s*(Group|Party|PathPrefix)\s*\(`)
	goNested    = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*(Route|Group)\s*\(`)
	goInner     = regexp.MustCompile(`^\s*func\s*\(\s*(\w+)\s`)
	goNewRouter = regexp.MustCompile(`\b(\w+)\s*:?=\s*(?:httprouter\.New|gin\.(?:New|Default)|echo\.New|fiber\.New|(?:\w+\.)?New\w*(?:Router|Mux|Engine)\w*)\s*\(`)
	goMount     = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*(?:Mount|Handle)\s*\(`)
	goStrip     = regexp.MustCompile(`^http\.StripPrefix\s*\(`)
	goCombo     = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*(?:Combo|Route)\s*\(`)
	goChained   = regexp.MustCompile(`^\s*\.\s*(Get|Post|Put|Delete|Patch|Head)\s*\(`)
	goGroupOf   = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*Group\s*\(`)
	goStep      = regexp.MustCompile(`^\s*\.\s*(Use|GET|POST|PUT|DELETE|PATCH|Get|Post|Put|Delete|Patch)\s*\(`)
	goMatch     = regexp.MustCompile(`\b([A-Za-z_][\w.]*)\s*\.\s*Match\s*\(`)
	goCallee    = regexp.MustCompile(`^([\w.]+)\s*\(`)
	goCallName  = regexp.MustCompile(`^(?:[\w.]*\.)?(\w+)\s*\(`)
	goAnyCall   = regexp.MustCompile(`\b((?:\w+\.)*\w+)\s*\(`)

	goClientVar = regexp.MustCompile(`\b(\w+)\s*(?::?=\s*&?http\.Client\b|\s\*?http\.Client\b|:?=\s*http\.DefaultClient\b|:?=\s*resty\.New\(|:?=\s*[\w.]+\.R\(\))`)
	goHTTPCall  = regexp.MustCompile(`\b([A-Za-z_][\w.]*?)\s*\.\s*(Get|Post|PostForm|Head|Put|Delete|Patch)\s*\(`)
	goNewReq    = regexp.MustCompile(`\bhttp\.NewRequest(WithContext)?\s*\(`)
)

// goRegion is a block whose routes are under a prefix: the function given
// to Route or Group, or a function kept in a variable.
type goRegion struct {
	from, to int
	recv     string // what Route was called on
	param    string // the router's name inside
	prefix   string
	closure  string // for a function in a variable: its key in ext, without the argument
	args     map[string]int
	outer    bool // it takes no router and uses the one around it
	given    bool // param is an argument of the block, and there is a path
}

type goScan struct {
	*textScan
	regions map[string][]goRegion
	// ext holds the prefixes of a router passed to a function, by the
	// function and the argument's position; a function called with several
	// has its routes under each.
	ext     map[string][]string
	mounted map[string][]string // a function that makes a router, or "file\x00variable": where it is mounted
	routers map[*Symbol]map[string]int
	imports map[string]map[string]string
}

const maxPrefixes = 8

func addPrefix(m map[string][]string, key string, prefixes []string) {
	for _, p := range prefixes {
		have := false
		for _, q := range m[key] {
			have = have || q == p
		}
		if !have && len(m[key]) < maxPrefixes {
			m[key] = append(m[key], p)
		}
	}
}

// withoutBase drops a leading part that is only known at run time:
// conf.BaseURL + "/api/v1". It is most often empty, and where it is not,
// callers have it in their base address too.
func withoutBase(p string) string {
	if i := strings.Index(p, "}/"); i > 0 && (strings.HasPrefix(p, "{}/") || strings.HasPrefix(p, "${")) {
		return p[i+1:]
	}
	return p
}

func under(prefixes []string, p string) []string {
	out := make([]string, len(prefixes))
	for i, q := range prefixes {
		out[i] = joinPath(q, p)
	}
	return out
}

func (t *textScan) golang() {
	g := &goScan{textScan: t, regions: map[string][]goRegion{}, ext: map[string][]string{}, mounted: map[string][]string{}, routers: map[*Symbol]map[string]int{}, imports: map[string]map[string]string{}}
	var files []*textFile
	for _, name := range t.order {
		if f := t.files[name]; f.lang == "go" && (strings.Contains(f.text, "http") || strings.Contains(f.text, "outer") || goRouterLib.MatchString(f.text)) {
			files = append(files, f)
		}
	}
	for _, f := range files {
		g.nested(f)
		for _, loc := range goFuncDecl.FindAllStringSubmatchIndex(f.text, -1) {
			params, _ := f.args(loc[1], 20)
			for i, p := range params {
				m := goRouterArg.FindStringSubmatch(p)
				if m == nil {
					continue
				}
				if fn := g.enclosing(f.name, f.line(loc[2])); fn != nil {
					if g.routers[fn] == nil {
						g.routers[fn] = map[string]int{}
					}
					g.routers[fn][m[1]] = i
				}
			}
		}
	}
	// A router passed on or mounted, up to four levels down.
	for pass := 0; pass < 4; pass++ {
		ext, mounted := g.ext, g.mounted
		g.ext, g.mounted = map[string][]string{}, map[string][]string{}
		next := &goScan{textScan: t, regions: g.regions, ext: ext, mounted: mounted, routers: g.routers, imports: g.imports}
		for _, f := range files {
			next.passed(f, g.ext, g.mounted)
		}
	}
	for _, f := range files {
		g.routes(f)
		g.requests(f)
	}
}

// function resolves a call's name to a function, through the file's imports.
func (g *goScan) function(f *textFile, expr string) *Symbol {
	owner, name, dotted := strings.Cut(expr, ".")
	if !dotted {
		name = owner
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	im := g.imports[f.name]
	if im == nil {
		im = map[string]string{}
		g.imports[f.name] = im
		for _, m := range goImports.FindAllStringSubmatch(f.text, -1) {
			local := m[1]
			if local == "" {
				local = path.Base(m[2])
			}
			im[local] = m[2]
		}
	}
	from, imported := im[owner]
	var found *Symbol
	n := 0
	for _, s := range g.byName[name] {
		if routeLang(s.File) != "go" {
			continue
		}
		dir := path.Dir(s.File)
		switch {
		case dotted && imported && dir != "." && !strings.HasSuffix("/"+from, "/"+dir) && !strings.HasSuffix("/"+from, "/"+path.Join(path.Base(path.Dir(dir)), path.Base(dir))):
			continue // another package's
		case dotted && imported && s.Parent != "":
			continue
		case !dotted && (dir != path.Dir(f.name) || s.Parent != ""):
			continue // a name alone is of this package
		}
		found = s
		n++
	}
	if n == 1 {
		return found
	}
	return nil
}

func fnKey(s *Symbol) string { return s.File + "\x00" + s.Qualified }

// nested reads r.Route("/api", func(r chi.Router) { … }), r.Group(func…),
// m.Group("/api", func() { m.Get(…) }), and register := func(r Router) { … }.
func (g *goScan) nested(f *textFile) {
	for _, loc := range goNested.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := f.args(loc[1], 4)
		at := -1
		for i, a := range args {
			if strings.HasPrefix(a, "func") {
				at = i
				break
			}
		}
		if at < 0 || at > 1 {
			continue
		}
		r := goRegion{from: loc[1], to: blockEnd(f.text, loc[1], f.str), recv: f.text[loc[2]:loc[3]]}
		if m := goInner.FindStringSubmatch(args[at]); m != nil {
			r.param, r.given = m[1], at == 1
		} else {
			r.param = r.recv // the block uses the router it is given to
		}
		if at == 1 {
			v, lit := g.value(f, args[0], loc[0], 0)
			if e := strings.TrimSpace(args[0]); !lit && e != `""` {
				v = "\x00"
			} else if !lit {
				v = ""
			}
			r.prefix = withoutBase(v)
		}
		g.regions[f.name] = append(g.regions[f.name], r)
	}
	for _, loc := range goClosure.FindAllStringSubmatchIndex(f.text, -1) {
		params, end := f.args(loc[1], 20)
		r := goRegion{from: loc[1], args: map[string]int{}, closure: f.name + "\x00" + f.text[loc[2]:loc[3]]}
		for i, p := range params {
			if m := goRouterArg.FindStringSubmatch(p); m != nil {
				r.args[m[1]] = i
			}
		}
		r.outer = len(params) == 0 || (len(params) == 1 && params[0] == "")
		if open := strings.IndexByte(f.text[min(end, len(f.text)):], '{'); (len(r.args) > 0 || r.outer) && open >= 0 {
			r.to = blockEnd(f.text, end+open+1, f.str)
			g.regions[f.name] = append(g.regions[f.name], r)
		}
	}
}

// blockEnd is the offset where the parenthesis opened before i closes.
func blockEnd(s string, i int, str stringReader) int {
	depth := 0
	for ; i < len(s); i++ {
		if startsString(s[i]) {
			if _, _, e, ok := str(s, i); ok {
				i = e - 1
				continue
			}
		}
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return len(s)
}

// prefix lists the paths a router's routes are under, where it is used.
// One holds \x00 when part of it is not written out.
func (g *goScan) prefix(f *textFile, recv string, at, depth int) []string {
	if depth > 12 {
		return []string{""}
	}
	var best *goRegion
	for i := range g.regions[f.name] {
		r := &g.regions[f.name][i]
		_, arg := r.args[recv]
		arg = arg || (r.outer && len(g.ext[r.closure+"#0"]) > 0)
		if r.from <= at && at < r.to && (r.param == recv || arg) && (best == nil || r.from > best.from) {
			best = r
		}
	}
	in := g.enclosing(f.name, f.line(at))
	from := 0
	if in != nil && in.Line >= 1 && in.Line <= len(f.starts) {
		from = f.starts[in.Line-1]
	}
	// A group made in this function, below the block it is in.
	var decl []int
	for _, loc := range f.outside(f.find(goGroupVar)) {
		if f.text[loc[2]:loc[3]] == recv && loc[0] < at && loc[0] >= from {
			decl = loc
		}
	}
	if decl != nil && (best == nil || decl[0] > best.from) {
		args, _ := f.args(decl[1], 2)
		if len(args) > 0 && !strings.HasPrefix(args[0], "func") {
			v, lit := g.value(f, args[0], decl[0], 0)
			if e := strings.TrimSpace(args[0]); !lit && e != `""` {
				v = "\x00"
			} else if !lit {
				v = ""
			}
			return under(g.prefix(f, f.text[decl[4]:decl[5]], decl[0], depth+1), withoutBase(v))
		}
	}
	if best != nil {
		if best.closure != "" {
			if p := g.ext[best.closure+"#"+itoa(best.args[recv])]; p != nil {
				return p
			}
			return []string{""}
		}
		return under(g.prefix(f, best.recv, best.from-1, depth+1), best.prefix)
	}
	if in != nil {
		if i, ok := g.routers[in][recv]; ok {
			if p := g.ext[fnKey(in)+"#"+itoa(i)]; p != nil {
				return p
			}
			return []string{""}
		}
		for _, loc := range f.outside(f.find(goNewRouter)) {
			if f.text[loc[2]:loc[3]] == recv && loc[0] >= from && loc[0] < at {
				if p := g.mounted[f.name+"\x00"+recv]; p != nil {
					return p
				}
				if p := g.mounted[fnKey(in)]; p != nil {
					return p
				}
			}
		}
	}
	return []string{""}
}

// passed learns the prefix of a router handed to another function
// (users.Register(api.Group("/users"))) or mounted (r.Mount("/users", users.Routes())).
func (g *goScan) passed(f *textFile, ext, mounted map[string][]string) {
	hand := func(key string, params map[string]int, args []string, at int) {
		for _, i := range params {
			if i >= len(args) {
				continue
			}
			var p []string
			if m := goGroupIn.FindStringSubmatchIndex(args[i]); m != nil {
				if in, _ := callArgs(args[i], m[1], 1, f.str); len(in) > 0 {
					v, lit := g.value(f, in[0], at, 0)
					if !lit && in[0] != `""` {
						v = "\x00"
					}
					p = under(g.prefix(f, args[i][m[2]:m[3]], at, 0), withoutBase(v))
				}
			} else if txtIdent.MatchString(args[i]) {
				p = g.prefix(f, args[i], at, 0)
			}
			addPrefix(ext, key+"#"+itoa(i), p)
		}
	}
	closures := map[string]*goRegion{}
	for i := range g.regions[f.name] {
		if r := &g.regions[f.name][i]; r.closure != "" {
			closures[r.closure] = r
		}
	}
	for _, loc := range f.outside(f.find(goAnyCall)) {
		name := f.text[loc[2]:loc[3]]
		if strings.HasSuffix(strings.TrimRight(f.text[max(0, loc[0]-6):loc[0]], " "), "func") || strings.HasPrefix(name, "func") {
			continue
		}
		if r := closures[f.name+"\x00"+name]; r != nil {
			args, _ := f.args(loc[1], 20)
			hand(r.closure, r.args, args, loc[0])
			continue
		}
		if g.byName[name[strings.LastIndexByte(name, '.')+1:]] == nil {
			continue
		}
		fn := g.function(f, name)
		if fn == nil || len(g.routers[fn]) == 0 || (fn.File == f.name && f.line(loc[0]) == fn.Line) {
			continue
		}
		args, _ := f.args(loc[1], 20)
		hand(fnKey(fn), g.routers[fn], args, loc[0])
	}
	// The block of a group, given by name: r.Route("/users", users.Routes).
	for _, loc := range f.outside(f.find(goNested)) {
		args, _ := f.args(loc[1], 4)
		if len(args) < 2 || !txtIdent.MatchString(args[1]) {
			continue
		}
		v, lit := g.value(f, args[0], loc[0], 0)
		if !lit {
			continue
		}
		p := under(g.prefix(f, f.text[loc[2]:loc[3]], loc[0], 0), v)
		if r := closures[f.name+"\x00"+args[1]]; r != nil {
			i := 0
			for _, n := range r.args {
				i = n
			}
			addPrefix(ext, r.closure+"#"+itoa(i), p)
		} else if fn := g.function(f, args[1]); fn != nil {
			for _, i := range g.routers[fn] {
				addPrefix(ext, fnKey(fn)+"#"+itoa(i), p)
			}
		}
	}
	for _, loc := range f.outside(f.find(goMount)) {
		args, _ := f.args(loc[1], 2)
		if len(args) < 2 {
			continue
		}
		v, lit := g.value(f, args[0], loc[0], 0)
		if !lit || !strings.HasPrefix(v, "/") {
			continue
		}
		what := args[1]
		if strings.Contains(f.text[loc[0]:loc[1]], "Handle") {
			// http.Handle("/api/", http.StripPrefix("/api", mux)): the inner
			// router sees the path without the prefix.
			m := goStrip.FindStringIndex(what)
			if m == nil {
				continue
			}
			in, _ := callArgs(what, m[1], 2, f.str)
			if len(in) < 2 {
				continue
			}
			what = in[1]
		}
		p := under(g.prefix(f, f.text[loc[2]:loc[3]], loc[0], 0), strings.TrimRight(v, "/"))
		if m := goCallee.FindStringSubmatch(what); m != nil {
			if fn := g.function(f, m[1]); fn != nil {
				addPrefix(mounted, fnKey(fn), p)
			}
		} else if txtIdent.MatchString(what) {
			addPrefix(mounted, f.name+"\x00"+what, p)
		}
	}
}

var goGroupIn = regexp.MustCompile(`^([A-Za-z_][\w.]*)\s*\.\s*(?:Group|Party)\s*\(`)

func (g *goScan) routes(f *textFile) {
	lib := goRouterLib.MatchString(f.text)
	{
		for _, loc := range f.code(goVerbRoute) {
			recv, verb := f.text[loc[2]:loc[3]], strings.ToUpper(f.text[loc[4]:loc[5]])
			args, _ := f.args(loc[1], 12)
			if len(args) < 2 || recv == "http" {
				continue
			}
			// A router of the project's own: r.GET("/x", h) is a route by its
			// form, r.Get("/x", h) when h takes a request, or r is what a
			// group gives to its block.
			if !lib && f.text[loc[4]:loc[5]] != verb && !g.ofGroup(f, recv, loc[0]) {
				if last := g.within(f, args[len(args)-1]); !strings.HasPrefix(last, "func(") {
					if h := g.goHandler(f, last); h == nil || !g.handles(h) {
						continue
					}
				}
			}
			if verb == "ANY" || verb == "ALL" {
				verb = "*"
			}
			g.route(f, recv, verb, args[0], args[len(args)-1], loc[0], false)
		}
	}
	for _, loc := range f.code(goMatch) { // g.Match([]string{"GET"}, "/x", h)
		if args, _ := f.args(loc[1], 12); len(args) > 2 {
			for _, v := range goVerbs(args[0]) {
				g.route(f, f.text[loc[2]:loc[3]], v, args[1], args[len(args)-1], loc[0], false)
			}
		}
	}
	for _, loc := range f.code(goHandle) {
		recv, form := f.text[loc[2]:loc[3]], f.text[loc[4]:loc[5]]
		args, end := f.args(loc[1], 5)
		switch {
		case len(args) == 3 || (len(args) > 3 && lib): // Handle("GET", "/x", h)
			if v, lit := g.value(f, args[0], loc[0], 0); lit && httpMethod[strings.ToUpper(v)] {
				g.route(f, recv, v, args[1], args[len(args)-1], loc[0], false)
			} else if m := goVerbName.FindStringSubmatch(args[0]); m != nil {
				g.route(f, recv, m[1], args[1], args[len(args)-1], loc[0], false)
			}
		case len(args) == 2 && (form == "HandleFunc" || form == "Handle"):
			if goStrip.MatchString(args[1]) {
				continue // a mount
			}
			verbs := goVerbsAfter(f, end)
			if len(verbs) == 0 {
				verbs = []string{"*"}
			}
			for _, v := range verbs {
				g.route(f, recv, v, args[0], args[1], loc[0], false)
			}
		}
	}
	// g.Group("/x").Use(auth).POST("/y", h): the router has no name.
	for _, loc := range f.outside(f.find(goGroupOf)) {
		args, end := f.args(loc[1], 8)
		if len(args) == 0 || strings.HasPrefix(args[len(args)-1], "func") {
			continue
		}
		v, lit := g.value(f, args[0], loc[0], 0)
		if e := strings.TrimSpace(args[0]); !lit && e != `""` {
			continue
		} else if !lit {
			v = ""
		}
		for steps := 0; end < len(f.text) && steps < 6; steps++ {
			m := goStep.FindStringSubmatchIndex(f.text[end+1:])
			if m == nil {
				break
			}
			at := end + 1 + m[1]
			hs, stop := f.args(at, 12)
			if verb := f.text[end+1+m[2] : end+1+m[3]]; verb != "Use" && len(hs) > 1 {
				if p, lit := g.value(f, hs[0], at, 0); lit || hs[0] == `""` {
					if !lit {
						p = ""
					}
					g.route(f, f.text[loc[2]:loc[3]], strings.ToUpper(verb), strconv.Quote(joinPath(withoutBase(v), p)), hs[len(hs)-1], loc[0], false)
				}
			}
			end = stop
		}
	}
	// One path, then a handler for each method: m.Combo("/x").Get(a).Post(b).
	for _, loc := range f.code(goCombo) {
		args, end := f.args(loc[1], 8)
		if len(args) == 0 || strings.HasPrefix(args[len(args)-1], "func") {
			continue
		}
		for end < len(f.text) {
			m := goChained.FindStringSubmatchIndex(f.text[end+1:])
			if m == nil {
				break
			}
			at := end + 1 + m[1]
			hs, stop := f.args(at, 12)
			if len(hs) == 0 {
				break
			}
			g.route(f, f.text[loc[2]:loc[3]], strings.ToUpper(f.text[end+1+m[2]:end+1+m[3]]), args[0], hs[len(hs)-1], loc[0], false)
			end = stop
		}
	}
	// gorilla: r.Methods("GET").Path("/x").Handler(h), in any order.
	if strings.Contains(f.text, "gorilla/mux") {
		for _, loc := range f.code(goPath) {
			start, stop := chainAround(f.text, loc[0], f.str)
			chain := f.text[start:stop]
			if strings.Contains(chain, ".Subrouter(") {
				continue
			}
			h := regexp.MustCompile(`\.\s*(?:Handler|HandlerFunc)\s*\(`).FindStringIndex(chain)
			if h == nil {
				continue
			}
			args, _ := f.args(loc[1], 1)
			hargs, _ := callArgs(chain, h[1], 1, f.str)
			if len(args) == 0 || len(hargs) == 0 {
				continue
			}
			recv := regexp.MustCompile(`^\s*([\w.]*\w)`).FindString(chain)
			recv = strings.TrimSpace(recv)
			for _, m := range []string{".Methods", ".Path", ".PathPrefix", ".Handler", ".HandlerFunc", ".Name", ".Queries"} {
				recv = strings.TrimSuffix(recv, m)
			}
			verbs := []string{"*"}
			if m := goMethods.FindStringIndex(chain); m != nil {
				vargs, _ := callArgs(chain, m[1], 8, f.str)
				if v := goVerbs(strings.Join(vargs, ",")); len(v) > 0 {
					verbs = v
				}
			}
			for _, v := range verbs {
				g.route(f, recv, v, args[0], hargs[0], loc[0], f.text[loc[2]:loc[3]] == "PathPrefix")
			}
		}
	}
}

// chainAround is the statement of chained calls an offset is in.
func chainAround(s string, at int, str stringReader) (start, stop int) {
	start = strings.LastIndexByte(s[:at], '\n') + 1
	for start > 0 {
		prev := strings.LastIndexByte(s[:start-1], '\n') + 1
		if !strings.HasPrefix(strings.TrimSpace(s[start:]), ".") && !strings.HasSuffix(strings.TrimRight(s[prev:start], " \t\n"), ".") {
			break
		}
		start = prev
	}
	depth := 0
	for i := start; i < len(s); i++ {
		if startsString(s[i]) {
			if _, _, e, ok := str(s, i); ok {
				i = e - 1
				continue
			}
		}
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '\n':
			if depth <= 0 && !strings.HasSuffix(strings.TrimRight(s[start:i], " \t"), ".") && !strings.HasPrefix(strings.TrimLeft(s[i:], " \t\n"), ".") {
				return start, i
			}
		}
	}
	return start, len(s)
}

func goVerbs(s string) []string {
	var out []string
	for _, m := range goVerbName.FindAllStringSubmatch(s, -1) {
		if v := strings.ToUpper(m[1]); v != "HEAD" && v != "OPTIONS" {
			out = append(out, v)
		}
	}
	return out
}

// goVerbsAfter reads a .Methods("GET") chained to a call that ends at end.
func goVerbsAfter(f *textFile, end int) []string {
	if end >= len(f.text) {
		return nil
	}
	rest := f.text[end+1:]
	if loc := goMethods.FindStringIndex(rest); loc != nil && strings.TrimSpace(rest[:loc[0]]) == "" {
		args, _ := callArgs(rest, loc[1], 8, f.str)
		return goVerbs(strings.Join(args, ","))
	}
	return nil
}

func (g *goScan) route(f *textFile, recv, verb, pathExpr, handler string, at int, below bool) {
	line := f.line(at)
	p, lit := g.value(f, pathExpr, at, 0)
	if v, _, _, ok := f.str(strings.TrimSpace(pathExpr), 0); ok && v == "" {
		p, lit = "", true
	}
	if !lit {
		if strings.HasPrefix(strings.TrimSpace(pathExpr), `"`) || strings.Contains(pathExpr, "+") {
			g.gap(f, line, "a route that is not written in this file")
		}
		return
	}
	// Go 1.22: "GET /orders/{id}", with an optional host.
	if v, rest, ok := strings.Cut(p, " "); ok && httpMethod[v] {
		verb, p = v, strings.TrimSpace(rest)
		if i := strings.IndexByte(p, '/'); i > 0 {
			p = p[i:]
		}
	}
	p = withoutBase(p)
	p = goWild.ReplaceAllString(p, "{$1}") // gin's and httprouter's "*filepath"
	if p != "" && !strings.HasPrefix(p, "/") {
		if !goBarePath.MatchString(p) || !strings.Contains(f.text, "gin-gonic/gin") {
			return
		}
		p = "/" + p // gin joins with a slash
	}
	p = strings.ReplaceAll(strings.ReplaceAll(p, "{$}", ""), "...}", "}")
	var fulls []string
	for _, prefix := range g.prefix(f, recv, at, 0) {
		if strings.Contains(prefix, "\x00") {
			g.gap(f, line, "a route under a group whose prefix is not written in this file")
			continue
		}
		fulls = append(fulls, joinPath(prefix, p))
	}
	var h *Symbol
	handler = g.within(f, handler)
	if txtIdent.MatchString(handler) {
		if h = g.goHandler(f, handler); h == nil {
			h = unnamed
		} else if !g.handles(h) {
			h = nil // an encoder or a middleware beside the handler
		}
	}
	verbs := []string{verb}
	if verb == "*" && h != nil && h != unnamed {
		verbs = g.bodyVerbs(h)
	}
	for _, v := range verbs {
		for _, full := range fulls {
			g.serve(f, v, full, "go-http", line, h)
			if below {
				g.serve(f, v, joinPath(full, "{}"), "go-http", line, h)
			}
		}
	}
}

// within gives the function in http.HandlerFunc(h) or auth(h), and
// s.handleOrders for s.handleOrders(), which makes the handler.
func (g *goScan) within(f *textFile, handler string) string {
	handler = strings.TrimSpace(handler)
	for i := 0; i < 3 && !strings.HasPrefix(handler, "func"); i++ {
		m := goCallName.FindStringIndex(handler)
		if m == nil {
			break
		}
		in, _ := callArgs(handler, m[1], 3, f.str)
		if len(in) == 0 || in[len(in)-1] == "" || (len(in) > 1 && !txtIdent.MatchString(in[len(in)-1])) {
			break
		}
		handler = in[len(in)-1]
	}
	return strings.TrimSuffix(handler, "()")
}

// ofGroup reports whether a name is the router that a group with a path gives
// to its block: x.Group("/api", func(r Router) { r.Get(…) }).
func (g *goScan) ofGroup(f *textFile, recv string, at int) bool {
	for i := range g.regions[f.name] {
		if r := &g.regions[f.name][i]; r.given && r.param == recv && r.from <= at && at < r.to {
			return true
		}
	}
	return false
}

// goHandler is the function a route names: a package's through the import,
// a method by its name.
func (g *goScan) goHandler(f *textFile, expr string) *Symbol {
	if fn := g.function(f, expr); fn != nil {
		return fn
	}
	if owner, _, dotted := strings.Cut(expr, "."); dotted && g.imports[f.name][owner] != "" {
		return nil // a package that is not in the repository, or a name it has twice
	}
	if h := g.methodOf(f, expr); h != nil {
		return h
	}
	return g.handler(f, expr)
}

// methodOf finds a.orders.Create by the type orders is declared with, and
// otherwise as the one method of that name that takes a request.
func (g *goScan) methodOf(f *textFile, expr string) *Symbol {
	parts := strings.Split(expr, ".")
	if len(parts) < 2 {
		return nil
	}
	name, owner := parts[len(parts)-1], parts[len(parts)-2]
	var takes []*Symbol
	for _, s := range g.byName[name] {
		if s.Parent != "" && routeLang(s.File) == "go" && !testDir.MatchString("/"+s.File) && g.handles(s) {
			takes = append(takes, s)
		}
	}
	if len(takes) < 2 {
		if len(takes) == 1 {
			return takes[0]
		}
		return nil
	}
	re := g.assigns["type "+owner]
	if re == nil {
		re = regexp.MustCompile(`\b` + regexp.QuoteMeta(owner) + `\s+\*?(?:\w+\.)?([A-Z]\w*)\b|\b` + regexp.QuoteMeta(owner) + `\s*:?=\s*&?(?:\w+\.)?(?:New)?([A-Z]\w*)\s*[({]`)
		g.assigns["type "+owner] = re
	}
	files := []*textFile{f}
	for _, other := range g.order {
		if o := g.files[other]; o != f && o.lang == "go" && path.Dir(other) == path.Dir(f.name) {
			files = append(files, o)
		}
	}
	for _, o := range files {
		for _, m := range o.find(re) {
			at := 2
			if m[2] < 0 {
				at = 4
			}
			typ := o.text[m[at]:m[at+1]]
			var found *Symbol
			n := 0
			for _, s := range takes {
				if s.Parent == typ {
					found = s
					n++
				}
			}
			if n == 1 {
				return found
			}
		}
	}
	return nil
}

var goHandles = regexp.MustCompile(`\*(?:\w+\.)?\w*Context\b|\*http\.Request\b|\b(?:gin|echo|iris)\.Context\b|\bfiber\.Ctx\b|\bhttprouter\.Params\b|\bhttp\.Handler(?:Func)?\b|\bgin\.HandlerFunc\b|\becho\.HandlerFunc\b|\bfiber\.Handler\b`)

// handles reports whether a function takes a request, or returns what does.
func (g *goScan) handles(h *Symbol) bool {
	f := g.files[h.File]
	if f == nil || h.Line < 1 || h.Line > len(f.lines) {
		return true
	}
	decl := strings.Join(f.lines[h.Line-1:min(len(f.lines), h.Line+4)], "\n")
	if i := strings.Index(decl, "{\n"); i >= 0 {
		decl = decl[:i]
	}
	return goHandles.MatchString(decl)
}

var goBarePath = regexp.MustCompile(`^[\w\-]+(?:/[\w\-:{}]+)*$`)

var goWild = regexp.MustCompile(`\*(\w+)`)

var goBodyVerb = regexp.MustCompile(`(?:\.Method\s*[!=]=\s*|\bcase\s+(?:[^:\n]*,\s*)?)(?:http\.Method|")(Get|Post|Put|Delete|Patch|GET|POST|PUT|DELETE|PATCH)\b`)

// bodyVerbs are the methods a handler of net/http tells apart itself:
// if r.Method != http.MethodPost { … }, switch r.Method { case … }.
func (g *goScan) bodyVerbs(h *Symbol) []string {
	f := g.files[h.File]
	if f == nil || h.Line < 1 || h.End > len(f.lines) {
		return []string{"*"}
	}
	body := strings.Join(f.lines[h.Line-1:h.End], "\n")
	if !strings.Contains(body, ".Method") {
		return []string{"*"}
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range goBodyVerb.FindAllStringSubmatch(body, -1) {
		if v := strings.ToUpper(m[1]); !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

func (g *goScan) requests(f *textFile) {
	clients := map[string]bool{"http": true}
	for _, m := range goClientVar.FindAllStringSubmatch(f.text, -1) {
		clients[m[1]] = true
	}
	for _, loc := range f.code(goHTTPCall) {
		recv, verb := f.text[loc[2]:loc[3]], strings.ToUpper(f.text[loc[4]:loc[5]])
		last := recv
		if i := strings.LastIndexByte(recv, '.'); i >= 0 {
			last = recv[i+1:]
		}
		if !clients[last] {
			continue
		}
		args, _ := f.args(loc[1], 4)
		if len(args) == 0 || args[0] == "" {
			continue
		}
		if last != "http" && len(args) > 1 && goRouterLib.MatchString(f.text) && strings.HasPrefix(args[0], `"/`) {
			continue // a route
		}
		if verb == "POSTFORM" {
			verb = "POST"
		}
		g.send(f, verb, "", args[0], "", "net/http", loc[0])
	}
	for _, loc := range f.code(goNewReq) {
		args, _ := f.args(loc[1], 4)
		if loc[2] >= 0 && len(args) > 0 {
			args = args[1:]
		}
		if len(args) < 2 {
			continue
		}
		verb := ""
		if args[0] == `""` {
			verb = "GET"
		}
		g.send(f, verb, args[0], args[1], "", "net/http", loc[0])
	}
}
