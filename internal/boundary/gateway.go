package boundary

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Forward is a rule of a gateway: a request whose path starts with From
// goes to another service, with From replaced by To. When Rest is false
// the rule is for the one path From and no longer one.
//
// A gateway is what stands between a caller and a service that share no
// path: the browser asks for /api/customer/owners/7, the service serves
// /owners/{ownerId}, and only the gateway's table says they are one route.
type Forward struct {
	From, To string // "/api/customer" and ""; variables are "{}"
	Rest     bool
	Methods  []string // empty for any
	Target   string   // the service or host it goes to, as written
	Via      string   // "spring-cloud-gateway", "zuul", "yarp", "ocelot", "ingress", ...
	File     string
	Line     int
	Hosts    []string // the hosts it is for ("*.example.com" for all below), empty for any
	// Some is set when it takes only some of the requests for its host, path
	// and method: a header decides, or a share goes to a new version.
	Some bool
}

// MaxHosts is how many hosts of one rule are kept. One for more is taken
// as a rule for any host.
const MaxHosts = 50

// A Host is a host as rules and calls are compared by it.
type Host struct {
	name   string
	below  string // of "*.example.com" ".example.com"
	public bool   // and not localhost, or a name inside a cluster
	plain  string // without the environment it names
}

func AsHost(name string) Host {
	h := Host{name: strings.ToLower(strings.TrimSpace(name))}
	bare := h.name
	if rest, ok := strings.CutPrefix(h.name, "*"); ok {
		h.below, bare = rest, strings.TrimPrefix(rest, ".")
	}
	if _, h.public = PublicHost(bare); h.public && h.below == "" {
		h.plain = withoutEnvironment(h.name)
	}
	return h
}

// RuleHosts are the hosts of a rule.
func (f Forward) RuleHosts() []Host {
	out := make([]Host, len(f.Hosts))
	for i, h := range f.Hosts {
		out[i] = AsHost(h)
	}
	return out
}

// Fits says how well a rule for hosts fits a call to h: more the closer, 1
// when one of the two names no host, and 0 when both do and they are not
// known to be one. That is no proof that they are not: a table in a
// repository often has a host that is replaced when it is deployed.
func (h Host) Fits(hosts []Host) int {
	fit, named := 0, false
	for _, r := range hosts {
		named = named || r.public
		switch {
		case r.name == h.name:
			return 4
		case !h.public:
		case r.below != "" && strings.HasSuffix(h.name, r.below):
			fit = max(fit, 3)
		case r.plain == h.plain && differInEnvironment(h.name, r.name, h.plain):
			fit = max(fit, 2)
		}
	}
	if fit == 0 && (!named || !h.public) {
		return 1
	}
	return fit
}

// forHosts sets the hosts of a rule as a table writes them. One that is
// filled in when it is deployed may be any.
func (f *Forward) forHosts(written ...string) {
	var out []string
	for i := 0; i < len(written); i++ {
		h := strings.ToLower(strings.TrimSpace(written[i]))
		if rest, ok := strings.CutPrefix(h, "**."); ok { // Spring: the domain and all below it
			h = "*." + rest
			written = append(written, rest)
		}
		if name, port, ok := strings.Cut(h, ":"); ok && strings.Trim(port, "0123456789*{}port") == "" {
			h = name
		}
		if h == "" {
			continue
		}
		if !plainHost.MatchString(strings.TrimPrefix(h, "*.")) {
			f.Hosts = nil
			return
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
		if len(out) > MaxHosts {
			f.Hosts = nil
			return
		}
	}
	sort.Strings(out)
	f.Hosts = out
}

func texts(n []*confNode) (out []string) {
	for _, x := range n {
		out = append(out, x.text)
	}
	return out
}

// To the service: the path a request for a public path arrives with.
func (f Forward) Inside(public string) (string, bool) { return rebase(public, f.From, f.To, f.Rest) }

// To the public: the path a caller asks for to reach a served one.
func (f Forward) Public(served string) (string, bool) { return rebase(served, f.To, f.From, f.Rest) }

// Allows reports whether the rule takes a method.
func (f Forward) Allows(method string) bool {
	if len(f.Methods) == 0 || method == "*" {
		return true
	}
	for _, m := range f.Methods {
		if m == method {
			return true
		}
	}
	return false
}

// rebase moves a path from under one prefix to under another. Segments
// are compared, and a variable of the prefix takes any segment.
func rebase(path, from, to string, rest bool) (string, bool) {
	ps, fs := segments(path), segments(from)
	if len(ps) < len(fs) || (!rest && len(ps) != len(fs)) {
		return "", false
	}
	var held []string // what the variables of from stand for
	for i, f := range fs {
		if f == "{}" {
			held = append(held, ps[i])
		} else if !strings.EqualFold(f, ps[i]) {
			return "", false
		}
	}
	out := append([]string{}, segments(to)...)
	for i, k := 0, 0; i < len(out); i++ {
		if out[i] == "{}" && k < len(held) {
			out[i] = held[k]
			k++
		}
	}
	return "/" + strings.Join(append(out, ps[len(fs):]...), "/"), true
}

func segments(path string) []string {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

// GatewayPrefix is the fixed start of a rule's public path, up to its
// first variable: what a rule is found by when a path is asked about.
func (f Forward) GatewayPrefix() string {
	var fixed []string
	for _, s := range segments(f.From) {
		if s == "{}" {
			break
		}
		fixed = append(fixed, s)
	}
	return "/" + strings.ToLower(strings.Join(fixed, "/"))
}

// GatewayKey is the boundary key of the rules whose public path starts
// with prefix; GatewayToKey of the rules that lead to a service.
func GatewayKey(prefix string) string { return "httpgw:" + strings.ToLower(prefix) }

// GatewayToKey: see GatewayKey.
func GatewayToKey(service string) string { return "httpgwto:" + strings.ToLower(service) }

// GatewayKeysFor lists the keys the rules that may take a path are under,
// the most specific first.
func GatewayKeysFor(path string) []string {
	var out []string
	segs := segments(path)
	for i, s := range segs {
		if strings.Contains(s, "{}") {
			segs = segs[:i]
			break
		}
	}
	for i := len(segs); i >= 0; i-- {
		out = append(out, GatewayKey("/"+strings.Join(segs[:i], "/")))
	}
	return out
}

// --- building a rule ----------------------------------------------------

// pattern reads a route pattern as a gateway writes it: "/api/orders/**",
// "/api/{version}/x", "/orders/{**catch-all}", "/orders/{everything}".
// ok is false for one that has a wildcard in its middle.
func pattern(p string) (prefix string, rest, ok bool) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", false, false
	}
	segs := segments(p)
	if n := len(segs); n > 0 {
		last := segs[n-1]
		if last == "**" || last == "*" || strings.HasPrefix(last, "{*") || strings.EqualFold(last, "{everything}") || strings.EqualFold(last, "{url}") {
			segs, rest = segs[:n-1], true
		}
	}
	for i, s := range segs {
		if strings.HasPrefix(s, "**") || strings.HasPrefix(s, "{*") || strings.ContainsAny(s, "()^$|") {
			return "", false, false
		}
		segs[i] = strings.TrimPrefix(NormalPath(s), "/")
	}
	return "/" + strings.Join(segs, "/"), rest, true
}

