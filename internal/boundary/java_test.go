package boundary

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// fixture turns Java source into the symbols and references an index of it
// would hold: enough of a parser for these tests, which are about what the
// extractor does with them. A line ending in "// ref: <key>" declares a
// compiler-resolved reference on that line.
type fixture struct {
	files map[string][]string
	syms  []Symbol
	refs  []Ref
}

var (
	fxType   = regexp.MustCompile(`^\s*(?:public\s+|abstract\s+|final\s+)*(class|interface)\s+(\w+)`)
	fxMethod = regexp.MustCompile(`^\s+(?:public\s+|private\s+|protected\s+|static\s+|default\s+)*[\w<>\[\], .?]+\s+(\w+)\s*\([^;{]*\)\s*(?:throws [\w, ]+)?\s*[;{]`)
	fxAnnot  = regexp.MustCompile(`^\s*@(.+)$`)
	fxRef    = regexp.MustCompile(`//\s*ref:\s*(\S+)\s*$`)
)

func (f *fixture) add(file, src string) {
	if f.files == nil {
		f.files = map[string][]string{}
	}
	lines := strings.Split(src, "\n")
	f.files[file] = lines
	var pending []string
	typ, method := "", ""
	first := 0 // line of the first pending annotation: where the symbol's span starts
	for i, line := range lines {
		n := i + 1
		if m := fxAnnot.FindStringSubmatch(line); m != nil {
			if len(pending) == 0 {
				first = n
			}
			pending = append(pending, strings.TrimSpace(m[1]))
			continue
		}
		start := n
		if len(pending) > 0 {
			start = first
		}
		if m := fxType.FindStringSubmatch(line); m != nil {
			typ, method = m[2], ""
			f.syms = append(f.syms, Symbol{Kind: m[1], Name: typ, Qualified: typ, File: file, Line: start, End: len(lines), Annotations: pending, Key: "jvm:com.acme#" + typ})
			pending = nil
			continue
		}
		if m := fxMethod.FindStringSubmatch(line); m != nil && typ != "" && !strings.Contains(line, " new ") && !strings.Contains(line, "=") {
			method = typ + "." + m[1]
			f.syms = append(f.syms, Symbol{Kind: "method", Name: m[1], Qualified: method, Parent: typ, File: file, Line: start, End: n,
				Annotations: pending, Key: "jvm:com.acme#" + method})
			pending = nil
		}
		if m := fxRef.FindStringSubmatch(line); m != nil {
			f.refs = append(f.refs, Ref{Key: m[1], File: file, From: method, Line: n})
		}
	}
	// A method goes on to the next one.
	next := len(lines) + 1
	for i := len(f.syms) - 1; i >= 0 && f.syms[i].File == file; i-- {
		if s := &f.syms[i]; s.Kind == "method" {
			s.End = max(s.Line, next-1)
		}
		next = f.syms[i].Line
	}
}

func (f *fixture) run() Result {
	return Java(f.syms, f.refs, func(file string) []string { return f.files[file] })
}

// show prints endpoints one per line, for comparison.
func show(r Result) string {
	var b strings.Builder
	for _, e := range r.Endpoints {
		fmt.Fprintf(&b, "%s %s | %s | target=%s | %s | %s:%d %s\n", e.Role, e.Key, e.Path, e.Target, e.Framework, e.File, e.Line, e.From)
	}
	for _, g := range r.Gaps {
		fmt.Fprintf(&b, "gap %s:%d %s\n", g.File, g.Line, g.Why)
	}
	return b.String()
}

func check(t *testing.T, got Result, want string) {
	t.Helper()
	w := strings.TrimSpace(strings.ReplaceAll(want, "\t", "")) + "\n"
	if g := show(got); g != w {
		t.Fatalf("got:\n%s\nwant:\n%s", g, w)
	}
}

