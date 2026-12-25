package boundary

import (
	"regexp"
	"strings"
)

// Rust: actix-web, axum and Rocket on the serving side, reqwest on the
// calling one.

var (
	rsAttr     = regexp.MustCompile(`(?m)^[ \t]*#\[(?:\w+::)?(get|post|put|delete|patch|head|options)\(\s*"([^"]*)"`)
	rsRoute    = regexp.MustCompile(`\.\s*route\s*\(`)
	rsScope    = regexp.MustCompile(`\bscope\s*\(`)
	rsResource = regexp.MustCompile(`\bresource\s*\(`)
	rsNest     = regexp.MustCompile(`\.\s*(nest|nest_service)\s*\(`)
	rsMount    = regexp.MustCompile(`\.\s*mount\s*\(`)
	rsWebTo    = regexp.MustCompile(`(?:web::)?\b(get|post|put|delete|patch|head|route)\(\)\s*(?:\.\s*\w+\([^()]*\)\s*)*\.\s*to(?:_async)?\s*\(\s*([\w:]+)`)
	rsAxum     = regexp.MustCompile(`(?:^|[.\s:(])(get|post|put|delete|patch|head|any)\s*\(\s*([A-Za-z_][\w:]*|\|)`)
	rsMethod   = regexp.MustCompile(`Method::(GET|POST|PUT|DELETE|PATCH|HEAD)`)
	rsService  = regexp.MustCompile(`\.\s*(service|configure|merge)\s*\(\s*([A-Za-z_][\w:]*)\s*(\(|\))`)
	rsCallee   = regexp.MustCompile(`^([A-Za-z_][\w:]*)\s*(?:\(|$)`)
	rsCall     = regexp.MustCompile(`(\breqwest::(?:blocking::)?|\.\s*)(get|post|put|delete|patch|head)\s*\(`)
	rsRequest  = regexp.MustCompile(`\.\s*request\s*\(\s*(?:reqwest::|http::)?Method::(\w+)\s*,`)
	rsRoutes   = regexp.MustCompile(`routes!\s*\[([^\]]*)\]`)
	rsRoutesFn = regexp.MustCompile(`\b((?:\w+::)*\w*routes)\s*\(\s*\)`)
	rsAs       = regexp.MustCompile(`\b((?:\w+::)+\w+)\s+as\s+(\w+)`)
	rsWord     = regexp.MustCompile(`[A-Za-z_][\w:]*`)
)

type rsScan struct {
	*textScan
	under map[string]string // a function's name -> the prefix it is registered under
	// Rocket mounts lists of handlers, and a handler that is in none of
	// them is not served where its attribute says.
	mounted map[*Symbol]string
	rocket  bool
	alias   map[string]string // a name given with "as" -> what it stands for
	areas   map[string][]rsArea
}

// rsArea is the text inside a scope or a nest, whose routes are under it.
type rsArea struct {
	from, to int
	prefix   string
}

// resolve finds a function by the name it has here, which may be one it is
// imported or passed on under: pub use core::routes as core_routes.
func (r *rsScan) resolve(f *textFile, expr string) *Symbol {
	if h := r.handler(f, expr); h != nil {
		return h
	}
	if at := r.alias[expr[strings.LastIndexByte(expr, ':')+1:]]; at != "" {
		return r.handler(f, at)
	}
	return nil
}

func (t *textScan) rust() {
	r := &rsScan{textScan: t, under: map[string]string{}, mounted: map[*Symbol]string{}, alias: map[string]string{}, areas: map[string][]rsArea{}}
	var files []*textFile
	for _, name := range t.order {
		if f := t.files[name]; f.lang == "rust" {
			files = append(files, f)
			r.scopes(f)
			for _, m := range rsAs.FindAllStringSubmatch(f.text, -1) {
				if _, twice := r.alias[m[2]]; twice && r.alias[m[2]] != m[1] {
					r.alias[m[2]] = "" // two things have the name
				} else {
					r.alias[m[2]] = m[1]
				}
			}
		}
	}
	for pass := 0; pass < 3; pass++ {
		for _, f := range files {
			r.registered(f)
		}
	}
	for _, f := range files {
		r.routes(f)
		r.requests(f)
	}
}

