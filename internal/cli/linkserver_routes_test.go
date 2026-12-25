package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// Two Java services share no code: accounts serves a route, orders calls
// it through a Feign client. Change impact on the handler in accounts
// lists the call in orders, from the link server, under its own heading:
// it is matched by method and path, not resolved by a compiler.
func TestLinkServerHTTPRouteCallers(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	pom := func(artifact string) string {
		return "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>" + artifact +
			"</artifactId><version>1.0</version></project>\n"
	}
	service := func(name string, yaml string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, "pom.xml", pom(name))
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
		writeCLIFile(t, dir, "prism.yaml", yaml)
		for rel, src := range files {
			writeCLIFile(t, dir, rel, src)
		}
		commitAll(t, dir)
		if rc := cmdIndex([]string{dir}); rc != 0 {
			t.Fatalf("index %s rc=%d", name, rc)
		}
		return dir
	}
	accounts := service("accounts", "version: 2\nworkspace_server: "+server+"\n", map[string]string{
		"src/main/resources/application.yml": "spring:\n  application:\n    name: accounts\n",
		"src/main/java/com/acme/accounts/AccountController.java": `package com.acme.accounts;

@RestController
@RequestMapping("/api/accounts")
public class AccountController {
    private static final String BY_ID = "/{accountId}";

    @GetMapping(BY_ID)
    public Account get(@PathVariable String accountId) { return load(accountId); }

    @PostMapping
    public Account create(@RequestBody Account a) { return a; }

    Account load(String id) { return null; }
}

class Account {}
`})
	orders := service("orders", "version: 2\n", map[string]string{
		"src/main/java/com/acme/orders/AccountsClient.java": `package com.acme.orders;

@FeignClient(name = "accounts", path = "/api")
public interface AccountsClient {
    @GetMapping("/accounts/{id}")
    Object account(@PathVariable("id") String id);
}
`,
		"src/main/java/com/acme/orders/StatisticsClient.java": `package com.acme.orders;

@FeignClient(name = "statistics-service")
public interface StatisticsClient {
    @PutMapping("/statistics/{accountName}")
    void save(@PathVariable("accountName") String name, Object stats);
}
`,
		"src/main/java/com/acme/orders/CatalogClient.java": `package com.acme.orders;

@FeignClient(name = "catalog")
public interface CatalogClient {
    @GetMapping("/v1/items/{id}")
    Object item(@PathVariable("id") String id);
}
`,
		"src/test/java/com/acme/orders/AccountsIT.java": `package com.acme.orders;

class AccountsIT {
    static final String URL = "http://localhost:8080/api/accounts/{id}";

    void reads(org.springframework.web.client.RestTemplate rest) {
        rest.getForObject(URL, String.class, "7");
    }
}
`})
	legacy := service("legacy", "version: 2\n", map[string]string{
		"src/main/java/com/acme/legacy/OldAccounts.java": `package com.acme.legacy;

@RestController
public class OldAccounts {
    @GetMapping("/api/accounts/{no}")
    public String read(@PathVariable String no) { return no; }
}
`})
	// A service whose context path (/statistics) is set outside its
	// repository: its code and its callers disagree about the path, and
	// agree about its name.
	stats := service("stats", "version: 2\nworkspace_server: "+server+"\n", map[string]string{
		"src/main/resources/bootstrap.yml": "spring:\n  application:\n    name: statistics-service\n",
		"src/main/java/com/acme/stats/StatisticsController.java": `package com.acme.stats;

@RestController
public class StatisticsController {
    @PutMapping("/{accountName}")
    public void save(@PathVariable String accountName, @RequestBody Object stats) {}

    @GetMapping("/current")
    public Object current() { return null; }
}
`})
	// An API-first service: the annotated interface is generated at build
	// time, so the source has no mapping. The OpenAPI document names the
	// route and the operation; the operation names the handler.
	catalog := service("catalog", "version: 2\nworkspace_server: "+server+"\n", map[string]string{
		"src/main/resources/application.yml": "spring:\n  application:\n    name: catalog\n",
		"api/openapi.yaml": `openapi: 3.0.3
info:
  title: Catalog
servers:
  - url: https://catalog.example.com/v1
paths:
  /items/{itemId}:
    get:
      operationId: getItem
    delete:
      operationId: removeItem
`,
		"src/main/java/com/acme/catalog/CatalogApiController.java": `package com.acme.catalog;

@RestController
public class CatalogApiController implements CatalogApi {
    @Override
    public Object getItem(String itemId) { return find(itemId); }

    @Override
    public void removeItem(String itemId) {}

    Object find(String id) { return null; }
}
`})
	b := pushConsumer(t, orders, server, "example.org/pay/orders")
	if !bundleHasKey(b, "http:GET /api/accounts/{}") {
		t.Fatalf("the orders bundle has no call to the route: %+v", b.Refs)
	}
	pushConsumer(t, legacy, server, "example.org/pay/legacy")
	pushConsumer(t, accounts, server, "accounts") // the asker's own upload
	// A repository uploaded by a prism from before format 3.
	old := linkserver.Bundle{Format: 2, Repo: "example.org/pay/ledger", SHA: "0a1b2c3d", Ref: "main", Created: "2026-11-01T00:00:00Z",
		Refs: []linkserver.Site{{Key: "jvm:com.other#Lib.f", File: "L.java", Line: 3, Text: "Lib.f();"}}}
	if err := linkserver.Push(context.Background(), server, old); err != nil {
		t.Fatal(err)
	}

	out := libraryImpact(t, accounts, "AccountController.get")
	requireLines(t, out,
		"consumers in other repositories",
		"// HTTP callers of GET /api/accounts/{accountId} (served by AccountController.get), matched by service name or by method and path, not resolved by a compiler:",
		"// the same method and path is also served by example.org/pay/legacy (OldAccounts.read): a call below that does not name this service may be to that one",
		"// repo example.org/pay/orders@",
		`example.org/pay/orders:src/main/java/com/acme/orders/AccountsClient.java:5: @GetMapping("/accounts/{id}")  [in AccountsClient.account]  [HTTP call, feign, to accounts, this service]`,
		// A call in a test, through RestTemplate with the URL in a constant.
		`example.org/pay/orders:src/test/java/com/acme/orders/AccountsIT.java:7: rest.getForObject(URL, String.class, "7");  [in AccountsIT.reads]  [HTTP call, resttemplate, to localhost]  [test]`,
		"HTTP callers of GET /api/accounts/{accountId}: 2 call(s) in 1 of 3 uploaded repositories, matched by service name or by method and path",
		"1 of them uploaded without HTTP calls (an older prism), not searched",
	)
	if strings.Contains(out, "also served by accounts") || strings.Contains(out, "// repo accounts@") {
		t.Fatalf("the asker's own upload is listed as another repository:\n%s", out)
	}
	// A path match is not a resolved site, and no completeness claim covers it.
	if !strings.Contains(out, "0 site(s) in 0 of 3 uploaded repositories, each at its uploaded commit") {
		t.Fatalf("a route match is counted as a resolved site:\n%s", out)
	}

	// A route nobody calls: the scope says what was searched, and nothing is listed.
	out = libraryImpact(t, accounts, "AccountController.create")
	requireLines(t, out, "HTTP callers of POST /api/accounts: 0 call(s) in 0 of 3 uploaded repositories")
	if strings.Contains(out, "// HTTP callers of") {
		t.Fatalf("callers are listed for a route nobody calls:\n%s", out)
	}
	// A method that serves no route: the answer says nothing about HTTP.
	out = libraryImpact(t, accounts, "AccountController.load")
	if strings.Contains(out, "HTTP") {
		t.Fatalf("a method that serves no route got an HTTP answer:\n%s", out)
	}
	// The call is written under /statistics, the handler is not: they meet
	// on the service's name. Nothing else serves it, so no other is named.
	out = libraryImpact(t, stats, "StatisticsController.save")
	requireLines(t, out,
		"// HTTP callers of PUT /{accountName} (served by StatisticsController.save), matched by service name or by method and path, not resolved by a compiler:",
		`example.org/pay/orders:src/main/java/com/acme/orders/StatisticsClient.java:5: @PutMapping("/statistics/{accountName}")  [in StatisticsClient.save]  [HTTP call, feign, to statistics-service, this service, under /statistics]`,
		"HTTP callers of PUT /{accountName}: 1 call(s) in 1 of 4 uploaded repositories",
	)
	if strings.Contains(out, "also served by") || strings.Contains(out, "AccountsClient") {
		t.Fatalf("the statistics answer names another service or lists another service's call:\n%s", out)
	}
	// Another route of the same service, which that client does not call.
	out = libraryImpact(t, stats, "StatisticsController.current")
	requireLines(t, out, "HTTP callers of GET /current: 0 call(s) in 0 of 4 uploaded repositories")

	// The handler of a generated API: its route comes from the document.
	out = libraryImpact(t, catalog, "CatalogApiController.getItem")
	requireLines(t, out,
		"// HTTP callers of GET /v1/items/{itemId} (served by CatalogApiController.getItem), matched by service name or by method and path, not resolved by a compiler:",
		`example.org/pay/orders:src/main/java/com/acme/orders/CatalogClient.java:5: @GetMapping("/v1/items/{id}")  [in CatalogClient.item]  [HTTP call, feign, to catalog, this service]`,
	)
	out = libraryImpact(t, catalog, "CatalogApiController.removeItem")
	requireLines(t, out, "HTTP callers of DELETE /v1/items/{itemId}: 0 call(s) in 0 of 4 uploaded repositories")
	out = libraryImpact(t, catalog, "CatalogApiController.find")
	if strings.Contains(out, "HTTP") {
		t.Fatalf("a method the document does not name got an HTTP answer:\n%s", out)
	}
	// Its upload carries the routes, each with its handler.
	cb := pushConsumer(t, catalog, server, "example.org/pay/catalog")
	var route *linkserver.Def
	for i, d := range cb.Defs {
		if d.Key == "http:GET /v1/items/{}" {
			route = &cb.Defs[i]
		}
	}
	if route == nil || route.Via != "openapi" || route.File != "api/openapi.yaml" || route.Line != 8 ||
		route.Symbol != "jvm:com.acme.catalog#CatalogApiController.getItem" || cb.Boundaries.Serves != 2 {
		t.Fatalf("catalog route: %+v (boundaries %+v)", route, cb.Boundaries)
	}

	// A link server from before HTTP routes answers the key with nothing.
	// That is not "nobody calls it".
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"repos":[],"searched":3}`)
	}))
	defer older.Close()
	writeCLIFile(t, accounts, "prism.yaml", "version: 2\nworkspace_server: "+older.URL+"\n")
	out = libraryImpact(t, accounts, "AccountController.get")
	requireLines(t, out, "HTTP callers of GET /api/accounts/{accountId}: not searched, this link server does not record HTTP routes")
	if strings.Contains(out, "call(s) in") {
		t.Fatalf("an older server's empty answer reads as a search:\n%s", out)
	}
	older.Close()
	out = libraryImpact(t, accounts, "AccountController.get")
	requireLines(t, out, "HTTP callers of GET /api/accounts/{accountId}: server NOT REACHED", "safeToClaimComplete: false")
}
