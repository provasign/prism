package boundary

import (
	"sort"
	"strings"
)

// Reach answers, inside one repository, which of the routes and rpcs it
// serves lead to which of the calls it makes to other services. With that
// recorded for every repository, a link server can follow a request from
// service to service without holding any source.
//
// It walks the repository's own call graph backwards from each outgoing
// call to the handlers that reach it. The graph is the index's: calls a
// compiler resolved, calls found from the syntax tree, and calls through an
// interface to its implementations. So "reaches" means "may reach". Work
// handed to a queue, a scheduler or an event bus is not followed.

// Outcall is a call to another service that a served route's handler reaches.
type Outcall struct {
	Key    string // "http:GET /carts/{}", "grpc:CartService/GetCart"
	Target string // what names the other side in the code, "" when unknown
	File   string
	Line   int
	Own    bool   // to this repository itself, see OwnCalls
	Path   string // the path of an HTTP call as written, "" when its key has it so
	// Setting and SetIn are the call's own, see Endpoint.
	Setting, SetIn string
}

// PathAsWritten is the path of a call when its key, which is in lower case,
// does not show it.
func (e Endpoint) PathAsWritten() string {
	if !strings.HasPrefix(e.Key, "http:") {
		return ""
	}
	p := NormalPath(e.Path)
	if p == strings.ToLower(p) {
		return ""
	}
	return MaskPath(e.Target, p)
}

// OwnCalls returns the keys of the routes a repository serves, for telling
// the calls to itself: a relative URL of a route served here. Another
// service may serve the same method and path, and is not what it asks.
func (r Result) OwnCalls() func(e Endpoint) bool {
	served := map[string]bool{}
	for _, e := range r.Endpoints {
		if e.Role == Serves {
			served[e.Key] = true
		}
	}
	return func(e Endpoint) bool {
		_, path, _ := strings.Cut(e.Key, " ")
		return e.Role == Calls && e.Relative && (served[e.Key] || served["http:* "+path])
	}
}

// CallEdge is one call between two symbols of the repository.
type CallEdge struct {
	From, To string // symbol IDs
	Lines    []int  // where in the caller's file the call is written
}

// Limits. A call keeps at most MaxReachedFrom served routes, a served route
// at most MaxReaches calls, each the first by key or position, and says how
// many more there are. The walk back from one call stops after reachSymbols
// symbols; what leads to the call from further away is then not known.
const (
	MaxReachedFrom = 256
	MaxReaches     = 256
	reachSymbols   = 60000
	// Once the walks together have been over reachWork symbols, each further
	// one stops after nearSymbols.
	reachWork   = 20_000_000
	nearSymbols = 4000
	inlineLines = 400

	// Uncounted is a number of further items that is not known.
	Uncounted = -1
)