// dropSegments is a rule's inner path when the gateway removes the first n
// segments. A prefix shorter than n grows by a variable for each one more.
func (f *Forward) dropSegments(n int) {
	from := segments(f.From)
	for f.Rest && len(from) < n {
		from = append(from, "{}")
	}
	f.From = "/" + strings.Join(from, "/")
	f.To = "/" + strings.Join(from[min(n, len(from)):], "/")
}

// removePrefix takes a written prefix off the inner path.
func (f *Forward) removePrefix(prefix string) {
	p, inner := segments(NormalPath(prefix)), segments(f.To)
	if len(p) > len(inner) {
		return
	}
	for i := range p {
		if !strings.EqualFold(p[i], inner[i]) {
			return
		}
	}
	f.To = "/" + strings.Join(inner[len(p):], "/")
}

func (f *Forward) addPrefix(prefix string) {
	if t := NormalPath(prefix); t != "/" {
		f.To = NormalPath(joinPath(t, f.To))
	}
}

// replacePrefix puts another prefix where the public one was.
func (f *Forward) replacePrefix(prefix string) { f.To = NormalPath(prefix) }

var (
	rewriteHead = regexp.MustCompile(`^\^?(/[A-Za-z0-9_\-./{}]*?)/?\??\(`)
	rewriteTail = regexp.MustCompile(`/?\$(?:\\?\{\w+\}|\w+)$`)
)

// rewrite applies a regular-expression rewrite of the common kind: a fixed
// start, then a group for the rest ("/red/?(?<segment>.*)", "/$\{segment}").
func (f *Forward) rewrite(from, to string) bool {
	m := rewriteHead.FindStringSubmatch(strings.TrimSpace(from))
	to = strings.TrimSpace(to)
	if m == nil || !rewriteTail.MatchString(to) {
		return false
	}
	to = rewriteTail.ReplaceAllString(to, "")
	if strings.ContainsAny(to, "$\\(") {
		return false
	}
	old, inner := NormalPath(m[1]), NormalPath(to)
	have, want := segments(f.To), segments(old)
	for i := 0; i < len(have) && i < len(want); i++ {
		if !strings.EqualFold(have[i], want[i]) && have[i] != "{}" {
			return true // not a path this rewrite is for: it goes on as it is
		}
	}
	if len(want) > len(have) { // the rewrite is for a part of what the rule takes
		if !f.Rest {
			return false
		}
		f.From = joinPath(f.From, strings.Join(want[len(have):], "/"))
		have = want
	}
	f.To = joinPath(inner, strings.Join(have[len(want):], "/"))
	return true
}

// --- reading the tables -------------------------------------------------

// gatewayWords are what a file that holds a gateway's table has in it.
var gatewayWords = []string{"context-path", "contextPath", "base-path", "gateway", "zuul", "proxy_pass", "ReverseProxy", "DownstreamPathTemplate", "Ingress", "HTTPRoute", "VirtualService"}

var gatewaySkip = regexp.MustCompile(`/(?:node_modules|testdata|tests?)/`)

