package boundary

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func forwardsOf(t *testing.T, files map[string]string) (string, []Gap) {
	t.Helper()
	var conf, src []string
	for f := range files {
		if strings.HasSuffix(f, ".java") || strings.HasSuffix(f, ".cs") {
			src = append(src, f)
		} else {
			conf = append(conf, f)
		}
	}
	res := Gateways(conf, src, func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	})
	var out []string
	for _, f := range res.Forwards {
		s := f.From
		if f.Rest {
			s += "/**"
		}
		s += " -> " + f.Target + " " + f.To
		if len(f.Methods) > 0 {
			s += " " + strings.Join(f.Methods, ",")
		}
		out = append(out, fmt.Sprintf("%s :%d", s, f.Line))
	}
	return strings.Join(out, "\n"), res.Gaps
}

func TestGatewayTables(t *testing.T) {
	for _, c := range []struct{ name, file, src, want string }{
		// The rewrite is for /v1 only: /v2 goes on as it is.
		{"spring cloud gateway", "application.yml", `spring:
  cloud:
    gateway:
      server:
        webflux:
          routes:
            - id: customers
              uri: lb://customers-service
              predicates:
                - Path=/api/customer/**
              filters:
                - StripPrefix=2
            - id: orders
              uri: http://orders:8080
              predicates:
                - Path=/v1/orders/**,/v2/orders/**
                - Method=GET,POST
              filters:
                - RewritePath=/v1/orders/?(?<segment>.*), /orders/$\{segment}
            - id: long
              uri: lb://long
              predicates:
                - name: Path
                  args:
                    pattern: /long/{id}
              filters:
                - name: SetPath
                  args: { template: "/items/{id}" }
            - id: fallback
              uri: forward:/fallback
              predicates: [ "Path=/x/**" ]
---
spring:
  config:
    activate:
      on-profile: docker
`, `/api/customer/** -> customers-service / :7
/v1/orders/** -> orders /orders GET,POST :13
/v2/orders/** -> orders /v2/orders GET,POST :13
/long/{} -> long /items/{} :20`},
		{"spring cloud gateway, rewrites", "application.yaml", `spring.cloud.gateway:
  routes:
  - id: a
    uri: lb://a
    predicates:
    - Path=/red/**
    filters:
    - RewritePath=/red/?(?<segment>.*), /$\{segment}
  - id: b
    uri: lb://b
    predicates:
    - Path=/blue/{segment}
    filters:
    - PrefixPath=/internal
  - id: c
    uri: lb://c
    predicates:
    - Path=/api/**
    filters:
    - RewritePath=/api/things(?<rest>/?.*), /things/v2$\{rest}
  - id: d
    uri: lb://d
    predicates:
    - Path=/odd/**
    filters:
    - RewritePath=/odd/(?<a>\d+)/(?<b>.*), /$\{b}/$\{a}
`, `/red/** -> a / :3
/blue/{} -> b /internal/blue/{} :9
/api/things/** -> c /things/v2 :15
/api/** -> c /api :15`},
		{"spring properties", "application.properties", `spring.cloud.gateway.routes[0].id=users
spring.cloud.gateway.routes[0].uri=lb://users
spring.cloud.gateway.routes[0].predicates[0]=Path=/u/**
spring.cloud.gateway.routes[0].filters[0]=StripPrefix=1
`, `/u/** -> users / :1`},
		{"spring code", "Routes.java", `class Routes {
  @Bean RouteLocator routes(RouteLocatorBuilder b) {
    return b.routes()
      .route("orders", r -> r.path("/api/orders/**").and().method(HttpMethod.GET)
          .filters(f -> f.rewritePath("/api/orders/(?<s>.*)", "/orders/${s}")).uri("lb://ORDERS"))
      .route(r -> r.path("/pay/**").filters(f -> f.stripPrefix(1).addRequestHeader("X", "/y")).uri("http://payments:8080"))
      .build();
  }
}`, `/api/orders/** -> ORDERS /orders GET :4
/pay/** -> payments / :6`},
		{"zuul", "gateway.yml", `zuul:
  ignoredServices: '*'
  routes:
    auth-service:
        path: /uaa/**
        url: http://auth-service:5000
        stripPrefix: false
        sensitiveHeaders:

    account-service:
        path: /accounts/**
        serviceId: account-service
    users: /people/**
`, `/uaa/** -> auth-service /uaa :4
/accounts/** -> account-service / :10
/people/** -> users / :13`},
		{"yarp settings", "appsettings.json", `{
  // comments are allowed here
  "ReverseProxy": {
    "Routes": {
      "catalog": {
        "ClusterId": "catalog",
        "Match": { "Path": "/c/{**catch-all}", "Methods": ["GET"] },
        "Transforms": [ { "PathRemovePrefix": "/c" }, { "PathPrefix": "/api/catalog" } ]
      },
      "pic": {
        "ClusterId": "catalog",
        "Match": { "Path": "/pics/{id}" },
        "Transforms": [ { "PathPattern": "/api/items/{id}/pic" }, ]
      }
    },
    "Clusters": { "catalog": { "Destinations": { "d1": { "Address": "http://catalog-api/" } } } }
  }
}`, `/c/** -> catalog-api /api/catalog GET :5
/pics/{} -> catalog-api /api/items/{}/pic :10`},
		{"yarp code", "Program.cs", `var catalogApi = builder.AddProject<Projects.Catalog_API>("catalog-api");
using Yarp.ReverseProxy;
app.MapForwarder("/product-images/{id}", "https+http://catalog-api", "/api/catalog/items/{id}/pic");
var cluster = yarp.AddCluster(catalogApi);
yarp.AddRoute("/catalog-api/api/items/{id?}", cluster)
    .WithMatchRouteQueryParameter([ new() { Name = "v" } ])
    .WithTransformPathRemovePrefix("/catalog-api");
yarp.AddRoute("/api/orders/{*any}", unknownApi.GetEndpoint("http"));
builder.AddProject<X>("y");`, `/product-images/{} -> catalog-api /api/catalog/items/{}/pic :3
/catalog-api/api/items/{} -> catalog-api /api/items/{} :5`},
		{"ocelot", "ocelot.json", `{ "Routes": [
  { "UpstreamPathTemplate": "/orders/{everything}", "DownstreamPathTemplate": "/api/orders/{everything}",
    "DownstreamHostAndPorts": [ { "Host": "ordering", "Port": 80 } ], "UpstreamHttpMethod": [ "Get", "Post" ] },
  { "UpstreamPathTemplate": "/basket/{id}", "DownstreamPathTemplate": "/api/v1/basket/{id}", "ServiceName": "basket" }
] }`, `/orders/** -> ordering /api/orders GET,POST :2
/basket/{} -> basket /api/v1/basket/{} :4`},
		{"ingress", "ingress.yaml", `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: {{ .Values.name }}
  annotations:
    nginx.ingress.kubernetes.io/rewrite-target: /$2
spec:
  rules:
    {{- if .Values.host }}
    - host: x.example.com
      http:
        paths:
          - path: /orders(/|$)(.*)
            pathType: ImplementationSpecific
            backend:
              service:
                name: orders
                port: { number: 80 }
          - path: /plain
            pathType: Prefix
            backend: { service: { name: plain } }
    {{- end }}
---
kind: Ingress
metadata:
  annotations: { appgw.ingress.kubernetes.io/backend-path-prefix: "/" }
spec:
  rules:
  - http:
      paths:
      - path: /pay/*
        backend: { serviceName: payments, servicePort: 80 }
`, `/orders/** -> orders / :13
/plain/** -> plain /plain :19
/pay/** -> payments / :31`},
		{"gateway api and istio", "routes.yaml", `kind: HTTPRoute
spec:
  rules:
  - matches:
    - path: { type: PathPrefix, value: /shop }
      method: GET
    filters:
    - type: URLRewrite
      urlRewrite:
        path: { type: ReplacePrefixMatch, replacePrefixMatch: / }
    backendRefs:
    - name: shop
      port: 80
---
kind: VirtualService
spec:
  http:
  - match:
    - uri:
        prefix: /reviews/
    rewrite:
      uri: /v1/reviews/
    route:
    - destination:
        host: reviews.prod.svc.cluster.local
`, `/shop/** -> shop / GET :5
/reviews/** -> reviews.prod.svc.cluster.local /v1/reviews :19`},
		{"nginx", "nginx.conf", `upstream orders_up { server orders:8080; }
server {
  location /api/orders/ { proxy_pass http://orders_up/orders/; }
  location /users { proxy_pass http://users:3000; }  # passes the path on
  location /old/ { rewrite ^/old/(.*)$ /$1 break; proxy_pass http://legacy; }
  location ~ \.php$ { proxy_pass http://php; }
  location /api/users { rewrite ^/api/users$ / break; rewrite ^/api/users(/.*)$ $1 break; proxy_pass http://users:3000; }
  location ~ ^/api/item/(?<id>\w+) { proxy_pass http://items:3000/item/$id; }
  location = /ping { proxy_pass http://health/status; }
  location / { root /usr/share/nginx/html; }
}`, `/api/orders/** -> orders /orders :3
/users/** -> users /users :4
/old/** -> legacy / :5
/api/users/** -> users / :7
/api/item/{} -> items /item/{} :8
/ping -> health /status :9`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, gaps := forwardsOf(t, map[string]string{c.file: c.src})
			if got != c.want {
				t.Fatalf("rules:\n%s\nwant:\n%s\ngaps %v", got, c.want, gaps)
			}
		})
	}
}

