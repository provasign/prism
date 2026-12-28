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
	name  string
	lang  string // "go", "python", "rust"
	lines []string
	codeText
	found map[*regexp.Regexp][][]int // what find has looked for
	holds map[int]*Symbol            // line -> the function around it
}

// find is FindAllStringSubmatchIndex over the file, done once. code leaves
// out what is inside strings; this does not: a key of a table is a string.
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

// maxRouteFiles is how many files are read for who registers a handler.
const maxRouteFiles = 2000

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
			if ReadsRoutes(f) {
				out = append(out, f)
			}
		}
	}
	// The nearest first: a handler is registered in its own part of the code.
	near := func(f string) int {
		a, b := strings.Split(path.Dir(f), "/"), strings.Split(path.Dir(file), "/")
		n := 0
		for n < len(a) && n < len(b) && a[n] == b[n] {
			n++
		}
		return n
	}
	sort.SliceStable(out, func(i, j int) bool { return near(out[i]) > near(out[j]) })
	return out[:min(len(out), maxRouteFiles)]
}

// TakesRequest reports whether a function may be the handler of a route,
// by its signature. Only Go says it there.
func TakesRequest(file, signature string) bool {
	return routeLang(file) != "" && (routeLang(file) != "go" || signature == "" || goHandles.MatchString(signature))
}

func newTextFile(name, lang string, lines []string) *textFile {
	return &textFile{name: name, lang: lang, lines: lines, codeText: readCode(name, lang, lines, 4000), found: map[*regexp.Regexp][][]int{}, holds: map[int]*Symbol{}}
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
		case format && strings.HasPrefix(s[k:], "}}"):
			b.WriteByte('}')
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
	// elsewhere and tags cache what a field is given outside its own package
	// and by a tag; having caches the files a name is in. Each is asked again for every use of a name such as
	// URL, and asks for other names in turn: uncached, the work multiplies
	// with every step, and a large repository was never done.
	elsewhere map[string]heldValue
	tags      map[string]heldValue
	having    map[string][]*textFile

	helpers  []textHelper
	paramsOf map[*Symbol]map[string]int
	marking  bool              // a parameter stands for itself in a value
	marked   *Symbol           // of this function
	handed   map[string]string // file, function and parameter -> the address its callers give it
	asking   int
	under    string // what a helper puts before the URL being read
}

