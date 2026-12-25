package boundary

import (
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"
)

// textScan is what the Go, Python and Rust extractors share: the files as
// text, the functions in them, and the reading of a URL written in code.

type textFile struct {
	name   string
	lang   string // "go", "python", "rust"
	lines  []string
	text   string // with comment lines blanked
	starts []int
	found  map[*regexp.Regexp][][]int // what find has looked for
	holds  map[int]*Symbol            // line -> the function around it
}

// find is FindAllStringSubmatchIndex over the file, done once.
func (f *textFile) find(re *regexp.Regexp) [][]int {
	if at, ok := f.found[re]; ok {
		return at
	}
	at := re.FindAllStringSubmatchIndex(f.text, -1)
	f.found[re] = at
	return at
}

// routeLang is the language of a file these extractors read, "" for any
// other, for generated code and for tests.
func routeLang(file string) string {
	base := path.Base(file)
	p := "/" + file
	if strings.Contains(p, "/vendor/") || strings.Contains(p, "/target/") || strings.Contains(p, "/site-packages/") || strings.Contains(p, "/.venv/") || strings.Contains(p, "/testdata/") {
		return ""
	}
	switch {
	case strings.HasSuffix(base, ".pb.go"), strings.HasSuffix(base, "_test.go"), strings.HasSuffix(base, "_pb2.py"), strings.HasSuffix(base, "_pb2_grpc.py"):
		return ""
	case strings.HasSuffix(base, ".go"):
		return "go"
	case strings.HasSuffix(base, ".py"):
		if strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py") || base == "conftest.py" {
			return ""
		}
		return "python"
	case strings.HasSuffix(base, ".rs"):
		return "rust"
	}
	return ""
}

// ReadsRoutes reports whether the Go, Python and Rust extractor reads a file.
func ReadsRoutes(file string) bool { return routeLang(file) != "" }

// routeMarks are what a file that registers routes has in it, as git grep
// reads it, by language.
var routeMarks = map[string][2]string{
	"go":     {"*.go", `HandleFunc\(|\.Handle\(|\.Handler\(|\.Mount\(|go-chi/chi|gin-gonic/gin|labstack/echo|gofiber/fiber|httprouter|gorilla/mux`},
	"python": {"*.py", `APIRouter|Blueprint|Flask\(|FastAPI\(|urlpatterns|include_router|register_blueprint|\.route\(|^[[:space:]]*@[a-zA-Z_.]+\.(get|post|put|delete|patch)\(`},
	"rust":   {"*.rs", `\.route\(|#\[(get|post|put|delete|patch)\(|scope\(|\.nest\(|\.mount\(|\.service\(|\.configure\(`},
}

// RouteFiles lists the files of a checkout that may register the routes of
// a handler in file: those of its language with a registration in them. A
// handler is often registered in another file than its own.
func RouteFiles(root, file string) []string {
	mark, ok := routeMarks[routeLang(file)]
	if !ok {
		return nil
	}
	var out []string
	if text, err := exec.Command("git", "-C", root, "grep", "-l", "-z", "-E", "-e", mark[1], "--", mark[0]).Output(); err == nil {
		for _, f := range strings.Split(string(text), "\x00") {
			if ReadsRoutes(f) && len(out) < 400 {
				out = append(out, f)
			}
		}
	}
	return out
}

// TakesRequest reports whether a function may be the handler of a route,
// by its signature. Only Go says it there.
func TakesRequest(file, signature string) bool {
	return routeLang(file) != "" && (routeLang(file) != "go" || signature == "" || goHandles.MatchString(signature))
}

func newTextFile(name string, lines []string) *textFile {
	f := &textFile{name: name, lang: routeLang(name), lines: lines, found: map[*regexp.Regexp][][]int{}, holds: map[int]*Symbol{}}
	mark := "//"
	if f.lang == "python" {
		mark = "#"
	}
	var b strings.Builder
	for i, l := range lines {
		if i == 0 {
			l = strings.TrimPrefix(l, "\xef\xbb\xbf")
		}
		f.starts = append(f.starts, b.Len())
		if t := strings.TrimSpace(l); !strings.HasPrefix(t, mark) && len(l) < 4000 {
			b.WriteString(strings.TrimSuffix(l, "\r"))
		}
		b.WriteByte('\n')
	}
	f.text = b.String()
	return f
}

func (f *textFile) line(offset int) int {
	return sort.Search(len(f.starts), func(i int) bool { return f.starts[i] > offset })
}

