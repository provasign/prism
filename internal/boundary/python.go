package boundary

import (
	"path"
	"regexp"
	"strings"
)

// Python: Flask, FastAPI and Starlette-style decorators, blueprints and
// included routers, Django's urls.py; requests, httpx and aiohttp calls.

var (
	pyRoute    = regexp.MustCompile(`(?m)^[ \t]*@(\w+(?:\.\w+)?)\.(route|get|post|put|delete|patch|head|options|api_route)\s*\(`)
	pyRouter   = regexp.MustCompile(`(?m)^[ \t]*(\w+)\s*(?::\s*[\w.]+\s*)?=\s*(?:\w+\.)?(\w*APIRouter|\w*Blueprint|Flask|FastAPI|Quart|Sanic)\s*\(`)
	pyInclude  = regexp.MustCompile(`\b(\w+(?:\.\w+)?)\s*\.\s*(include_router|register_blueprint)\s*\(`)
	pyFrom     = regexp.MustCompile(`(?m)^[ \t]*from\s+([\w.]+)\s+import\s+(\([^)]*\)|[^\n]+)`)
	pyImport   = regexp.MustCompile(`(?m)^[ \t]*import\s+([\w.]+)(?:\s+as\s+(\w+))?`)
	pyMethods  = regexp.MustCompile(`["'](GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS|get|post|put|delete|patch|head|options)["']`)
	pyURL      = regexp.MustCompile(`(?:^|[^\w.])path\s*\(`)
	pyInc      = regexp.MustCompile(`^include\s*\(`)
	pyAsView   = regexp.MustCompile(`^([\w.]+)\.as_view\s*\(`)
	pyClient   = regexp.MustCompile(`\b(\w+)\s*(?::\s*[\w.]+\s*)?=\s*(?:await\s+)?(?:requests\.Session|httpx\.(?:Async)?Client|aiohttp\.ClientSession)\s*\(`)
	pyWith     = regexp.MustCompile(`\b(?:requests\.Session|httpx\.(?:Async)?Client|aiohttp\.ClientSession)\s*\(`)
	pyAs       = regexp.MustCompile(`^\s*as\s+(\w+)`)
	pyTyped    = regexp.MustCompile(`\b(\w+)\s*:\s*(?:requests\.Session|httpx\.(?:Async)?Client|(?:aiohttp\.)?ClientSession)\b`)
	pyHTTPCall = regexp.MustCompile(`\b([A-Za-z_][\w.]*?)\s*\.\s*(get|post|put|delete|patch|head|request|stream)\s*\(`)
	pyVerbList = regexp.MustCompile(`(?:require_http_methods|api_view)\s*\(([^)]*)\)|@require_(GET|POST)\b`)
)

// keyword splits "url_prefix='/x'" into its name and value.
func keyword(arg string) (name, value string) {
	i := strings.IndexByte(arg, '=')
	if i <= 0 || (i+1 < len(arg) && arg[i+1] == '=') {
		return "", arg
	}
	if n := strings.TrimSpace(arg[:i]); regexp.MustCompile(`^\w+$`).MatchString(n) {
		return n, strings.TrimSpace(arg[i+1:])
	}
	return "", arg
}

func argNamed(args []string, name string, at int) string {
	for i, a := range args {
		n, v := keyword(a)
		if n == name || (n == "" && i == at) {
			return v
		}
	}
	return ""
}

type pyScan struct {
	*textScan
	own     map[string]string // "file\x00router" -> the prefix it is made with
	under   map[string]string // "file\x00router" -> the prefix it is included under
	imports map[string]map[string]string
}

