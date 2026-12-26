package boundary

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

// An application often has one function every request goes through:
//
//	export async function request(url, options) { … await fetch(url, options) … }
//
// The library call is then in the helper, with a path nobody wrote there,
// and the paths are at the helper's callers. A function whose own parameter
// is the URL of a library call, or the end of it, is followed one step: each
// call to it is a call to the path given there.

// jsHelper is such a function.
type jsHelper struct {
	file, name string
	arg        int    // which argument is the URL
	prefix     string // what the helper puts before it
	based      bool   // the prefix is the client's address: a whole URL goes without it
	method     string // the method when the helper fixes it, "" when its caller does
	framework  string
	// from are the arguments the method comes from when the caller fixes it:
	// the options, or the method itself. The others (who is asking, a body)
	// say nothing of it. nil when the helper's code does not show which.
	from map[int]bool
	// given: the method depends on whether the caller gives argument from
	// (body ? 'POST' : 'GET'); this is it when it does, standard when not.
	given string
	// standard is the method when the caller gives none.
	standard string
	// prop is the field of that argument the URL is, when the helper takes
	// an object: call({ path: '/orders', method: 'POST' }); methodProp the
	// one the method is.
	prop, methodProp string
	// whole records the call when the helper's URL is its own and only the
	// method is its caller's.
	whole     func(method string)
	otherwise func() // reads the library call as it stands, when nobody calls the helper
}

var (
	jsVerbWord   = regexp.MustCompile(`['"` + "`" + `](GET|POST|PUT|DELETE|PATCH|HEAD|get|post|put|delete|patch|head)['"` + "`" + `]`)
	jsParamName  = regexp.MustCompile(`^\.{0,3}([A-Za-z_$][\w$]*)`)
	jsPathName   = regexp.MustCompile(`(?i)(?:path|url|uri|endpoint|route)$`)
	jsTypedParam = regexp.MustCompile(`^(?:(?:public|private|protected|readonly)\s+)*[A-Za-z_$][\w$]*\s*\??\s*:`)
	jsHelperName = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
)

// methodSource finds where a helper's library call takes its method from.
// options is the call's second argument as written, or the object it is
// known to be; params and written are the helper's parameters.
func (h *jsHelper) methodSource(options string, params, written []string) {
	if h.method != "" {
		return
	}
	uses := func(expr string) map[int]bool {
		out := map[int]bool{}
		for i, p := range params {
			if p != "" && i != h.arg && regexp.MustCompile(`(?:^|[^\w$.]|\.\.\.)`+regexp.QuoteMeta(p)+`(?:$|[^\w$:])`).MatchString(expr) {
				out[i] = true
			}
		}
		return out
	}
	options = strings.TrimSpace(options)
	h.standard = "GET"
	if !strings.HasPrefix(options, "{") {
		if from := uses(options); options == "" || len(from) > 0 && jsIdent.MatchString(options) {
			h.from = from // fetch(url), fetch(url, init)
		}
		return
	}
	own := ownProps(options)
	expr, ok := rawProp(options, "method")
	if _, top := rawProp(own, "method"); !top {
		ok = false
	}
	if !ok && regexp.MustCompile(`[{,]\s*method\s*[,}]`).MatchString(own) {
		expr, ok = "method", true // { method, headers }
	}
	if !ok {
		// No method of its own: what it spreads may have one.
		spread := ""
		for _, m := range jsSpread.FindAllStringSubmatch(own, -1) {
			spread += " " + m[1]
		}
		if h.from = uses(spread); len(h.from) == 0 && spread != "" {
			h.from = nil
		}
		return
	}
	if m := jsMethodIf.FindStringSubmatch(expr); m != nil {
		if from := uses(m[1]); len(from) == 1 {
			h.from, h.given, h.standard = from, strings.ToUpper(m[3]), strings.ToUpper(m[4])
			if strings.HasPrefix(m[2], "=") { // body === undefined ? 'GET' : 'POST'
				h.given, h.standard = h.standard, h.given
			}
		}
		return
	}
	if strings.Contains(expr, "?") && !strings.Contains(strings.NewReplacer("??", "", "?.", "").Replace(expr), "?") || !strings.Contains(expr, "?") {
		h.from = uses(expr)
		if m := jsVerbWord.FindStringSubmatch(expr); m != nil {
			h.standard = strings.ToUpper(m[1]) // init.method ?? 'POST'
		}
		for i := range h.from {
			if _, def, ok := strings.Cut(written[i], "="); ok { // method = 'POST'
				if m := jsVerbWord.FindStringSubmatch(def); m != nil {
					h.standard = strings.ToUpper(m[1])
				}
			}
		}
		if len(h.from) == 0 {
			h.from = nil // from something else: this.method
		}
	}
}

