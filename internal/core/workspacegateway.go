package core

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// A gateway stands between a caller and a service: the caller asks for
// /api/customer/owners/7 and the service serves /owners/{ownerId}. Neither
// side's code says they are one route. The gateway's table does, and the
// repository that configures it uploads it (boundary.Gateways).

// gatewayRule is one uploaded rule, with where it is written.
type gatewayRule struct {
	boundary.Forward
	Repo  string
	hosts []boundary.Host
}

// at says where the rule is: "api-gateway:src/main/resources/application.yml:35".
func (g gatewayRule) at() string { return fmt.Sprintf("%s:%s:%d", g.Repo, g.File, g.Line) }

// definer asks the server what is declared under a key.
type definer func(key string) linkserver.DefineAnswer

// cachedDefine is a definer that asks for each key once. The first error is
// kept in err.
func cachedDefine(ctx context.Context, server string, err *error) definer {
	seen := map[string]linkserver.DefineAnswer{}
	return func(key string) linkserver.DefineAnswer {
		if ans, ok := seen[key]; ok {
			return ans
		}
		ans, e := linkserver.AskDefine(ctx, server, key)
		if e != nil && *err == nil {
			*err = e
		}
		seen[key] = ans
		return ans
	}
}

// gateways answers from the uploaded rules. A rule and a question are read
// once: a large table is asked about for every call.
type gateways struct {
	define  definer
	rules   map[string][]gatewayRule
	taking  map[string][]passage // a public route -> the rules that take its path
	through map[[2]string][]passage
}

func newGateways(define definer) *gateways {
	return &gateways{define: define, rules: map[string][]gatewayRule{}, taking: map[string][]passage{}, through: map[[2]string][]passage{}}
}

func (w *gateways) under(key string) []gatewayRule {
	if out, ok := w.rules[key]; ok {
		return out
	}
	var out []gatewayRule
	for _, r := range w.define(key).Repos {
		for _, d := range r.Defs {
			if d.Kind != "http-forward" || d.Forward == nil {
				continue
			}
			f := d.Forward
			var hosts []string
			if len(f.Hosts) <= boundary.MaxHosts {
				for _, h := range f.Hosts {
					hosts = append(hosts, linkserver.CleanName(h, 256))
				}
			}
			g := gatewayRule{Repo: linkserver.CleanName(r.Repo, 256), Forward: boundary.Forward{
				From: linkserver.CleanName(f.From, 1024), To: linkserver.CleanName(f.To, 1024), Rest: f.Rest, Methods: f.Methods,
				Target: linkserver.CleanName(f.Target, 256), Via: linkserver.CleanName(d.Via, 64), File: linkserver.CleanName(d.File, 1024), Line: d.Line, Hosts: hosts, Some: f.Some}}
			g.hosts = g.RuleHosts()
			out = append(out, g)
		}
	}
	w.rules[key] = out
	return out
}

// passage is a route as one side of a gateway sees it: the key there, and
// the rule between.
type passage struct {
	rule gatewayRule
	key  string
	sure bool // the caller names the rule's host, and no other rule may take the call
}

// takers are the rules that take the path and method of a public route,
// whatever the host.
func (w *gateways) takers(key string) []passage {
	if out, ok := w.taking[key]; ok {
		return out
	}
	var out []passage
	if method, path, ok := strings.Cut(strings.TrimPrefix(key, "http:"), " "); ok && strings.HasPrefix(key, "http:") {
		for _, k := range boundary.GatewayKeysFor(path) {
			for _, g := range w.under(k) {
				if inside, ok := g.Inside(path); ok && g.Allows(method) {
					out = append(out, passage{rule: g, key: boundary.Key(method, inside)})
				}
			}
		}
	}
	w.taking[key] = out
	return out
}

// services are the services a public route goes to: for each table that
// takes it, by the table's most specific rule, and by those that take a part
// of its requests. key is a route key, and host what the caller names, ""
// when that is not known.
//
// The rules for that host count, and when there is none, those for others
// do: the host of a table is often replaced when it is deployed. The answer
// then names the rule's own. With no host known, each host of a table is a
// table of its own.
func (w *gateways) services(key, host string) []passage {
	id := [2]string{key, host}
	if out, ok := w.through[id]; ok {
		return out
	}
	asked := boundary.AsHost(host)
	type taken struct {
		passage
		fit int
	}
	all := w.takers(key)
	fits := make([]int, len(all))
	most := 0
	for i := range all {
		fits[i] = asked.Fits(all[i].rule.hosts)
		most = max(most, fits[i])
	}
	rules := map[string][]taken{} // table -> its rules
	var tables []string
	for i, fit := range fits {
		// A rule for any host is no sign that one for another host is not
		// meant. One for this host is.
		if fit == 0 && most > 1 {
			continue
		}
		p := taken{all[i], fit}
		hosts := []string{""}
		if most < 2 && len(p.rule.Hosts) > 0 {
			hosts = p.rule.Hosts
		}
		for _, h := range hosts {
			table := p.rule.Repo + "\x00" + p.rule.File + "\x00" + h
			if rules[table] == nil {
				tables = append(tables, table)
			}
			rules[table] = append(rules[table], p)
		}
	}
	better := func(a, b taken) bool {
		return a.fit > b.fit || a.fit == b.fit && moreSpecific(a.rule.Forward, b.rule.Forward)
	}
	sort.Strings(tables)
	out := []passage{}
	for _, t := range tables {
		var best *taken // of those that take every request
		for i, p := range rules[t] {
			if !p.rule.Some && (best == nil || better(p, *best)) {
				best = &rules[t][i]
			}
		}
		for _, p := range rules[t] {
			if best != nil && better(*best, p) {
				continue
			}
			p.sure = p.fit > 1 && !p.rule.Some
			if !hasPassage(out, p.passage) {
				out = append(out, p.passage)
			}
		}
	}
	w.through[id] = out
	return out
}

