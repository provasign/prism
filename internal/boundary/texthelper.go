package boundary

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// A client of an API is often a function around the library, and more
// functions around that one:
//
//	func (c *Client) do(method, path string) { http.NewRequest(method, c.base+path, nil) }
//	func (c *Client) get(path string)        { return c.do("GET", path) }
//	func (c *Client) Orders()                { return c.get("/api/orders") }
//
// While the URL of a library call is read, each parameter of the function
// around it stands for itself, as \x01<position>\x01. A URL that ends in one
// is written by the function's callers: they are read in its place, up to
// helperDepth steps up.

const helperDepth = 3

type textHelper struct {
	fn        *Symbol
	lang      string
	arg       int
	verbArg   int // the parameter that is the method, -1 when it is fixed
	prefix    string
	baseArg   int // the parameter that goes before the URL, -1 for none
	verb      string
	framework string
	depth     int
	otherwise func()
}

var (
	paramMark  = regexp.MustCompile("\x01(\\d+)\x01")
	paramAtEnd = regexp.MustCompile("^([^\x01]*)\x01(\\d+)\x01$")
	anyVerb    = regexp.MustCompile(`(?:http\.Method|Method::|["'` + "`" + `])(GET|POST|PUT|DELETE|PATCH|HEAD|Get|Post|Put|Delete|Patch|Head|get|post|put|delete|patch|head)\b`)
)

// params maps the parameters of a function to their positions as a caller
// counts them: without Python's and Rust's self.
func (t *textScan) params(fn *Symbol) map[string]int {
	if fn == nil {
		return nil
	}
	if p, ok := t.paramsOf[fn]; ok {
		return p
	}
	out := map[string]int{}
	t.paramsOf[fn] = out
	f := t.files[fn.File]
	if f == nil || fn.Line < 1 || fn.Line > len(f.starts) {
		return out
	}
	from := f.starts[fn.Line-1]
	loc := regexp.MustCompile(`\b` + regexp.QuoteMeta(fn.Name) + `\s*(?:[\[<][^()]*[\]>])?\s*\(`).FindStringIndex(f.text[from:])
	if loc == nil {
		return out
	}
	args, _ := f.args(from+loc[1], 30)
	n := 0
	for _, a := range args {
		a = strings.TrimSpace(a)
		if s := strings.TrimLeft(a, "&* "); s == "self" || s == "mut self" || s == "cls" || strings.HasPrefix(s, "self:") {
			continue
		}
		a = strings.TrimPrefix(strings.TrimLeft(a, "*"), "mut ")
		if end := strings.IndexAny(a, " :=\t"); end > 0 {
			a = a[:end]
		}
		if a != "" {
			out[a] = n
		}
		n++
	}
	return out
}

// send reads one request: verb is its method ("" when verbExpr gives it),
// urlExpr its URL and base what the client puts before it.
func (t *textScan) send(f *textFile, verb, verbExpr, urlExpr, base, framework string, at int) {
	t.sendFrom(f, verb, verbExpr, urlExpr, base, framework, at, 0)
}

func (t *textScan) sendFrom(f *textFile, verb, verbExpr, urlExpr, base, framework string, at, depth int) {
	fn := t.enclosing(f.name, f.line(at))
	verbArg := -1
	if verb == "" {
		if m := anyVerb.FindStringSubmatch(verbExpr); m != nil {
			verb = strings.ToUpper(m[1])
		} else if i, ok := t.params(fn)[strings.TrimSpace(verbExpr)]; ok {
			verbArg = i
		} else if v, lit := t.value(f, verbExpr, at, 0); lit && httpMethod[strings.ToUpper(v)] {
			verb = strings.ToUpper(v)
		}
	}
	t.marking, t.marked = true, fn
	url, lit := t.value(f, urlExpr, at, 0)
	t.marking, t.marked = false, nil
	if under := t.under; under != "" { // what the helper puts before it
		t.under = ""
		if !strings.HasSuffix(under, "/") && !strings.HasPrefix(url, "/") && !strings.HasPrefix(url, "\x01") {
			under += "/"
		}
		if lit = lit || fixedSegment(NormalPath(strings.TrimPrefix(under, "{}"))) && !strings.HasPrefix(url, "{}"); strings.HasPrefix(url, "{}") {
			lit = false
		}
		url = under + url
	}
	if base != "" && !strings.Contains(url, "://") {
		url = strings.TrimRight(base, "/") + "/" + strings.TrimLeft(strings.TrimPrefix(url, "{}"), "/")
	}
	plain := func() {
		if verb == "" {
			t.gap(f, f.line(at), "a call whose method is not written out")
			return
		}
		t.call(f, verb, paramMark.ReplaceAllString(url, "{}"), lit, framework, at)
	}
	// base + path, both given: the first is where the request goes.
	baseArg := -1
	if at := paramMark.FindAllStringSubmatchIndex(url, -1); len(at) > 1 && at[len(at)-1][1] == len(url) {
		last := at[len(at)-1][0]
		if at[0][0] == 0 {
			baseArg, _ = strconv.Atoi(url[at[0][2]:at[0][3]])
		}
		url = paramMark.ReplaceAllString(url[:last], "{}") + url[last:]
	}
	if m := paramAtEnd.FindStringSubmatch(url); m != nil && fn != nil && depth < helperDepth && (verb != "" || verbArg >= 0) {
		arg, _ := strconv.Atoi(m[2])
		// "/users/" + id ends in a segment of a path; "/v1/" + path says
		// what it is.
		_, p := SplitURL(strings.TrimPrefix(m[1], "{}"))
		segment := strings.HasSuffix(m[1], "/") && fixedSegment(NormalPath(p))
		for name, i := range t.params(fn) {
			if i == arg && segment && jsPathName.MatchString(name) {
				segment = false
			}
		}
		if !segment {
			t.helpers = append(t.helpers, textHelper{fn: fn, lang: f.lang, arg: arg, verbArg: verbArg, prefix: m[1], baseArg: baseArg, verb: verb, framework: framework, depth: depth, otherwise: plain})
			return
		}
	}
	plain()
}