var jsMethodIf = regexp.MustCompile(`^\(?\s*([A-Za-z_$][\w$]*)\s*(?:([!=]==?)\s*(?:undefined|null)\s*)?\?\s*['"](\w+)['"]\s*:\s*['"](\w+)['"]\s*\)?$`)

var jsSpread = regexp.MustCompile(`\.\.\.\s*\(?\s*([\w$.]+)`)

// jsParams are the names of a function's parameters, "" for a pattern, and
// the parameters as written.
func (n *nodeScan) jsParams(f *jsFile, s *Symbol) (names, written []string, body int) {
	if s.Line < 1 || s.Line > len(f.starts) {
		return nil, nil, 0
	}
	from := f.starts[s.Line-1]
	// Past the name, so that a decorator or a type before it is not read.
	if i := strings.Index(f.text[from:], s.Name); i >= 0 {
		from += i + len(s.Name)
	}
	open := strings.IndexByte(f.text[from:], '(')
	if open < 0 || open > 200 {
		return nil, nil, 0
	}
	args, end := callArgs(f.text, from+open+1, 12, jsString)
	for _, a := range args {
		m := jsParamName.FindStringSubmatch(strings.TrimSpace(a))
		if m == nil {
			names = append(names, "")
		} else {
			names = append(names, m[1])
		}
	}
	return names, args, end
}

// helper reads a library call whose URL is a parameter of the function
// around it. expr is the URL as written, options the object with the
// call's other settings, given what stands there in the call.
func (n *nodeScan) helper(f *jsFile, expr, options, given, verb, base, framework string, at int, otherwise func()) bool {
	in := n.enclosing(f.name, f.line(at))
	if in == nil || !jsHelperName.MatchString(in.Name) {
		return false
	}
	params, written, body := n.jsParams(f, in)
	expr = strings.TrimSpace(expr)
	// const url = `${base}${path}`; fetch(url, …)
	if jsHelperName.MatchString(expr) && !slices.Contains(params, expr) && body > 0 && body < at {
		re := regexp.MustCompile(`\b(?:const|let|var)\s+` + regexp.QuoteMeta(expr) + `\s*(?::[^=;\n]+)?=\s*`)
		if all := re.FindAllStringIndex(f.text[body:at], -1); len(all) == 1 && !regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(expr)+`\s*\+?=[^=>]`).MatchString(f.text[body+all[0][1]:at]) {
			expr = initializer(f.text, body+all[0][1])
		}
	}
	for _, c := range helperParams(params, written, expr) {
		i, p := c.arg, c.name
		before := ""
		switch {
		case expr == p:
		case strings.HasPrefix(expr, "`") && strings.HasSuffix(expr, "${"+p+"}`"):
			before = strings.TrimSuffix(expr, "${"+p+"}`") + "`"
		default:
			terms := plusTerms(expr, jsString)
			if len(terms) < 2 || strings.TrimSpace(terms[len(terms)-1]) != p {
				continue
			}
			before = strings.TrimSpace(expr[:strings.LastIndex(expr, p)])
			before = strings.TrimSpace(strings.TrimSuffix(before, "+"))
		}
		// A parameter given another value first is not what the caller wrote.
		if at > body && regexp.MustCompile(`(?:^|[^\w$.])`+regexp.QuoteMeta(p)+`\s*(?:\+)?=[^=>]`).MatchString(f.text[body:at]) {
			return false
		}
		h := jsHelper{file: f.name, name: in.Name, arg: i, prop: c.prop, framework: framework, otherwise: otherwise}
		if before != "" && before != "``" {
			v, _ := n.value(f, before, at, 0)
			if v == "" {
				v = "{}"
			}
			if strings.ContainsAny(v, "?#") {
				return false // `/users?id=${id}`: the path is whole
			}
			// "/users/" + id ends in a segment of a path, not in a path;
			// "/v1/" + path says what it is.
			_, path := SplitURL(strings.TrimPrefix(v, "{}"))
			if strings.HasSuffix(v, "/") && fixedSegment(NormalPath(path)) && !jsPathName.MatchString(p) {
				return false
			}
			h.prefix = v
		} else if base != "" {
			h.prefix, h.based = strings.TrimRight(base, "/")+"/", true
		}
		if m := jsMethodProp.FindStringSubmatch(options); m != nil {
			h.method = strings.ToUpper(m[1])
		} else if verb != "" && verb != "REQUEST" {
			h.method = verb
		}
		if options != "" {
			given = options
		}
		if h.prop != "" {
			h.methodField(given, params, written)
		} else {
			h.methodSource(given, params, written)
		}
		n.helpers = append(n.helpers, h)
		return true
	}
	return false
}