// takes reports whether a call to host for p's public route goes by p's rule.
func (w *gateways) takes(p passage, host string) bool {
	return hasPassage(w.services(p.key, host), passage{rule: p.rule, key: boundary.Key(methodOf(p.key), p.inside())})
}

func methodOf(key string) string {
	method, _, _ := strings.Cut(strings.TrimPrefix(key, "http:"), " ")
	return method
}

func (p passage) inside() string {
	_, path, _ := strings.Cut(p.key, " ")
	in, _ := p.rule.Inside(path)
	return in
}

// behind are the passages to follow for a public route: through a
// gateway, and through the base path of the service it leads to.
func (w *gateways) behind(key, host string) []passage {
	out := slices.Clone(w.services(key, host))
	for _, p := range out {
		for _, q := range w.services(p.key, "") {
			if q.rule.Via == boundary.BasePathVia && p.rule.Via != boundary.BasePathVia &&
				strings.EqualFold(boundary.ServiceName(p.rule.Target), q.rule.Target) && !hasPassage(out, q) {
				out = append(out, q)
			}
		}
	}
	return out
}

// completed reports whether another passage takes p's request further, by
// the base path of the service it goes to.
func completed(list []passage, p passage) bool {
	for _, q := range list {
		if q.rule.Via == boundary.BasePathVia && p.rule.Via != boundary.BasePathVia && strings.EqualFold(boundary.ServiceName(p.rule.Target), q.rule.Target) {
			return true
		}
	}
	return false
}

func hasPassage(list []passage, p passage) bool {
	for _, x := range list {
		if x.rule.Line == p.rule.Line && x.key == p.key && x.rule.File == p.rule.File && x.rule.Repo == p.rule.Repo && x.rule.Target == p.rule.Target {
			return true
		}
	}
	return false
}

// how names the rule in an answer.
func (p passage) how() string {
	if p.rule.Via == boundary.BasePathVia {
		return "under the base path set at " + p.rule.at()
	}
	return "through the gateway rule at " + p.rule.at() + p.rule.forHosts()
}

// forHosts names the hosts a rule is for, "" for any.
func (g gatewayRule) forHosts() string {
	switch n := len(g.Hosts); {
	case n == 0:
		return ""
	case n > 3:
		return fmt.Sprintf(" for %s and %d more hosts", strings.Join(g.Hosts[:3], ", "), n-3)
	}
	return " for " + strings.Join(g.Hosts, ", ")
}

func moreSpecific(a, b boundary.Forward) bool {
	x, y := strings.Count(strings.TrimRight(a.From, "/"), "/"), strings.Count(strings.TrimRight(b.From, "/"), "/")
	if x != y {
		return x > y
	}
	if a.Rest != b.Rest {
		return !a.Rest
	}
	return strings.Count(a.From, "{}") < strings.Count(b.From, "{}")
}

// publicRoutes are the paths a service's route is reached by through
// gateways, other than its own. A path that a more specific rule of the
// same table sends elsewhere is left out.
//
// A service that is served under a base path is asked for under it by a
// gateway too: that is two rules.
func (w *gateways) publicRoutes(service, key string) []passage {
	out := w.passagesTo(service, key)
	for _, p := range out {
		if p.rule.Via == boundary.BasePathVia {
			for _, q := range w.passagesTo(service, p.key) {
				if q.key != key {
					out = append(out, q)
				}
			}
		}
	}
	return out
}

func (w *gateways) passagesTo(service, key string) []passage {
	method, path, ok := strings.Cut(strings.TrimPrefix(key, "http:"), " ")
	if service == "" || !ok || !strings.HasPrefix(key, "http:") {
		return nil
	}
	var out []passage
	for _, g := range w.under(boundary.GatewayToKey(service)) {
		public, ok := g.Public(path)
		if !ok || !g.Allows(method) {
			continue
		}
		p := passage{rule: g, key: boundary.Key(method, public)}
		if p.key == key {
			continue
		}
		for _, t := range w.services(p.key, "") {
			if t.rule.Repo == g.Repo && t.rule.File == g.File && t.key == key && strings.EqualFold(boundary.ServiceName(t.rule.Target), service) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}
