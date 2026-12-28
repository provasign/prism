package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// A trace follows one route or rpc across the repositories uploaded to a
// link server: down, to what its handler calls in other services and what
// those call in turn; and up, to the routes of other services that lead to
// it. It is a question for design work ("what does this request touch",
// "who is behind this API"), asked on its own command. No coding answer
// (lookup, change-impact) runs it.
//
// Every link is one of two kinds, and neither is resolved by a compiler.
// Between repositories a call is matched to a route by the service it
// names or by method and path, as change-impact matches route callers.
// Inside a repository a route leads to a call when its handler reaches the
// call in that repository's own call graph, as recorded when it uploaded
// (boundary.Reach): it may reach it.

const (
	traceDefaultDepth = 3
	traceMaxDepth     = 6
	traceMaxNodes     = 400
)

// TraceOptions says how far and which way to follow.
type TraceOptions struct {
	Depth    int  // services away from the asked route; 0 means 3
	Up, Down bool // neither set means both
	Tables   bool // follow the tables a route uses, down
}

// TraceCall is a call from one repository to a route of another.
type TraceCall struct {
	Repo   string `json:"repo"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Key    string `json:"key"`
	Target string `json:"target,omitempty"`
	Text   string `json:"text,omitempty"`
}

// TraceNode is a route as one uploaded repository serves it, or, with no
// Repo, something a call names that no uploaded repository serves.
type TraceNode struct {
	Route   string `json:"route"`
	Key     string `json:"key,omitempty"`
	Repo    string `json:"repo,omitempty"`
	SHA     string `json:"sha,omitempty"`
	Handler string `json:"handler,omitempty"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	// Call is the call that links this node to the one above it, and
	// Match how the two were matched.
	Call  *TraceCall `json:"call,omitempty"`
	Match string     `json:"match,omitempty"`
	// Note says why the node is not followed further.
	Note     string       `json:"note,omitempty"`
	Calls    []*TraceNode `json:"calls,omitempty"`
	CalledBy []*TraceNode `json:"calledBy,omitempty"`
	// More says what else it calls, or on a caller which other routes lead
	// to the call, when there are more than an upload records.
	More string `json:"more,omitempty"`

	def    linkserver.Def
	format int
	// unasked is why the server did not answer who calls it, "" when it
	// did: an empty CalledBy then says nothing.
	unasked string
	// passed is the gateway's rule that leads to it, when one does.
	passed string
}

// notAnswered is the note of a node the server did not answer about.
const notAnswered = "not known: the link server did not answer"

// overLimit is the same when it refused for the number of requests.
const overLimit = "not known: the link server limits this token's requests; ask again, or raise --rate on the server"

// unanswered says why the server did not say.
func unanswered(err error) string {
	if errors.Is(err, linkserver.ErrRateLimited) {
		return overLimit
	}
	return notAnswered
}

// TraceResult is the answer to one trace.
type TraceResult struct {
	Asked string       `json:"asked"`
	Depth int          `json:"depth"`
	Down  bool         `json:"down"` // what the route calls was followed
	Up    bool         `json:"up"`   // who calls the route was followed
	Roots []*TraceNode `json:"roots"`
	Scope string       `json:"scope"`
	// Incomplete is why part of the trace is missing: the server refused a
	// question or stopped answering. What is listed holds; "none" does not.
	Incomplete string `json:"incomplete,omitempty"`
}

type tracer struct {
	tables   bool
	ctx      context.Context
	server   string
	defs     map[string]linkserver.DefineAnswer
	nodes    int
	searched int
	hidden   int
	damaged  int
	older    map[string]bool // repositories uploaded before reach was recorded
	err      error
	settings *settingResolver
	ways     *gateways
	// moreSettings: settings that lead to a service of the trace and were
	// not asked about.
	moreSettings int
	oneByOne     bool // the server is one that answers one key at a time
}