func TestForwardBothWays(t *testing.T) {
	for _, c := range []struct {
		f              Forward
		public, inside string
	}{
		{Forward{From: "/api/customer", To: "/", Rest: true}, "/api/customer/owners/{}", "/owners/{}"},
		{Forward{From: "/api/customer", To: "/", Rest: true}, "/api/customer", "/"},
		{Forward{From: "/pics/{}", To: "/api/items/{}/pic"}, "/pics/{}", "/api/items/{}/pic"},
		{Forward{From: "/{}/orders", To: "/orders", Rest: true}, "/{}/orders/{}", "/orders/{}"},
	} {
		if got, ok := c.f.Inside(c.public); !ok || got != c.inside {
			t.Errorf("%+v Inside(%s) = %q, %v", c.f, c.public, got, ok)
		}
		if got, ok := c.f.Public(c.inside); !ok || got != c.public {
			t.Errorf("%+v Public(%s) = %q, %v", c.f, c.inside, got, ok)
		}
	}
	f := Forward{From: "/api/order", To: "/", Rest: true}
	if p, ok := f.Inside("/api/orders/1"); ok {
		t.Errorf("/api/order took /api/orders/1 as %q: a prefix ends at a segment", p)
	}
	if p, ok := (Forward{From: "/ping", To: "/status"}).Inside("/ping/x"); ok {
		t.Errorf("a rule for one path took a longer one: %q", p)
	}
	if got := strings.Join(GatewayKeysFor("/api/customer/{}/x"), " "); got != "httpgw:/api/customer httpgw:/api httpgw:/" {
		t.Errorf("keys %s", got)
	}
}