// str reads the string literal at s[i], as csString does: each hole of an
// f-string is \x00 in the value, with its expression in holes.
func (f *textFile) str(s string, i int) (value string, holes []string, end int, ok bool) {
	if i >= len(s) {
		return "", nil, i, false
	}
	if f.lang == "python" {
		return pyString(s, i)
	}
	if f.lang == "js" {
		return jsString(s, i)
	}
	if f.lang == "csharp" {
		return csString(s, i)
	}
	switch q := s[i]; {
	case q == '`' && f.lang == "go":
		if j := strings.IndexByte(s[i+1:], '`'); j >= 0 {
			return s[i+1 : i+1+j], nil, i + j + 2, true
		}
	case q == '\'' && f.lang == "go": // a rune
		for j := i + 1; j < len(s) && j < i+12; j++ {
			if s[j] == '\\' {
				j++
			} else if s[j] == '\'' {
				return s[i+1 : j], nil, j + 1, true
			}
		}
	case q == '"':
		var b strings.Builder
		for j := i + 1; j < len(s); j++ {
			switch {
			case s[j] == '\\' && j+1 < len(s):
				j++
				b.WriteByte(s[j])
			case s[j] == '"':
				return b.String(), nil, j + 1, true
			case s[j] == '\n' && f.lang == "go":
				return "", nil, i, false
			default:
				b.WriteByte(s[j])
			}
		}
	}
	return "", nil, i, false
}

func pyString(s string, i int) (value string, holes []string, end int, ok bool) {
	j, format := i, false
	for j < len(s) && j < i+3 && strings.IndexByte("fFrRbBuU", s[j]) >= 0 {
		format = format || s[j] == 'f' || s[j] == 'F'
		j++
	}
	if j >= len(s) || (s[j] != '"' && s[j] != '\'') {
		return "", nil, i, false
	}
	quote := s[j : j+1]
	if strings.HasPrefix(s[j:], strings.Repeat(quote, 3)) {
		quote = strings.Repeat(quote, 3)
	}
	var b strings.Builder
	for k := j + len(quote); k < len(s); k++ {
		switch {
		case s[k] == '\\' && k+1 < len(s):
			k++
			b.WriteByte(s[k])
		case strings.HasPrefix(s[k:], quote):
			return b.String(), holes, k + len(quote), true
		case s[k] == '\n' && len(quote) == 1:
			return "", nil, i, false
		case format && s[k] == '{' && k+1 < len(s) && s[k+1] == '{':
			b.WriteByte('{')
			k++
		case format && s[k] == '{':
			e := strings.IndexByte(s[k:], '}')
			if e < 0 {
				return "", nil, i, false
			}
			hole := s[k+1 : k+e]
			if c := strings.LastIndexAny(hole, "!:"); c > 0 && !strings.Contains(hole, "[") {
				hole = hole[:c]
			}
			holes = append(holes, strings.TrimSpace(hole))
			b.WriteByte(0)
			k += e
		default:
			b.WriteByte(s[k])
		}
	}
	return "", nil, i, false
}

func (f *textFile) args(at, max int) (args []string, end int) {
	return callArgs(f.text, at, max, f.str)
}

type heldValue struct {
	text        string
	literal, ok bool
}

type textScan struct {
	files  map[string]*textFile
	order  []string
	byFile map[string][]*Symbol
	byName map[string][]*Symbol
	res    Result
	seen   map[string]bool
	// assigns caches assignment by language and name.
	assigns map[string]*regexp.Regexp
	// held caches the values of names outside functions, by file and name.
	held map[string]heldValue

	helpers  []textHelper
	paramsOf map[*Symbol]map[string]int
	marking  bool   // a parameter stands for itself in a value
	under    string // what a helper puts before the URL being read
}

func newTextScan(files []string, syms []Symbol, read func(string) []string) *textScan {
	t := &textScan{files: map[string]*textFile{}, byFile: map[string][]*Symbol{}, byName: map[string][]*Symbol{}, seen: map[string]bool{}, assigns: map[string]*regexp.Regexp{}, held: map[string]heldValue{}, paramsOf: map[*Symbol]map[string]int{}}
	for _, file := range files {
		if routeLang(file) == "" || t.files[file] != nil {
			continue
		}
		if lines := read(file); lines != nil && len(lines) < 30000 {
			t.files[file] = newTextFile(file, lines)
			t.order = append(t.order, file)
		}
	}
	sort.Strings(t.order)
	for i := range syms {
		s := &syms[i]
		if t.files[s.File] == nil {
			continue
		}
		t.byFile[s.File] = append(t.byFile[s.File], s)
		if s.Kind == "function" || s.Kind == "method" {
			t.byName[s.Name] = append(t.byName[s.Name], s)
		}
	}
	return t
}