// TraceRoute follows name ("POST /api/orders", "/api/orders",
// "CartService/AddItem") on the link server.
func TraceRoute(ctx context.Context, server, name string, opts TraceOptions) (*TraceResult, error) {
	name = routeNoSlash.ReplaceAllString(strings.TrimSpace(name), "$1 /$2")
	var keys []string
	if m := routeAsked.FindStringSubmatch(name); m != nil {
		verbs := []string{strings.ToUpper(m[1])}
		if m[1] == "" {
			verbs = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
		}
		for _, v := range verbs {
			keys = append(keys, boundary.Key(v, m[2]))
		}
	} else if m := messageAsked.FindStringSubmatch(name); m != nil {
		keys = messageKeys(m[1], m[2])
	} else if m := rpcAsked.FindStringSubmatch(name); m != nil {
		keys = append(keys, boundary.GRPCKey(m[1], m[2]))
	} else {
		return nil, fmt.Errorf("%q is not a route, an rpc or a queue: give a method and a path (\"POST /api/orders\"), a service and a method (\"CartService/AddItem\"), or \"topic <name>\" or \"message <type>\"", name)
	}
	depth := opts.Depth
	if depth <= 0 {
		depth = traceDefaultDepth
	}
	depth = min(depth, traceMaxDepth)
	up, down := opts.Up, opts.Down
	if !up && !down {
		up, down = true, true
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	t := &tracer{ctx: ctx, server: server, tables: opts.Tables, defs: map[string]linkserver.DefineAnswer{}, older: map[string]bool{}}
	res := &TraceResult{Asked: name, Depth: depth, Down: down, Up: up, Roots: []*TraceNode{}}
	for _, key := range keys {
		roots := t.serving(key, "")
		if len(roots) == 0 {
			// A gateway's public path: start from the route it leads to.
			roots, _ = t.behindGateway(key, "")
			for _, n := range roots {
				n.Note = "asked for as " + routeOfKey(key) + ", " + n.passed
			}
		}
		if t.err != nil {
			// Whether anybody serves it is the question: with no answer to
			// that there is no trace, and "nobody" would be wrong.
			return nil, fmt.Errorf("link server %s NOT REACHED (%w): %s was not looked up", server, t.err, name)
		}
		if len(roots) == 0 && len(keys) == 1 && up {
			// Nobody uploaded serves it: it may still be called.
			note := notServed(key)
			if t.hidden > t.damaged {
				note = strings.Replace(note, "no uploaded repository", "no uploaded repository this token may read", 1)
			} else if t.damaged > 0 {
				note = strings.Replace(note, "no uploaded repository", "no uploaded repository that could be searched", 1)
			}
			roots = []*TraceNode{{Route: name, Key: key, Note: note}}
		}
		for _, n := range roots {
			if down && n.Repo != "" {
				t.down(n, depth, map[string]bool{n.Repo + "\x00" + n.Key: true})
			}
			if up {
				t.up(n, depth, map[string]bool{n.Repo + "\x00" + n.Key: true})
				if n.Repo == "" {
					t.outsideRoot(n)
				}
			}
			res.Roots = append(res.Roots, n)
		}
	}
	if t.err != nil {
		res.Incomplete = fmt.Sprintf("the link server stopped answering (%v)", t.err)
	}
	res.Scope = t.scope(depth)
	return res, nil
}

func (t *tracer) scope(depth int) string {
	away := fmt.Sprintf("%d services", depth)
	if depth == 1 {
		away = "1 service"
	}
	s := fmt.Sprintf("uploaded repositories only, %s away at most; between repositories a call is matched by the service it names or by method and path; "+
		"inside one, a route leads to a call when its handler reaches it in the call graph (may reach); a message is matched by the name of its queue, topic or type; work handed to a scheduler is not followed", away)
	if t.searched > 0 {
		s += fmt.Sprintf("; %d uploaded repositories searched for callers", t.searched)
	}
	if len(t.older) > 0 {
		names := make([]string, 0, len(t.older))
		for r := range t.older {
			names = append(names, r)
		}
		sort.Strings(names)
		s += "; uploaded before this was recorded, so not followed through: " + strings.Join(names, ", ") + " (push them again with this prism)"
	}
	s += notSearched(t.hidden, t.damaged)
	if t.moreSettings > 0 {
		s += fmt.Sprintf("; %d more settings lead to a service here, and calls through them were not searched for", t.moreSettings)
	}
	if t.nodes >= traceMaxNodes {
		s += fmt.Sprintf("; stopped after %d routes: ask again from a route further along", traceMaxNodes)
	}
	if t.err != nil {
		s += fmt.Sprintf("; NOT WHOLE: the link server stopped answering (%v)", t.err)
	}
	return s
}

func (t *tracer) define(key string) linkserver.DefineAnswer {
	if ans, ok := t.defs[key]; ok {
		return ans
	}
	ans, err := linkserver.AskDefine(t.ctx, t.server, key)
	if err != nil && t.err == nil {
		t.err = err
	}
	t.hidden, t.damaged = max(t.hidden, ans.Unreadable), max(t.damaged, ans.Damaged)
	t.defs[key] = ans
	return ans
}

// deployedAs is the name a route's service is called by: the one it
// registers, else the one it is likely deployed as.
func deployedAs(d linkserver.Def) string {
	if d.Service != "" {
		return d.Service
	}
	return d.Called
}

func (t *tracer) settingValues() *settingResolver {
	if t.settings == nil {
		t.settings = newSettingResolver(t.define)
	}
	return t.settings
}

// ask gets the answers for keys that will be needed, in as few requests as
// the server allows: a trace asks a few keys for every call it follows,
// and one at a time they are more than a server lets a token ask.
func (t *tracer) ask(keys []string) {
	if t.oneByOne {
		return
	}
	var need []string
	for _, k := range keys {
		if _, have := t.defs[k]; !have && k != "" && !slices.Contains(need, k) {
			need = append(need, k)
		}
	}
	for len(need) > 1 {
		part := need[:min(len(need), linkserver.MaxDefineKeys)]
		need = need[len(part):]
		answers, many, err := linkserver.AskDefineMany(t.ctx, t.server, part)
		if err != nil {
			if t.err == nil {
				t.err = err
			}
			return
		}
		if !many {
			t.oneByOne = true
			return
		}
		for _, k := range part {
			ans := answers[k]
			t.hidden, t.damaged = max(t.hidden, ans.Unreadable), max(t.damaged, ans.Damaged)
			t.defs[k] = ans
		}
	}
}

// keysOfCall are the keys it takes to say where a call goes.
func keysOfCall(key, target string) []string {
	keys := append(keysServing(key), boundary.MapExternalKey)
	if boundary.IsMessageKey(key) || boundary.IsTableKey(key) {
		return append(keys, boundary.MapNameKey(key))
	}
	if name, ok := boundary.SettingOf(target); ok {
		for _, n := range boundary.SettingNames(name) {
			keys = append(keys, "setting:"+n)
		}
	}
	if host, ok := boundary.PublicHost(target); ok {
		keys = append(keys, boundary.MapHostKey(host))
	}
	if _, path, ok := strings.Cut(strings.TrimPrefix(key, "http:"), " "); ok && strings.HasPrefix(key, "http:") {
		keys = append(keys, boundary.GatewayKeysFor(path)...)
	}
	return keys
}

// serving lists the repositories that serve key, each as a node; only
// repo when it is set.
func (t *tracer) serving(key, repo string) []*TraceNode {
	var out []*TraceNode
	var repos []linkserver.RepoDefs
	for _, k := range append(keysServing(key), t.settingValues().otherNames(key)...) {
		repos = append(repos, t.define(k).Repos...)
	}
	for _, r := range repos {
		if repo != "" && r.Repo != repo {
			continue
		}
		sha := linkserver.CleanName(r.SHA, 128)
		if len(sha) > 8 {
			sha = sha[:8]
		}
		for _, d := range r.Defs {
			if d.Kind != "http-route" && d.Kind != "grpc-method" && d.Kind != "message-consumer" && d.Kind != "program" && d.Kind != "table" {
				continue
			}
			// A handler written in place has no name of its own.
			handler := linkserver.KeyLeafPath(linkserver.CleanName(d.Symbol, 1024))
			if strings.HasPrefix(handler, "<") {
				handler = ""
			}
			out = append(out, &TraceNode{Route: routeShown(linkserver.CleanName(d.Name, 512)), Key: d.Key, Repo: linkserver.CleanName(r.Repo, 256), SHA: sha,
				Handler: handler, File: linkserver.CleanName(d.File, 1024), Line: d.Line, def: d, format: r.Format})
		}
	}
	return out
}

// grpcContract is the service of a gRPC name with its package:
// "shop.v1.CartService" of "shop.v1.CartService/AddItem", "" without one.
func grpcContract(name string) string {
	svc, _, _ := strings.Cut(name, "/")
	if !strings.Contains(svc, ".") {
		return ""
	}
	return svc
}

// servers are the uploaded repositories that serve what a call names.
func (t *tracer) servers(from string, c linkserver.Reach) (nodes []*TraceNode, how string) {
	exact := t.serving(c.Key, "")
	if boundary.IsNamedKey(c.Key) {
		if boundary.IsTableKey(c.Key) {
			for _, n := range exact {
				if boundary.SameDatabase(n.def.Service, c.Target) {
					nodes = append(nodes, n)
				}
			}
			return nodes, matchedBy(c.Key)
		}
		return exact, matchedBy(c.Key)
	}
	if strings.HasPrefix(c.Key, "grpc:") {
		theirs := linkserver.CleanName(c.Target, 256)
		how = "service and method name"
		for _, n := range exact {
			mine := grpcContract(n.def.Name)
			if mine != "" && theirs != "" && mine != theirs {
				continue // another package's service of that name
			}
			if mine != "" && mine == theirs {
				how = "contract"
			}
			nodes = append(nodes, n)
		}
		return nodes, how
	}
	name := boundary.ServiceName(c.Target)
	if c.Own {
		return t.serving(c.Key, from), "this service's own route"
	}
	if name == "" {
		for _, n := range exact {
			if n.Repo == from {
				return exact, "method and path"
			}
		}
		if nodes, how = t.behindGateway(c.Key, c.Target); len(nodes) > 0 {
			return nodes, how
		}
		return exact, "method and path"
	}
	of := func(list []*TraceNode) (named, unnamed []*TraceNode) {
		for _, n := range list {
			switch service := strings.ToLower(n.def.Service); {
			case service == name, service == "" && strings.ToLower(n.def.Called) == name, t.settingValues().repoService(n.Repo) == name:
				named = append(named, n)
			case service == "" || boundary.NamedByDirectory(n.def.Via):
				unnamed = append(unnamed, n)
			}
		}
		return
	}
	named, unnamed := of(exact)
	if len(named) > 0 {
		return named, "service " + name
	}
	// The calling code may put a prefix before the path the service
	// declares: a context path, a gateway.
	if method, path, ok := strings.Cut(strings.TrimPrefix(c.Key, "http:"), " "); ok {
		segs := strings.Split(strings.Trim(path, "/"), "/")
		for i := 1; i <= 3 && i < len(segs); i++ {
			if strings.Contains(strings.Join(segs[:i], "/"), "{}") {
				break
			}
			under, _ := of(t.serving("http:"+method+" /"+strings.Join(segs[i:], "/"), ""))
			if len(under) > 0 {
				return under, "service " + name + ", under /" + strings.Join(segs[:i], "/")
			}
		}
	}
	// The service named may be a gateway, which serves nothing itself.
	if nodes, how = t.behindGateway(c.Key, c.Target); len(nodes) > 0 {
		return nodes, how
	}
	return unnamed, "method and path"
}

func (t *tracer) gateways() *gateways {
	if t.ways == nil {
		t.ways = newGateways(t.define)
	}
	return t.ways
}

// behindGateway are the routes a gateway's rule sends a request for key to,
// asked of host.
func (t *tracer) behindGateway(key, host string) (nodes []*TraceNode, how string) {
	seen := map[string]bool{}
	for _, p := range t.gateways().behind(key, host) {
		to := boundary.ServiceName(p.rule.Target)
		if to == "" {
			continue // an address outside: nothing uploaded answers to it
		}
		for _, n := range t.serving(p.key, "") {
			if id := n.Repo + "\x00" + n.Key; strings.EqualFold(n.def.Service, to) && !seen[id] {
				seen[id] = true
				how = p.how() + ", to service " + to
				behind := *n
				behind.passed = how
				nodes = append(nodes, &behind)
			}
		}
	}
	return nodes, how
}

// down follows what n's handler calls.
func (t *tracer) down(n *TraceNode, depth int, seen map[string]bool) {
	if n.format < linkserver.ReachFormat {
		t.older[n.Repo] = true
		return
	}
	if depth == 0 {
		return
	}
	n.More = moreReached(n.def.MoreReaches, n.def.MoreTables, t.tables)
	var keys []string
	for _, c := range n.def.Reaches {
		if !boundary.IsTableKey(c.Key) || t.tables {
			keys = append(keys, keysOfCall(c.Key, c.Target)...)
		}
	}
	t.ask(keys)
	keys = nil
	for _, c := range n.def.Reaches {
		keys = append(keys, t.settingValues().hostKeys(n.Repo, c.File, c.Target)...)
	}
	t.ask(keys)
	for _, c := range n.def.Reaches {
		if boundary.IsTableKey(c.Key) && !t.tables {
			continue
		}
		if t.nodes >= traceMaxNodes || t.ctx.Err() != nil {
			return
		}
		call := &TraceCall{Repo: n.Repo, File: linkserver.CleanName(c.File, 1024), Line: c.Line, Key: linkserver.CleanName(c.Key, 1024), Target: linkserver.CleanName(c.Target, 256)}
		c.Key = boundary.MaskKey(c.Target, c.Key)
		call.Key = linkserver.CleanName(c.Key, 1024)
		by := ""
		shown := boundary.MaskPath(c.Target, linkserver.CleanName(c.Path, 1024))
		if name, a, ok := t.settingValues().address(n.Repo, c.File, c.Target); ok {
			shown = boundary.WrittenUnder(a.Path, c.Key, shown)
			c.Target, c.Key = a.Target, boundary.UnderPath(a.Path, c.Key)
			call.Target, call.Key = a.Target, c.Key
			by = bySetting(linkserver.Site{Setting: name, SetIn: a.From.File + ":" + strconv.Itoa(a.From.Line)})
		} else if svc, at, ok := t.settingValues().hostService(c.Target); ok {
			by = bySetting(linkserver.Site{Setting: c.Target, SetIn: at})
			c.Target, call.Target = svc, svc
		}
		if by == "" && c.Setting != "" {
			by = bySetting(linkserver.Site{Setting: c.Setting, SetIn: n.Repo + ":" + c.SetIn})
		}
		servers, how := t.servers(n.Repo, c)
		if how == "method and path" && boundary.OfEveryService(c.Key) {
			servers = slices.DeleteFunc(slices.Clone(servers), func(s *TraceNode) bool { return s.Repo != n.Repo })
		}
		if host, public := boundary.PublicHost(c.Target); public && how == "method and path" {
			how += "; it asks " + linkserver.CleanName(host, 256)
		}
		how += by
		if by == "" && how == "method and path" {
			if places := t.settingValues().places(n.Repo, c.File, c.Target); places != "" {
				how += "; " + places
			}
		}
		if len(servers) == 0 {
			note := notServed(call.Key)
			at, out := t.settingValues().external(c.Target)
			if out {
				note = outside(c.Target, at)
				if by != "" {
					note += ";" + by
				}
			} else if places := t.settingValues().places(n.Repo, c.File, c.Target); places != "" {
				note += "; " + places
			} else if _, public := boundary.PublicHost(c.Target); public || by != "" || strings.HasPrefix(c.Key, "http:") && boundary.ServiceName(c.Target) != "" {
				note += "; it goes to " + linkserver.CleanName(c.Target, 256) + by
			}
			if t.err != nil && !out {
				note = unanswered(t.err)
			}
			n.Calls = append(n.Calls, &TraceNode{Route: routeWritten(call.Key, shown), Key: call.Key, Call: call, Note: note})
			continue
		}
		for _, s := range servers {
			t.nodes++
			child := *s
			child.Call, child.Match = call, how
			if s.passed != "" {
				child.Match = s.passed + by
			}
			n.Calls = append(n.Calls, &child)
			id := child.Repo + "\x00" + child.Key
			if seen[id] {
				child.Note = "shown above"
				continue
			}
			seen[id] = true
			t.down(&child, depth-1, seen)
		}
	}
}

// outsideRoot says of a route that nobody serves and everybody asks an
// outside host for that it is outside.
func (t *tracer) outsideRoot(n *TraceNode) {
	note := ""
	for _, c := range n.CalledBy {
		at, out := "", false
		if c.Call != nil {
			at, out = t.settingValues().external(c.Call.Target)
		}
		if !out {
			return
		}
		if note == "" {
			note = outside(c.Call.Target, at)
		}
	}
	if note != "" {
		n.Note = note
	}
}

// up follows who calls n.
func (t *tracer) up(n *TraceNode, depth int, seen map[string]bool) {
	if depth == 0 {
		return
	}
	route := servedRoute{Key: n.Key, Name: n.Route, Service: deployedAs(n.def), GRPC: strings.HasPrefix(n.Key, "grpc:"), Contract: grpcContract(n.def.Name)}
	if svc := t.settingValues().repoService(n.Repo); svc != "" {
		route.Service = svc
	}
	others := t.settingValues().otherNames(n.Key)
	req := linkserver.ConsumersRequest{Keys: append(keysCalled(n.Key), others...)}
	if k := serviceKeyOf(route); k != "" {
		req.Keys = append(req.Keys, k)
	}
	settings := t.settingValues()
	if !route.GRPC && !boundary.IsNamedKey(n.Key) {
		keys, more := settings.keysTo(route.Service)
		req.Keys = append(req.Keys, keys...)
		t.moreSettings = max(t.moreSettings, more)
	}
	public := map[string][]passage{}
	if !route.GRPC && !boundary.IsNamedKey(n.Key) {
		public[n.Key] = t.gateways().publicRoutes(route.Service, n.Key)
		for _, p := range public[n.Key] {
			req.Keys = append(req.Keys, p.key)
		}
	}
	resp, err := linkserver.AskConsumers(t.ctx, t.server, req)
	if err != nil {
		if t.err == nil {
			t.err = err
		}
		n.unasked = unanswered(err)
		if n.Note == "" {
			n.Note = "who calls it is " + n.unasked
		}
		return
	}
	renameSites(resp.Repos, n.Key, others)
	var keys []string
	for _, repo := range resp.Repos {
		for _, st := range repo.Sites {
			keys = append(append(keys, st.Reached...), keysOfCall(st.Key, st.Target)...)
		}
	}
	t.ask(keys)
	t.searched, t.hidden, t.damaged = max(t.searched, resp.Searched), max(t.hidden, resp.Unreadable), max(t.damaged, resp.Damaged)
	for _, repo := range resp.Repos {
		name := linkserver.CleanName(repo.Repo, 256)
		sites := repo.Sites
		if name != n.Repo {
			sites = callsOut(sites)
		}
		sites = settings.settle(name, sites)
		matched := matchRouteCalls(sites, []servedRoute{route})
		addGatewayCalls(t.gateways(), matched, sites, []servedRoute{route}, public)
		for _, c := range matched[n.Key] {
			if t.nodes >= traceMaxNodes || t.ctx.Err() != nil {
				return
			}
			st := c.site
			// A call that names another service is not a call to this
			// one, though both serve the same method and path.
			if other := boundary.ServiceName(st.Target); !route.GRPC && !c.named && c.via == nil && other != "" && n.def.Service != "" && other != strings.ToLower(route.Service) && !boundary.NamedByDirectory(n.def.Via) {
				continue
			}
			if !c.named && c.via == nil && strings.HasPrefix(n.Key, "http:") && route.Service != "" && hostOfAnother(t.gateways(), st, map[string]bool{strings.ToLower(route.Service): true}) {
				continue
			}
			if boundary.IsTableKey(n.Key) && !boundary.SameDatabase(n.def.Service, st.Target) {
				continue
			}
			call := &TraceCall{Repo: name, File: linkserver.CleanName(st.File, 1024), Line: st.Line, Key: n.Key,
				Target: linkserver.CleanName(st.Target, 256), Text: linkserver.CleanLine(st.Text, "")}
			how := "method and path"
			switch {
			case boundary.IsNamedKey(n.Key):
				how = matchedBy(n.Key)
			case c.via != nil:
				_, asked, _ := strings.Cut(c.via.key, " ")
				how = "as " + asked + " " + c.via.how()
			case route.GRPC && c.named:
				how = "contract"
			case route.GRPC:
				how = "service and method name"
			case c.named && c.prefix != "":
				how = "service " + route.Service + ", under " + c.prefix
			case c.named:
				how = "service " + route.Service
			}
			if st.Setting != "" && c.named {
				how += bySetting(st)
			}
			if repo.Format < linkserver.ReachFormat {
				t.older[name] = true
			}
			var from []*TraceNode
			for _, key := range st.Reached {
				from = append(from, t.serving(linkserver.CleanName(key, 1024), repo.Repo)...)
			}
			if len(from) == 0 {
				note := "no route recorded for " + name + " leads to it"
				if st.MoreReached != 0 {
					note = moreRoutes(st.MoreReached)
				}
				if repo.Format < linkserver.ReachFormat {
					note = ""
				}
				n.CalledBy = append(n.CalledBy, &TraceNode{Call: call, Match: how, Note: note})
				continue
			}
			for i, s := range from {
				t.nodes++
				parent := *s
				parent.Call, parent.Match = call, how
				if i == len(from)-1 {
					parent.More = moreRoutes(st.MoreReached)
				}
				n.CalledBy = append(n.CalledBy, &parent)
				id := parent.Repo + "\x00" + parent.Key
				if seen[id] {
					parent.Note = "shown above"
					continue
				}
				seen[id] = true
				t.up(&parent, depth-1, seen)
			}
		}
	}
}

// routeShown is a route's name as the code writes it, with the slash a
// mapping may leave out ("GET pets/visits").
func routeShown(name string) string {
	verb, path, ok := strings.Cut(name, " ")
	if !ok || path == "" || strings.HasPrefix(path, "/") || verb != strings.ToUpper(verb) || strings.Contains(verb, "/") {
		return name
	}
	return verb + " /" + path
}

// routeWritten is routeOfKey with the path as the code or a setting has it:
// keys are in lower case, to match whatever case either side uses.
func routeWritten(key, path string) string {
	if method, _, ok := strings.Cut(routeOfKey(key), " "); ok && path != "" && strings.HasPrefix(key, "http:") {
		return method + " " + path
	}
	return routeOfKey(key)
}

// routeOfKey is a key as a person writes the route: "GET /carts/{}".
func routeOfKey(key string) string {
	for _, p := range []string{"http:", "grpc:"} {
		if rest, ok := strings.CutPrefix(key, p); ok {
			return rest
		}
	}
	if kind, name, ok := strings.Cut(key, ":"); ok && boundary.IsNamedKey(key) {
		return strings.Replace(kind, "event", "message", 1) + " " + name
	}
	return key
}

// Text prints the trace.
func (r *TraceResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "// trace %s: %s\n", r.Asked, r.Scope)
	if len(r.Roots) == 0 {
		fmt.Fprintf(&b, "No uploaded repository serves %s, as the link server records it (a route is recorded when its path is written in the code, in a supported framework).\n", r.Asked)
		return b.String()
	}
	for _, n := range r.Roots {
		if n.Repo == "" {
			fmt.Fprintf(&b, "%s: %s\n", n.Route, n.Note)
		} else {
			fmt.Fprintf(&b, "%s  %s by %s\n", n.Route, n.served(), n.where())
			if n.Note != "" && (n.unasked == "" || !strings.HasSuffix(n.Note, n.unasked)) {
				fmt.Fprintf(&b, "  %s\n", n.Note)
			}
		}
		switch {
		case !r.Down || n.Repo == "":
		case len(n.Calls) == 0:
			b.WriteString("  calls: none recorded\n")
		default:
			b.WriteString("  calls:\n")
			printDown(&b, n.Calls, "    ")
		}
		if r.Down && n.More != "" {
			fmt.Fprintf(&b, "    %s\n", n.More)
		}
		switch {
		case !r.Up:
		case n.unasked != "":
			fmt.Fprintf(&b, "  %s by: %s\n", n.called(), n.unasked)
		case len(n.CalledBy) == 0:
			fmt.Fprintf(&b, "  %s by: none recorded\n", n.called())
		default:
			fmt.Fprintf(&b, "  %s by:\n", n.called())
			printUp(&b, n.CalledBy, "    ")
		}
	}
	return b.String()
}