// Reach sets ReachedFrom on the calls of res and Reaches on its served
// routes. callersOf returns the call edges into the given symbols.
func Reach(res *Result, syms []Symbol, read func(file string) []string, callersOf func(ids []string) []CallEdge) {
	var serves, calls []int
	for i, e := range res.Endpoints {
		if e.Role == Serves {
			serves = append(serves, i)
		} else {
			calls = append(calls, i)
		}
	}
	if len(serves) == 0 || len(calls) == 0 {
		return
	}
	own := res.OwnCalls()
	w := &reachWalk{callersOf: callersOf, bySym: map[string][]int{}, inline: map[string][]inlineRegion{},
		fileOf: map[string]string{}, into: map[string][]CallEdge{}, funcs: map[string][]*Symbol{}}
	for i := range syms {
		s := &syms[i]
		if s.ID == "" {
			continue
		}
		w.fileOf[s.ID] = s.File
		if s.Kind == "function" || s.Kind == "method" || s.Kind == "constructor" {
			w.funcs[s.File] = append(w.funcs[s.File], s)
		}
	}
	for _, i := range serves {
		e := &res.Endpoints[i]
		if e.Inline {
			// A handler of one line is that line.
			w.inline[e.File] = append(w.inline[e.File], inlineRegion{e.Line, statementEnd(read(e.File), e.Line), i})
			continue
		}
		file := e.File
		if e.home != "" {
			file = e.home
		}
		for _, s := range w.handlers(file, e.From, e.Line, e.home != "") {
			w.bySym[s.ID] = append(w.bySym[s.ID], i)
		}
	}
	w.fetch(res, calls)
	reaches := map[int][]int{} // served endpoint -> calls
	for _, c := range calls {
		e := &res.Endpoints[c]
		routes, whole := w.routesReaching(e.File, e.Line)
		keys := map[string]bool{}
		for r := range routes {
			reaches[r] = append(reaches[r], c)
			keys[res.Endpoints[r].Key] = true
		}
		for k := range keys {
			e.ReachedFrom = append(e.ReachedFrom, k)
		}
		sort.Strings(e.ReachedFrom)
		if more := len(e.ReachedFrom) - MaxReachedFrom; more > 0 {
			e.ReachedFrom, e.MoreReachedFrom = e.ReachedFrom[:MaxReachedFrom], more
		}
		if !whole {
			e.MoreReachedFrom = Uncounted
			res.Gaps = append(res.Gaps, Gap{File: e.File, Line: e.Line, Why: "a call that so much code leads to that not all of its routes were looked for"})
		}
	}
	for r, cs := range reaches {
		e := &res.Endpoints[r]
		seen := map[Outcall]bool{}
		for _, c := range cs {
			o := Outcall{Key: res.Endpoints[c].Key, Target: res.Endpoints[c].Target, File: res.Endpoints[c].File, Line: res.Endpoints[c].Line, Own: own(res.Endpoints[c]), Path: res.Endpoints[c].PathAsWritten(),
				Setting: res.Endpoints[c].Setting, SetIn: res.Endpoints[c].SetIn}
			if !seen[o] {
				seen[o] = true
				e.Reaches = append(e.Reaches, o)
			}
		}
		sort.Slice(e.Reaches, func(i, j int) bool {
			a, b := e.Reaches[i], e.Reaches[j]
			// Tables last: they are many, and the list is cut.
			if x, y := IsTableKey(a.Key), IsTableKey(b.Key); x != y {
				return y
			}
			if a.File != b.File {
				return a.File < b.File
			}
			if a.Line != b.Line {
				return a.Line < b.Line
			}
			return a.Key < b.Key
		})
		if len(e.Reaches) > MaxReaches {
			for _, o := range e.Reaches[MaxReaches:] {
				if IsTableKey(o.Key) {
					e.MoreTables++
				} else {
					e.MoreReaches++
				}
			}
			e.Reaches = e.Reaches[:MaxReaches]
		}
	}
}

// inlineRegion is the statement a handler is written inside.
type inlineRegion struct {
	from, to int
	serve    int
}

type reachWalk struct {
	callersOf func(ids []string) []CallEdge
	bySym     map[string][]int          // handler symbol -> served endpoints
	inline    map[string][]inlineRegion // file -> handlers written in place
	funcs     map[string][]*Symbol      // file -> functions and methods
	fileOf    map[string]string         // symbol -> file
	into      map[string][]CallEdge     // symbol -> the calls into it, once asked
	work      int                       // symbols walked over so far
}

// handlers are the functions a served endpoint names as its handler. The
// name can be shared by overloads: the one that holds the endpoint's line
// is the handler, else the first that starts at or after it, else all.
func (w *reachWalk) handlers(file, qualified string, line int, elsewhere bool) []*Symbol {
	var named []*Symbol
	for _, s := range w.funcs[file] {
		if s.Qualified == qualified {
			named = append(named, s)
		}
	}
	if len(named) < 2 || elsewhere {
		return named
	}
	var after *Symbol
	for _, s := range named {
		if s.Line <= line && line <= s.End {
			return []*Symbol{s}
		}
		if s.Line >= line && (after == nil || s.Line < after.Line) {
			after = s
		}
	}
	if after != nil {
		return []*Symbol{after}
	}
	return named
}

// fetch asks for the edges the walks from all calls need, level by level
// and all calls at once: a question to the index costs far more than one
// more symbol in it. What it stops short of, a walk asks for itself.
func (w *reachWalk) fetch(res *Result, calls []int) {
	var frontier []string
	for _, c := range calls {
		e := &res.Endpoints[c]
		if s := w.enclosing(e.File, e.Line); s != nil && len(w.inlineAt(e.File, e.Line)) == 0 {
			if _, asked := w.into[s.ID]; !asked {
				w.into[s.ID] = nil
				frontier = append(frontier, s.ID)
			}
		}
	}
	for total := 0; len(frontier) > 0 && total < 4*reachSymbols; {
		total += len(frontier)
		var next []string
		for i := 0; i < len(frontier); i += 500 {
			for _, e := range w.callersOf(frontier[i:min(i+500, len(frontier))]) {
				w.into[e.To] = append(w.into[e.To], e)
				if _, asked := w.into[e.From]; !asked {
					w.into[e.From] = nil
					next = append(next, e.From)
				}
			}
		}
		if total+len(next) >= 4*reachSymbols {
			for _, id := range next { // not asked after all
				delete(w.into, id)
			}
			break
		}
		frontier = next
	}
}