func (r *rsScan) scopes(f *textFile) {
	for _, loc := range rsScope.FindAllStringIndex(f.text, -1) {
		args, end := f.args(loc[1], 1)
		if v, _, _, ok := f.str(first(args), 0); ok {
			// The scope is an argument of .service( … ): what is chained to it
			// runs to the end of that argument.
			r.areas[f.name] = append(r.areas[f.name], rsArea{end, blockEnd(f.text, min(end+1, len(f.text)), f.str), v})
		}
	}
	for _, loc := range rsNest.FindAllStringIndex(f.text, -1) {
		args, _ := f.args(loc[1], 2)
		if v, _, _, ok := f.str(first(args), 0); ok {
			r.areas[f.name] = append(r.areas[f.name], rsArea{loc[1], blockEnd(f.text, loc[1], f.str), v})
		}
	}
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// at is the prefix of a route written at an offset.
func (r *rsScan) at(f *textFile, offset int) string {
	p := ""
	if in := r.enclosing(f.name, f.line(offset)); in != nil {
		p = r.under[in.Name]
	}
	for _, a := range r.areas[f.name] { // in the order they open: outer first
		if a.from <= offset && offset < a.to {
			p = joinPath(p, a.prefix)
		}
	}
	return p
}

// registered learns the prefix of what is registered by name: .service(list),
// .configure(routes), .nest("/api", users::router()), mount("/api", routes![list]).
func (r *rsScan) registered(f *textFile) {
	for _, loc := range rsService.FindAllStringSubmatchIndex(f.text, -1) {
		name := f.text[loc[4]:loc[5]]
		if p := r.at(f, loc[0]); p != "" && name != "web::scope" && name != "scope" {
			r.under[name[strings.LastIndexByte(name, ':')+1:]] = p
		}
	}
	for _, loc := range rsNest.FindAllStringIndex(f.text, -1) {
		args, _ := f.args(loc[1], 2)
		if len(args) == 2 {
			if m := rsCallee.FindStringSubmatch(args[1]); m != nil && !strings.HasPrefix(args[1], "Router") {
				r.under[m[1][strings.LastIndexByte(m[1], ':')+1:]] = r.at(f, loc[1]+len(args[0])+1)
			}
		}
	}
	for _, loc := range rsMount.FindAllStringIndex(f.text, -1) {
		args, _ := f.args(loc[1], 2)
		if len(args) != 2 {
			continue
		}
		// "/api", or [base, "/api"].concat(): what is written out of it.
		p := ""
		for i := 0; i < len(args[0]); i++ {
			if v, _, e, ok := f.str(args[0], i); ok {
				p = joinPath(p, v)
				i = e - 1
			}
		}
		if p == "" {
			continue
		}
		r.rocket = true
		if m := rsRoutes.FindStringSubmatch(args[1]); m != nil {
			r.mount(f, m[1], p)
		} else if m := rsCallee.FindStringSubmatch(args[1]); m != nil {
			r.mountFrom(r.resolve(f, m[1]), p, 0)
		}
	}
}

// mount puts the functions of a routes![…] list under a prefix.
func (r *rsScan) mount(f *textFile, list, p string) {
	for _, w := range rsWord.FindAllString(list, -1) {
		if h := r.resolve(f, w); h != nil {
			r.mounted[h] = p
		}
	}
}

// mountFrom follows a function that returns routes: its own routes![…],
// and the functions of that kind it calls.
func (r *rsScan) mountFrom(fn *Symbol, p string, depth int) {
	if fn == nil || depth > 4 {
		return
	}
	f := r.files[fn.File]
	if f == nil || fn.Line < 1 || fn.End > len(f.lines) {
		return
	}
	body := strings.Join(f.lines[fn.Line-1:fn.End], "\n")
	for _, m := range rsRoutes.FindAllStringSubmatch(body, -1) {
		r.mount(f, m[1], p)
	}
	for _, m := range rsRoutesFn.FindAllStringSubmatch(body, -1) {
		if next := r.resolve(f, m[1]); next != nil && next != fn {
			r.mountFrom(next, p, depth+1)
		}
	}
}

func (r *rsScan) routes(f *textFile) {
	for _, loc := range rsAttr.FindAllStringSubmatchIndex(f.text, -1) {
		line := f.line(loc[2])
		var h *Symbol
		for _, s := range r.byFile[f.name] {
			if (s.Kind == "function" || s.Kind == "method") && s.End >= line && s.Line >= line-6 && (h == nil || s.Line < h.Line) {
				h = s
			}
		}
		if h == nil {
			continue
		}
		p := f.text[loc[4]:loc[5]]
		if i := strings.IndexByte(p, '?'); i >= 0 {
			p = p[:i] // Rocket: "/orders?<page>"
		}
		prefix, known := r.mounted[h]
		if r.rocket && !known {
			r.gap(f, line, "a route under a group whose prefix is not written in this file")
			continue
		}
		if !known {
			prefix = r.under[h.Name]
		}
		r.serve(f, f.text[loc[2]:loc[3]], joinPath(prefix, p), "rust-http", line, h)
	}
	for _, loc := range rsRoute.FindAllStringIndex(f.text, -1) {
		args, _ := f.args(loc[1], 3)
		if len(args) < 2 {
			continue // resource("/x").route(web::get().to(h))
		}
		p, lit := r.value(f, args[0], loc[0], 0)
		line := f.line(loc[1] - 1)
		if v, _, _, ok := f.str(args[0], 0); ok && v == "" {
			p, lit = "", true
		}
		if !lit {
			r.gap(f, line, "a route that is not written in this file")
			continue
		}
		r.methods(f, args[1], joinPath(r.at(f, loc[0]), p), line)
	}
	for _, loc := range rsResource.FindAllStringIndex(f.text, -1) {
		args, end := f.args(loc[1], 1)
		if p, _, _, ok := f.str(first(args), 0); ok {
			stop := blockEnd(f.text, min(end+1, len(f.text)), f.str)
			r.methods(f, f.text[min(end+1, len(f.text)):stop], joinPath(r.at(f, loc[0]), p), f.line(loc[0]))
		}
	}
}

// methods reads what a path is routed to: web::get().to(list), or
// get(list).post(create).
func (r *rsScan) methods(f *textFile, expr, p string, line int) {
	ms := rsWebTo.FindAllStringSubmatch(expr, -1)
	if ms == nil {
		ms = rsAxum.FindAllStringSubmatch(expr, -1)
	}
	for _, m := range ms {
		verb := m[1]
		if verb == "route" || verb == "any" {
			verb = "*"
			if v := rsMethod.FindStringSubmatch(expr); v != nil {
				verb = v[1]
			}
		}
		h := r.handler(f, m[2])
		if h == nil && m[2] != "|" {
			h = unnamed
		}
		r.serve(f, verb, p, "rust-http", line, h)
	}
}

func (r *rsScan) requests(f *textFile) {
	if !strings.Contains(f.text, "reqwest") && !strings.Contains(f.text, "http_client") {
		return
	}
	for _, loc := range rsCall.FindAllStringSubmatchIndex(f.text, -1) {
		args, end := f.args(loc[1], 2)
		if len(args) != 1 || args[0] == "" {
			continue
		}
		direct := strings.Contains(f.text[loc[2]:loc[3]], "reqwest")
		// .get("x") is also a map's: a URL has a slash, or the chain goes on
		// as a request does.
		sent := strings.HasPrefix(strings.TrimLeft(f.text[min(end+1, len(f.text)):], " \n\t"), ".send") ||
			regexp.MustCompile(`^\s*\.\s*(?:json|header|headers|query|body|bearer_auth|timeout|form)\s*\(`).MatchString(f.text[min(end+1, len(f.text)):])
		if !direct && !sent {
			continue
		}
		r.send(f, strings.ToUpper(f.text[loc[4]:loc[5]]), "", args[0], "", "reqwest", loc[0])
	}
	for _, loc := range rsRequest.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := f.args(loc[1], 1)
		if len(args) > 0 {
			r.send(f, strings.ToUpper(f.text[loc[2]:loc[3]]), "", args[0], "", "reqwest", loc[0])
		}
	}
}

// Scripts finds the HTTP routes a repository's Go, Python and Rust serve
// and the HTTP calls they make. modules lists what marks a module's
// directory (ModuleFiles).
func Scripts(files []string, modules func() []string, syms []Symbol, read func(file string) []string) Result {
	t := newTextScan(files, syms, read)
	if len(t.order) == 0 {
		return t.res
	}
	t.golang()
	t.python()
	t.rust()
	t.followHelpers()
	t.nameModules(modules)
	t.res.sort()
	return t.res
}
