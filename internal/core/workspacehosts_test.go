package core

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
)

func traced(t *testing.T, server, route string, opts TraceOptions) string {
	t.Helper()
	res, err := TraceRoute(context.Background(), server, route, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text()
}

// checkoutOf is an empty repository cloned from origin.
func checkoutOf(t *testing.T, origin string) string {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	return root
}

// hostRules are the rules of a table as a repository uploads them.
func hostRules(t *testing.T, file, text string) []linkserver.Def {
	t.Helper()
	read := func(string) []string { return strings.Split(text, "\n") }
	var b linkserver.Bundle
	linkbundle.AddForwards(&b, boundary.Gateways([]string{file}, nil, read).Forwards, read)
	return b.Defs
}

// Two hosts of one gateway serve the same path from different services. The
// host a call names decides, in both directions; a call that names none may
// be to either, and is said to be.
func TestGatewayHosts(t *testing.T) {
	rules := hostRules(t, "ingress.yaml", `kind: Ingress
metadata: {name: a}
spec:
  rules:
    - host: a.example.com
      http:
        paths:
          - path: /api
            backend: { service: { name: alpha } }
    - host: b.example.com
      http:
        paths:
          - path: /api
            backend: { service: { name: beta } }
`)
	const things, page = "http:GET /api/things/{}", "http:GET /page"
	bed := func(hosts ...string) string {
		var web []linkserver.Def
		var calls []linkserver.Site
		for i, h := range hosts {
			web = append(web, route(page+h, "GET /page"+h, "page.js", "web", linkserver.Reach{Key: things, Target: h, File: "page.js", Line: 5 + i}))
			calls = append(calls, linkserver.Site{Key: things, File: "page.js", Line: 5 + i, Text: "fetch(" + h + ")", Via: "fetch", Target: h})
		}
		return traceServer(t,
			linkserver.Bundle{Repo: "example.org/deploy", Defs: rules},
			linkserver.Bundle{Repo: "example.org/web", Defs: web, Refs: calls},
			linkserver.Bundle{Repo: "example.org/alpha", Defs: []linkserver.Def{route(things, "GET /api/things/{id}", "A.java", "alpha")}},
			linkserver.Bundle{Repo: "example.org/beta", Defs: []linkserver.Def{route(things, "GET /api/things/{id}", "B.java", "beta")}})
	}
	server := bed("a.example.com", "b.example.com", "b-uat.example.com", "")
	for host, want := range map[string][2]bool{"a.example.com": {true, false}, "b.example.com": {false, true}, "b-uat.example.com": {false, true}, "": {true, true}} {
		out := traced(t, server, "GET /page"+host, TraceOptions{Down: true})
		alpha, beta := strings.Contains(out, "served by example.org/alpha@"), strings.Contains(out, "served by example.org/beta@")
		if alpha != want[0] || beta != want[1] {
			t.Errorf("asked of %q: alpha %v, beta %v\n%s", host, alpha, beta, out)
		}
		if beta && !strings.Contains(out, "for b.example.com, to service beta]") {
			t.Errorf("asked of %q: the rule for beta is not named\n%s", host, out)
		}
	}
}

// The same, where the gateway takes a prefix off: who calls the service. A
// call to a host that no rule has stays, with both hosts named: the host of
// a table is often replaced when it is deployed.
func TestGatewayHostsUp(t *testing.T) {
	rules := hostRules(t, "gw.yml", `spring:
  cloud:
    gateway:
      default-filters:
        - StripPrefix=1
      routes:
        - id: a
          uri: lb://alpha
          predicates:
            - Path=/api/**
            - Host=a.example.com
        - id: b
          uri: lb://beta
          predicates:
            - Path=/api/**
            - Host=**.b.example.com
`)
	const inside, public = "http:GET /things/{}", "http:GET /api/things/{}"
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/deploy", Defs: rules},
		linkserver.Bundle{Repo: "example.org/web", Refs: []linkserver.Site{
			{Key: public, File: "page.js", Line: 5, Text: "toAlpha", Via: "fetch", Target: "a.example.com"},
			{Key: public, File: "page.js", Line: 6, Text: "toBeta", Via: "fetch", Target: "x.b.example.com"},
			{Key: public, File: "page.js", Line: 7, Text: "toNeither", Via: "fetch", Target: "c.example.net"},
			{Key: public, File: "page.js", Line: 8, Text: "toEither", Via: "fetch"}}},
		linkserver.Bundle{Repo: "example.org/alpha", Defs: []linkserver.Def{route(inside, "GET /things/{id}", "A.java", "alpha")}},
		linkserver.Bundle{Repo: "example.org/beta", Defs: []linkserver.Def{route(inside, "GET /things/{id}", "B.java", "beta")}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	for service, want := range map[string]string{"alpha": "toAlpha toNeither toEither", "beta": "toBeta toNeither toEither"} {
		lines, _, _ := h.routeCallers(context.Background(), server, []servedRoute{{Key: inside, Name: "GET /things/{id}", Handler: "x", Service: service}})
		out := strings.Join(lines, "\n")
		var got []string
		for _, call := range []string{"toAlpha", "toBeta", "toNeither", "toEither"} {
			if strings.Contains(out, call) {
				got = append(got, call)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s is called by %v, want %s\n%s", service, got, want, out)
		}
	}
}

// A call that names another service, which serves the same method and path,
// is not one to this service. One that names a service nobody serves the
// route under may be.
func TestCallersNameTheirService(t *testing.T) {
	const key = "http:GET /items/{}"
	call := func(line int, target string) linkserver.Site {
		return linkserver.Site{Key: key, File: "Client.java", Line: line, Text: "call" + target, Via: "feign", Target: target}
	}
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/web", Refs: []linkserver.Site{call(1, "inventory"), call(2, "unheard"), call(3, "")}},
		linkserver.Bundle{Repo: "example.org/inventory", Defs: []linkserver.Def{route(key, "GET /items/{id}", "Inv.java", "inventory")}},
		linkserver.Bundle{Repo: "example.org/catalog", Defs: []linkserver.Def{route(key, "GET /items/{id}", "Cat.java", "catalog")}})
	ask := func(origin, service string) (string, string) {
		h := &Handler{Root: checkoutOf(t, origin), Cfg: &config.Config{WorkspaceServer: server}}
		lines, _, scope := h.routeCallers(context.Background(), server, []servedRoute{{Key: key, Name: "GET /items/{id}", Handler: "Cat.get", Service: service}})
		return strings.Join(lines, "\n"), scope
	}
	out, scope := ask("https://example.org/catalog.git", "catalog")
	if strings.Contains(out, "callinventory") || !strings.Contains(out, "Client.java:2") || !strings.Contains(out, "Client.java:3") ||
		!strings.Contains(scope, "2 call(s) in 1 of 3") || !strings.Contains(scope, "1 call(s) of the same method and path name another service that serves it, not listed") {
		t.Errorf("%s\n%s", out, scope)
	}
	// Not known which upload this is, or what the service is called: the
	// call may be to this one.
	for origin, service := range map[string]string{"https://example.org/fork.git": "catalog", "https://example.org/catalog.git": ""} {
		if out, scope := ask(origin, service); !strings.Contains(out, "callinventory") || !strings.Contains(scope, "3 call(s)") {
			t.Errorf("%s, service %q:\n%s\n%s", origin, service, out, scope)
		}
	}
}

// Production asks a partner, development a stub of it: the stub is not where
// the setting leads.
func TestAStubIsNotTheService(t *testing.T) {
	set := func(name, file, host string) linkserver.Def {
		return linkserver.Def{Key: boundary.SettingKey(name), Kind: "setting", Name: name, File: file, Line: 9, Via: "deployment", Setting: &linkserver.SettingValue{Host: host, Workload: "web"}}
	}
	const pay = "http:POST /payments"
	reach := func(name string) linkserver.Def {
		return route(boundary.Key("GET", name), "GET /"+name, "page.js", "web", linkserver.Reach{Key: pay, Target: "${" + name + "}", File: "page.js", Line: 5})
	}
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/deploy", Defs: []linkserver.Def{
			set("PARTNER_URL", "k8s/prod/web.yaml", "api.partner.example.com"), set("PARTNER_URL", "k8s/dev/web.yaml", "orders-stub"),
			set("ORDERS_URL", "k8s/prod/web.yaml", "orders.example.com"), set("ORDERS_URL", "k8s/dev/web.yaml", "orders-service")}},
		linkserver.Bundle{Repo: "example.org/web", Defs: []linkserver.Def{reach("PARTNER_URL"), reach("ORDERS_URL")}},
		linkserver.Bundle{Repo: "example.org/orders-stub", Defs: []linkserver.Def{route(pay, "POST /payments", "A.java", "orders-stub")}},
		linkserver.Bundle{Repo: "example.org/orders", Defs: []linkserver.Def{route(pay, "POST /payments", "B.java", "orders-service")}})
	out := traced(t, server, "GET /PARTNER_URL", TraceOptions{Down: true})
	if strings.Contains(out, "service orders-stub") || !strings.Contains(out, "[method and path; it asks api.partner.example.com by PARTNER_URL, set at example.org/deploy:k8s/prod/web.yaml:9]") {
		t.Errorf("a partner:\n%s", out)
	}
	out = traced(t, server, "GET /ORDERS_URL", TraceOptions{Down: true})
	if !strings.Contains(out, "[service orders-service by ORDERS_URL") || strings.Contains(out, "example.org/orders-stub@") {
		t.Errorf("the service from inside and from outside:\n%s", out)
	}
}