// Unreadable input is skipped, never a panic or a loop.
func TestConfigReadersOnBrokenInput(t *testing.T) {
	for _, s := range []string{"", ":", "- ", "-", "a: [", "a: {b", "{", "[[[[", "\"", "a:\n  - \n b: |", "{\"a\":", "'a", "- - - a: b", "a: \"x", "\xef\xbb\xbf{}", "{,,}", "]]", "a: &x\n  <<: *y", "a:\n\t- b: c\n   d"} {
		readYAML(strings.Split(s, "\n"))
		readJSON(strings.Split(s, "\n"))
		readProperties(strings.Split(s, "\n"))
		forwardsOf(t, map[string]string{"a.yml": s + "\nproxy_pass", "b.json": s, "nginx.conf": "location / {" + s + "proxy_pass http://x"})
	}
}

// TestGatewaysOf prints the rules of a checkout: PRISM_GATEWAY_DIR=<dir>.
func TestGatewaysOf(t *testing.T) {
	root := os.Getenv("PRISM_GATEWAY_DIR")
	if root == "" {
		t.Skip("set PRISM_GATEWAY_DIR")
	}
	res := Gateways(GatewayFiles(OpenCheckout(root)), OpenCheckout(root).Files(".java", ".cs"), func(f string) []string {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return nil
		}
		return strings.Split(string(b), "\n")
	})
	for _, f := range res.Forwards {
		t.Logf("%s rest=%v -> %s %s %v [%s] %s:%d", f.From, f.Rest, f.Target, f.To, f.Methods, f.Via, f.File, f.Line)
	}
	for _, g := range res.Gaps {
		t.Logf("gap %+v", g)
	}
}

// A configuration repository holds each service's settings in a file of
// its name. A service's own application.yml is read with the service.
func TestBasePathOfAnotherService(t *testing.T) {
	yml := "server:\n  servlet:\n    context-path: %s\n  port: 6000\n"
	got, gaps := forwardsOf(t, map[string]string{
		"shared/account-service.yml":         fmt.Sprintf(yml, "/accounts/"),
		"shared/application.yml":             fmt.Sprintf(yml, "/all"),
		"shared/application-prod.yml":        fmt.Sprintf(yml, "/all"),
		"shared/root-service.yml":            fmt.Sprintf(yml, "/"),
		"shared/set-elsewhere.yml":           fmt.Sprintf(yml, "${BASE}"),
		"shared/ledger-service.properties":   "server.servlet.context-path=/ledger",
		"src/main/resources/bootstrap.yml":   fmt.Sprintf(yml, "/own"),
		"shared/reactive-service.properties": "spring.webflux.base-path=/live",
	})
	// The filter before the reader lets such a file through.
	root := t.TempDir()
	for f, text := range map[string]string{"shared/account-service.yml": fmt.Sprintf(yml, "/accounts"), "shared/plain.yml": "server:\n  port: 1\n"} {
		if err := os.MkdirAll(filepath.Join(root, "shared"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, f), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if files := GatewayFiles(OpenCheckout(root)); len(files) != 1 || files[0] != "shared/account-service.yml" {
		t.Fatalf("files read: %v", files)
	}
	if want := "/accounts/** -> account-service / :3\n/ledger/** -> ledger-service / :1\n/live/** -> reactive-service / :1"; got != want || len(gaps) != 0 {
		t.Fatalf("got\n%s\nwant\n%s\n%v", got, want, gaps)
	}
}