func TestSpringControllerRoutes(t *testing.T) {
	var f fixture
	f.add("OrderController.java", `package com.acme.orders;
@RestController
@RequestMapping("/api/orders")
public class OrderController {
    private static final String BY_ID = "/{id}";
    static final String ITEMS = BY_ID + "/items";

    @GetMapping(BY_ID)
    public Order get(@PathVariable String id) { return null; }

    @PostMapping(path = "/bulk", consumes = "application/json")
    public void bulk(@RequestBody List<Order> orders) {}

    @RequestMapping(value = {"/search", "/find"}, method = {RequestMethod.GET, RequestMethod.POST})
    public List<Order> search(String q) { return null; }

    @RequestMapping("/any")
    public void any() {}

    @DeleteMapping
    public void clear() {}

    @GetMapping(Routes.EXPORT)
    public void export() {}

    @PutMapping(BY_ID + "/status")
    public void status(String id) {}

    public void helper() {}
}`)
	check(t, f.run(), `
	serves http:GET /api/orders/{} | /api/orders/{id} | target= | spring-mvc | OrderController.java:8 OrderController.get
	serves http:POST /api/orders/bulk | /api/orders/bulk | target= | spring-mvc | OrderController.java:11 OrderController.bulk
	serves http:GET /api/orders/find | /api/orders/find | target= | spring-mvc | OrderController.java:14 OrderController.search
	serves http:GET /api/orders/search | /api/orders/search | target= | spring-mvc | OrderController.java:14 OrderController.search
	serves http:POST /api/orders/find | /api/orders/find | target= | spring-mvc | OrderController.java:14 OrderController.search
	serves http:POST /api/orders/search | /api/orders/search | target= | spring-mvc | OrderController.java:14 OrderController.search
	serves http:* /api/orders/any | /api/orders/any | target= | spring-mvc | OrderController.java:17 OrderController.any
	serves http:DELETE /api/orders | /api/orders | target= | spring-mvc | OrderController.java:20 OrderController.clear
	serves http:PUT /api/orders/{}/status | /api/orders/{id}/status | target= | spring-mvc | OrderController.java:26 OrderController.status
	gap OrderController.java:23 the path of OrderController.export is not a literal or a constant of this file`)
	// The handler's own key travels with the route.
	if e := f.run().Endpoints[0]; e.Symbol != "jvm:com.acme#OrderController.get" {
		t.Fatalf("symbol of the first route: %q", e.Symbol)
	}
}

func TestFeignAndHttpInterfaceClients(t *testing.T) {
	var f fixture
	f.add("Clients.java", `package com.acme.orders;
@FeignClient(name = "accounts", url = "${accounts.url}", path = "/api")
interface AccountsClient {
    @GetMapping("/accounts/{accountId}")
    Account account(@PathVariable("accountId") String id);

    @RequestMapping(method = RequestMethod.POST, value = "/accounts")
    Account create(Account a);
}

@FeignClient("ledger")
interface LedgerClient {
    @DeleteMapping("/entries/{id}")
    void remove(String id);
}

@HttpExchange("/billing")
interface BillingClient {
    @GetExchange("/invoices/{id}")
    Invoice invoice(String id);
}

@HttpExchange(url = "https://tax.internal:8443/v2")
interface TaxClient {
    @PostExchange("/quotes")
    Quote quote(Order o);
}`)
	check(t, f.run(), `
	calls http:GET /api/accounts/{} | /api/accounts/{accountId} | target=accounts | feign | Clients.java:4 AccountsClient.account
	calls http:POST /api/accounts | /api/accounts | target=accounts | feign | Clients.java:7 AccountsClient.create
	calls http:DELETE /entries/{} | /entries/{id} | target=ledger | feign | Clients.java:13 LedgerClient.remove
	calls http:GET /billing/invoices/{} | /billing/invoices/{id} | target= | spring-http-interface | Clients.java:19 BillingClient.invoice
	calls http:POST /v2/quotes | /v2/quotes | target=tax.internal | spring-http-interface | Clients.java:25 TaxClient.quote`)
}

func TestJaxRsResources(t *testing.T) {
	var f fixture
	f.add("OrderResource.java", `package com.acme.orders;
@Path("/orders")
public class OrderResource {
    @GET
    public List<Order> list() { return null; }

    @GET
    @Path("{id}")
    public Order get(@PathParam("id") String id) { return null; }

    @POST
    @Path("/{id}/cancel")
    public void cancel(String id) {}

    @Deprecated
    public void old() {}
}

public class NotAResource {
    @GET
    public String cached() { return null; }
}`)
	check(t, f.run(), `
	serves http:GET /orders | /orders | target= | jax-rs | OrderResource.java:4 OrderResource.list
	serves http:GET /orders/{} | /orders/{id} | target= | jax-rs | OrderResource.java:8 OrderResource.get
	serves http:POST /orders/{}/cancel | /orders/{id}/cancel | target= | jax-rs | OrderResource.java:12 OrderResource.cancel`)
}