// GatewayFiles lists the configuration files that may hold a gateway's
// table: by extension, then by a word every such table has.
func GatewayFiles(root string) []string {
	var out []string
	for _, rel := range trackedFiles(root, ".yml", ".yaml", ".json", ".properties", ".conf", ".template", ".tpl") {
		base := strings.ToLower(filepath.Base(rel))
		if strings.HasSuffix(base, "lock.json") || strings.HasSuffix(base, "lock.yaml") || isTestFile(rel) || gatewaySkip.MatchString("/"+rel) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		if st, err := os.Stat(full); err != nil || st.Size() > 1<<20 {
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		for _, w := range gatewayWords {
			if strings.Contains(string(data), w) {
				out = append(out, rel)
				break
			}
		}
	}
	return out
}

type gatewayScan struct {
	read func(string) []string
	out  []Forward
	gaps []Gap
	seen map[string]int // a rule -> where it is in out, from 1
	// aspire: C# variable -> the service it was registered as.
	aspire map[string]string
}

// Gateways reads the forwarding rules of a repository: files are its
// configuration files (GatewayFiles), sources its source files, for the
// tables written in Java and C#.
func Gateways(files, sources []string, read func(string) []string) Result {
	g := &gatewayScan{read: read, seen: map[string]int{}}
	for _, file := range files {
		lines := read(file)
		if lines == nil {
			continue
		}
		lower := strings.ToLower(file)
		switch {
		case strings.HasSuffix(lower, ".properties"):
			g.document(file, readProperties(lines))
		case strings.HasSuffix(lower, ".json"):
			if n := readJSON(lines); n != nil {
				g.document(file, n)
			}
		case strings.HasSuffix(lower, ".yml"), strings.HasSuffix(lower, ".yaml"):
			for _, n := range readYAML(lines) {
				g.document(file, n)
			}
		}
		if strings.Contains(strings.Join(lines, "\n"), "proxy_pass") {
			g.nginx(file, lines)
		}
	}
	for _, file := range sources {
		switch {
		case strings.HasSuffix(file, ".java") || strings.HasSuffix(file, ".kt"):
			g.springCode(file)
		case ReadsDotNet(file):
			g.yarpCode(file, sources)
		}
	}
	sort.SliceStable(g.out, func(i, j int) bool {
		if g.out[i].File != g.out[j].File {
			return g.out[i].File < g.out[j].File
		}
		return g.out[i].Line < g.out[j].Line
	})
	return Result{Forwards: g.out, Gaps: g.gaps}
}

func (g *gatewayScan) add(f Forward) {
	if f.Target == "" || strings.ContainsAny(f.Target, "{}") {
		g.gap(f.File, f.Line, "a gateway route whose target is not written in this file")
		return
	}
	if f.To == "" {
		f.To = "/"
	}
	sort.Strings(f.Methods)
	// One rule per environment is one rule, for the hosts of all.
	id := strings.ToLower(f.From + "\x00" + f.To + "\x00" + f.Target + "\x00" + strings.Join(f.Methods, ",") + "\x00" + strconv.FormatBool(f.Rest))
	at := g.seen[id]
	if at == 0 {
		g.out = append(g.out, f)
		g.seen[id] = len(g.out)
		return
	}
	have := &g.out[at-1]
	have.Some = have.Some && f.Some
	if len(have.Hosts) > 0 {
		if len(f.Hosts) == 0 {
			have.Hosts = nil
		} else {
			have.forHosts(append(have.Hosts, f.Hosts...)...)
		}
	}
}

func (g *gatewayScan) gap(file string, line int, why string) {
	g.gaps = append(g.gaps, Gap{File: file, Line: line, Why: why})
}

func (g *gatewayScan) document(file string, n *confNode) {
	switch n.str("kind") {
	case "Ingress":
		g.ingress(file, n)
		return
	case "HTTPRoute":
		g.httpRoute(file, n)
		return
	case "VirtualService":
		g.virtualService(file, n)
		return
	}
	for _, at := range []string{"spring.cloud.gateway", "spring.cloud.gateway.server.webflux", "spring.cloud.gateway.server.webmvc", "spring.cloud.gateway.mvc"} {
		if gw := n.get(at); gw != nil {
			every := springSteps(gw.get("default-filters").items())
			for _, r := range gw.get("routes").items() {
				g.springRoute(file, r, every)
			}
		}
	}
	if z := n.get("zuul"); z != nil {
		g.zuul(file, z)
	}
	g.basePath(file, n)
	if y := n.get("ReverseProxy"); y != nil {
		g.yarp(file, y)
	}
	for _, name := range []string{"Routes", "ReRoutes"} {
		for _, r := range n.get(name).items() {
			g.ocelot(file, r)
		}
	}
}

// BasePathVia marks the rule for a service's base path.
const BasePathVia = "spring base path"

// basePath reads the path a service is served under from a repository that
// holds the configuration of others (Spring Cloud Config): <service>.yml.
// The service's own code does not say it, so to a caller it is what a
// gateway's rule is.
func (g *gatewayScan) basePath(file string, n *confNode) {
	base := path.Base(strings.ReplaceAll(file, "\\", "/"))
	name := strings.ToLower(strings.TrimSuffix(base, path.Ext(base)))
	if name == "application" || name == "bootstrap" || strings.HasPrefix(name, "application-") || strings.HasPrefix(name, "bootstrap-") || !serviceName.MatchString(name) {
		return
	}
	for _, key := range basePathKeys {
		c := n.get(key)
		if c == nil {
			continue
		}
		if p, ok := configScalar(c.text); ok && strings.HasPrefix(p, "/") && strings.Trim(p, "/") != "" {
			g.add(Forward{From: NormalPath(p), To: "/", Rest: true, Target: name, Via: BasePathVia, File: file, Line: c.line})
			return
		}
	}
}

// springStep is one predicate or filter: "StripPrefix=2", or its long form
// {name: StripPrefix, args: {parts: 2}}.
func springStep(n *confNode) (name string, args []string) {
	if n.text != "" {
		name, rest, _ := strings.Cut(n.text, "=")
		return strings.TrimSpace(name), splitTop(rest, ',')
	}
	name = n.str("name")
	a := n.get("args")
	if a == nil {
		return name, nil
	}
	for _, k := range a.keys {
		for _, v := range a.kids[confName(k)].items() {
			args = append(args, v.text)
		}
	}
	for _, v := range a.list {
		args = append(args, v.text)
	}
	return name, args
}

func springSteps(filters []*confNode) (steps [][]string) {
	for _, s := range filters {
		name, args := springStep(s)
		steps = append(steps, append([]string{name}, args...))
	}
	return steps
}

// springRoute reads one route. every are the filters all routes have: the
// gateway runs the first of them, the route's first, the second of them,
// and so on.
func (g *gatewayScan) springRoute(file string, r *confNode, every [][]string) {
	target, _ := SplitURL(r.str("uri"))
	if r.str("uri") == "" || strings.HasPrefix(r.str("uri"), "forward:") || strings.HasPrefix(r.str("uri"), "no:") {
		return
	}
	var paths, methods, hosts []string
	some := false
	for _, p := range r.get("predicates").items() {
		switch name, args := springStep(p); name {
		case "Path":
			for _, a := range args {
				if a = strings.TrimSpace(a); strings.HasPrefix(a, "/") {
					paths = append(paths, a)
				}
			}
		case "Method":
			for _, a := range args {
				methods = append(methods, strings.ToUpper(strings.TrimSpace(a)))
			}
		case "Host":
			hosts = append(hosts, args...)
		default:
			some = true // Weight, Header, Query, After, ...
		}
	}
	own := springSteps(r.get("filters").items())
	var steps [][]string
	for i := range max(len(every), len(own)) {
		if i < len(every) {
			steps = append(steps, every[i])
		}
		if i < len(own) {
			steps = append(steps, own[i])
		}
	}
	g.springRule(file, r.line, target, some, paths, methods, hosts, steps)
}

// springRule makes the rules of one Spring Cloud Gateway route, written in
// configuration or in code.
func (g *gatewayScan) springRule(file string, line int, target string, some bool, paths, methods, hosts []string, steps [][]string) {
	for _, p := range paths {
		from, rest, ok := pattern(p)
		if !ok {
			g.gap(file, line, "a gateway route with a wildcard inside its path")
			continue
		}
		f := Forward{From: from, To: from, Rest: rest, Methods: append([]string{}, methods...), Target: target, Via: "spring-cloud-gateway", File: file, Line: line, Some: some}
		f.forHosts(hosts...)
		known, narrowed := true, false
		for _, s := range steps {
			arg := func(i int) string {
				if i < len(s) {
					return strings.TrimSpace(s[i])
				}
				return ""
			}
			switch strings.ToLower(s[0]) {
			case "stripprefix":
				n, err := strconv.Atoi(arg(1))
				if arg(1) == "" {
					n, err = 1, nil
				}
				if known = known && err == nil; known {
					f.dropSegments(n)
				}
			case "prefixpath":
				f.addPrefix(arg(1))
			case "setpath":
				if to, _, ok := pattern(arg(1)); ok {
					f.To = to
				}
			case "rewritepath":
				was := f.From
				known = known && f.rewrite(arg(1), arg(2))
				narrowed = narrowed || f.From != was
			}
		}
		if !known {
			g.gap(file, line, "a gateway route that rewrites the path in a way not read")
			continue
		}
		g.add(f)
		if narrowed {
			// The rewrite is for a part of what the route takes. The rest
			// goes on without it.
			g.springRule(file, line, target, some, []string{p}, methods, hosts, slices.DeleteFunc(slices.Clone(steps), func(s []string) bool { return strings.EqualFold(s[0], "rewritepath") }))
		}
	}
}

func (g *gatewayScan) zuul(file string, z *confNode) {
	strip := z.str("stripPrefix") != "false"
	routes := z.get("routes")
	if routes == nil {
		return
	}
	for _, name := range routes.keys {
		r := routes.kids[confName(name)]
		path, target, base := r.text, name, ""
		own := true
		if r.text == "" {
			path = r.str("path")
			if id := r.str("serviceId"); id != "" {
				target = id
			} else if u := r.str("url"); u != "" {
				if strings.HasPrefix(u, "forward:") {
					continue
				}
				target, base = SplitURL(u)
			}
			own = r.str("stripPrefix") != "false"
		}
		if path == "" {
			path = "/" + name + "/**"
		}
		from, rest, ok := pattern(path)
		if !ok {
			g.gap(file, r.line, "a gateway route with a wildcard inside its path")
			continue
		}
		f := Forward{From: from, To: from, Rest: rest, Target: target, Via: "zuul", File: file, Line: r.line}
		if own {
			f.removePrefix(from)
		}
		f.addPrefix(base)
		if p := z.str("prefix"); p != "" {
			f.From = joinPath(NormalPath(p), f.From)
			if !strip {
				f.addPrefix(p)
			}
		}
		g.add(f)
	}
}

func (g *gatewayScan) yarp(file string, y *confNode) {
	address := map[string]string{}
	if cs := y.get("Clusters"); cs != nil {
		for _, name := range cs.keys {
			if ds := cs.kids[confName(name)].get("Destinations"); ds != nil && len(ds.keys) > 0 {
				address[strings.ToLower(name)] = ds.kids[confName(ds.keys[0])].str("Address")
			}
		}
	}
	routes := y.get("Routes")
	if routes == nil {
		return
	}
	list := routes.list
	for _, name := range routes.keys {
		list = append(list, routes.kids[confName(name)])
	}
	for _, r := range list {
		from, rest, ok := pattern(r.str("Match", "Path"))
		if !ok {
			continue // matched by host or header only
		}
		target, base := SplitURL(address[strings.ToLower(r.str("ClusterId"))])
		f := Forward{From: from, To: from, Rest: rest, Target: target, Via: "yarp", File: file, Line: r.line}
		f.forHosts(texts(r.get("Match", "Hosts").items())...)
		f.Some = len(r.get("Match", "Headers").items())+len(r.get("Match", "QueryParameters").items()) > 0
		for _, m := range r.get("Match", "Methods").items() {
			f.Methods = append(f.Methods, strings.ToUpper(m.text))
		}
		for _, t := range r.get("Transforms").items() {
			g.yarpTransform(&f, t.str("PathRemovePrefix"), t.str("PathPrefix"), t.str("PathPattern"), t.str("PathSet"))
		}
		f.addPrefix(base)
		g.add(f)
	}
}

func (g *gatewayScan) yarpTransform(f *Forward, remove, prefix, patt, set string) {
	switch {
	case remove != "":
		f.removePrefix(remove)
	case prefix != "":
		f.addPrefix(prefix)
	case patt != "" || set != "":
		if to, _, ok := pattern(patt + set); ok {
			f.To = to
		}
	}
}

func (g *gatewayScan) ocelot(file string, r *confNode) {
	up, down := r.str("UpstreamPathTemplate"), r.str("DownstreamPathTemplate")
	if up == "" || down == "" {
		return
	}
	from, rest, ok := pattern(up)
	to, restTo, ok2 := pattern(down)
	if !ok || !ok2 || rest != restTo {
		g.gap(file, r.line, "a gateway route with a wildcard inside its path")
		return
	}
	target := r.str("ServiceName")
	if target == "" {
		if hosts := r.get("DownstreamHostAndPorts").items(); len(hosts) > 0 {
			target = hostOf(hosts[0].str("Host"))
		}
	}
	f := Forward{From: from, To: to, Rest: rest, Target: target, Via: "ocelot", File: file, Line: r.line}
	f.forHosts(r.str("UpstreamHost"))
	f.Some = r.get("UpstreamHeaderTemplates") != nil
	for _, m := range r.get("UpstreamHttpMethod").items() {
		if m.text != "" {
			f.Methods = append(f.Methods, strings.ToUpper(m.text))
		}
	}
	g.add(f)
}

// --- Kubernetes ---------------------------------------------------------

func (g *gatewayScan) ingress(file string, n *confNode) {
	notes := n.get("metadata", "annotations")
	note := func(k string) string {
		if notes == nil || notes.kids[confName(k)] == nil {
			return ""
		}
		return notes.kids[confName(k)].text
	}
	rewrite := note("nginx.ingress.kubernetes.io/rewrite-target")
	appgw := note("appgw.ingress.kubernetes.io/backend-path-prefix")
	for _, rule := range n.get("spec", "rules").items() {
		for _, p := range rule.get("http", "paths").items() {
			target := p.str("backend", "service", "name")
			if target == "" {
				target = p.str("backend", "serviceName")
			}
			path := p.str("path")
			f := Forward{Rest: p.str("pathType") != "Exact", Target: target, Via: "ingress", File: file, Line: p.line}
			f.forHosts(rule.str("host"))
			f.Some = note("nginx.ingress.kubernetes.io/canary") == "true"
			switch i := strings.IndexByte(path, '('); {
			case i >= 0 && strings.HasPrefix(path, "/"):
				// "/orders(/|$)(.*)", rewritten to "/$2"
				from := NormalPath(path[:i])
				f.From, f.To, f.Rest = from, from, true
				if rewrite != "" {
					if !rewriteTail.MatchString(rewrite) {
						g.gap(file, p.line, "a gateway route that rewrites the path in a way not read")
						continue
					}
					f.To = NormalPath(rewriteTail.ReplaceAllString(rewrite, ""))
				}
			default:
				from, rest, ok := pattern(path)
				if path == "" {
					from, ok = "/", true
				}
				if !ok {
					g.gap(file, p.line, "a gateway route with a wildcard inside its path")
					continue
				}
				f.From, f.To, f.Rest = from, from, f.Rest || rest
				if rewrite != "" && !strings.Contains(rewrite, "$") {
					f.To, f.Rest = NormalPath(rewrite), false
				}
			}
			if appgw != "" {
				f.replacePrefix(appgw)
			}
			g.add(f)
		}
	}
}

func (g *gatewayScan) httpRoute(file string, n *confNode) {
	for _, rule := range n.get("spec", "rules").items() {
		// None is a redirect; several share the requests.
		targets := named(rule.get("backendRefs").items(), "name")
		matches := rule.get("matches").items()
		if len(matches) == 0 {
			matches = []*confNode{{line: rule.line}}
		}
		for _, m := range matches {
			path := m.str("path", "value")
			if path == "" {
				path = "/"
			}
			kind := m.str("path", "type")
			if kind == "RegularExpression" && len(targets) > 0 {
				g.gap(file, m.line, "a gateway route with a wildcard inside its path")
				continue
			}
			f := Forward{From: NormalPath(path), To: NormalPath(path), Rest: kind != "Exact", Via: "gateway-api", File: file, Line: m.line}
			f.forHosts(texts(n.get("spec", "hostnames").items())...)
			f.Some = len(m.get("headers").items())+len(m.get("queryParams").items()) > 0
			if v := m.str("method"); v != "" {
				f.Methods = []string{strings.ToUpper(v)}
			}
			for _, flt := range rule.get("filters").items() {
				if p := flt.get("urlRewrite", "path"); p != nil {
					if v := p.get("replacePrefixMatch"); v != nil {
						f.replacePrefix(v.text)
					} else if v := p.get("replaceFullPath"); v != nil {
						f.To, f.Rest = NormalPath(v.text), false
					}
				}
			}
			g.addEach(f, targets)
		}
	}
}

// named are the different values the nodes have under a key.
func named(list []*confNode, key ...string) (out []string) {
	for _, n := range list {
		if v := n.str(key...); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// addEach adds a rule once for each service that shares its requests.
func (g *gatewayScan) addEach(f Forward, targets []string) {
	for _, t := range targets {
		f.Target = t
		f.Methods = slices.Clone(f.Methods)
		g.add(f)
	}
}

func (g *gatewayScan) virtualService(file string, n *confNode) {
	for _, h := range n.get("spec", "http").items() {
		targets := named(h.get("route").items(), "destination", "host")
		if len(targets) == 0 {
			continue
		}
		matches := h.get("match").items()
		if len(matches) == 0 {
			matches = []*confNode{{line: h.line}}
		}
		for _, m := range matches {
			f := Forward{From: "/", To: "/", Rest: true, Via: "istio", File: file, Line: m.line}
			f.forHosts(texts(n.get("spec", "hosts").items())...)
			for _, k := range m.keys {
				if k = strings.ToLower(k); k != "uri" && k != "method" && k != "name" && k != "ignoreuricase" {
					f.Some = true // headers, queryParams, sourceLabels, ...
				}
			}
			switch u := m.get("uri"); {
			case u == nil:
			case u.str("prefix") != "":
				f.From = NormalPath(u.str("prefix"))
				f.To = f.From
			case u.str("exact") != "":
				f.From, f.Rest = NormalPath(u.str("exact")), false
				f.To = f.From
			default:
				g.gap(file, m.line, "a gateway route with a wildcard inside its path")
				continue
			}
			if v := m.str("method", "exact"); v != "" {
				f.Methods = []string{strings.ToUpper(v)}
			}
			if v := h.str("rewrite", "uri"); v != "" {
				f.replacePrefix(v)
			}
			g.addEach(f, targets)
		}
	}
}

// --- nginx --------------------------------------------------------------

var (
	nginxUpstream = regexp.MustCompile(`(?s)\bupstream\s+(\S+)\s*\{[^}]*?\bserver\s+([^\s;]+)`)
	nginxLocation = regexp.MustCompile(`\blocation\s+(?:(=|\^~|~\*?)\s+)?(\S+)\s*\{`)
	nginxPass     = regexp.MustCompile(`\bproxy_pass\s+(https?://[^\s;]+)`)
	nginxOneGroup = regexp.MustCompile(`^\^(/[A-Za-z0-9_\-./]*?)/\((?:\?<\w+>)?(?:\\w\+|\\d\+|\[\^/\]\+)\)\$?$`)
	nginxRewrite  = regexp.MustCompile(`\brewrite\s+(\S+)\s+(\S+)\s+break`)
)

var (
	nginxServer = regexp.MustCompile(`\bserver\s*\{`)
	nginxNames  = regexp.MustCompile(`\bserver_name\s+([^;{}]+);`)
)

type nginxHost struct {
	from, to int
	names    []string // as Forward.Hosts
}

// blockEnds is, for each brace that opens a block, where the block ends; the
// end of the text when it does not.
func blockEnds(text string) map[int]int {
	ends := map[int]int{}
	var open []int
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"', '\'': // a value with a brace in it; none goes over a line
			for j := i + 1; j < len(text) && text[j] != '\n'; j++ {
				if text[j] == '\\' {
					j++
				} else if text[j] == text[i] {
					i = j
					break
				}
			}
		case '{':
			open = append(open, i)
		case '}':
			if n := len(open); n > 0 {
				ends[open[n-1]], open = i, open[:n-1]
			}
		}
	}
	for _, i := range open {
		ends[i] = len(text)
	}
	return ends
}

// nginxServers are the server blocks of a file and the hosts each is for, in
// order.
func nginxServers(text string, ends map[int]int) (out []nginxHost) {
	names := nginxNames.FindAllStringSubmatchIndex(text, -1)
	for _, loc := range nginxServer.FindAllStringIndex(text, -1) {
		s := nginxHost{from: loc[0], to: ends[loc[1]-1]}
		if n := len(out); n > 0 && s.from < out[n-1].to {
			continue // a server in a server is none, and the outer one has no end
		}
		for len(names) > 0 && names[0][0] < s.from {
			names = names[1:]
		}
		for ; len(names) > 0 && names[0][0] < s.to; names = names[1:] {
			for _, name := range strings.Fields(text[names[0][2]:names[0][3]]) {
				if below, ok := strings.CutPrefix(name, "."); ok { // the domain and all below it
					s.names = append(s.names, below, "*."+below)
				} else {
					s.names = append(s.names, name)
				}
			}
		}
		var f Forward
		f.forHosts(s.names...)
		s.names = f.Hosts
		out = append(out, s)
	}
	return out
}

func (g *gatewayScan) nginx(file string, lines []string) {
	kept := make([]string, len(lines))
	for i, l := range lines {
		if j := strings.IndexByte(l, '#'); j >= 0 {
			l = l[:j]
		}
		kept[i] = l
	}
	text := strings.Join(kept, "\n")
	upstream := map[string]string{}
	for _, m := range nginxUpstream.FindAllStringSubmatch(text, -1) {
		upstream[m[1]] = hostOf(m[2])
	}
	ends := blockEnds(text)
	servers := nginxServers(text, ends)
	counted, lineNow := 0, 1
	for _, m := range nginxLocation.FindAllStringSubmatchIndex(text, -1) {
		var hosts []string
		if i := sort.Search(len(servers), func(i int) bool { return servers[i].from > m[0] }) - 1; i >= 0 && m[0] < servers[i].to {
			hosts = servers[i].names
		}
		body := text[m[1]:max(m[1], ends[m[1]-1])]
		if i := strings.Index(body, "location "); i >= 0 {
			body = body[:i] // a nested location is its own rule
		}
		passes := nginxPass.FindAllStringSubmatchIndex(body, -1)
		if passes == nil {
			continue
		}
		lineNow += strings.Count(text[counted:m[0]], "\n")
		counted = m[0]
		mod, path := "", text[m[4]:m[5]]
		if m[2] >= 0 {
			mod = text[m[2]:m[3]]
		}
		// Several: if ($http_x_beta) { proxy_pass http://beta; } proxy_pass http://main;
		depth, at := 0, 0
		for _, pass := range passes {
			depth += strings.Count(body[at:pass[0]], "{") - strings.Count(body[at:pass[0]], "}")
			at = pass[0]
			g.nginxPass(Forward{Via: "nginx", File: file, Line: lineNow, Hosts: hosts, Some: depth > 0}, mod, path, body[pass[2]:pass[3]], body, upstream)
		}
	}
}

// nginxPass adds the rule of one proxy_pass to url in the location of path.
func (g *gatewayScan) nginxPass(f Forward, mod, path, url, body string, upstream map[string]string) {
	host := strings.SplitN(strings.SplitN(url, "://", 2)[1], "/", 2)
	f.Target = orUnknown(upstream[hostOf(host[0])], hostOf(host[0]))
	if m := nginxOneGroup.FindStringSubmatch(path); m != nil && strings.HasPrefix(mod, "~") && len(host) == 2 && rewriteTail.MatchString("/"+host[1]) {
		// location ~ ^/api/orders/(?<id>\w+) { proxy_pass http://orders/order/$id; }
		f.From, f.To = joinPath(NormalPath(m[1]), "{}"), joinPath(NormalPath(rewriteTail.ReplaceAllString("/"+host[1], "")), "{}")
		g.add(f)
		return
	}
	if strings.HasPrefix(mod, "~") || !strings.HasPrefix(path, "/") || strings.Contains(host[0], "$") {
		g.gap(f.File, f.Line, "a gateway route with a pattern or a variable not read")
		return
	}
	f.From, f.Rest = NormalPath(path), mod != "="
	f.To = f.From
	if rws := nginxRewrite.FindAllStringSubmatch(body, -1); rws != nil {
		// Often two: "^/api/x$ /" for the path itself, "^/api/x(/.*)$ $1"
		// for what is below it.
		read := false
		for _, rw := range rws {
			if read = f.rewrite(rw[1], rw[2]); read {
				break
			}
		}
		if !read {
			g.gap(f.File, f.Line, "a gateway route that rewrites the path in a way not read")
			return
		}
	} else if len(host) == 2 { // a path after the host replaces the location's
		f.replacePrefix("/" + host[1])
	}
	g.add(f)
}

// --- tables written in code ---------------------------------------------

var (
	springDSLRoute = regexp.MustCompile(`\.\s*route\s*\(`)
	springDSLCall  = regexp.MustCompile(`\.\s*(path|method|host|stripPrefix|rewritePath|prefixPath|setPath|uri)\s*\(`)
	springDSLSome  = regexp.MustCompile(`\.\s*(?:weight|header|query|cookie|after|before|between|remoteAddr|readBody|predicate|asyncPredicate|not|negate|or)\s*\(`)
	javaMethodName = regexp.MustCompile(`\b(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\b`)
)

// springCode reads routes built with a RouteLocatorBuilder:
// .route("orders", r -> r.path("/api/orders/**").filters(f -> f.stripPrefix(1)).uri("lb://orders")).
func (g *gatewayScan) springCode(file string) {
	lines := g.read(file)
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "RouteLocator") {
		return
	}
	for _, loc := range springDSLRoute.FindAllStringIndex(text, -1) {
		args, _ := callArgs(text, loc[1], 2, jsString)
		if len(args) == 0 {
			continue
		}
		body := args[len(args)-1]
		var paths, methods, hosts []string
		var steps [][]string
		target := ""
		for _, c := range springDSLCall.FindAllStringSubmatchIndex(body, -1) {
			raw, _ := callArgs(body, c[1], 8, jsString)
			var vals []string
			for _, a := range raw {
				if v, _, _, ok := jsString(a, 0); ok {
					vals = append(vals, v)
				} else {
					vals = append(vals, a)
				}
			}
			if len(vals) == 0 {
				continue
			}
			switch name := body[c[2]:c[3]]; name {
			case "path":
				for _, v := range vals {
					if strings.HasPrefix(v, "/") {
						paths = append(paths, v)
					}
				}
			case "host":
				hosts = append(hosts, vals...)
			case "method":
				methods = append(methods, javaMethodName.FindAllString(strings.Join(raw, " "), -1)...)
			case "uri":
				target, _ = SplitURL(vals[0])
			default:
				steps = append(steps, append([]string{name}, vals...))
			}
		}
		if len(paths) > 0 {
			g.springRule(file, 1+strings.Count(text[:loc[0]], "\n"), target, springDSLSome.MatchString(body), paths, methods, hosts, steps)
		}
	}
}

