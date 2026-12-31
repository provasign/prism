package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// Two Java services with no code in common: orders calls accounts over
// HTTP. Each uploads; the server then answers "who calls this route" and
// "who serves it" from the boundary key alone.
func TestUploadCarriesHTTPBoundaries(t *testing.T) {
	ctx := context.Background()
	build := func(name string, files map[string]string) linkserver.Bundle {
		t.Helper()
		root, _ := filepath.EvalSymlinks(t.TempDir())
		for rel, src := range files {
			depsWrite(t, root, rel, src)
		}
		gc := grove.NewClient().WithTokenFromDir(root)
		if err := gc.EnsureRunning(t.Context()); err != nil {
			t.Fatalf("grove ensure: %v", err)
		}
		if _, err := gc.Index(ctx, root); err != nil {
			t.Fatalf("index: %v", err)
		}
		gc.Shutdown()
		b, err := linkbundle.BuildAttributed(ctx, root, "gitlab.example.com/pay/"+name, "main", TrackedAttribution)
		if err != nil {
			t.Fatal(err)
		}
		b.SHA = "0123abc"
		return b
	}
	accounts := build("accounts", map[string]string{
		"pom.xml": "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>accounts</artifactId><version>1.0</version></project>\n",
		"src/main/java/com/acme/accounts/AccountController.java": `package com.acme.accounts;

@RestController
@RequestMapping("/api/accounts")
public class AccountController {
    private static final String BY_ID = "/{accountId}";

    @GetMapping(BY_ID)
    public Account get(@PathVariable String accountId) { return null; }

    @PostMapping
    public Account create(@RequestBody Account a) { return a; }
}

class Account {}
`})
	orders := build("orders", map[string]string{
		"pom.xml": "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>orders</artifactId><version>1.0</version></project>\n",
		"src/main/java/com/acme/orders/AccountsClient.java": `package com.acme.orders;

@FeignClient(name = "accounts", path = "/api")
public interface AccountsClient {
    @GetMapping("/accounts/{id}")
    Object account(@PathVariable("id") String id);
}
`})
	if accounts.Format != linkserver.FormatVersion || accounts.Boundaries == nil || accounts.Boundaries.Serves != 2 || accounts.Boundaries.Calls != 0 {
		t.Fatalf("accounts: format %d, boundaries %+v", accounts.Format, accounts.Boundaries)
	}
	if orders.Boundaries == nil || orders.Boundaries.Calls != 1 || orders.Boundaries.Serves != 0 {
		t.Fatalf("orders: boundaries %+v", orders.Boundaries)
	}
	const key = "http:GET /api/accounts/{}"
	var route *linkserver.Def
	for i, d := range accounts.Defs {
		if d.Key == key {
			route = &accounts.Defs[i]
		}
	}
	if route == nil || route.Kind != "http-route" || route.Name != "GET /api/accounts/{accountId}" || route.Via != "spring-mvc" ||
		route.Symbol != "jvm:com.acme.accounts#AccountController.get" || route.Signature != "@GetMapping(BY_ID)" || route.Line != 8 {
		t.Fatalf("served route: %+v", route)
	}

	store, err := linkserver.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []linkserver.Bundle{accounts, orders} {
		if err := store.Put(b); err != nil {
			t.Fatal(err)
		}
	}
	// Who calls the route accounts serves?
	resp := store.Consumers(linkserver.ConsumersRequest{Keys: []string{key}})
	if len(resp.Repos) != 1 || resp.Repos[0].Repo != "gitlab.example.com/pay/orders" || len(resp.Repos[0].Sites) != 1 {
		t.Fatalf("callers of %s: %+v", key, resp.Repos)
	}
	site := resp.Repos[0].Sites[0]
	if site.Target != "accounts" || site.Via != "feign" || site.From != "AccountsClient.account" || site.Line != 5 ||
		site.Text != `@GetMapping("/accounts/{id}")` || !strings.HasSuffix(site.File, "AccountsClient.java") {
		t.Fatalf("call site: %+v", site)
	}
	// Who serves the route orders calls?
	defs := store.Define(key)
	if len(defs) != 1 || defs[0].Repo != "gitlab.example.com/pay/accounts" || len(defs[0].Defs) != 1 ||
		defs[0].Defs[0].Symbol != "jvm:com.acme.accounts#AccountController.get" {
		t.Fatalf("who serves %s: %+v", key, defs)
	}
	// A route nobody calls has no consumers, and the answer says the
	// repositories were searched.
	if r := store.Consumers(linkserver.ConsumersRequest{Keys: []string{"http:POST /api/accounts"}}); len(r.Repos) != 0 || r.Searched != 2 {
		t.Fatalf("POST route: %+v", r)
	}
}

// A server from before format 3 refuses the bundle; the client sends it
// again without boundaries, and everything else arrives unchanged.
func TestPushToAnOlderServerDropsOnlyBoundaries(t *testing.T) {
	var got []linkserver.Bundle
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var b linkserver.Bundle
		if err := json.Unmarshal(data, &b); err != nil { // compressed: it never reads that
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		got = append(got, b)
		if b.Format > 2 {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"bundle format 3 is newer than this server accepts (up to 2); upgrade the link server"}`)
			return
		}
		io.WriteString(w, `{"stored":"x@y"}`)
	}))
	defer old.Close()
	b := linkserver.Bundle{Format: 3, Repo: "example.org/app", SHA: "c1", Ref: "main",
		Refs: []linkserver.Site{{Key: "go:example.org/lib#F", File: "a.go", Line: 1},
			{Key: "http:GET /x/{}", File: "A.java", Line: 4, Target: "svc", Via: "feign"}},
		Defs: []linkserver.Def{{Key: "go:example.org/app#G", Kind: "function", Name: "G", File: "a.go", Line: 3},
			{Key: "http:POST /y", Kind: "http-route", Name: "POST /y", File: "B.java", Line: 9, Symbol: "jvm:a#B.y", Via: "spring-mvc"}},
		Boundaries: &linkserver.BoundarySummary{Serves: 1, Calls: 1}}
	sent, err := linkserver.PushAny(context.Background(), old.URL, b)
	if err != nil || sent != 2 {
		t.Fatalf("push: format %d, %v", sent, err)
	}
	if len(got) != 2 || got[0].Format != 3 {
		t.Fatalf("the server saw %d uploads", len(got))
	}
	second := got[1]
	if second.Format != 2 || len(second.Refs) != 1 || second.Refs[0].Key != "go:example.org/lib#F" ||
		len(second.Defs) != 1 || second.Defs[0].Key != "go:example.org/app#G" || second.Boundaries != nil {
		t.Fatalf("second upload: %+v", second)
	}
	if len(b.Refs) != 2 || b.Format != 3 {
		t.Fatal("PushAny changed the caller's bundle")
	}
}