func (t *textScan) enclosing(file string, line int) *Symbol {
	f := t.files[file]
	if f == nil {
		return nil
	}
	if s, ok := f.holds[line]; ok {
		return s
	}
	var best *Symbol
	for _, s := range t.byFile[file] {
		if (s.Kind == "function" || s.Kind == "method") && s.Line <= line && line <= s.End && (best == nil || s.Line >= best.Line) {
			best = s
		}
	}
	f.holds[line] = best
	return best
}

// handler finds the function a route names: in the file, then in its
// directory, else the only one of that name in the same language.
func (t *textScan) handler(f *textFile, expr string) *Symbol {
	name := strings.TrimSpace(expr)
	owner := ""
	if i := strings.LastIndexAny(name, ".:"); i >= 0 {
		owner = strings.TrimRight(name[:i], ":")
		owner = owner[strings.LastIndexAny(owner, ".:")+1:]
		name = name[i+1:]
	}
	var file, dir, all, named []*Symbol
	for _, s := range t.byName[name] {
		if routeLang(s.File) != f.lang || testDir.MatchString("/"+s.File) || (owner == "" && s.Parent != "" && s.Kind == "method") {
			continue // a name alone is a function, not a method
		}
		all = append(all, s)
		if s.File == f.name {
			file = append(file, s)
		}
		if path.Dir(s.File) == path.Dir(f.name) {
			dir = append(dir, s)
		}
		// handlers.List, views.detail, users::list: the package or the module.
		if stem := strings.TrimSuffix(path.Base(s.File), path.Ext(s.File)); owner != "" && moduleNamed(f.lang, owner, path.Base(path.Dir(s.File)), stem) {
			named = append(named, s)
		}
	}
	for _, list := range [][]*Symbol{named, file, dir, all} {
		if len(list) == 1 {
			return list[0]
		}
	}
	return nil
}

// moduleNamed reports whether a file is of the package or module a name is
// qualified with.
func moduleNamed(lang, owner, dir, stem string) bool {
	switch lang {
	case "go":
		return dir == owner
	case "rust":
		return stem == owner || (dir == owner && stem == "mod")
	}
	return stem == owner || (dir == owner && stem == "__init__")
}

func (t *textScan) gap(f *textFile, line int, why string) {
	t.res.Gaps = append(t.res.Gaps, Gap{File: f.name, Line: line, Why: why})
}

// unnamed is the handler of a route whose name fits several functions.
var unnamed = &Symbol{}

// serve records a route. h is its handler; nil when it is written in place.
func (t *textScan) serve(f *textFile, method, p, framework string, line int, h *Symbol) {
	if testDir.MatchString("/" + f.name) {
		return // a stand-in for a service, not one
	}
	p = angleVar.ReplaceAllString(p, "{$1}")
	e := Endpoint{Role: Serves, Method: strings.ToUpper(method), Path: NormalDisplay(p), Key: Key(method, p), Framework: framework, File: f.name, Line: line}
	if h == nil {
		h = t.enclosing(f.name, line)
		e.Inline = true
	}
	if h != nil && h != unnamed {
		e.From, e.Symbol = h.Qualified, h.Key
		if !e.Inline {
			e.File, e.Line = h.File, h.Line
		}
	}
	if id := "s" + e.Key + "\x00" + e.File + "\x00" + itoa(e.Line); !t.seen[id] {
		t.seen[id] = true
		t.res.Endpoints = append(t.res.Endpoints, e)
	}
}

var testDir = regexp.MustCompile(`(?i)/(?:tests?|testing|testhelpers?|testutils?|testdata|mocks?|fixtures?|examples?|e2e)/`)

// angleVar is a path variable of Flask, Django and Rocket: <int:id>, <id>.
var angleVar = regexp.MustCompile(`<(?:\w+:)?(\w+)(?:\.\.)?>`)