// inlineAt are the handlers written in place around a line.
func (w *reachWalk) inlineAt(file string, line int) []int {
	var out []int
	for _, r := range w.inline[file] {
		if r.from <= line && line <= r.to {
			out = append(out, r.serve)
		}
	}
	return out
}

// enclosing is the innermost function or method that holds a line.
func (w *reachWalk) enclosing(file string, line int) *Symbol {
	var best *Symbol
	for _, s := range w.funcs[file] {
		if s.Line <= line && line <= s.End && (best == nil || s.Line >= best.Line) {
			best = s
		}
	}
	return best
}

// routesReaching walks back from a call site to the served endpoints
// whose handlers reach it. whole is false when it stopped before the end.
func (w *reachWalk) routesReaching(file string, line int) (out map[int]bool, whole bool) {
	out = map[int]bool{}
	// Written inside a handler: that handler makes the call, not the
	// function that registers it.
	if in := w.inlineAt(file, line); len(in) > 0 {
		for _, r := range in {
			out[r] = true
		}
		return out, true
	}
	start := w.enclosing(file, line)
	if start == nil {
		return out, true
	}
	seen := map[string]bool{start.ID: true}
	frontier := []string{start.ID}
	most := reachSymbols
	if w.work > reachWork {
		most = nearSymbols
	}
	defer func() { w.work += len(seen) }()
	for len(frontier) > 0 && len(seen) <= most {
		var ask []string
		for _, id := range frontier {
			for _, r := range w.bySym[id] {
				out[r] = true
			}
			if _, ok := w.into[id]; !ok {
				w.into[id] = nil
				ask = append(ask, id)
			}
		}
		if len(ask) > 0 {
			for _, e := range w.callersOf(ask) {
				w.into[e.To] = append(w.into[e.To], e)
			}
		}
		var next []string
		for _, id := range frontier {
			for _, e := range w.into[id] {
				from := w.fileOf[e.From]
				if from == "" {
					from, _, _ = strings.Cut(e.From, "::")
				}
				// A call written inside an in-place handler belongs to
				// that handler; any other is the calling function's.
				outside := len(e.Lines) == 0
				for _, l := range e.Lines {
					in := w.inlineAt(from, l)
					for _, r := range in {
						out[r] = true
					}
					outside = outside || len(in) == 0
				}
				if outside && !seen[e.From] {
					seen[e.From] = true
					next = append(next, e.From)
				}
			}
		}
		frontier = next
	}
	for _, id := range frontier { // found, and not looked behind
		for _, r := range w.bySym[id] {
			out[r] = true
		}
	}
	return out, len(frontier) == 0
}

// statementEnd is the last line of the call that opens on a line: where
// its first parenthesis closes. Strings and comments are skipped. It is
// the line itself when nothing opens on it or nothing closes within
// inlineLines lines.
func statementEnd(lines []string, line int) int {
	if line < 1 || line > len(lines) {
		return line
	}
	depth, opened := 0, false
	var quote byte
	block := false
	for n := line; n <= len(lines) && n < line+inlineLines; n++ {
		s := lines[n-1]
		if quote != '`' {
			quote = 0 // only a template literal runs over a line end
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			switch {
			case block:
				if c == '*' && i+1 < len(s) && s[i+1] == '/' {
					block = false
					i++
				}
			case quote != 0:
				if c == '\\' {
					i++
				} else if c == quote {
					quote = 0
				}
			case c == '"' || c == '\'' || c == '`':
				quote = c
			case c == '/' && i+1 < len(s) && s[i+1] == '/':
				i = len(s)
			case c == '/' && i+1 < len(s) && s[i+1] == '*':
				block = true
				i++
			case c == '(':
				depth++
				opened = true
			case c == ')':
				depth--
				if opened && depth <= 0 {
					return n
				}
			}
		}
		if !opened {
			return line
		}
	}
	return line
}