func (t *textScan) python() {
	p := &pyScan{textScan: t, own: map[string]string{}, under: map[string]string{}, imports: map[string]map[string]string{}}
	var files []*textFile
	for _, name := range t.order {
		if f := t.files[name]; f.lang == "python" {
			files = append(files, f)
		}
	}
	for _, f := range files {
		for _, loc := range pyRouter.FindAllStringSubmatchIndex(f.text, -1) {
			args, _ := f.args(loc[1], 20)
			for _, a := range args {
				if n, v := keyword(a); n == "prefix" || n == "url_prefix" {
					if s, lit := p.value(f, v, loc[0], 0); lit {
						p.own[f.name+"\x00"+f.text[loc[2]:loc[3]]] = s
					} else {
						p.own[f.name+"\x00"+f.text[loc[2]:loc[3]]] = "\x00"
					}
				}
			}
		}
	}
	for pass := 0; pass < 3; pass++ {
		for _, f := range files {
			p.includes(f)
		}
	}
	for _, f := range files {
		p.decorated(f)
		if strings.Contains(f.text, "urlpatterns") {
			p.django(f, p.djangoPrefix(files, f, 0))
		}
		p.requests(f)
	}
}

// importsOf maps a file's local names to "file" or "file\x00name".
func (p *pyScan) importsOf(f *textFile) map[string]string {
	if m := p.imports[f.name]; m != nil {
		return m
	}
	m := map[string]string{}
	p.imports[f.name] = m
	for _, x := range pyFrom.FindAllStringSubmatch(f.text, -1) {
		for _, part := range strings.Split(strings.Trim(x[2], "()"), ",") {
			w := strings.Fields(part)
			if len(w) == 0 || w[0] == "*" {
				continue
			}
			local := w[len(w)-1]
			mod := x[1]
			sep := "."
			if strings.HasSuffix(mod, ".") {
				sep = ""
			}
			if file := p.module(f, mod+sep+w[0]); file != "" {
				m[local] = file
			} else if file := p.module(f, mod); file != "" {
				m[local] = file + "\x00" + w[0]
			}
		}
	}
	for _, x := range pyImport.FindAllStringSubmatch(f.text, -1) {
		if file := p.module(f, x[1]); file != "" {
			local := x[2]
			if local == "" {
				local = x[1]
			}
			m[local] = file
		}
	}
	return m
}

// module finds the file of a module: relative to the importing file for a
// leading dot, else the nearest file whose path ends in it.
func (p *pyScan) module(f *textFile, mod string) string {
	dir := path.Dir(f.name)
	if strings.HasPrefix(mod, ".") {
		for mod = mod[1:]; strings.HasPrefix(mod, "."); mod = mod[1:] {
			dir = path.Dir(dir)
		}
		rel := strings.ReplaceAll(mod, ".", "/")
		for _, c := range []string{path.Join(dir, rel) + ".py", path.Join(dir, rel, "__init__.py")} {
			if p.files[c] != nil {
				return c
			}
		}
		return ""
	}
	rel := strings.ReplaceAll(mod, ".", "/")
	for {
		for _, c := range []string{path.Join(dir, rel) + ".py", path.Join(dir, rel, "__init__.py")} {
			if p.files[c] != nil {
				return c
			}
		}
		if dir == "." || dir == "/" {
			return ""
		}
		dir = path.Dir(dir)
	}
}

// routerKey is the router a name stands for in a file.
func (p *pyScan) routerKey(f *textFile, name string) string {
	first, rest, dotted := strings.Cut(name, ".")
	at := p.importsOf(f)[first]
	switch {
	case at == "":
		return f.name + "\x00" + name
	case strings.Contains(at, "\x00"):
		// from .users import router; a package may pass on what it imports.
		file, n, _ := strings.Cut(at, "\x00")
		if g := p.files[file]; g != nil && g != f {
			if via := p.importsOf(g)[n]; strings.Contains(via, "\x00") {
				return via
			}
		}
		return at
	case dotted:
		return at + "\x00" + rest
	}
	return f.name + "\x00" + name
}

// prefix is where a router's routes are; it holds \x00 when not known.
func (p *pyScan) prefix(key string) string { return joinPath(p.under[key], p.own[key]) }

func (p *pyScan) includes(f *textFile) {
	for _, loc := range pyInclude.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := f.args(loc[1], 20)
		child := argNamed(args, "router", 0)
		if f.text[loc[4]:loc[5]] == "register_blueprint" {
			child = argNamed(args, "blueprint", 0)
		}
		if !txtIdent.MatchString(child) {
			continue
		}
		key := p.routerKey(f, child)
		at := p.prefix(p.routerKey(f, f.text[loc[2]:loc[3]]))
		for _, a := range args {
			if n, v := keyword(a); n == "prefix" || n == "url_prefix" {
				s, lit := p.value(f, v, loc[0], 0)
				if !lit && v != `""` && v != "''" {
					s = "\x00"
				}
				if n == "url_prefix" {
					p.own[key] = "" // given at registration, it replaces the blueprint's
				}
				at = joinPath(at, s)
			}
		}
		if at != "" {
			p.under[key] = at
		}
	}
}

