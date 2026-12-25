package core

import (
	"context"
	"fmt"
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
	Repo string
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

func rulesUnder(define definer, key string) []gatewayRule {
	var out []gatewayRule
	for _, r := range define(key).Repos {
		for _, d := range r.Defs {
			if d.Kind != "http-forward" || d.Forward == nil {
				continue
			}
			f := d.Forward
			out = append(out, gatewayRule{Repo: linkserver.CleanName(r.Repo, 256), Forward: boundary.Forward{
				From: linkserver.CleanName(f.From, 1024), To: linkserver.CleanName(f.To, 1024), Rest: f.Rest, Methods: f.Methods,
				Target: linkserver.CleanName(f.Target, 256), Via: linkserver.CleanName(d.Via, 64), File: linkserver.CleanName(d.File, 1024), Line: d.Line}})
		}
	}
	return out
}

// passage is a route as one side of a gateway sees it: the key there, and
// the rule between.
type passage struct {
	rule gatewayRule
	key  string
}

// throughGateways are the services a public route goes to: for each table
// that takes it, by the table's most specific rule. key is a route key.
func throughGateways(define definer, key string) []passage {
	method, path, ok := strings.Cut(strings.TrimPrefix(key, "http:"), " ")
	if !ok || !strings.HasPrefix(key, "http:") {
		return nil
	}
	best := map[string]passage{} // table -> its rule
	var tables []string
	for _, k := range boundary.GatewayKeysFor(path) {
		for _, g := range rulesUnder(define, k) {
			inside, ok := g.Inside(path)
			if !ok || !g.Allows(method) {
				continue
			}
			table := g.Repo + "\x00" + g.File
			have, seen := best[table]
			if !seen {
				tables = append(tables, table)
			} else if !moreSpecific(g.Forward, have.rule.Forward) {
				continue
			}
			best[table] = passage{g, boundary.Key(method, inside)}
		}
	}
	sort.Strings(tables)
	out := make([]passage, 0, len(tables))
	for _, t := range tables {
		out = append(out, best[t])
	}
	return out
}

// servicesBehind are the passages to follow for a public route: through a
// gateway, and through the base path of the service it leads to.
func servicesBehind(define definer, key string) []passage {
	out := throughGateways(define, key)
	for _, p := range out {
		for _, q := range throughGateways(define, p.key) {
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
		if x.key == p.key && x.rule.at() == p.rule.at() {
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
	return "through the gateway rule at " + p.rule.at()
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
func publicRoutes(define definer, service, key string) []passage {
	out := passagesTo(define, service, key)
	for _, p := range out {
		if p.rule.Via == boundary.BasePathVia {
			for _, q := range passagesTo(define, service, p.key) {
				if q.key != key {
					out = append(out, q)
				}
			}
		}
	}
	return out
}

func passagesTo(define definer, service, key string) []passage {
	method, path, ok := strings.Cut(strings.TrimPrefix(key, "http:"), " ")
	if service == "" || !ok || !strings.HasPrefix(key, "http:") {
		return nil
	}
	var out []passage
	for _, g := range rulesUnder(define, boundary.GatewayToKey(service)) {
		public, ok := g.Public(path)
		if !ok || !g.Allows(method) {
			continue
		}
		p := passage{g, boundary.Key(method, public)}
		if p.key == key {
			continue
		}
		for _, t := range throughGateways(define, p.key) {
			if t.rule.Repo == g.Repo && t.rule.File == g.File && t.key == key && strings.EqualFold(boundary.ServiceName(t.rule.Target), service) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}
