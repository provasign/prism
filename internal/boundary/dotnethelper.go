package boundary

import (
	"regexp"
	"strings"
)

// The same as jsHelper, for C#: a class whose methods pass their own
// parameter to an HttpClient, called through its interface.
//
//	public class RequestProvider : IRequestProvider {
//	    public async Task<T> GetAsync<T>(string uri) { … await client.GetAsync(uri) … }

type csHelper struct {
	types     []string // the class and what it implements
	method    string
	arg       int
	verb      string
	file      string
	otherwise func()
}

var (
	csBaseList  = regexp.MustCompile(`^\s*(?:<[^{>]*>)?\s*(?:\([^{]*?\))?\s*:\s*([^{]+)`)
	csParamName = regexp.MustCompile(`(\w+)\s*(?:=.*)?$`)
	csCombine   = regexp.MustCompile(`^(?:\w+\.)*(?:Combine|Join)\w*\(`)
)

// helper reads an HttpClient call whose URL is a parameter of the method
// around it, for helperCalls.
func (d *dotnetScan) helper(f *csFile, expr, verb string, at int, otherwise func()) bool {
	expr = strings.TrimSpace(expr)
	line := f.line(at)
	in := d.enclosing(f.name, line, "method", "function")
	class := d.enclosing(f.name, line, "class")
	if in == nil || class == nil || !csIdent.MatchString(expr) || in.Line < 1 || in.Line > len(f.starts) {
		return false
	}
	from := f.starts[in.Line-1]
	name := regexp.MustCompile(`\b` + regexp.QuoteMeta(in.Name) + `\s*(?:<[^(]*>)?\s*\(`).FindStringIndex(f.text[from:])
	if name == nil || from+name[1] > at {
		return false
	}
	params, end := csArgs(f.text, from+name[1], 16)
	arg := -1
	for i, p := range params {
		if m := csParamName.FindStringSubmatch(p); m != nil && m[1] == expr {
			arg = i
		}
	}
	// Given another value first, it is not what the caller wrote.
	if arg < 0 || end > at || regexp.MustCompile(`\b`+regexp.QuoteMeta(expr)+`\s*\+?=[^=>]`).MatchString(f.text[end:at]) {
		return false
	}
	h := csHelper{types: []string{class.Name}, method: in.Name, arg: arg, verb: verb, file: f.name, otherwise: otherwise}
	if class.Line >= 1 && class.Line <= len(f.starts) {
		decl := f.text[f.starts[class.Line-1]:]
		if i := strings.Index(decl, class.Name); i >= 0 {
			if m := csBaseList.FindStringSubmatch(decl[i+len(class.Name) : min(len(decl), i+2000)]); m != nil {
				for _, b := range splitTop(m[1], ',') {
					b, _, _ = strings.Cut(strings.TrimSpace(b), "<")
					if csIdent.MatchString(b) {
						h.types = append(h.types, lastSegment(b))
					}
				}
			}
		}
	}
	d.helpers = append(d.helpers, h)
	return true
}

// helperCalls finds the calls to each helper: on a variable, field or
// parameter declared with one of its types.
func (d *dotnetScan) helperCalls(files []*csFile) {
	type key struct{ types, method string }
	verbs := map[key]map[string]bool{} // overloads that use different methods are not told apart
	for _, h := range d.helpers {
		k := key{strings.Join(h.types, "|"), h.method}
		if verbs[k] == nil {
			verbs[k] = map[string]bool{}
		}
		verbs[k][h.verb] = true
	}
	done := map[key]bool{}
	for _, h := range d.helpers {
		k := key{strings.Join(h.types, "|"), h.method}
		if done[k] {
			continue
		}
		done[k] = true
		quoted := make([]string, len(h.types))
		for i, t := range h.types {
			quoted[i] = regexp.QuoteMeta(t)
		}
		declared := regexp.MustCompile(`\b(?:` + strings.Join(quoted, "|") + `)\??\s+(\w+)\s*[;=,){]`)
		call := regexp.MustCompile(`\b(\w+)\s*\.\s*` + regexp.QuoteMeta(h.method) + `\s*(?:<[^;(]*>)?\s*\(`)
		found := false
		for _, f := range files {
			if !strings.Contains(f.text, h.method) {
				continue
			}
			names := map[string]bool{}
			for _, m := range declared.FindAllStringSubmatch(f.text, -1) {
				names[m[1]] = true
			}
			if len(names) == 0 {
				continue
			}
			for _, loc := range call.FindAllStringSubmatchIndex(f.text, -1) {
				if !names[f.text[loc[2]:loc[3]]] {
					continue
				}
				args, _ := csArgs(f.text, loc[1], 16)
				if len(args) <= h.arg || args[h.arg] == "" {
					continue
				}
				found = true
				url, literal := f.value(args[h.arg], loc[0], 0)
				for verb := range verbs[k] {
					d.call(f, verb, url, literal, "httpclient", f.line(loc[0]), nil)
				}
			}
		}
		if !found {
			h.otherwise()
		}
	}
}