// call records a call to a URL as far as it is known; see nodeScan.call.
func (t *textScan) call(f *textFile, method, url string, literal bool, framework string, at int) {
	line := f.line(at)
	if i := strings.IndexAny(url, "?#"); i >= 0 {
		url = url[:i]
	}
	if i := strings.Index(url, "://"); i >= 0 {
		if authority, rest, slash := strings.Cut(url[i+3:], "/"); strings.Contains(authority, "{}") {
			if !slash || strings.Trim(authority, "{}:0123456789") != "" {
				t.gap(f, line, "a URL built at run time")
				return
			}
			url = "{}/" + rest // "http://%s/orders": the path is known
		}
	}
	if rest, ok := strings.CutPrefix(url, "{}"); ok {
		url = "/" + strings.TrimLeft(rest, "/")
	}
	target, p := SplitURL(url)
	if p == "" {
		p = "/"
	}
	if normal := NormalPath(p); (!literal && target == "") || (!fixedSegment(normal) && !(normal == "/" && ServiceName(target) != "")) {
		t.gap(f, line, "a URL built at run time")
		return
	}
	e := Endpoint{Role: Calls, Method: strings.ToUpper(method), Path: NormalDisplay(p), Key: Key(method, p), Target: target, Framework: framework, File: f.name, Line: line}
	if in := t.enclosing(f.name, line); in != nil {
		e.From, e.Symbol = in.Qualified, in.Key
	}
	if id := "c" + e.Key + "\x00" + e.File + "\x00" + itoa(line); !t.seen[id] {
		t.seen[id] = true
		t.res.Endpoints = append(t.res.Endpoints, e)
	}
}

var (
	txtFormat = regexp.MustCompile(`^(?:fmt\.Sprintf|format!)\s*\(`)
	txtJoin   = regexp.MustCompile(`^(?:url\.JoinPath|path\.Join|urljoin|urllib\.parse\.urljoin)\s*\(`)
	txtEnv    = regexp.MustCompile(`\b(?:os\.Getenv|os\.LookupEnv|os\.getenv|os\.environ\.get|os\.environ|env::var|std::env::var)\s*[(\[]\s*["'](\w+)["']`)
	txtURL    = regexp.MustCompile(`["'](https?://[^"'\s]+)["']`)
	txtVerb   = regexp.MustCompile(`%[+#\-0-9.]*[a-zA-Z]`)
	txtHole   = regexp.MustCompile(`\{[^{}]*\}`)
	txtIdent  = regexp.MustCompile(`^&?[A-Za-z_]\w*(?:(?:\.|::)[A-Za-z_]\w*)*$`)
	txtTail   = regexp.MustCompile(`\s*(?:\.(?:to_string|to_owned|clone|as_str|into|String|rstrip|strip|trim_end_matches)\s*\([^()]*\)|\?)$`)
)