// decoratedFunc is the function a decorator on a line belongs to.
func (p *pyScan) decoratedFunc(file string, line int) *Symbol {
	var best *Symbol
	for _, s := range p.byFile[file] {
		if (s.Kind != "function" && s.Kind != "method") || strings.HasPrefix(s.Name, "<") {
			continue
		}
		// The index starts a function at its def or at its first decorator.
		if s.End > line && s.Line >= line-12 && (best == nil || s.Line < best.Line) {
			if s.Line < line && !p.decoratorsReach(file, s.Line, line) {
				continue
			}
			best = s
		}
	}
	return best
}

func (p *pyScan) decoratorsReach(file string, from, to int) bool {
	f := p.files[file]
	for i := from; i < to && i <= len(f.lines); i++ {
		if t := strings.TrimSpace(f.lines[i-1]); strings.HasPrefix(t, "def ") || strings.HasPrefix(t, "async def ") {
			return false
		}
	}
	return true
}

func (p *pyScan) decorated(f *textFile) {
	for _, loc := range pyRoute.FindAllStringSubmatchIndex(f.text, -1) {
		recv, form := f.text[loc[2]:loc[3]], f.text[loc[4]:loc[5]]
		line := f.line(loc[4])
		args, _ := f.args(loc[1], 30)
		expr := argNamed(args, "path", 0)
		if expr == "" {
			expr = argNamed(args, "rule", 0)
		}
		v, lit := p.value(f, expr, loc[0], 0)
		if s, _, _, ok := pyString(expr, 0); ok && s == "" {
			v, lit = "", true
		}
		if !lit {
			if expr != "" && (strings.Contains(expr, "+") || strings.ContainsAny(expr[:1], `"'fF`)) {
				p.gap(f, line, "a route that is not written in this file")
			}
			continue
		}
		if v != "" && !strings.HasPrefix(v, "/") {
			continue // @cache.get("key")
		}
		prefix := p.prefix(p.routerKey(f, recv))
		if strings.Contains(prefix, "\x00") {
			p.gap(f, line, "a route under a group whose prefix is not written in this file")
			continue
		}
		verbs := []string{strings.ToUpper(form)}
		if form == "route" || form == "api_route" {
			verbs = nil
			for _, m := range pyMethods.FindAllStringSubmatch(argNamed(args, "methods", -1), -1) {
				verbs = append(verbs, strings.ToUpper(m[1]))
			}
			if len(verbs) == 0 {
				verbs = []string{"GET"}
			}
		}
		h := p.decoratedFunc(f.name, line)
		for _, m := range verbs {
			p.serve(f, m, joinPath(prefix, v), "python-http", line, h)
		}
	}
}