func newTextScan(files []string, syms []Symbol, read func(string) []string) *textScan {
	t := &textScan{files: map[string]*textFile{}, byFile: map[string][]*Symbol{}, byName: map[string][]*Symbol{}, seen: map[string]bool{}, assigns: map[string]*regexp.Regexp{}, held: map[string]heldValue{}, paramsOf: map[*Symbol]map[string]int{}, handed: map[string]string{}}
	for _, file := range files {
		if routeLang(file) == "" || t.files[file] != nil {
			continue
		}
		if lines := read(file); lines != nil && !t.res.tooLong(file, lines, 30000) {
			t.files[file] = newTextFile(file, routeLang(file), lines)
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

// within is enclosing for what a name means: the code of a file outside
// its functions, which the index records as a function of its own, is in
// none.
func (t *textScan) within(file string, line int) *Symbol {
	if s := t.enclosing(file, line); s != nil && !strings.HasPrefix(s.Name, "<") {
		return s
	}
	return nil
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
	txtEnv    = regexp.MustCompile(`\b(?:os\.Getenv|os\.LookupEnv|os\.getenv|os\.environ\.get|os\.environ|environ\.get|environ|getenv|env::var|env!|std::env::var|viper\.GetString|(?i:\w*get_?env\w*|env_or\w*|envOr\w*|must_?env\w*))\s*[(\[]\s*["']([\w.]+)["']\s*(?:,\s*["']([^"'\n]*)["'])?`)
	// app.config["ORDERS_URI"], settings['orders_url']: a setting kept in a
	// dictionary of the application's.
	txtItem = regexp.MustCompile(`^[A-Za-z_][\w.]*\[\s*["'](\w+)["']\s*\]$`)
	// a dictionary that holds settings, when nothing sets the item.
	txtItemOf = regexp.MustCompile(`(?i)(?:config|settings|conf|env)\[`)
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
			// Of a setting, what names the other side is kept: the whole
			// start of the URL, or its host ("http://%s/orders").
			before, _, _ := strings.Cut(v, "\x00")
			if sub == "" || strings.HasPrefix(sub, "${") && before != "" && before != "http://" && before != "https://" {
				sub = "{}"
			}
			if before == "http://" || before == "https://" {
				sub = strings.TrimPrefix(strings.TrimPrefix(sub, "http://"), "https://")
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
			byName := map[string]string{} // '{host}/x'.format(host=HOST)
			var plain []string
			for _, a := range args {
				if name, value := keyword(a); name != "" {
					byName[name] = value
				} else {
					plain = append(plain, a)
				}
			}
			var parts []string
			v = txtHole.ReplaceAllStringFunc(v, func(h string) string {
				name, _, _ := strings.Cut(strings.Trim(h, "{}"), ":")
				if e, ok := byName[name]; ok {
					parts = append(parts, e)
				} else if len(plain) > 0 {
					parts, plain = append(parts, plain[0]), plain[1:]
				} else {
					parts = append(parts, "?")
				}
				return "\x00"
			})
			return fill(v, parts), v != ""
		case strings.HasPrefix(rest, "%") && f.lang == "python":
			inner := strings.Trim(strings.TrimSpace(rest[1:]), "()")
			args, _ := callArgs(inner+")", 0, 20, f.str)
			return fill(txtVerb.ReplaceAllString(v, "\x00"), args), v != ""
		}
	}
	// A setting with a default: getEnv("ORDERS_URL", "http://orders:8080").
	if m := txtURL.FindStringSubmatch(expr); m != nil && strings.ContainsAny(expr, "([") {
		if env := txtEnv.FindStringSubmatch(expr); env != nil && localURL(m[1]) {
			return settingAt(env[1], m[1]), false
		}
		return m[1], true
	}
	if m := jsEnv.FindStringSubmatch(expr); m != nil && f.lang == "js" {
		return "${" + m[1] + "}", false
	}
	if m := txtEnv.FindStringSubmatch(expr); m != nil {
		if d := m[2]; d != "" && !localURL("http://"+d) && serviceHost.MatchString(d) {
			return d, true // os.getenv('CART_HOST', 'cart')
		}
		return "${" + m[1] + "}", false
	}
	if m := txtItem.FindStringSubmatch(expr); m != nil && f.lang == "python" {
		if v, lit, ok := t.item(f, m[1], at, depth+1); ok {
			return v, lit
		}
		if txtItemOf.MatchString(expr) {
			return "${" + m[1] + "}", false
		}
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
	fn := t.within(f.name, f.line(at))
	look := func(g *textFile, at int, own bool) (string, bool, bool) {
		best := -1
		locs := g.find(re)
		for i, loc := range locs {
			in := t.within(g.name, g.line(loc[2]))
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
		if strings.TrimSpace(init) == name { // Client{baseURL: baseURL}
			in := t.within(g.name, g.line(locs[best][2]))
			if i, ok := t.params(in)[name]; ok {
				if v, ok := t.fromCallers(in, name, i); ok {
					return v, !strings.HasPrefix(v, "${"), true
				}
			}
			return "", false, false
		}
		if init == "" {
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
			if t.marking && (t.marked == nil || t.marked == fn) {
				return "\x01" + itoa(i) + "\x01", false, true
			}
			if v, ok := t.fromCallers(fn, name, i); ok {
				return v, !strings.HasPrefix(v, "${"), true
			}
			return "{}", false, true
		}
	}
	if v, lit, ok := from(f, at, false); ok {
		return v, lit, true
	}
	for _, other := range t.order {
		if g := t.files[other]; g != f && g.lang == f.lang && path.Dir(other) == path.Dir(f.name) && strings.Contains(g.text, name) {
			if v, lit, ok := from(g, len(g.text), false); ok && (lit || strings.HasPrefix(v, "${")) {
				return v, lit, true
			}
		}
	}
	// A field of a settings object that another package of the module fills
	// from the environment.
	if field && addressName.MatchString(name) {
		if v, ok := t.givenElsewhere(f, name, depth, from); ok {
			return v, !strings.HasPrefix(v, "${"), true
		} else if v != "" {
			return "", false, false // two of them, with one name
		}
	}
	// A field filled from the environment by its tag, or by a function
	// given its address.
	if f.lang == "go" && field {
		if v, ok := t.filled(f, name); ok {
			return v, false, true
		}
	}
	// SETTINGS.API_PREFIX: a constant's name that one file of the repository
	// gives a value.
	if name == strings.ToUpper(name) && len(name) > 3 {
		val, n := "", 0
		for _, g := range t.filesHaving(name) {
			if g != f && g.lang == f.lang && !testDir.MatchString("/"+g.name) {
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

// fromCallers is the address every call of a function gives one of its
// parameters: OrdersClient(os.environ["ORDERS_URL"]) of an __init__(self,
// base_url), NewClient(cfg.OrdersURL) of a func NewClient(base string).
func (t *textScan) fromCallers(fn *Symbol, param string, arg int) (string, bool) {
	id := fn.File + "\x00" + fn.Qualified + "\x00" + param
	if v, ok := t.handed[id]; ok {
		return v, v != ""
	}
	if t.asking > 2 || !addressName.MatchString(param) {
		return "", false
	}
	t.handed[id] = ""
	name := fn.Name
	if name == "__init__" {
		name = fn.Parent
	}
	if name == "" {
		return "", false
	}
	call := `(?:^|[^\w.:])(?:\w+\.)?` + regexp.QuoteMeta(name) + `\s*\(`
	if lang := routeLang(fn.File); lang == "rust" {
		if fn.Parent == "" || fn.Name != "new" {
			call = `(?:^|[^\w.])(?:\w+::)*` + regexp.QuoteMeta(name) + `\s*\(`
		} else {
			call = `\b` + regexp.QuoteMeta(fn.Parent) + `::new\s*\(`
		}
	} else if lang == "go" && fn.Parent != "" {
		return "", false // a method: its receiver is what is made
	}
	marking := t.marking
	t.marking = false
	t.asking++
	defer func() { t.marking = marking; t.asking-- }()
	re := regexp.MustCompile(call)
	val := ""
	for _, file := range t.order {
		g := t.files[file]
		if g.lang != routeLang(fn.File) || testDir.MatchString("/"+file) || IsTestPath(file) || !strings.Contains(g.text, name) {
			continue
		}
		for _, loc := range g.find(re) {
			if in := t.enclosing(file, g.line(loc[1]-1)); in == fn && g.line(loc[1]-1) <= fn.Line+1 {
				continue // its declaration
			}
			args, _ := g.args(loc[1], 30)
			expr := ""
			if g.lang == "python" {
				expr = argNamed(args, param, arg)
			} else if arg < len(args) {
				expr = args[arg]
			}
			if expr == "" {
				continue
			}
			v, _ := t.value(g, expr, loc[0], 1)
			if !isAddress(v) {
				continue
			}
			if val != "" && v != val {
				return "", false // two of them, to two places
			}
			val = v
		}
	}
	t.handed[id] = val
	return val, val != ""
}

// filesHaving returns the files whose text has name in it, in order.
func (t *textScan) filesHaving(name string) []*textFile {
	if list, ok := t.having[name]; ok {
		return list
	}
	var list []*textFile
	for _, file := range t.order {
		if g := t.files[file]; strings.Contains(g.text, name) {
			list = append(list, g)
		}
	}
	if t.having == nil {
		t.having = map[string][]*textFile{}
	}
	t.having[name] = list
	return list
}

// givenElsewhere returns the setting or address the other packages of f's
// module give a field called name. Without ok, a value means that two of
// them give it different ones. from reads the field's value outside the
// functions of a file.
func (t *textScan) givenElsewhere(f *textFile, name string, depth int, from func(g *textFile, at int, own bool) (string, bool, bool)) (string, bool) {
	// The depth is part of it: near the limit a value can be cut short.
	id := f.lang + "\x00" + path.Dir(f.name) + "\x00" + name + "\x00" + itoa(depth)
	if v, ok := t.elsewhere[id]; ok {
		return v.text, v.ok
	}
	if t.elsewhere == nil {
		t.elsewhere = map[string]heldValue{}
	}
	t.elsewhere[id] = heldValue{} // a value that needs itself has none
	val := ""
	for _, g := range t.filesHaving(name) {
		if g == f || g.lang != f.lang || path.Dir(g.name) == path.Dir(f.name) || moduleRoot(g.name) != moduleRoot(f.name) || testDir.MatchString("/"+g.name) {
			continue
		}
		v, _, ok := from(g, len(g.text), false)
		if !ok {
			v, ok = t.keywordValue(g, name, depth)
		}
		if !ok || !strings.HasPrefix(v, "${") && !strings.Contains(v, "://") {
			continue
		}
		if val != "" && v != val {
			t.elsewhere[id] = heldValue{text: v}
			return v, false
		}
		val = v
	}
	t.elsewhere[id] = heldValue{text: val, ok: val != ""}
	return val, val != ""
}

// keywordValue is what a name is given as an argument or in a literal,
// inside a function: Config(ordersUrl=os.getenv("ORDERS_URL")),
// let orders_url = env::var("ORDERS_URL").
func (t *textScan) keywordValue(g *textFile, name string, depth int) (string, bool) {
	re := t.assigns[g.lang+name]
	if re == nil {
		re = assignment(g.lang, regexp.QuoteMeta(name))
		t.assigns[g.lang+name] = re
	}
	for _, loc := range g.find(re) {
		args, _ := callArgs(g.text[:min(len(g.text), loc[2]+1500)], loc[2], 1, g.str)
		if len(args) == 0 {
			continue
		}
		init := args[0]
		if g.lang != "rust" {
			init = firstStatement(init, g.str)
		}
		if v, _ := t.value(g, init, loc[0], depth); strings.HasPrefix(v, "${") {
			return v, true
		}
	}
	return "", false
}

// item is the value a file, or another of the repository's, gives an item of
// a dictionary: app.config["ORDERS_URI"] = …
func (t *textScan) item(f *textFile, name string, at, depth int) (string, bool, bool) {
	re := t.assigns["item "+name]
	if re == nil {
		re = regexp.MustCompile(`\[\s*["']` + regexp.QuoteMeta(name) + `["']\s*\]\s*=\s*([^=\s])`)
		t.assigns["item "+name] = re
	}
	look := func(g *textFile) (string, bool, bool) {
		for _, loc := range g.find(re) {
			args, _ := g.args(loc[2], 1)
			if len(args) == 0 {
				continue
			}
			if v, lit := t.value(g, firstStatement(args[0], g.str), loc[0], depth); v != "{}" {
				return v, lit, true
			}
		}
		return "", false, false
	}
	if v, lit, ok := look(f); ok {
		return v, lit, true
	}
	for _, other := range t.order {
		if g := t.files[other]; g != f && g.lang == f.lang && moduleRoot(other) == moduleRoot(f.name) && strings.Contains(g.text, name) {
			if v, lit, ok := look(g); ok {
				return v, lit, true
			}
		}
	}
	return "", false, false
}

// moduleRoot is the first directory of a path below the ones that only
// group: src/frontend/app/views.py is of src/frontend.
func moduleRoot(file string) string {
	parts := strings.Split(file, "/")
	n := 0
	for n < len(parts)-1 && (plainDir[parts[n]] || parts[n] == "services" || parts[n] == "apps" || parts[n] == "packages") {
		n++
	}
	return strings.Join(parts[:min(n+1, len(parts)-1)], "/")
}

// filled is the setting a Go field is filled from: a tag
// (`+"`"+`env:"ORDERS_URL"`+"`"+`), or a call that is given its address and the name.
func (t *textScan) filled(f *textFile, name string) (string, bool) {
	id := path.Dir(f.name) + "\x00" + name
	v, ok := t.tags[id]
	if !ok {
		v.text, v.ok = t.findFilled(f, name)
		if t.tags == nil {
			t.tags = map[string]heldValue{}
		}
		t.tags[id] = v
	}
	return v.text, v.ok
}

func (t *textScan) findFilled(f *textFile, name string) (string, bool) {
	q := regexp.QuoteMeta(name)
	re := regexp.MustCompile("\\b" + q + "\\s+string\\s+`[^`\n]*\\b(?:env|envconfig|mapstructure)\\s*:\\s*\"([\\w.]+)" +
		`|(?i:\w*env\w*)\(\s*&(?:\w+\.)*` + q + `\s*,\s*"([\w.]+)"`)
	for _, g := range t.filesHaving(name) {
		if g.lang != "go" || path.Dir(g.name) != path.Dir(f.name) && !strings.Contains(g.text, "env") {
			continue
		}
		for _, loc := range g.find(re) {
			for i := 2; i < len(loc); i += 2 {
				if loc[i] >= 0 {
					return "${" + g.text[loc[i]:loc[i+1]] + "}", true
				}
			}
		}
	}
	return "", false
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