// value resolves a string expression, as nodeScan.value does: a part that
// is not known is "{}", an environment variable "${NAME}".
func (t *textScan) value(f *textFile, expr string, at, depth int) (out string, literal bool) {
	expr = strings.TrimSpace(expr)
	for {
		cut := strings.TrimSpace(txtTail.ReplaceAllString(expr, ""))
		if cut == expr {
			break
		}
		expr = cut
	}
	expr = strings.TrimSpace(strings.TrimPrefix(expr, "&"))
	if depth > 5 || expr == "" {
		return "{}", false
	}
	fill := func(v string, parts []string) string {
		for _, p := range parts {
			sub, _ := t.value(f, p, at, depth+1)
			if sub == "" || strings.HasPrefix(sub, "${") && !strings.HasPrefix(v, "\x00") {
				sub = "{}"
			}
			v = strings.Replace(v, "\x00", sub, 1)
		}
		return strings.ReplaceAll(v, "\x00", "{}")
	}
	if loc := txtFormat.FindStringIndex(expr); loc != nil {
		args, _ := callArgs(expr, loc[1], 20, f.str)
		if len(args) == 0 {
			return "{}", false
		}
		v, _, _, ok := f.str(args[0], 0)
		if !ok {
			return "{}", false
		}
		parts := args[1:]
		if f.lang == "rust" {
			var named []string
			rest := parts
			v = txtHole.ReplaceAllStringFunc(v, func(h string) string {
				if name := strings.Trim(h, "{}"); name != "" && !strings.HasPrefix(name, ":") {
					named = append(named, name)
				} else if len(rest) > 0 {
					named, rest = append(named, rest[0]), rest[1:]
				} else {
					named = append(named, "?")
				}
				return "\x00"
			})
			parts = named
		} else {
			v = txtVerb.ReplaceAllString(v, "\x00")
		}
		return fill(v, parts), strings.Trim(v, "\x00") != ""
	}
	if loc := txtJoin.FindStringIndex(expr); loc != nil {
		args, _ := callArgs(expr, loc[1], 12, f.str)
		for i, a := range args {
			v, lit := t.value(f, a, at, depth+1)
			literal = literal || lit
			if i == 0 {
				out = v
			} else {
				out = strings.TrimRight(out, "/") + "/" + strings.TrimLeft(v, "/")
			}
		}
		return out, literal
	}
	terms := plusTerms(expr, f.str)
	if len(terms) > 1 {
		for i, term := range terms {
			v, lit := t.value(f, term, at, depth+1)
			if i > 0 && strings.HasPrefix(v, "${") {
				v = "{}"
			}
			out += v
			literal = literal || lit
		}
		return out, literal
	}
	if v, holes, end, ok := f.str(expr, 0); ok {
		rest := strings.TrimSpace(expr[end:])
		switch {
		case rest == "":
			return fill(v, holes), strings.Trim(v, "\x00") != ""
		case strings.HasPrefix(rest, ".format(") && f.lang == "python":
			args, _ := callArgs(rest, len(".format("), 20, f.str)
			return fill(txtHole.ReplaceAllString(v, "\x00"), args), v != ""
		case strings.HasPrefix(rest, "%") && f.lang == "python":
			inner := strings.Trim(strings.TrimSpace(rest[1:]), "()")
			args, _ := callArgs(inner+")", 0, 20, f.str)
			return fill(txtVerb.ReplaceAllString(v, "\x00"), args), v != ""
		}
	}
	// A setting with a default: getEnv("ORDERS_URL", "http://orders:8080").
	if m := txtURL.FindStringSubmatch(expr); m != nil && strings.ContainsAny(expr, "([") {
		return m[1], true
	}
	if m := jsEnv.FindStringSubmatch(expr); m != nil && f.lang == "js" {
		return "${" + m[1] + "}", false
	}
	if m := txtEnv.FindStringSubmatch(expr); m != nil {
		return "${" + m[1] + "}", false
	}
	if txtIdent.MatchString(expr) {
		if v, lit, ok := t.variable(f, expr, at, depth+1); ok {
			return v, lit
		}
	}
	return "{}", false
}

// variable is the string a name or a field holds: its nearest value above
// the use in the same function, else one of the file, else one of a file
// in its directory.
func (t *textScan) variable(f *textFile, name string, at, depth int) (string, bool, bool) {
	name = strings.TrimPrefix(name, "&")
	field := false // c.baseURL, settings.ORDERS_URL
	if i := strings.LastIndexAny(name, ".:"); i >= 0 {
		name, field = name[i+1:], true
	}
	q := regexp.QuoteMeta(name)
	re := t.assigns[f.lang+name]
	if re == nil {
		re = assignment(f.lang, q)
		t.assigns[f.lang+name] = re
	}
	fn := t.enclosing(f.name, f.line(at))
	look := func(g *textFile, at int, own bool) (string, bool, bool) {
		best := -1
		locs := g.find(re)
		for i, loc := range locs {
			in := t.enclosing(g.name, g.line(loc[2]))
			switch {
			case own && (in != fn || loc[2] > at):
				continue // another function's variable
			case !own && in != nil && !field:
				continue
			}
			best = i
			if !own {
				break // the first in the file
			}
		}
		if best < 0 {
			return "", false, false
		}
		args, _ := callArgs(g.text[:min(len(g.text), locs[best][2]+1500)], locs[best][2], 1, g.str)
		if len(args) == 0 {
			return "", false, false
		}
		init := args[0]
		if g.lang != "rust" { // a statement ends with its line
			init = firstStatement(init, g.str)
		}
		if init == "" || strings.TrimSpace(init) == name {
			return "", false, false
		}
		v, lit := t.value(g, init, locs[best][0], depth)
		return v, lit, v != "{}"
	}
	from := func(g *textFile, at int, own bool) (string, bool, bool) {
		if own {
			return look(g, at, own)
		}
		// Outside a function it is the same for every use.
		id := g.name + "\x00" + name
		if field {
			id += "."
		}
		if v, ok := t.held[id]; ok {
			return v.text, v.literal, v.ok
		}
		t.held[id] = heldValue{} // a value that needs itself has none
		v, lit, ok := look(g, at, own)
		t.held[id] = heldValue{v, lit, ok}
		return v, lit, ok
	}
	if fn != nil {
		if v, lit, ok := from(f, at, true); ok {
			return v, lit, true
		}
		if i, ok := t.params(fn)[name]; ok && !field {
			if t.marking {
				return "\x01" + itoa(i) + "\x01", false, true
			}
			return "{}", false, true
		}
	}
	if v, lit, ok := from(f, at, false); ok {
		return v, lit, true
	}
	for _, other := range t.order {
		if g := t.files[other]; g != f && g.lang == f.lang && path.Dir(other) == path.Dir(f.name) && strings.Contains(g.text, name) {
			if v, lit, ok := from(g, len(g.text), false); ok && lit {
				return v, lit, true
			}
		}
	}
	// SETTINGS.API_PREFIX: a constant's name that one file of the repository
	// gives a value.
	if name == strings.ToUpper(name) && len(name) > 3 {
		val, n := "", 0
		for _, other := range t.order {
			if g := t.files[other]; g != f && g.lang == f.lang && strings.Contains(g.text, name) && !testDir.MatchString("/"+other) {
				if v, lit, ok := from(g, len(g.text), false); ok && lit && v != val {
					val, n = v, n+1
				}
			}
		}
		if n == 1 {
			return val, true, true
		}
	}
	return "", false, false
}