var (
	yarpAddRoute  = regexp.MustCompile(`\.\s*AddRoute\s*\(`)
	yarpCluster   = regexp.MustCompile(`\b(\w+)\s*=\s*\w+\s*\.\s*AddCluster\s*\(\s*(\w+)`)
	yarpForwarder = regexp.MustCompile(`\.\s*MapForwarder\s*\(`)
	yarpWith      = regexp.MustCompile(`^\s*\.\s*(With\w+)\s*\(`)
	aspireNamed   = regexp.MustCompile(`\b(\w+)\s*=\s*\w+\s*\.\s*Add\w+(?:<[^>;]*>)?\s*\(\s*"([^"]+)"`)
	csIdentStart  = regexp.MustCompile(`^\w+`)
)

// yarpCode reads the two ways C# writes a rule: MapForwarder(path, address,
// path there), and .NET Aspire's AddRoute(path, cluster) with transforms.
func (g *gatewayScan) yarpCode(file string, sources []string) {
	lines := g.read(file)
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "MapForwarder") && !strings.Contains(text, "Yarp") {
		return
	}
	for _, loc := range yarpForwarder.FindAllStringIndex(text, -1) {
		args, _ := csArgs(text, loc[1], 4)
		var vals []string
		for _, a := range args {
			if v, _, _, ok := csString(a, 0); ok {
				vals = append(vals, v)
			}
		}
		if len(vals) < 2 {
			continue
		}
		from, rest, ok := pattern(vals[0])
		if !ok {
			continue
		}
		target, base := SplitURL(vals[1])
		f := Forward{From: from, To: from, Rest: rest, Target: target, Via: "yarp", File: file, Line: 1 + strings.Count(text[:loc[0]], "\n")}
		if len(vals) > 2 {
			g.yarpTransform(&f, "", "", vals[2], "")
		}
		f.addPrefix(base)
		g.add(f)
	}
	cluster := map[string]string{}
	for _, m := range yarpCluster.FindAllStringSubmatch(text, -1) {
		cluster[m[1]] = m[2]
	}
	for _, loc := range yarpAddRoute.FindAllStringIndex(text, -1) {
		args, end := csArgs(text, loc[1], 2)
		if len(args) < 2 {
			continue
		}
		p, _, _, ok := csString(args[0], 0)
		if !ok {
			continue
		}
		from, rest, ok := pattern(p)
		if !ok {
			continue
		}
		f := Forward{From: from, To: from, Rest: rest, Via: "yarp", File: file, Line: 1 + strings.Count(text[:loc[0]], "\n")}
		name := csIdentStart.FindString(args[1])
		if via := cluster[name]; via != "" {
			name = via
		}
		f.Target = g.aspireService(name, sources)
		// The transforms chained to it.
		tail := text[min(end, len(text)):]
		tail = strings.TrimPrefix(tail, ")")
		for {
			m := yarpWith.FindStringSubmatchIndex(tail)
			if m == nil {
				break
			}
			vals, stop := csArgs(tail, m[1], 1)
			v := ""
			if len(vals) > 0 {
				v, _, _, _ = csString(vals[0], 0)
			}
			switch tail[m[2]:m[3]] {
			case "WithTransformPathRemovePrefix":
				f.removePrefix(v)
			case "WithTransformPathPrefix":
				f.addPrefix(v)
			case "WithTransformPathSet", "WithTransformPathRouteValues":
				g.yarpTransform(&f, "", "", v, "")
			}
			tail = strings.TrimPrefix(tail[min(stop, len(tail)):], ")")
		}
		g.add(f)
	}
}

// aspireService is the name a resource variable was registered under:
// var catalogApi = builder.AddProject<…>("catalog-api").
func (g *gatewayScan) aspireService(name string, sources []string) string {
	if g.aspire == nil {
		g.aspire = map[string]string{}
		for _, s := range sources {
			if !ReadsDotNet(s) {
				continue
			}
			text := strings.Join(g.read(s), "\n")
			if !strings.Contains(text, "DistributedApplication") && !strings.Contains(text, "AddProject") {
				continue
			}
			for _, m := range aspireNamed.FindAllStringSubmatch(text, -1) {
				g.aspire[m[1]] = m[2]
			}
		}
	}
	return g.aspire[name]
}