// djangoPrefix is where another urls.py includes this one.
func (p *pyScan) djangoPrefix(files []*textFile, f *textFile, depth int) []string {
	if depth > 3 {
		return []string{""}
	}
	mod := strings.TrimSuffix(strings.ReplaceAll(f.name, "/", "."), ".py")
	var out []string
	for _, g := range files {
		if g == f || !strings.Contains(g.text, "include(") {
			continue
		}
		for _, loc := range pyURL.FindAllStringIndex(g.text, -1) {
			args, _ := g.args(loc[1], 4)
			if len(args) < 2 {
				continue
			}
			m := pyInc.FindStringIndex(args[1])
			if m == nil {
				continue
			}
			in, _ := callArgs(args[1], m[1], 2, g.str)
			if len(in) == 0 {
				continue
			}
			name, _, _, ok := pyString(strings.Trim(in[0], "( "), 0)
			if !ok || (mod != name && !strings.HasSuffix(mod, "."+name)) {
				continue
			}
			v, lit := p.value(g, args[0], loc[0], 0)
			if !lit && args[0] != `""` && args[0] != "''" {
				continue
			}
			if !lit {
				v = ""
			}
			for _, up := range p.djangoPrefix(files, g, depth+1) {
				out = append(out, joinPath(up, v))
			}
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func (p *pyScan) django(f *textFile, prefixes []string) {
	for _, loc := range pyURL.FindAllStringIndex(f.text, -1) {
		args, _ := f.args(loc[1], 4)
		if len(args) < 2 || pyInc.MatchString(args[1]) {
			continue
		}
		v, _, _, ok := pyString(args[0], 0)
		if !ok {
			continue
		}
		line := f.line(loc[1] - 1)
		type served struct {
			verb string
			h    *Symbol
		}
		var out []served
		if m := pyAsView.FindStringSubmatch(args[1]); m != nil {
			class := lastSegment(m[1])
			for _, verb := range []string{"get", "post", "put", "patch", "delete"} {
				for _, s := range p.byName[verb] {
					if s.Parent == class && routeLang(s.File) == "python" {
						out = append(out, served{verb, s})
					}
				}
			}
		} else if txtIdent.MatchString(args[1]) {
			if h := p.handler(f, args[1]); h != nil {
				for _, verb := range p.djangoVerbs(h) {
					out = append(out, served{verb, h})
				}
			}
		}
		for _, prefix := range prefixes {
			for _, s := range out {
				p.serve(f, s.verb, "/"+strings.TrimLeft(joinPath(prefix, v), "/"), "django", line, s.h)
			}
		}
	}
}

func (p *pyScan) djangoVerbs(h *Symbol) []string {
	f := p.files[h.File]
	var out []string
	if f != nil && h.Line >= 1 && h.Line <= len(f.lines) {
		for i := h.Line; i >= 1 && i > h.Line-8; i-- {
			t := strings.TrimSpace(f.lines[i-1])
			if i < h.Line && !strings.HasPrefix(t, "@") {
				break
			}
			if m := pyVerbList.FindStringSubmatch(t); m != nil {
				if m[2] != "" {
					return []string{m[2]}
				}
				for _, v := range pyMethods.FindAllStringSubmatch(m[1], -1) {
					out = append(out, strings.ToUpper(v[1]))
				}
			}
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

func (p *pyScan) requests(f *textFile) {
	if !strings.Contains(f.text, "requests") && !strings.Contains(f.text, "httpx") && !strings.Contains(f.text, "aiohttp") {
		return
	}
	clients := map[string]string{"requests": "", "httpx": ""}
	base := func(at int) string {
		args, _ := f.args(at, 12)
		if v := argNamed(args, "base_url", -1); v != "" {
			s, _ := p.value(f, v, at, 0)
			return s
		}
		return ""
	}
	for _, loc := range pyClient.FindAllStringSubmatchIndex(f.text, -1) {
		clients[f.text[loc[2]:loc[3]]] = base(loc[1])
	}
	for _, loc := range pyWith.FindAllStringIndex(f.text, -1) {
		_, end := f.args(loc[1], 12)
		if end+1 < len(f.text) {
			if m := pyAs.FindStringSubmatch(f.text[end+1:]); m != nil {
				clients[m[1]] = base(loc[1])
			}
		}
	}
	for _, m := range pyTyped.FindAllStringSubmatch(f.text, -1) {
		if _, ok := clients[m[1]]; !ok {
			clients[m[1]] = ""
		}
	}
	for _, loc := range pyHTTPCall.FindAllStringSubmatchIndex(f.text, -1) {
		b, ok := clients[lastSegment(f.text[loc[2]:loc[3]])]
		if !ok {
			continue
		}
		verb := strings.ToUpper(f.text[loc[4]:loc[5]])
		args, _ := f.args(loc[1], 12)
		at, verbExpr := 0, ""
		if verb == "REQUEST" || verb == "STREAM" {
			verbExpr, verb, at = argNamed(args, "method", 0), "", 1
		}
		expr := argNamed(args, "url", at)
		if expr == "" {
			continue
		}
		p.send(f, verb, verbExpr, expr, b, "python-http", loc[0])
	}
}
