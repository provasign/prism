package boundary

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVariablesWithAPattern(t *testing.T) {
	for path, want := range map[string]string{
		"/a/{id}":                       "/a/{}",
		"/a/{id?}":                      "/a/{}",
		"/a/{id:[0-9]{4}}/x":            "/a/{}/x",
		"/a/{id:[^/]+}/x":               "/a/{}/x",
		`/a/{id:\}}/x`:                  "/a/{}/x",
		"/files/{path:.*}":              "/files/{}",
		"/files/{*path}":                "/files/{}",
		"/files/*path":                  "/files/{}",
		"/files/**":                     "/files/{}",
		`/a/:id(\d+)/x`:                 "/a/{}/x",
		"/a/:id([0-9]{4})":              "/a/{}",
		"/a/:id{[0-9]+}/x":              "/a/{}/x",
		"/a/:id<int>/x":                 "/a/{}/x",
		"/a/:id?/x":                     "/a/{}/x",
		"/a/:rest*":                     "/a/{}",
		"/a/:from-:to":                  "/a/{}-{}",
		"/a/<int:id>/x":                 "/a/{}/x",
		`/a/<regex("[a-z]{2}/x"):id>/x`: "/a/{}/x",
		"/a/${enc(id)}/x?y=${z}":        "/a/{}/x",
		"/a/${f({a:1})}/x":              "/a/{}/x",
		"/a?at=12:30":                   "/a",
		"/a/{open/x":                    "/a/{open/x",
		"/a/$ref/x":                     "/a/$ref/x",
		"/a/$":                          "/a/$",
		"/a/:":                          "/a/:",
	} {
		if got := NormalPath(path); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

// Every table that can say which host a rule is for.
func TestHostsOfGatewayRules(t *testing.T) {
	for name, tc := range map[string]struct{ file, text, want string }{
		"ingress": {"i.yaml", `kind: Ingress
spec:
  rules:
    - host: A.example.com
      http: {paths: [{path: /api, backend: {service: {name: alpha}}}]}
    - host: "*.b.example.com"
      http: {paths: [{path: /api, backend: {service: {name: beta}}}]}
    - host: "{{ .Values.host }}"
      http: {paths: [{path: /api, backend: {service: {name: gamma}}}]}
    - http: {paths: [{path: /api, backend: {service: {name: delta}}}]}
`, "alpha a.example.com|beta *.b.example.com|gamma |delta "},
		"one rule for each environment": {"i.yaml", `kind: Ingress
spec:
  rules:
    - host: a.example.com
      http: {paths: [{path: /api, backend: {service: {name: alpha}}}]}
    - host: a-uat.example.com
      http: {paths: [{path: /api, backend: {service: {name: alpha}}}]}
`, "alpha a-uat.example.com,a.example.com"},
		"gateway api": {"r.yaml", `kind: HTTPRoute
spec:
  hostnames: [a.example.com, b.example.com]
  rules:
    - matches: [{path: {type: PathPrefix, value: /api}}]
      backendRefs: [{name: alpha}]
`, "alpha a.example.com,b.example.com"},
		"istio": {"v.yaml", `kind: VirtualService
spec:
  hosts: ["a.example.com", "*"]
  http:
    - match: [{uri: {prefix: /api}}]
      route: [{destination: {host: alpha}}]
`, "alpha "},
		"istio inside the mesh": {"v.yaml", `kind: VirtualService
spec:
  hosts: [reviews]
  http:
    - match: [{uri: {prefix: /api}}]
      route: [{destination: {host: alpha}}]
`, "alpha reviews"},
		"spring": {"application.yml", `spring:
  cloud:
    gateway:
      routes:
        - uri: lb://alpha
          predicates: ["Path=/api/**", "Host=**.example.com,b.example.net"]
        - uri: lb://beta
          predicates: ["Path=/api/**", "Host={sub}.example.org"]
`, "alpha *.example.com,b.example.net,example.com|beta "},
		"yarp": {"appsettings.json", `{"ReverseProxy": {"Routes": {"r": {"ClusterId": "c", "Match": {"Path": "/api/{**rest}", "Hosts": ["a.example.com:8443"]}}},
 "Clusters": {"c": {"Destinations": {"d": {"Address": "http://alpha/"}}}}}}`, "alpha a.example.com"},
		"ocelot": {"ocelot.json", `{"Routes": [{"UpstreamPathTemplate": "/api/{everything}", "DownstreamPathTemplate": "/api/{everything}", "UpstreamHost": "a.example.com", "ServiceName": "alpha"}]}`, "alpha a.example.com"},
		"nginx": {"nginx.conf", `http {
  server {
    server_name a.example.com .example.org;
    location /api { proxy_pass http://alpha; }
  }
  server {
    server_name _;
    location /api { proxy_pass http://beta; }
  }
  server {
    location /api { proxy_pass http://gamma; }
  }
}`, "alpha *.example.org,a.example.com,example.org|beta |gamma "},
		"nginx, a brace in a text": {"nginx.conf", "server { server_name a.example.com; add_header X '{'; add_header Y \"it's }\";\n location /api { proxy_pass http://alpha; } }\nserver { server_name b.example.com;\n location /api { proxy_pass http://beta; } }", "alpha a.example.com|beta b.example.com"},
	} {
		res := Gateways([]string{tc.file}, nil, func(string) []string { return strings.Split(tc.text, "\n") })
		var got []string
		for _, f := range res.Forwards {
			got = append(got, f.Target+" "+strings.Join(f.Hosts, ","))
		}
		if s := strings.Join(got, "|"); s != tc.want {
			t.Errorf("%s: %q, want %q (gaps %v)", name, s, tc.want, res.Gaps)
		}
	}
	code := `RouteLocator routes(RouteLocatorBuilder b) {
  return b.routes().route("a", r -> r.host("a.example.com").and().path("/api/**").uri("lb://alpha")).build();
}`
	res := Gateways(nil, []string{"Gw.java"}, func(string) []string { return strings.Split(code, "\n") })
	if len(res.Forwards) != 1 || strings.Join(res.Forwards[0].Hosts, ",") != "a.example.com" {
		t.Errorf("in code: %+v", res)
	}
}

func TestRuleForHost(t *testing.T) {
	rule := func(hosts ...string) Forward { return Forward{Hosts: hosts} }
	for _, tc := range []struct {
		f    Forward
		host string
		want int
	}{
		{rule(), "a.example.com", 1}, {rule(), "", 1},
		{rule("a.example.com"), "A.example.com", 4},
		{rule("*.example.com"), "a.example.com", 3}, {rule("*.example.com"), "example.com", 0}, {rule("*.example.com"), "badexample.com", 0},
		{rule("a.example.com"), "a-uat.example.com", 2},
		{rule("a.example.com"), "b.example.com", 0}, {rule("localhost"), "b.example.com", 1}, {rule("a.example.com", "*.example.com"), "a.example.com", 4},
		{rule("a.example.com"), "", 1}, {rule("a.example.com"), "${API_URL}", 1}, {rule("a.example.com"), "gateway", 1},
		{rule("reviews"), "reviews", 4},
	} {
		if got := AsHost(tc.host).Fits(tc.f.RuleHosts()); got != tc.want {
			t.Errorf("%v for %q: %d, want %d", tc.f.Hosts, tc.host, got, tc.want)
		}
	}
}

// The filters all routes have run between the route's own.
func TestDefaultFilters(t *testing.T) {
	text := `spring:
  cloud:
    gateway:
      default-filters: ["StripPrefix=1", "AddRequestHeader=a, b"]
      routes:
        - uri: lb://orders
          predicates: ["Path=/api/orders/**"]
        - uri: lb://pets
          predicates: ["Path=/api/pets/**"]
          filters: ["PrefixPath=/v1"]
`
	res := Gateways([]string{"application.yml"}, nil, func(string) []string { return strings.Split(text, "\n") })
	if len(res.Forwards) != 2 || res.Forwards[0].To != "/orders" || res.Forwards[1].To != "/v1/pets" {
		t.Errorf("%+v", res.Forwards)
	}
}

// The first filter for all routes runs before the route's first, and the
// second after it.
func TestDefaultFiltersInTurn(t *testing.T) {
	for text, want := range map[string]string{
		"default-filters: [\"AddRequestHeader=a, b\", \"PrefixPath=/outer\"]\n      routes:\n        - uri: lb://a\n          predicates: [\"Path=/x/**\"]\n          filters: [\"PrefixPath=/inner\"]": "/x -> /outer/inner/x",
		"default-filters: [\"PrefixPath=/first\", \"AddRequestHeader=a, b\"]\n      routes:\n        - uri: lb://a\n          predicates: [\"Path=/x/**\"]\n          filters: [\"PrefixPath=/last\"]":  "/x -> /last/first/x",
		"default-filters: [\"RewritePath=/api/(?<seg>.*), /$\\{seg}\"]\n      routes:\n        - uri: lb://a\n          predicates: [\"Path=/**\"]":                                                     "/api -> /, / -> /",
	} {
		res := Gateways([]string{"application.yml"}, nil, func(string) []string {
			return strings.Split("spring:\n  cloud:\n    gateway:\n      "+text, "\n")
		})
		var got []string
		for _, f := range res.Forwards {
			got = append(got, f.From+" -> "+f.To)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%s\n%v, want %s %v", text, got, want, res.Gaps)
		}
	}
}

// Rules that are one but for their hosts are one for all of them, and for
// any host when one of them is.
func TestHostsOfOneRule(t *testing.T) {
	g := &gatewayScan{seen: map[string]int{}}
	add := func(target string, hosts ...string) {
		f := Forward{From: "/x", To: "/x", Target: target}
		f.forHosts(hosts...)
		g.add(f)
	}
	add("a", "one.example.com")
	add("a", "two.example.com")
	add("b", "one.example.com")
	add("b")
	add("b", "two.example.com")
	many := make([]string, MaxHosts+1)
	for i := range many {
		many[i] = strings.Repeat("x", i+1) + ".example.com"
	}
	add("c", many...)
	if len(g.out) != 3 || len(g.out[0].Hosts) != 2 || g.out[1].Hosts != nil || g.out[2].Hosts != nil {
		t.Errorf("%+v", g.out)
	}
}

// Which of a setting's addresses counts when one may be a stub.
func TestStubsAmongAddresses(t *testing.T) {
	for _, tc := range []struct{ setting, prod, dev, want string }{
		{"PARTNER_URL", "api.partner.example.com", "orders-stub", "api.partner.example.com"},
		{"PARTNER_URL", "partner-service", "wiremock", "partner-service"},
		{"ORDER_API_URL", "order.example.com", "orders-service", "orders-service"},
		{"ORDERS_URL", "orders.example.com", "shop-orders", "shop-orders"},
		{"ORDERS_URL", "orders.example.com", "orders-v2", "orders-v2"},
		{"BACKEND_URL", "api.example.com", "order-service", "order-service"},
		{"MOCK_EXAM_URL", "exams.example.com", "mock-exam", "mock-exam"},
		{"EXAM_URL", "mock-exam.example.com", "mock-exam", "mock-exam"},
		{"PARTNER_URL", "partner-mock", "", "partner-mock"},
		{"PRICING_URL", "pricing.example.com", "pricing-simulator", "pricing-simulator"},
		{"EXAMS_URL", "exams.example.com", "mock-exams", "mock-exams"},
	} {
		list := []Setting{{Name: tc.setting, Host: tc.prod, File: "k8s/prod/web.yaml"}}
		if tc.dev != "" {
			list = append(list, Setting{Name: tc.setting, Host: tc.dev, File: "k8s/dev/web.yaml"})
		}
		a, ok := AddressOf(tc.setting, nil, func(string) []Setting { return list })
		if !ok || a.Target != tc.want {
			t.Errorf("%s, %s or %s: %q %v, want %s", tc.setting, tc.prod, tc.dev, a.Target, ok, tc.want)
		}
	}
}

// Configurations and paths with marks that nothing closes.
func TestGatewaysInTime(t *testing.T) {
	const n = 1 << 20
	for name, tc := range map[string]struct{ file, text string }{
		"servers":   {"nginx.conf", strings.Repeat("server{\n", n/8) + "location / { proxy_pass http://a; }"},
		"locations": {"nginx.conf", "server {\n" + strings.Repeat("location /a { proxy_pass http://a;\n", n/35)},
		"both":      {"nginx.conf", strings.Repeat("server { server_name a.b; location /a { proxy_pass http://a; } }\n", n/65)},
		"names":     {"nginx.conf", "server { server_name " + manyNames(n/16) + ";" + strings.Repeat("location /a { proxy_pass http://a; }\n", n/70) + "}"},
		"a path":    {"i.yaml", "kind: Ingress\nspec:\n  rules:\n    - http: {paths: [{path: \"/" + strings.Repeat("{", n) + "\", backend: {service: {name: a}}}]}\n"},
	} {
		start := time.Now()
		Gateways([]string{tc.file}, nil, func(string) []string { return strings.Split(tc.text, "\n") })
		if d := time.Since(start); d > 60*time.Second {
			t.Errorf("%s: %s for 1 MB", name, d)
		} else {
			t.Logf("%s: %s", name, d)
		}
	}
	for _, unit := range []string{"{", "<", ":a(", "${", ":", "*"} {
		start := time.Now()
		NormalPath(strings.Repeat(unit, n/len(unit)))
		if d := time.Since(start); d > 60*time.Second {
			t.Errorf("a path of %s: %s", unit, d)
		} else {
			t.Logf("a path of %s: %s", unit, d)
		}
	}
}

func manyNames(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("h" + strconv.Itoa(i) + ".example.com ")
	}
	return b.String()
}