// The table in the repository has another host than callers use, or none
// that says anything. The call is still found, in both directions.
func TestGatewayHostReplaced(t *testing.T) {
	const inside, public = "http:GET /items/{}", "http:GET /api/items/{}"
	for host, called := range map[string]string{"localhost": "www.example.com", "gateway.internal": "www.example.com", "shop.example.local": "shop.example.com",
		"dev.example.com": "example.com", "api.example.com": "api-eu.example.com", "": "www.example.com"} {
		name := ""
		if host != "" {
			name = "server_name " + host + ";"
		}
		server := traceServer(t,
			linkserver.Bundle{Repo: "example.org/deploy", Defs: hostRules(t, "nginx.conf", "server { "+name+"\n location /api/ { proxy_pass http://orders:8080/; } }")},
			linkserver.Bundle{Repo: "example.org/web", Defs: []linkserver.Def{route("http:GET /page", "GET /page", "page.js", "web", linkserver.Reach{Key: public, Target: called, File: "page.js", Line: 5})},
				Refs: []linkserver.Site{{Key: public, File: "page.js", Line: 5, Text: "thecall", Via: "fetch", Target: called}}},
			linkserver.Bundle{Repo: "example.org/orders", Defs: []linkserver.Def{route(inside, "GET /items/{id}", "A.java", "orders")}})
		if out := traced(t, server, "GET /page", TraceOptions{Down: true}); !strings.Contains(out, "served by example.org/orders@") {
			t.Errorf("%q asked as %s, down:\n%s", host, called, out)
		}
		h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
		if lines, _, _ := h.routeCallers(context.Background(), server, []servedRoute{{Key: inside, Name: "GET /items/{id}", Handler: "x", Service: "orders"}}); !strings.Contains(strings.Join(lines, "\n"), "thecall") {
			t.Errorf("%q asked as %s, up: %q", host, called, lines)
		}
	}
}