// helperParam is a name a helper's caller gives a value.
type helperParam struct {
	name string // as the helper writes it: path, options.path
	arg  int
	prop string // of which field of the argument, "" for the argument itself
}

var jsEndField = regexp.MustCompile(`(?:^|[^\w$.])([A-Za-z_$][\w$]*)\.([A-Za-z_$][\w$]*)\s*(?:\}` + "`" + `)?$`)

// helperParams are the names a URL in a helper may end in.
func helperParams(params, written []string, expr string) []helperParam {
	var out []helperParam
	for i, p := range params {
		if p != "" {
			out = append(out, helperParam{p, i, ""})
		}
	}
	if m := jsEndField.FindStringSubmatch(expr); m != nil {
		if i := slices.Index(params, m[1]); i >= 0 && jsPathName.MatchString(m[2]) {
			out = append(out, helperParam{m[1] + "." + m[2], i, m[2]})
		}
	}
	for i, w := range written {
		if w = strings.TrimSpace(w); strings.HasPrefix(w, "{") {
			for local, original := range patternNames(w) {
				if strings.HasSuffix(strings.TrimRight(expr, "`} "), local) {
					out = append(out, helperParam{local, i, original})
				}
			}
		}
	}
	return out
}

// methodField finds the field of a helper's object the method is in.
func (h *jsHelper) methodField(options string, params, written []string) {
	h.standard = "GET"
	if h.method != "" {
		return
	}
	expr, ok := rawProp(ownProps(options), "method")
	if !ok {
		if !regexp.MustCompile(`[{,]\s*method\s*[,}]`).MatchString(ownProps(options)) {
			return
		}
		expr = "method"
	}
	if m := jsVerbWord.FindStringSubmatch(expr); m != nil {
		h.standard = strings.ToUpper(m[1])
	}
	for _, word := range regexp.MustCompile(`[A-Za-z_$][\w$]*(?:\.[\w$]+)*`).FindAllString(expr, -1) {
		if first, prop, ok := strings.Cut(word, "."); ok && slices.Index(params, first) == h.arg {
			h.methodProp, _, _ = strings.Cut(prop, ".")
			return
		}
		if i, original := destructured(written, word); i == h.arg && original != "" {
			h.methodProp = original
			return
		}
	}
}

// methodHelper reads a request whose URL is known and whose method is a
// parameter of the function around it: it is sent with each method its
// callers give.
func (n *nodeScan) methodHelper(f *jsFile, options string, args []string, framework string, at int, whole func(string)) bool {
	given := options
	if given == "" && len(args) > 1 {
		given = args[1]
	}
	in := n.enclosing(f.name, f.line(at))
	if given == "" || in == nil || !jsHelperName.MatchString(in.Name) {
		return false
	}
	params, written, _ := n.jsParams(f, in)
	h := jsHelper{file: f.name, name: in.Name, arg: -1, framework: framework, whole: whole}
	h.methodSource(given, params, written)
	if len(h.from) == 0 {
		return false
	}
	n.helpers = append(n.helpers, h)
	return true
}

