package boundary

import (
	"strings"
	"testing"
)

const invoicesSpec = `openapi: 3.0.3
info:
  title: Invoices
  version: "6.0"
paths:
  /invoices:
    get:
      tags:
        - Invoices
      operationId: searchInvoices
  /invoices/{invoiceId}:
    get:
      tags: [Invoices]
      operationId: getInvoice
  /customers/{id}:
    get:
      tags: [Customers]
      operationId: getCustomer
`

func openAPIOf(f *fixture, specs ...string) Result {
	return OpenAPI(func() []string { return specs }, f.syms, func(file string) []string { return f.files[file] })
}

// Two controllers implement one generated interface, one for each version
// of the API: each operation has two handlers, at two paths.
func TestOpenAPIVersionedControllers(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/InvoicesApiController.java", `package com.acme;
@RestController
@RequestMapping("/api/v2")
public class InvoicesApiController implements InvoicesApi {
    public List<Invoice> searchInvoices() { return null; }
    public Invoice getInvoice(String invoiceId) { return null; }
}`)
	f.add("src/main/java/com/acme/InvoicesControllerV3.java", `package com.acme;
@RestController
@RequestMapping("${openapi.invoices.base-path:/api/v3}")
public class InvoicesControllerV3 implements InvoicesApi {
    public List<Invoice> searchInvoices() { return null; }
    public Invoice getInvoice(String invoiceId) { return null; }
}`)
	// Two unrelated controllers with a method of the operation's name.
	f.add("src/main/java/com/acme/CustomersController.java", `package com.acme;
@RestController
public class CustomersController {
    public Customer getCustomer(String id) { return null; }
}`)
	f.add("src/main/java/com/acme/AdminController.java", `package com.acme;
@RestController
public class AdminController {
    public Customer getCustomer(String id) { return null; }
}`)
	f.files["api/invoices.yaml"] = strings.Split(invoicesSpec, "\n")
	check(t, openAPIOf(&f, "api/invoices.yaml"), `
	serves http:GET /api/v2/invoices | /api/v2/invoices | target= | openapi | api/invoices.yaml:7 InvoicesApiController.searchInvoices
	serves http:GET /api/v3/invoices | /api/v3/invoices | target= | openapi | api/invoices.yaml:7 InvoicesControllerV3.searchInvoices
	serves http:GET /api/v2/invoices/{} | /api/v2/invoices/{invoiceId} | target= | openapi | api/invoices.yaml:12 InvoicesApiController.getInvoice
	serves http:GET /api/v3/invoices/{} | /api/v3/invoices/{invoiceId} | target= | openapi | api/invoices.yaml:12 InvoicesControllerV3.getInvoice
	gap api/invoices.yaml:1 1 of 3 operation(s) have no single handler in this repository: an API it calls, or handlers that are generated or named differently`)
	// The setting the path names is in the module's configuration.
	f.files["src/main/resources/application.yml"] = strings.Split("openapi:\n  invoices:\n    base-path: /shop/v3\n", "\n")
	if got := show(openAPIOf(&f, "api/invoices.yaml")); !strings.Contains(got, "http:GET /shop/v3/invoices |") || strings.Contains(got, "/api/v3") {
		t.Fatalf("with the setting:\n%s", got)
	}
}

// One document for each version, one controller for each: each handles its
// own document's operations.
func TestOpenAPIVersionedDocuments(t *testing.T) {
	var f fixture
	controller := func(pkg, name string) {
		f.add("src/main/java/com/acme/"+pkg+"/"+name+".java", `package com.acme.`+pkg+`;
import com.acme.`+pkg+`.api.InvoicesApi;
@RestController
public class `+name+` implements InvoicesApi {
    public Invoice getInvoice(String invoiceId) { return null; }
}`)
	}
	controller("v2", "InvoicesController")
	controller("v3", "CurrentInvoicesController")
	doc := func(v string) []string {
		return strings.Split("openapi: 3.0.3\nservers:\n  - url: https://api.example.com/"+v+"\npaths:\n  /invoices/{id}:\n    get:\n      operationId: getInvoice\n", "\n")
	}
	f.files["api/v2/invoices.yaml"], f.files["api/v3/invoices.yaml"] = doc("v2"), doc("v3")
	check(t, openAPIOf(&f, "api/v2/invoices.yaml", "api/v3/invoices.yaml"), `
	serves http:GET /v2/invoices/{} | /v2/invoices/{id} | target= | openapi | api/v2/invoices.yaml:6 InvoicesController.getInvoice
	serves http:GET /v3/invoices/{} | /v3/invoices/{id} | target= | openapi | api/v3/invoices.yaml:6 CurrentInvoicesController.getInvoice`)
	// With only the newer document, the older controller's path is not
	// known: a gap, not the other version's path.
	got := show(openAPIOf(&f, "api/v3/invoices.yaml"))
	if !strings.Contains(got, "CurrentInvoicesController.getInvoice") || strings.Contains(got, "openapi | api/v3/invoices.yaml:6 InvoicesController.getInvoice") ||
		!strings.Contains(got, "is for version 2 of an operation whose document is served as version 3") {
		t.Fatalf("one document:\n%s", got)
	}
}

func TestVersionIn(t *testing.T) {
	for s, want := range map[string]string{"InvoicesControllerV3": "3", "com/acme/v2/api/A.java": "2", "/api/v12/x": "12", "import com.acme.v3.InvoicesApi;": "3",
		"invoices-v2.yaml": "2", "RevController": "", "ipv4/Address.java": "", "IPV4Controller": "", "Mv3dController": "", "InvoicesController": ""} {
		if got := versionIn(s); got != want {
			t.Errorf("versionIn(%q) = %q, want %q", s, got, want)
		}
	}
}

// inherit gives a fixture's symbol what the compiler read from a library.
func (f *fixture) inherit(qualified string, in ...Inherited) {
	for i := range f.syms {
		if f.syms[i].Qualified == qualified {
			f.syms[i].Inherited = in
			return
		}
	}
	panic(qualified)
}

func mapped(member string, annotations ...string) Inherited {
	return Inherited{Owner: "com.acme.spec.InvoicesApi", Member: member, Annotations: annotations}
}

// The mapping annotations are on an interface that comes in a jar.
func TestJavaRoutesMappedInALibrary(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/InvoicesController.java", `package com.acme;
@RestController
public class InvoicesController implements InvoicesApi {
    @Override
    public Invoice getInvoice(String id) { return null; }
    @GetMapping("/own")
    public Invoice own() { return null; }
}`)
	onType := mapped("", `RequestMapping(value = {"/v3"})`)
	get := `RequestMapping(method = {RequestMethod.GET}, value = {"/invoices/{id}"}, produces = {"application/json"})`
	f.inherit("InvoicesController", onType, mapped("ping", `GetMapping(value = {"/ping"})`))
	f.inherit("InvoicesController.getInvoice", mapped("", get))
	f.inherit("InvoicesController.own", mapped("", `GetMapping(value = {"/not-this"})`))
	// A class with the interface's methods that is no controller.
	f.add("src/main/java/com/acme/InvoicesGateway.java", `package com.acme;
@Service
public class InvoicesGateway implements InvoicesApi {
    public Invoice getInvoice(String id) { return null; }
}`)
	f.inherit("InvoicesGateway", onType)
	f.inherit("InvoicesGateway.getInvoice", mapped("", get))
	// A Feign client that only extends it calls all of it.
	f.add("src/main/java/com/acme/InvoicesClient.java", `package com.acme;
@FeignClient(name = "invoices")
public interface InvoicesClient extends InvoicesApi {
}`)
	f.inherit("InvoicesClient", onType, mapped("getInvoice", get))
	// JAX-RS takes them the same way.
	f.add("src/main/java/com/acme/OrdersResource.java", `package com.acme;
public class OrdersResource implements OrdersApi {
    public Order find(String id) { return null; }
}`)
	f.inherit("OrdersResource", mapped("", `Path(value = "/orders")`))
	f.inherit("OrdersResource.find", mapped("", "GET", `Path(value = "/{id}")`))
	check(t, f.run(), `
	calls http:GET /v3/invoices/{} | /v3/invoices/{id} | target=invoices | feign | src/main/java/com/acme/InvoicesClient.java:3 InvoicesClient
	serves http:GET /v3/ping | /v3/ping | target= | spring-mvc | src/main/java/com/acme/InvoicesController.java:3 InvoicesController
	serves http:GET /v3/invoices/{} | /v3/invoices/{id} | target= | spring-mvc | src/main/java/com/acme/InvoicesController.java:5 InvoicesController.getInvoice
	serves http:GET /v3/own | /v3/own | target= | spring-mvc | src/main/java/com/acme/InvoicesController.java:6 InvoicesController.own
	serves http:GET /orders/{} | /orders/{id} | target= | jax-rs | src/main/java/com/acme/OrdersResource.java:3 OrdersResource.find`)
}

// A path that is a setting nobody gives a value here is not known.
func TestSpringMappingFromASetting(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/A.java", `package com.acme;
@RestController
public class A {
    @GetMapping("${api.root}/a")
    public String a() { return null; }
    @GetMapping("${api.root:/fallback}/b")
    public String b() { return null; }
}`)
	check(t, f.run(), `
	serves http:GET /fallback/b | /fallback/b | target= | spring-mvc | src/main/java/com/acme/A.java:6 A.b
	gap src/main/java/com/acme/A.java:4 the path of A.a is not a literal or a constant of this file`)
	f.files["src/main/resources/application.properties"] = []string{"api.root=/root"}
	check(t, f.run(), `
	serves http:GET /root/a | /root/a | target= | spring-mvc | src/main/java/com/acme/A.java:4 A.a
	serves http:GET /root/b | /root/b | target= | spring-mvc | src/main/java/com/acme/A.java:6 A.b`)
}