// A path that a more specific rule of every host sends elsewhere does not
// lead to the service of the shorter rule.
func TestGatewayRulesOfEachHost(t *testing.T) {
	const items = "http:GET /api/items/{}"
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/deploy", Defs: hostRules(t, "nginx.conf", `server { server_name a.example.com;
 location /api { proxy_pass http://alpha; }
 location /api/items { proxy_pass http://beta; } }
server { server_name admin.example.com;
 location /api/items { proxy_pass http://beta; } }`)},
		linkserver.Bundle{Repo: "example.org/web", Defs: []linkserver.Def{route("http:GET /page", "GET /page", "page.js", "web", linkserver.Reach{Key: items, File: "page.js", Line: 5})}},
		linkserver.Bundle{Repo: "example.org/alpha", Defs: []linkserver.Def{route(items, "GET /api/items/{id}", "A.java", "alpha")}},
		linkserver.Bundle{Repo: "example.org/beta", Defs: []linkserver.Def{route(items, "GET /api/items/{id}", "B.java", "beta")}})
	if out := traced(t, server, "GET /page", TraceOptions{Down: true}); !strings.Contains(out, "example.org/beta@") || strings.Contains(out, "example.org/alpha@") {
		t.Errorf("%s", out)
	}
}

// Two services serve one path, each for a host of its own, and the gateway
// changes nothing of it: a call to the other's host is not listed.
func TestCallersOfTheSamePathByHost(t *testing.T) {
	const items = "http:GET /items/{}"
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/deploy", Defs: hostRules(t, "nginx.conf", `server { server_name a.example.com; server_name www.a.example.com;
 location / { proxy_pass http://alpha; } }
server { server_name b.example.com;
 location / { proxy_pass http://beta; } }`)},
		linkserver.Bundle{Repo: "example.org/web", Refs: []linkserver.Site{
			{Key: items, File: "page.js", Line: 5, Text: "toAlpha", Via: "fetch", Target: "www.a.example.com"},
			{Key: items, File: "page.js", Line: 6, Text: "toBeta", Via: "fetch", Target: "b.example.com"},
			{Key: items, File: "page.js", Line: 7, Text: "toSome", Via: "fetch", Target: "c.example.net"}}},
		linkserver.Bundle{Repo: "example.org/alpha", Defs: []linkserver.Def{route(items, "GET /items/{id}", "A.java", "alpha")}},
		linkserver.Bundle{Repo: "example.org/beta", Defs: []linkserver.Def{route(items, "GET /items/{id}", "B.java", "beta")}})
	res, err := TraceRoute(context.Background(), server, "GET /items/{id}", TraceOptions{Up: true})
	if err != nil || len(res.Roots) != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	for _, root := range res.Roots {
		var got []string
		for _, c := range root.CalledBy {
			got = append(got, c.Call.Text)
		}
		want := map[string]string{"example.org/alpha": "toAlpha toSome", "example.org/beta": "toBeta toSome"}[root.Repo]
		if strings.Join(got, " ") != want {
			t.Errorf("%s is called by %v, want %s", root.Repo, got, want)
		}
	}
	h := &Handler{Root: checkoutOf(t, "https://example.org/beta.git"), Cfg: &config.Config{WorkspaceServer: server}}
	lines, _, scope := h.routeCallers(context.Background(), server, []servedRoute{{Key: items, Name: "GET /items/{id}", Handler: "x", Service: "beta"}})
	if out := strings.Join(lines, "\n"); strings.Contains(out, "toAlpha") || !strings.Contains(out, "toBeta") || !strings.Contains(out, "toSome") || !strings.Contains(scope, "1 call(s) of the same method and path name another service") {
		t.Errorf("%s\n%s", out, scope)
	}
}

// A canary, a share of the requests or a header sends calls to a second
// service. The callers of both are the same, and a trace goes to both.
func TestGatewaySplitsTraffic(t *testing.T) {
	const items = "http:GET /api/items/{}"
	route1 := "kind: HTTPRoute\nspec:\n  hostnames: [a.example.com]\n  rules:\n"
	istio := "kind: VirtualService\nspec:\n  hosts: [a.example.com]\n  http:\n"
	for name, text := range map[string]string{
		"weight.yml":    "spring:\n  cloud:\n    gateway:\n      routes:\n        - uri: lb://alpha\n          predicates: [\"Path=/api/**\", \"Host=a.example.com\", \"Weight=g, 9\"]\n        - uri: lb://beta\n          predicates: [\"Path=/api/**\", \"Host=a.example.com\", \"Weight=g, 1\"]\n",
		"canary.yaml":   "kind: Ingress\nspec: {rules: [{host: a.example.com, http: {paths: [{path: /api, backend: {service: {name: alpha}}}]}}]}\n---\nkind: Ingress\nmetadata: {annotations: {nginx.ingress.kubernetes.io/canary: \"true\"}}\nspec: {rules: [{host: a.example.com, http: {paths: [{path: /api, backend: {service: {name: beta}}}]}}]}\n",
		"backends.yaml": route1 + "    - matches: [{path: {value: /api}}]\n      backendRefs: [{name: alpha, weight: 9}, {name: beta, weight: 1}]\n",
		"header.yaml":   route1 + "    - matches: [{path: {value: /api/items}, headers: [{name: x, value: y}]}]\n      backendRefs: [{name: beta}]\n    - matches: [{path: {value: /api}}]\n      backendRefs: [{name: alpha}]\n",
		"shares.yaml":   istio + "    - match: [{uri: {prefix: /api}}]\n      route: [{destination: {host: alpha}, weight: 90}, {destination: {host: beta}, weight: 10}]\n",
		"match.yaml":    istio + "    - match: [{uri: {prefix: /api}, headers: {x: {exact: y}}}]\n      route: [{destination: {host: beta}}]\n    - route: [{destination: {host: alpha}}]\n",
		"nginx.conf":    "server { server_name a.example.com;\n location /api {\n if ($http_x_beta) { proxy_pass http://beta; }\n proxy_pass http://alpha; } }",
	} {
		server := traceServer(t,
			linkserver.Bundle{Repo: "example.org/deploy", Defs: hostRules(t, name, text)},
			linkserver.Bundle{Repo: "example.org/web", Defs: []linkserver.Def{route("http:GET /page", "GET /page", "page.js", "web", linkserver.Reach{Key: items, Target: "a.example.com", File: "page.js", Line: 5})},
				Refs: []linkserver.Site{{Key: items, File: "page.js", Line: 5, Text: "thecall", Via: "fetch", Target: "a.example.com"}}},
			linkserver.Bundle{Repo: "example.org/alpha", Defs: []linkserver.Def{route(items, "GET /api/items/{id}", "A.java", "alpha")}},
			linkserver.Bundle{Repo: "example.org/beta", Defs: []linkserver.Def{route(items, "GET /api/items/{id}", "B.java", "beta")}})
		down := traced(t, server, "GET /page", TraceOptions{Down: true})
		for _, to := range []string{"alpha", "beta"} {
			if !strings.Contains(down, ", to service "+to+"]") {
				t.Errorf("%s: a trace does not go to %s\n%s", name, to, down)
			}
			h := &Handler{Root: checkoutOf(t, "https://example.org/"+to+".git"), Cfg: &config.Config{WorkspaceServer: server}}
			lines, _, scope := h.routeCallers(context.Background(), server, []servedRoute{{Key: items, Name: "GET /api/items/{id}", Handler: "x", Service: to}})
			if !strings.Contains(strings.Join(lines, "\n"), "thecall") {
				t.Errorf("%s: %s has lost its caller\n%s", name, to, scope)
			}
		}
	}
}

// A rule for any host in another repository is no sign that the one for a
// host that is replaced when deployed is not meant.
func TestGatewayBesideAnother(t *testing.T) {
	const inside, public = "http:GET /items/{}", "http:GET /api/items/{}"
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/deploy", Defs: hostRules(t, "i.yaml", "kind: Ingress\nmetadata: {annotations: {nginx.ingress.kubernetes.io/rewrite-target: /$1}}\nspec: {rules: [{host: shop.example.local.net, http: {paths: [{path: \"/api/(.*)\", backend: {service: {name: orders}}}]}}]}\n")},
		linkserver.Bundle{Repo: "example.org/other", Defs: hostRules(t, "nginx.conf", "server { server_name localhost; location / { proxy_pass http://intranet:8080/; } }")},
		linkserver.Bundle{Repo: "example.org/web", Refs: []linkserver.Site{{Key: public, File: "page.js", Line: 5, Text: "thecall", Via: "fetch", Target: "shop.example.com"}}},
		linkserver.Bundle{Repo: "example.org/orders", Defs: []linkserver.Def{route(inside, "GET /items/{id}", "A.java", "orders")}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	lines, _, scope := h.routeCallers(context.Background(), server, []servedRoute{{Key: inside, Name: "GET /items/{id}", Handler: "x", Service: "orders"}})
	if !strings.Contains(strings.Join(lines, "\n"), "thecall") {
		t.Errorf("%s\n%s", strings.Join(lines, "\n"), scope)
	}
}

// A table with thousands of rules, asked for thousands of calls.
func TestManyGatewayRules(t *testing.T) {
	const n = 2000
	var defs []linkserver.Def
	for i := range n {
		f := boundary.Forward{From: "/api", To: "/", Rest: true, Target: "orders", Hosts: []string{fmt.Sprintf("h%d.example.com", i)}, File: "i.yaml", Line: i + 1}
		var b linkserver.Bundle
		linkbundle.AddForwards(&b, []boundary.Forward{f}, func(string) []string { return nil })
		defs = append(defs, b.Defs...)
	}
	ways := newGateways(func(key string) linkserver.DefineAnswer {
		var out []linkserver.Def
		for _, d := range defs {
			if d.Key == key {
				out = append(out, d)
			}
		}
		return linkserver.DefineAnswer{Repos: []linkserver.RepoDefs{{Repo: "example.org/deploy", Defs: out}}}
	})
	start := time.Now()
	public := ways.publicRoutes("orders", "http:GET /items/{}")
	var sites []linkserver.Site
	for i := range n {
		sites = append(sites, linkserver.Site{Key: "http:GET /api/items/{}", File: "a.js", Line: i + 1, Target: fmt.Sprintf("h%d.example.com", i)})
	}
	matched := map[string][]routeCall{}
	addGatewayCalls(ways, matched, sites, []servedRoute{{Key: "http:GET /items/{}", Service: "orders"}}, map[string][]passage{"http:GET /items/{}": public})
	if got := len(matched["http:GET /items/{}"]); got != n {
		t.Errorf("%d calls of %d", got, n)
	}
	if d := time.Since(start); d > time.Minute {
		t.Errorf("%s", d)
	} else {
		t.Log(d)
	}
}

// A trace says that a route calls more, and that more routes lead to a call,
// than an upload records.
func TestTraceSaysWhatIsNotRecorded(t *testing.T) {
	const page, out = "http:GET /page", "http:GET /out"
	d := route(page, "GET /page", "page.js", "web", linkserver.Reach{Key: out, Target: "other", File: "page.js", Line: 5})
	d.MoreReaches, d.MoreTables = 7, 3
	site := linkserver.Site{Key: out, File: "page.js", Line: 5, Text: "x", Via: "fetch", Target: "other", Reached: []string{page}, MoreReached: 9}
	far := linkserver.Site{Key: out, File: "job.js", Line: 5, Text: "y", Via: "fetch", Target: "other", MoreReached: -1}
	server := traceServer(t, linkserver.Bundle{Repo: "example.org/web", Defs: []linkserver.Def{d}, Refs: []linkserver.Site{site, far}},
		linkserver.Bundle{Repo: "example.org/other", Defs: []linkserver.Def{route(out, "GET /out", "o.js", "other")}})
	if text := traced(t, server, "GET /page", TraceOptions{Down: true}); !strings.Contains(text, "\n    and 7 more calls, not recorded:") {
		t.Errorf("%s", text)
	}
	if text := traced(t, server, "GET /page", TraceOptions{Down: true, Tables: true}); !strings.Contains(text, "and 7 more calls and 3 more tables, not recorded:") {
		t.Errorf("%s", text)
	}
	if text := traced(t, server, "GET /out", TraceOptions{Up: true}); !strings.Contains(text, "and 9 more routes lead to this call, not recorded:") || !strings.Contains(text, "more routes may lead to this call") {
		t.Errorf("%s", text)
	}
}

func TestContractSaysWhatItLeavesOut(t *testing.T) {
	got := strings.Join(contractLines(linkserver.Def{Request: "A", MoreTypes: 2, Types: []linkserver.DefType{{Name: "A", Fields: []string{"int x"}, More: 7}}}), "\n")
	if want := "  takes A\n  A { int x; and 7 more fields }\n  and 2 more types these name"; got != want {
		t.Errorf("%q", got)
	}
}