// helperCalls finds the calls to each helper: in its own file, and in the
// files that import it.
func (n *nodeScan) helperCalls() {
	for _, h := range n.helpers {
		re := regexp.MustCompile(`(^|[^\w.$])(?:(\w+)\s*\.\s*)?` + regexp.QuoteMeta(h.name) + `\s*(?:<[^;(]*>)?\s*\(`)
		found := false
		sent := map[string]bool{}
		for _, name := range n.order {
			f := n.files[name]
			if !strings.Contains(f.text, h.name) {
				continue
			}
			for _, loc := range re.FindAllStringSubmatchIndex(f.text, -1) {
				at := loc[3]
				local := h.name
				if loc[4] >= 0 {
					local = f.text[loc[4]:loc[5]]
				}
				spec, imported := f.imports[local]
				switch {
				case imported && n.module(f, spec) == h.file:
				case !imported && name == h.file && (loc[4] < 0 || local == "this"):
				default:
					continue
				}
				if word := strings.TrimRight(f.text[max(0, at-12):at], " "); strings.HasSuffix(word, "function") || strings.HasSuffix(word, "async") {
					continue // its declaration
				}
				args, end := callArgs(f.text, loc[1], 12, jsString)
				first := max(h.arg, 0)
				if len(args) <= first || args[first] == "" {
					continue
				}
				if next := strings.TrimLeft(f.text[min(end+1, len(f.text)):min(end+3, len(f.text))], " "); strings.HasPrefix(next, "{") && name == h.file {
					continue // a method's declaration
				}
				if name == h.file && jsTypedParam.MatchString(args[first]) {
					continue // request(url: string): Promise<X> {
				}
				methods, known := []string{h.method}, true
				if h.method == "" {
					methods, known = h.methods(args)
				}
				if h.whole != nil {
					for _, m := range methods {
						sent[m] = sent[m] || known
					}
					continue
				}
				raw := args[h.arg]
				if h.prop != "" {
					if raw, known = rawProp(args[h.arg], h.prop); !known {
						if !regexp.MustCompile(`[{,]\s*` + h.prop + `\s*[,}]`).MatchString(args[h.arg]) {
							continue
						}
						raw = h.prop
					}
					if h.method == "" {
						methods, known = h.methodIn(args[h.arg])
					} else {
						known = true
					}
				}
				found = true
				url, literal := n.value(f, raw, at, 0)
				if !known {
					n.res.Gaps = append(n.res.Gaps, Gap{File: f.name, Line: f.line(at), Why: "a call whose method is not written out"})
					continue
				}
				if h.prefix != "" && !(h.based && (strings.Contains(url, "://") || strings.HasPrefix(url, "${") || strings.HasPrefix(url, "{}"))) {
					url = strings.TrimRight(h.prefix, "/") + "/" + strings.TrimLeft(url, "/")
				}
				for _, m := range methods {
					n.call(f, m, url, literal, h.framework, at)
				}
			}
		}
		if h.whole != nil {
			var all []string
			for m, known := range sent {
				if known {
					all = append(all, m)
				}
			}
			if len(all) == 0 {
				all = append(all, h.standard)
			}
			sort.Strings(all)
			for _, m := range all {
				h.whole(m)
			}
			continue
		}
		if !found {
			h.otherwise()
		}
	}
}

// methodIn is the method an object handed to the helper asks for.
func (h *jsHelper) methodIn(object string) ([]string, bool) {
	if h.methodProp == "" {
		return []string{h.standard}, true
	}
	raw, ok := rawProp(ownProps(object), h.methodProp)
	if !ok {
		return []string{h.standard}, !regexp.MustCompile(`[{,]\s*` + regexp.QuoteMeta(h.methodProp) + `\s*[,}]`).MatchString(ownProps(object))
	}
	if m := jsVerbWord.FindStringSubmatch(raw); m != nil {
		return []string{strings.ToUpper(m[1])}, true
	}
	return nil, false
}

// methods are the methods a call to the helper may use.
func (h *jsHelper) methods(args []string) ([]string, bool) {
	if h.from == nil {
		return helperMethods(args, h.arg)
	}
	var of []string
	for i, a := range args {
		if h.from[i] && strings.TrimSpace(a) != "" {
			of = append(of, a)
		}
	}
	if h.given != "" {
		if len(of) == 1 && of[0] != "undefined" && of[0] != "null" {
			return []string{h.given}, true
		}
		return []string{h.standard}, true
	}
	methods, known := helperMethods(append([]string{""}, of...), 0)
	if known && len(methods) == 1 && methods[0] == "GET" && !strings.Contains(strings.ToUpper(strings.Join(of, " ")), "GET") {
		return []string{h.standard}, true
	}
	return methods, known
}

// helperMethods are the methods a call to a helper may use: those written
// in its arguments, in a "method" property or as an argument of their own
// or of a function that makes the options. GET when nothing else is given.
// known is false when the options come from a name.
func helperMethods(args []string, url int) (methods []string, known bool) {
	seen := map[string]bool{}
	opaque := false
	for i, a := range args {
		if i == url {
			continue
		}
		for _, m := range jsVerbWord.FindAllStringSubmatch(a, -1) {
			if v := strings.ToUpper(m[1]); !seen[v] {
				seen[v] = true
				methods = append(methods, v)
			}
		}
		if a = strings.TrimSpace(a); jsIdent.MatchString(a) && a != "undefined" && a != "null" {
			opaque = true
		}
	}
	if len(methods) == 0 {
		return []string{"GET"}, !opaque
	}
	return methods, true
}