// followHelpers reads the callers of each helper. A name that more than
// one function has is followed inside its directory only, and not at all
// when the directory has two.
func (t *textScan) followHelpers() {
	done := map[string]bool{}
	for i := 0; i < len(t.helpers) && i < 2000; i++ { // it grows as helpers of helpers are found
		h := t.helpers[i]
		id := h.fn.File + "\x00" + h.fn.Qualified + "\x00" + strconv.Itoa(h.arg) + "\x00" + h.prefix + "\x00" + h.verb
		if done[id] {
			continue
		}
		done[id] = true
		dir := path.Dir(h.fn.File)
		all, near := 0, 0
		for _, s := range t.byName[h.fn.Name] {
			if routeLang(s.File) == h.lang {
				all++
				if path.Dir(s.File) == dir {
					near++
				}
			}
		}
		if near > 1 {
			h.otherwise()
			continue
		}
		re := regexp.MustCompile(`(?:^|[^\w])` + regexp.QuoteMeta(h.fn.Name) + `\s*(?:::<[^()]*>|\[[^()\]]*\])?\s*\(`)
		found := false
		for _, name := range t.order {
			f := t.files[name]
			if f.lang != h.lang || (all > 1 && path.Dir(name) != dir) || !strings.Contains(f.text, h.fn.Name) {
				continue
			}
			for _, loc := range re.FindAllStringIndex(f.text, -1) {
				at := loc[0] + 1
				if in := t.enclosing(f.name, f.line(at)); in == h.fn && f.line(at) <= h.fn.Line+1 {
					continue // its declaration
				}
				args, _ := f.args(loc[1], 30)
				if len(args) <= h.arg {
					continue
				}
				arg, verbExpr := args[h.arg], ""
				if h.lang == "python" {
					for pname, i := range t.params(h.fn) {
						if i == h.arg {
							arg = argNamed(args, pname, h.arg)
						}
						if i == h.verbArg {
							verbExpr = argNamed(args, pname, h.verbArg)
						}
					}
				} else if h.verbArg >= 0 && h.verbArg < len(args) {
					verbExpr = args[h.verbArg]
				}
				if arg == "" {
					continue
				}
				found = true
				use := h
				if h.baseArg >= 0 && h.baseArg < len(args) && strings.HasPrefix(h.prefix, "{}") {
					// What the caller gives for the start, when it is known.
					if v, _ := t.value(f, args[h.baseArg], at, 0); strings.HasPrefix(v, "${") || strings.Contains(v, "://") && !strings.Contains(v, "{}") {
						use.prefix = v + strings.TrimPrefix(h.prefix, "{}")
					}
				}
				t.sendUnder(f, use, verbExpr, arg, at)
			}
		}
		if !found {
			h.otherwise()
		}
	}
}

// sendUnder reads a call to a helper as the request it makes.
func (t *textScan) sendUnder(f *textFile, h textHelper, verbExpr, arg string, at int) {
	t.under = h.prefix
	t.sendFrom(f, h.verb, verbExpr, arg, "", h.framework, at, h.depth+1)
	t.under = ""
}