// words are how a kind of node is spoken of: a route is served and called,
// a message taken and sent.
type words struct{ served, called, missing string }

func nodeWords(key string) words {
	switch {
	case boundary.IsMessageKey(key):
		return words{"taken", "sent", "no uploaded repository takes it"}
	case boundary.IsTableKey(key):
		return words{"created", "used", "no uploaded repository creates it"}
	case boundary.IsProgramKey(key):
		return words{"defined", "called", "no uploaded repository has it"}
	}
	return words{"served", "called", "no uploaded repository serves it"}
}

func (n *TraceNode) served() string { return nodeWords(n.Key).served }
func (n *TraceNode) called() string { return nodeWords(n.Key).called }
func notServed(key string) string   { return nodeWords(key).missing }

// matchedBy says what two sides of a message have in common.
func matchedBy(key string) string {
	switch {
	case strings.HasPrefix(key, "event:"):
		return "message type"
	case boundary.IsTableKey(key):
		return "table name"
	case boundary.IsProgramKey(key):
		return "program name"
	case strings.HasPrefix(key, "topic:${"):
		return "the setting that names the queue"
	}
	return "queue or topic name"
}

func (n *TraceNode) where() string {
	s := n.Repo + "@" + n.SHA
	if n.Handler != "" {
		s += "  " + n.Handler
	}
	return fmt.Sprintf("%s  %s:%d", s, n.File, n.Line)
}

