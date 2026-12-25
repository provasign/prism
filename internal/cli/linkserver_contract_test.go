package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

// A Java service serves a route that takes one data type and gives
// another. A JavaScript application calls it and has no checkout of the
// service.
//
// In the application, looking the route up by its name answers from the
// link server: who serves it, and what it takes and gives, field by field.
// In the service, change impact on the data type lists the application's
// call: the type travels over the route.
func TestLinkServerContracts(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	repo := func(name string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\nnode_modules/\n")
		writeCLIFile(t, dir, "prism.yaml", "version: 2\nworkspace_server: "+server+"\n")
		for rel, src := range files {
			writeCLIFile(t, dir, rel, src)
		}
		commitAll(t, dir)
		if rc := cmdIndex([]string{dir}); rc != 0 {
			t.Fatalf("index %s rc=%d", name, rc)
		}
		return dir
	}
	orders := repo("orders", map[string]string{
		"pom.xml":                            "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>orders</artifactId><version>1.0</version></project>\n",
		"src/main/resources/application.yml": "spring:\n  application:\n    name: orders\n",
		"src/main/java/com/acme/orders/OrderController.java": `package com.acme.orders;

@RestController
@RequestMapping("/api/orders")
public class OrderController {
    @PostMapping
    public ResponseEntity<Order> create(@Valid @RequestBody OrderRequest request) { return null; }

    @GetMapping("/{id}")
    public Order get(@PathVariable long id) { return null; }

    @DeleteMapping("/{id}")
    public void cancel(@PathVariable long id) {}
}
`,
		"src/main/java/com/acme/orders/OrderRequest.java": `package com.acme.orders;

import java.util.List;

public class OrderRequest {
    private String customerId;
    private List<OrderLine> lines;

    public String getCustomerId() { return customerId; }
}
`,
		"src/main/java/com/acme/orders/OrderLine.java": `package com.acme.orders;

public record OrderLine(String sku, int quantity) {}
`,
		"src/main/java/com/acme/orders/Order.java": `package com.acme.orders;

public class Order {
    private long id;
    private String status;
}
`})
	web := repo("web", map[string]string{
		"package.json": `{ "name": "web", "version": "1.0.0" }` + "\n",
		"src/orders.js": `const axios = require('axios');

async function place(order) {
  return axios.post('http://orders:8080/api/orders', order);
}

async function show(id) {
  return axios.get('http://orders:8080/api/orders/' + id);
}

async function cancel(id) {
  return axios.delete('http://orders:8080/api/orders/' + id);
}

module.exports = { place, show, cancel };
`})
	b := pushConsumer(t, orders, server, "example.org/shop/orders")
	found := false
	for _, d := range b.Defs {
		if d.Key == "http:POST /api/orders" {
			found = true
			if d.Request != "OrderRequest" || d.Response != "Order" || len(d.Types) != 3 {
				t.Fatalf("the route's contract in the bundle: %+v", d)
			}
		}
	}
	if !found {
		t.Fatalf("the orders bundle has no POST route: %+v", b.Defs)
	}
	pushConsumer(t, web, server, "example.org/shop/web")

	// The caller's side: no checkout of orders.
	t.Chdir(web)
	out := captureStdout(func() { cmdLookup([]string{"POST /api/orders", "--format", "text"}) })
	t.Logf("lookup:\n%s", out)
	requireLines(t, out,
		"POST /api/orders is served by example.org/shop/orders@",
		"(not checked out here) at src/main/java/com/acme/orders/OrderController.java:6, handler OrderController.create [spring-mvc]",
		"takes OrderRequest, gives Order",
		"OrderRequest { String customerId; List<OrderLine> lines }",
		"Order { long id; String status }",
		"OrderLine { String sku; int quantity }",
	)
	// The path as the caller writes it: a variable has any name.
	out = captureStdout(func() { cmdLookup([]string{"GET /api/orders/:orderId", "--format", "text"}) })
	requireLines(t, out, "GET /api/orders/{id} is served by example.org/shop/orders@", "handler OrderController.get", "gives Order")
	out = captureStdout(func() { cmdLookup([]string{"GET /api/nothing", "--format", "text"}) })
	requireLines(t, out, "No uploaded repository serves GET /api/nothing")

	// The service's side: the types travel over two routes.
	out = libraryImpact(t, orders, "OrderRequest")
	requireLines(t, out,
		"// HTTP callers of POST /api/orders (served by OrderController.create, which takes OrderRequest), matched by service name or by method and path, not resolved by a compiler:",
		"example.org/shop/web:src/orders.js:4: return axios.post('http://orders:8080/api/orders', order);  [in place]  [HTTP call, axios, to orders, this service]",
	)
	if strings.Contains(out, "src/orders.js:8") {
		t.Fatalf("a call to a route that does not take OrderRequest is listed:\n%s", out)
	}
	// A field of the type is a change to the type.
	out = libraryImpact(t, orders, "OrderRequest.customerId")
	requireLines(t, out, "// HTTP callers of POST /api/orders (served by OrderController.create, which takes OrderRequest)", "example.org/shop/web:src/orders.js:4:")
	out = libraryImpact(t, orders, "Order")
	requireLines(t, out,
		"// HTTP callers of POST /api/orders (served by OrderController.create, which gives Order)",
		"// HTTP callers of GET /api/orders/{id} (served by OrderController.get, which gives Order)",
		"example.org/shop/web:src/orders.js:8:",
	)
	if strings.Contains(out, "src/orders.js:12") {
		t.Fatalf("a call to a route that gives nothing is listed:\n%s", out)
	}
}