// assignment finds where a name is given a value.
func assignment(lang, q string) *regexp.Regexp {
	switch lang {
	case "go":
		return regexp.MustCompile(`(?:^|[^\w])` + q + `(?:\s+string)?\s*(?::?=|:)\s*([^=\s])`)
	case "python":
		return regexp.MustCompile(`(?:^|[^\w])` + q + `\s*(?::\s*[\w\[\]. ]+)?=\s*([^=\s])`)
	default:
		return regexp.MustCompile(`(?:^|[^\w:])` + q + `\s*(?::\s*&?(?:'static\s+)?(?:str|String))?\s*(?:=|:)\s*([^=:\s])`)
	}
}

// firstStatement cuts an expression at the first line end that is not
// inside brackets or a string.
func firstStatement(s string, str stringReader) string {
	depth := 0
	for i := 0; i < len(s); i++ {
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
			if t := strings.TrimSpace(s[:i]); depth == 0 && t != "" && !strings.HasSuffix(t, "+") && !strings.HasSuffix(t, "\\") {
				return t
			}
		}
	}
	return strings.TrimSpace(s)
}

// nameModules gives each served route the name of the directory that holds
// its module: in a repository of several services that is the name they
// are deployed under. A route of the repository's root module gets none:
// what it is called there is the repository's name (see addBoundaries).
func (t *textScan) nameModules(markers func() []string) {
	serves := false
	for _, e := range t.res.Endpoints {
		serves = serves || e.Role == Serves
	}
	if !serves {
		return
	}
	dirs := map[string]bool{}
	for _, m := range markers() {
		d := path.Dir(m)
		if strings.HasSuffix(m, "src/main.rs") {
			d = path.Dir(d) // a crate that is a program, not a library of one
		}
		dirs[d] = true
	}
	for i := range t.res.Endpoints {
		e := &t.res.Endpoints[i]
		if e.Role != Serves {
			continue
		}
		for d := path.Dir(e.File); d != "." && d != "/"; d = path.Dir(d) {
			if dirs[d] {
				if n := strings.ToLower(path.Base(d)); serviceName.MatchString(n) && !plainDir[n] {
					e.Service = n
				}
				break
			}
		}
	}
}

// NamedByDirectory reports whether a framework's routes have no service
// name in the code, so that the directory's or the repository's name
// stands for it. Such a name is a guess: it can say that a call is to a
// service, and not that it is to another.
func NamedByDirectory(framework string) bool {
	switch framework {
	case "go-http", "python-http", "django", "rust-http":
		return true
	}
	return false
}

// plainDir are directory names that name no service.
var plainDir = map[string]bool{"src": true, "app": true, "cmd": true, "server": true, "api": true, "backend": true, "service": true, "main": true, "code": true, "go": true, "python": true, "rust": true}

// ModuleFiles lists what marks the directory of a Go, Python or Rust
// module or of a deployed service.
func ModuleFiles(root string) []string {
	return trackedFiles(root, "go.mod", "src/main.rs", "pyproject.toml", "requirements.txt", "Dockerfile")
}
