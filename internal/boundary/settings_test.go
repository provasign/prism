package boundary

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

func settingsText(files map[string]string) string {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	read := func(f string) []string {
		if s, ok := files[f]; ok {
			return strings.Split(s, "\n")
		}
		return nil
	}
	var out []string
	for _, x := range Settings(names, read) {
		s := x.Name + " = " + x.Host + x.Path
		if x.alias != "" {
			s += " <- " + x.alias
		}
		out = append(out, fmt.Sprintf("%s [%s] %s:%d", s, x.Workload, x.File, x.Line))
	}
	return strings.Join(out, "\n")
}

func TestSettingsOfDeployments(t *testing.T) {
	got := settingsText(map[string]string{
		"k8s/config.yaml": `apiVersion: v1
kind: ConfigMap
metadata:
  name: addresses
data:
  ORDERS_ADDR: "orders:8080"
  FEATURE_API: "true"
  app.properties: |
    billing.url=http://billing.pay.svc.cluster.local/api
    greeting=hello
---
apiVersion: v1
kind: Secret
metadata:
  name: hidden
stringData:
  PARTNER_URL: http://user:pw@partner.example.com`,
		"k8s/web.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    spec:
      containers:
        - name: web
          envFrom:
            - configMapRef:
                name: addresses
          env:
            - name: USERS_URL
              value: http://users.shop:3000/
            - name: API_TOKEN
              value: orders:8080
            - name: DATABASE_URL
              value: postgres://u:p@db/x
            - name: REDIS_ADDR
              value: redis:6379
            - name: LOG_LEVEL
              value: info`,
		"docker-compose.yml": `services:
  web:
    image: web
    environment:
      - CART_URL=http://user:secret@cart:8080/v1?key=abc
      - DEV_URL=http://localhost:3000
  jobs:
    environment:
      STOCK_HOST: stock`,
		"charts/orders/values.yaml": `replicas: 2
endpoints:
  stock: http://stock:8080
service:
  type: ClusterIP`,
		"charts/orders/templates/deploy.yaml": `kind: Deployment
metadata:
  name: {{ .Release.Name }}
spec:
  template:
    spec:
      containers:
        - env:
            - name: STOCK_URL
              value: {{ .Values.endpoints.stock | quote }}`,
		"src/web/.env": `PORT=8080
export MAIL_API=http://mail-api:${PORT}/
HOST_ONLY=$OTHER`,
		"src/web/Dockerfile": "FROM x\nENV A=1 \\\n    PRICE_HOST=prices \\\n    B=2\nENV TAX_URL http://tax/",
		"orders/src/main/resources/application.yml": `server:
  port: 8080
orders:
  stock-url: ${STOCK_URL:http://localhost:9000}
  tax-url: ${TAX_URL:http://tax:80}/v2`,
		"Shop.Web/appsettings.json": `{ "Services": { "Orders": { "Url": "https://orders-api" } }, "ConnectionStrings": { "Db": "Server=db;Password=x" } }`,
	})
	want := `Services:Orders:Url = orders-api [shop-web] Shop.Web/appsettings.json:1
STOCK_URL = stock [orders] charts/orders/templates/deploy.yaml:9
endpoints.stock = stock [orders] charts/orders/values.yaml:3
CART_URL = cart/v1 [web] docker-compose.yml:5
STOCK_HOST = stock [jobs] docker-compose.yml:9
ORDERS_ADDR = orders [web] k8s/config.yaml:6
billing.url = billing.pay.svc.cluster.local/api [web] k8s/config.yaml:8
USERS_URL = users.shop [web] k8s/web.yaml:14
orders.stock-url =  <- STOCK_URL [orders] orders/src/main/resources/application.yml:4
orders.tax-url = tax/v2 <- TAX_URL [orders] orders/src/main/resources/application.yml:5
MAIL_API = mail-api [web] src/web/.env:2
PRICE_HOST = prices [web] src/web/Dockerfile:3
TAX_URL = tax [web] src/web/Dockerfile:5`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	for _, secret := range []string{"pw", "secret", "key=", "Password", "partner", "postgres", "redis"} {
		if strings.Contains(got, secret) {
			t.Errorf("%q was read out of a deployment's files", secret)
		}
	}
}

func TestAddressOf(t *testing.T) {
	list := []Setting{
		{Name: "API_URL", Host: "orders", Workload: "web"},
		{Name: "API_URL", Host: "billing", Workload: "jobs"},
		{Name: "ORDERS_URL", Host: "orders", Workload: "web"},
		{Name: "ORDERS_URL", Host: "orders.example.com", Workload: "prod"},
		{Name: "STOCK_URL", Host: "stock-blue"}, {Name: "STOCK_URL", Host: "stock-green"},
		{Name: "SHIP_URL", Host: "ship.logistics", Path: "/v2"},
		{Name: "OUT_URL", Host: "api.partner.com"},
		{Name: "OrdersUrl", alias: "ORDERS_URL"},
	}
	find := func(n string) (out []Setting) {
		for _, x := range list {
			if SettingName(x.Name) == n {
				out = append(out, x)
			}
		}
		return
	}
	for _, c := range []struct{ name, caller, want string }{
		{"API_URL", "web", "orders"},
		{"API_URL", "jobs", "billing"},
		{"API_URL", "other", ""}, // two services, and nothing says which
		{"ORDERS_URL", "other", "orders"},
		{"orders.url", "other", "orders"},
		{"VITE_ORDERS_URL", "other", "orders"},
		{"STOCK_URL", "web", ""},
		{"SHIP_URL", "web", "ship/v2"},
		{"OUT_URL", "web", "api.partner.com"},
		{"NOBODY", "web", ""},
	} {
		a, ok := AddressOf(c.name, []string{c.caller}, find)
		if got := a.Target + a.Path; got != c.want || ok != (c.want != "") {
			t.Errorf("%s for %s = %q, want %q", c.name, c.caller, got, c.want)
		}
	}
}

func targets(r Result) string {
	var out []string
	for _, e := range r.Endpoints {
		if e.Role == Calls {
			out = append(out, fmt.Sprintf("%s %s -> %s", e.Method, e.Path, e.Target))
		}
	}
	for _, g := range r.Gaps {
		out = append(out, fmt.Sprintf("gap %d", g.Line))
	}
	return strings.Join(out, "\n")
}

// The address of a call is a setting, in the ways each language reads one.
func TestCallsThroughASetting(t *testing.T) {
	src := map[string]string{
		"py/app.py": `import os, requests
CART = os.getenv('CART_HOST', 'cart')
AUTH = environ['AUTH_URL'] if environ.get('AUTH_URL') not in (None, '') else ''
STOCK = os.getenv("STOCK_URL", "http://localhost:9000/api")
def setup(app):
    app.config["LOGIN_URI"] = 'http://{}/login'.format(os.environ.get('USERS_ADDR'))
    app.config["USER_URI"] = 'http://{}/users'.format(
        os.environ.get('USERS_ADDR'))
def use(app, id, user):
    requests.post(url=app.config["LOGIN_URI"], json={})
    requests.get('{}/{}'.format(app.config["USER_URI"], user))
    requests.delete('http://{cart}:8080/cart/{id}'.format(cart=CART, id=id))
    requests.get(f"{STOCK}/items")
    requests.post(AUTH + "/verify")`,
		"go/main.go": `package main
type cfg struct {
	Billing string ` + "`env:\"BILLING_URL\"`" + `
}
func load(s *svc) { mustMapEnv(&s.shippingAddr, "SHIPPING_ADDR") }
func (s *svc) quote() { http.Post(s.shippingAddr+"/quote", "", nil) }
func (s *svc) bill(c cfg) { http.Get(c.Billing + "/bills") }
func users() {
	base := os.Getenv("USERS_ADDR")
	http.Get(fmt.Sprintf("%s/users/%s", base, id))
}`,
		"rs/src/config.rs": `pub fn load() -> Settings {
    let ai_url = env::var("AI_URL").unwrap_or_else(|_| "http://127.0.0.1:5001".into());
    Settings { ai_url: ai_url.trim_end_matches('/').to_string() }
}`,
		"rs/src/routes/ai.rs": `pub async fn health(data: Data) {
    let url = format!("{}/health", data.settings.ai_url);
    reqwest::get(&url).await;
}`,
	}
	var files []string
	for n := range src {
		files = append(files, n)
	}
	sort.Strings(files)
	fn := func(file, name string, from, to int) Symbol {
		return Symbol{Kind: "function", Name: name, Qualified: name, File: file, Line: from, End: to}
	}
	syms := []Symbol{fn("py/app.py", "<top-level>", 1, 14), fn("py/app.py", "setup", 5, 8), fn("py/app.py", "use", 9, 14),
		fn("go/main.go", "load", 5, 5), fn("go/main.go", "quote", 6, 6), fn("go/main.go", "bill", 7, 7), fn("go/main.go", "users", 8, 11),
		fn("rs/src/config.rs", "load", 1, 4), fn("rs/src/routes/ai.rs", "health", 1, 4)}
	got := targets(Scripts(files, func() []string { return nil }, syms, func(f string) []string { return strings.Split(src[f], "\n") }))
	want := `POST /quote -> ${SHIPPING_ADDR}
GET /bills -> ${BILLING_URL}
GET /users/{} -> ${USERS_ADDR}
POST /login -> ${USERS_ADDR}
GET /users/{} -> ${USERS_ADDR}
DELETE /cart/{} -> cart
GET /api/items -> ${STOCK_URL}
POST /verify -> ${AUTH_URL}
GET /health -> ${AI_URL}`
	if got != want {
		t.Errorf("Go, Python, Rust:\n%s\nwant\n%s", got, want)
	}

	var js jsFixture
	js.file("web/a.ts", `const { CART_URL = '' } = process.env;
const ORDERS = import.meta.env.VITE_ORDERS_URL || "http://localhost:3000/";
fetch(`+"`${CART_URL}/cart`"+`);
fetch(`+"`${ORDERS}orders`"+`);
fetch(`+"`http://${process.env.STOCK_HOST}:8080/stock`"+`);
fetch(process.env['TAX_URL'] + '/tax');
const cfg = await load();
fetch(cfg.billingUrl + "/bills");`)
	js.file("web/config.ts", `export async function load() { return { billingUrl: process.env.BILLING_URL || "http://localhost:4242" }; }`)
	if got, want := targets(js.run()), `GET /cart -> ${CART_URL}
GET /orders -> ${VITE_ORDERS_URL}
GET /stock -> ${STOCK_HOST}
GET /tax -> ${TAX_URL}
GET /bills -> ${BILLING_URL}`; got != want {
		t.Errorf("TypeScript:\n%s\nwant\n%s", got, want)
	}

	var java fixture
	java.add("src/main/java/com/acme/A.java", `package com.acme;
public class A {
    @Value("http://${BALANCES_ADDR}/balances") String balances;
    @Value("${orders.url:http://localhost:80}") private String orders;
    @Value("${tax.url:http://tax-service}/v1") private String tax;
    private final String stock;
    void a(String id) {
        String uri = balances + "/" + id;
        restTemplate.getForObject(uri, X.class); // ref: jvm:org.springframework.web.client#RestTemplate.getForObject
        restTemplate.getForObject(orders + "/orders", X.class); // ref: jvm:org.springframework.web.client#RestTemplate.getForObject
        restTemplate.getForObject(tax + "/rates", X.class); // ref: jvm:org.springframework.web.client#RestTemplate.getForObject
        restTemplate.getForObject(stock + "/stock", X.class); // ref: jvm:org.springframework.web.client#RestTemplate.getForObject
    }
}`)
	if got, want := targets(java.run()), `GET /balances/{} -> ${BALANCES_ADDR}
GET /orders -> ${orders.url}
GET /v1/rates -> tax-service
GET /stock -> ${stock}`; got != want {
		t.Errorf("Java:\n%s\nwant\n%s", got, want)
	}

	var cs csFixture
	cs.file("Web/S.cs", `public class S(HttpClient http, IConfiguration configuration)
{
    public Task A() => http.GetAsync($"{configuration["Services:Orders:Url"]}/orders");
    public Task B() => http.GetAsync(_options.Value.StockUrl + "/stock");
}`, "class S 1 5", "method S.A 3 3", "method S.B 4 4")
	if got, want := targets(cs.run()), `GET /orders -> ${Services:Orders:Url}
GET /stock -> ${StockUrl}`; got != want {
		t.Errorf("C#:\n%s\nwant\n%s", got, want)
	}
}

func TestApplySettings(t *testing.T) {
	call := func(target, path, file string) Endpoint {
		return Endpoint{Role: Calls, Method: "GET", Path: path, Key: Key("GET", path), Target: target, File: file}
	}
	r := Result{Endpoints: []Endpoint{call("${ORDERS_URL}", "/orders", "src/web/a.py"), call("${orders.url}", "/x", "src/web/a.java"),
		call("${far.url}", "/y", "src/web/a.java"), call("${UNKNOWN}", "/z", "a.py"), call("stock", "/s", "a.py")}}
	r.ApplySettings([]Setting{{Name: "ORDERS_URL", Host: "orders", Path: "/v1", Workload: "web", File: "compose.yml", Line: 3},
		{Name: "far.url", alias: "FAR_URL", File: "application.yml", Line: 2}})
	var got []string
	for _, e := range r.Endpoints {
		got = append(got, e.Key[5:]+" "+e.Target+" "+e.Setting+" "+e.SetIn)
	}
	want := "GET /v1/orders orders ORDERS_URL compose.yml:3|GET /v1/x orders orders.url compose.yml:3|GET /y ${FAR_URL}  |GET /z ${UNKNOWN}  |GET /s stock  "
	if strings.Join(got, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
	if len(r.Settings) != 1 {
		t.Fatalf("recorded settings: %+v", r.Settings)
	}
}

// What looks like an address and is none is not uploaded.
func TestWhatIsNoAddress(t *testing.T) {
	for _, x := range [][2]string{
		{"keyVault.secretNames.databaseUrl", "team-orders-db"},
		{"keyVault.secretNames.ordersUrl", "team-orders-url"},
		{"vault.secretName.host", "orders-host"},
		{"databaseUrl", "orders-db:5432"},
		{"virtualservice.gateway", "istio-ingress/public-gateway"},
		{"ingress.gateway", "public-gateway"},
		{"orders.host", "unknown"},
		{"ORDERS_URL", "changeme"},
		{"ORDERS_URL", "your-orders-host"},
		{"ORDERS_URL", "https://unknown"},
		{"orders.url", "http://TBD:8080/orders"},
		{"orders.url", "https://changeme/v1"},
	} {
		if a, ok := address(x[0], x[1]); ok {
			t.Errorf("%s: %s is read as the address %s%s", x[0], x[1], a.Host, a.Path)
		}
	}
	for _, x := range [][2]string{
		{"ORDERS_URL", "http://orders:8080/api"},
		{"ORDERS_HOST", "orders-api"},
		{"ORDERS_ADDR", "orders:8080"},
		{"orders.url", "orders.shop.svc.cluster.local/api"},
	} {
		if _, ok := address(x[0], x[1]); !ok {
			t.Errorf("%s: %s is not read as an address", x[0], x[1])
		}
	}
	files := map[string]string{
		"src/main/resources/batch.properties":      "orders.url=http://orders/v2\nname=batch\nother.host=not-said\n",
		"src/main/resources/messages.properties":   "help.url=http://help\n",
		"src/main/resources/labels_fr.properties":  "help.url=http://help\n",
		"gradle/wrapper/gradle-wrapper.properties": "distributionUrl=https://services.gradle.org/x.zip\n",
	}
	got := settingsText(map[string]string{"src/main/resources/batch.properties": files["src/main/resources/batch.properties"]})
	if got != "orders.url = orders/v2 [] src/main/resources/batch.properties:1" {
		t.Errorf("an application's own file: %s", got)
	}
	for f := range files {
		if read := !toolFile.MatchString(f[strings.LastIndexByte(f, '/')+1:]); read != strings.Contains(f, "batch") {
			t.Errorf("%s is read: %v", f, read)
		}
	}
}