func printDown(b *strings.Builder, nodes []*TraceNode, indent string) {
	for _, n := range nodes {
		at := fmt.Sprintf("%s:%s:%d", n.Call.Repo, n.Call.File, n.Call.Line)
		if n.Repo == "" {
			fmt.Fprintf(b, "%s-> %s  %s at %s: %s\n", indent, n.Route, n.called(), at, n.Note)
			continue
		}
		fmt.Fprintf(b, "%s-> %s  %s at %s  [%s]\n", indent, n.Route, n.called(), at, n.Match)
		tail := ""
		if n.Note != "" {
			tail = "  (" + n.Note + ")"
		}
		fmt.Fprintf(b, "%s   %s by %s%s\n", indent, n.served(), n.where(), tail)
		printDown(b, n.Calls, indent+"   ")
		if n.More != "" {
			fmt.Fprintf(b, "%s   %s\n", indent, n.More)
		}
	}
}

// moreReached says what a route calls beyond what its upload records. The
// tables count only when they were asked for.
func moreReached(calls, tables int, asked bool) string {
	var parts []string
	if calls > 0 {
		parts = append(parts, fmt.Sprintf("%d more calls", calls))
	}
	if tables > 0 && asked {
		parts = append(parts, fmt.Sprintf("%d more tables", tables))
	}
	if len(parts) == 0 {
		return ""
	}
	return "and " + strings.Join(parts, " and ") + ", not recorded: an upload keeps the first " + strconv.Itoa(boundary.MaxReaches) + " for each route"
}

