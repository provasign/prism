// Package boundary finds the points where a repository meets other
// repositories without sharing code: the HTTP routes and gRPC methods it
// serves, and the calls it makes to those of others. It works from what the index already holds (symbols with
// their annotations, compiler-resolved references) and the source lines; it
// is not part of indexing. It runs when a repository uploads to a link
// server, so a laptop with no link server never runs it.
//
// A boundary is named by a key, "http:GET /orders/{}", that is the same in
// the repository that serves a route and in every repository that calls it.
package boundary

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Roles.
const (
	Serves = "serves"
	Calls  = "calls"
)

// Symbol is what the extractors need of an indexed symbol.
type Symbol struct {
	Kind        string // "class", "interface", "method", ...
	Name        string
	Qualified   string // "OrderController.get"
	Parent      string // qualified name of the enclosing symbol in the same file, "" at top level
	File        string
	Line, End   int
	Annotations []string // as written, without "@": `GetMapping("/x")`
	Key         string   // the symbol's cross-repository key, "" when it has none
	ID          string   // the symbol's ID in the index, for walking the call graph
	// Inherited: mapping annotations taken from a supertype that comes in a
	// library, as the Java compiler read them.
	Inherited []Inherited
}

// Inherited is what one outside supertype maps for a symbol: on a type,
// what is on the supertype itself, or with Member on a method the type does
// not declare; on a method, what is on the one it implements.
type Inherited struct {
	Owner, Member string
	Annotations   []string
}

// Ref is a compiler-resolved reference to something outside the repository.
type Ref struct {
	Key  string // "jvm:org.springframework.web.client#RestTemplate.getForObject"
	File string
	From string // qualified name of the enclosing symbol
	Line int
}

// Endpoint is one served route or one outgoing call.
type Endpoint struct {
	Role      string
	Method    string // "GET", ...; "*" when any method is served
	Path      string // as written and joined: "/api/orders/{id}"
	Key       string // "http:GET /api/orders/{}"
	Target    string // calls only: what names the other side: a service name, a host, "${property}"; "" when unknown
	Framework string // "spring-mvc", "jax-rs", "feign", "resttemplate", "webclient"
	File      string
	Line      int
	From      string // qualified name of the enclosing symbol
	Symbol    string // the enclosing symbol's cross-repository key, when it has one
	Service   string // serves only: the name its module registers under, "" when not configured
	// Called, serves only: what the service is likely deployed as when it
	// has no Service: its module's directory. A call to that name is to it;
	// a call to another name may be too.
	Called   string
	Contract string // gRPC: the service as its .proto names it ("shop.CartService"), "" when the .proto is not in the repository
	Shape    *Shape // serves only: what it takes and gives, nil when not read
	// Setting, calls only: the setting the address comes from, when it was
	// one, and SetIn where that has its value ("file:line").
	Setting, SetIn string
	// Relative, calls only: the URL has no host, so a browser asks the
	// server its page came from.
	Relative bool
	// Inline, serves only: the handler is written inside the statement at
	// File:Line, and From names the function that registers the route, not
	// the handler.
	Inline bool
	// Set by Reach. On a call: the keys of the routes and rpcs this
	// repository serves whose handlers reach it. On a served one: the calls
	// its handler reaches.
	ReachedFrom []string
	Reaches     []Outcall
	// How many more there are than the limits keep: routes that reach a
	// call (Uncounted when the walk back from it was not finished), and
	// calls and tables that a route reaches.
	MoreReachedFrom, MoreReaches, MoreTables int
	home                                     string // the file whose module serves it, when that is not File (a route read from a document)
}

// Gap is a route or call the extractor saw and could not turn into a key.
type Gap struct {
	File string
	Line int
	Why  string
}

// Result is what one repository's extraction found.
type Result struct {
	Endpoints []Endpoint
	Gaps      []Gap
	Services  []Service // the named services that serve a route
	Forwards  []Forward // the rules of a gateway this repository configures
	Settings  []Setting // the addresses this repository gives settings
	Map       []MapEntry
}

// tooLong reports whether a file has more lines than are read, and notes it.
func (r *Result) tooLong(file string, lines []string, most int) bool {
	if len(lines) <= most {
		return false
	}
	r.Gaps = append(r.Gaps, Gap{File: file, Line: 1, Why: fmt.Sprintf("a file of more than %d lines, not read", most)})
	return true
}