func TestRestTemplateAndWebClientCalls(t *testing.T) {
	var f fixture
	f.add("Calls.java", `package com.acme.orders;
public class Calls {
    private static final String ACCOUNTS = "http://accounts/api/accounts/{id}";
    private final WebClient web = WebClient.create("http://billing:8080");

    public String a(String id) {
        return rest.getForObject(ACCOUNTS, String.class, id); // ref: jvm:org.springframework.web.client#RestTemplate.getForObject
    }
    public String b(String body) {
        return rest.postForObject("http://ledger/api/entries?dry=1", body, String.class); // ref: jvm:org.springframework.web.client#RestTemplate.postForObject
    }
    public void c(String id) {
        rest.exchange(baseUrl + "/orders/" + id + "/status", HttpMethod.PUT, null, Void.class); // ref: jvm:org.springframework.web.client#RestTemplate.exchange
    }
    public void d(String url) {
        rest.delete(url); // ref: jvm:org.springframework.web.client#RestTemplate.delete
    }
    public String e(String id) {
        return web.get() // ref: jvm:org.springframework.web.reactive.function.client#WebClient.get
            .uri("/invoices/{id}", id) // ref: jvm:org.springframework.web.reactive.function.client#WebClient.UriSpec.uri
            .retrieve().bodyToMono(String.class).block();
    }
    public void f(Invoice i) {
        web.post().uri("/invoices").bodyValue(i).retrieve(); // ref: jvm:org.springframework.web.reactive.function.client#WebClient.UriSpec.uri
    }
    public void g() {
        rest.getForObject("${inventory.url}/stock/" + sku, Stock.class); // ref: jvm:org.springframework.web.client#RestTemplate.getForObject
    }
    public void h() {
        log.info("unrelated"); // ref: jvm:org.slf4j#Logger.info
    }
}`)
	check(t, f.run(), `
	calls http:GET /api/accounts/{} | /api/accounts/{id} | target=accounts | resttemplate | Calls.java:7 Calls.a
	calls http:POST /api/entries | /api/entries?dry=1 | target=ledger | resttemplate | Calls.java:10 Calls.b
	calls http:PUT /orders/{}/status | /orders/{}/status | target=${baseUrl} | resttemplate | Calls.java:13 Calls.c
	calls http:GET /invoices/{} | /invoices/{id} | target=billing | webclient | Calls.java:20 Calls.e
	calls http:POST /invoices | /invoices | target=billing | webclient | Calls.java:24 Calls.f
	calls http:GET /stock/{} | /stock/{} | target=${inventory.url} | resttemplate | Calls.java:27 Calls.g
	gap Calls.java:16 the URL of the resttemplate call is built at run time`)
}

func TestKeysAgreeAcrossSpellings(t *testing.T) {
	same := [][]string{
		{"/orders/{id}", "/orders/{orderId}", "orders/{id}/", "/orders/:id", "/orders/{id:[0-9]+}", "//orders/{id}?x=1"},
		{"/files/**", "/files/*", "/files/{path}"},
		{"/", ""},
	}
	for _, group := range same {
		for _, p := range group[1:] {
			if Key("get", p) != Key("GET", group[0]) {
				t.Errorf("%q gives %q, %q gives %q", p, Key("get", p), group[0], Key("GET", group[0]))
			}
		}
	}
	// Case does not separate keys: ASP.NET serves /api/orders to a caller of /api/Orders.
	if Key("GET", "/api/Orders/{Id}") != Key("GET", "/api/orders/{id}") {
		t.Error("paths that differ only in case must be one key")
	}
	for a, b := range map[string]string{"/orders/{id}": "/orders", "/orders/{id}/items": "/orders/{id}"} {
		if Key("GET", a) == Key("GET", b) {
			t.Errorf("%q and %q must differ", a, b)
		}
	}
	if Key("GET", "/x") == Key("POST", "/x") || Key("bogus", "/x") != "http:* /x" {
		t.Error("methods must separate keys, and an unknown method is any")
	}
	for u, want := range map[string][2]string{
		"http://accounts/api/x":     {"accounts", "/api/x"},
		"https://tax.internal:8443": {"tax.internal", "/"},
		"${accounts.url}/x":         {"${accounts.url}", "/x"},
		"/x":                        {"", "/x"},
		"http://${host}:80/x":       {"${host}", "/x"},
	} {
		if tg, p := SplitURL(u); tg != want[0] || p != want[1] {
			t.Errorf("SplitURL(%q) = %q, %q; want %q, %q", u, tg, p, want[0], want[1])
		}
	}
}

func (f *fixture) read(file string) []string { return f.files[file] }