// moreRoutes says that further routes lead to a call.
func moreRoutes(n int) string {
	switch {
	case n > 0:
		return fmt.Sprintf("and %d more routes lead to this call, not recorded: an upload keeps the first %d for each call", n, boundary.MaxReachedFrom)
	case n < 0:
		return "more routes may lead to this call: so much code does that not all of it was followed"
	}
	return ""
}

func printUp(b *strings.Builder, nodes []*TraceNode, indent string) {
	for _, n := range nodes {
		text := ""
		if n.Call.Text != "" {
			text = "  `" + n.Call.Text + "`"
		}
		fmt.Fprintf(b, "%s<- %s:%s:%d%s  [%s]\n", indent, n.Call.Repo, n.Call.File, n.Call.Line, text, n.Match)
		if n.Repo == "" {
			if n.Note != "" {
				fmt.Fprintf(b, "%s   %s\n", indent, n.Note)
			}
			continue
		}
		tail := ""
		if n.Note != "" {
			tail = "  (" + n.Note + ")"
		}
		fmt.Fprintf(b, "%s   inside %s  %s by %s%s\n", indent, n.Route, n.served(), n.where(), tail)
		printUp(b, n.CalledBy, indent+"   ")
		if n.More != "" {
			fmt.Fprintf(b, "%s%s\n", indent, n.More)
		}
	}
}