func (r *Result) sort() {
	sort.SliceStable(r.Endpoints, func(i, j int) bool {
		a, b := r.Endpoints[i], r.Endpoints[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Key < b.Key
	})
	sort.SliceStable(r.Gaps, func(i, j int) bool {
		a, b := r.Gaps[i], r.Gaps[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
}

var (
	pathName   = regexp.MustCompile(`^(?::[A-Za-z_]|\*+[A-Za-z_]?)[A-Za-z0-9_]*`)
	manySlash  = regexp.MustCompile(`/{2,}`)
	httpMethod = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true, "*": true}
)

// Key names an HTTP boundary. Path variables, whatever they are called and
// however the framework writes them, become "{}", so "/orders/{id}" served
// and "/orders/{orderId}" called are one key. Query strings are dropped.
// The path is lower case: ASP.NET matches routes without regard to case,
// and a caller cannot know which framework serves the other side. Two
// routes that differ only in case are one key.
func Key(method, path string) string {
	method = strings.ToUpper(strings.TrimSpace(method))
	if !httpMethod[method] {
		method = "*"
	}
	return "http:" + method + " " + strings.ToLower(NormalPath(path))
}

// NormalPath is the path part of a key.
func NormalPath(path string) string {
	// Variables first: the "?" of an optional one ("{id?}") starts no query.
	path = plainVars(strings.TrimSpace(path))
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	path = manySlash.ReplaceAllString("/"+path, "/")
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
	}
	return path
}

// plainVars writes each variable of a path as "{}", with the pattern a
// framework lets it have: {id}, ${id}, {id:[0-9]{4}}, {name:[^/]+}, :id,
// :id(\\d+), :id{[0-9]+}, <int:id>, *rest.
func plainVars(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); {
		rest := path[i:]
		n := 0
		switch rest[0] {
		case '{', '<':
			n = enclosed(rest)
		case '$':
			if n = enclosed(rest[1:]); n > 0 && rest[1] == '{' {
				n++
			} else {
				n = 0
			}
		case ':', '*':
			if n = len(pathName.FindString(rest)); n > 0 && rest[0] == ':' && n < len(rest) {
				n += enclosed(rest[n:])
				// :id? and :path* of Express: no query starts here.
				if n < len(rest) && strings.IndexByte("?*+", rest[n]) >= 0 && (n+1 == len(rest) || rest[n+1] == '/') {
					n++
				}
			}
		}
		if n == 0 {
			b.WriteByte(rest[0])
			i++
			continue
		}
		b.WriteString("{}")
		i += n
	}
	return b.String()
}

// maxVariable is the longest variable of a path that is read, in bytes.
const maxVariable = 500

// enclosed is the length of the bracketed part s starts with, 0 when it
// starts with none or that does not end.
func enclosed(s string) int {
	if s == "" {
		return 0
	}
	end := map[byte]byte{'{': '}', '(': ')', '<': '>'}[s[0]]
	if end == 0 {
		return 0
	}
	depth := 0
	for i := 0; i < min(len(s), maxVariable); i++ {
		switch s[i] {
		case '\\':
			i++
		case s[0]:
			depth++
		case end:
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

// joinPath joins a prefix and a path as frameworks do: exactly one slash
// between them.
func joinPath(prefix, path string) string {
	switch {
	case prefix == "":
		return path
	case path == "":
		return prefix
	}
	return strings.TrimRight(prefix, "/") + "/" + strings.TrimLeft(path, "/")
}

// SplitURL separates what names the other side from the path of a URL as
// written in code: "http://accounts/api/x" gives "accounts" and "/api/x";
// "${accounts.url}/x" gives "${accounts.url}" and "/x"; "/x" gives "" and
// "/x".
func SplitURL(u string) (target, path string) {
	u = strings.TrimSpace(u)
	if i := strings.Index(u, "://"); i >= 0 && i < 12 { // "https+http://", the .NET service discovery scheme
		rest := u[i+3:]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			return hostOf(rest[:j]), rest[j:]
		}
		return hostOf(rest), "/"
	}
	if strings.HasPrefix(u, "${") {
		if j := strings.IndexByte(u, '}'); j >= 0 {
			target, path = u[:j+1], u[j+1:]
			// ${ORDERS_URL}${API_PREFIX}/orders: a prefix kept in a setting
			// is nearly always the one of a gateway in front, or empty.
			if k := strings.Index(path, "}/"); k > 0 && strings.HasPrefix(path, "${") && strings.Count(path[:k], "}") == 0 {
				path = path[k+1:]
			}
			return target, path
		}
	}
	return "", u
}

// hostOf drops user info and a port: what is left names the service.
func hostOf(authority string) string {
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		authority = authority[i+1:]
	}
	if strings.HasPrefix(authority, "${") {
		if i := strings.IndexByte(authority, '}'); i >= 0 {
			return authority[:i+1]
		}
		return authority
	}
	if i := strings.LastIndexByte(authority, ':'); i >= 0 && !strings.Contains(authority[i:], "]") {
		authority = authority[:i]
	}
	return authority
}
