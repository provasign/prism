package core

import (
	"context"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkserver"
)

func forward(from, to, target string, line int) []linkserver.Def {
	f := boundary.Forward{From: from, To: to, Rest: true, Target: target}
	d := linkserver.Def{Key: boundary.GatewayKey(f.GatewayPrefix()), Kind: "http-forward", Name: from, File: "application.yml", Line: line, Via: "spring-cloud-gateway",
		Forward: &linkserver.Forward{From: from, To: to, Rest: true, Target: target}}
	other := d
	other.Key = boundary.GatewayToKey(target)
	return []linkserver.Def{d, other}
}

// A browser asks the gateway for /api/customer/owners/7. The customers
// service serves /owners/{ownerId}, and so does the archive service, which
// the gateway reaches by another path. Two rules overlap: the longer one
// takes what is under it.
func gatewayBed(t *testing.T) string {
	const (
		owner   = "http:GET /owners/{}"
		public  = "http:GET /api/customer/owners/{}"
		reports = "http:GET /api/customer/reports/owners/{}"
		archive = "http:GET /api/archive/owners/{}"
		page    = "http:GET /page"
	)
	var rules []linkserver.Def
	rules = append(rules, forward("/api/customer", "/", "customers", 10)...)
	rules = append(rules, forward("/api/customer/reports", "/", "archive", 20)...)
	rules = append(rules, forward("/api/archive", "/", "archive", 30)...)
	web := []linkserver.Def{route(page, "GET /page", "page.js", "web", linkserver.Reach{Key: public, File: "page.js", Line: 5})}
	var calls []linkserver.Site
	calls = append(calls,
		linkserver.Site{Key: public, File: "page.js", Line: 5, Text: "request(a)", Via: "fetch", Reached: []string{page}},
		linkserver.Site{Key: reports, File: "page.js", Line: 6, Text: "request(b)", Via: "fetch"},
		linkserver.Site{Key: archive, File: "page.js", Line: 7, Text: "request(c)", Via: "fetch"})
	return traceServer(t,
		linkserver.Bundle{Repo: "example.org/pets/gateway", Defs: rules},
		linkserver.Bundle{Repo: "example.org/pets/web", Defs: web, Refs: calls},
		linkserver.Bundle{Repo: "example.org/pets/customers", Defs: []linkserver.Def{route(owner, "GET /owners/{ownerId}", "Owner.java", "customers")}},
		linkserver.Bundle{Repo: "example.org/pets/archive", Defs: []linkserver.Def{route(owner, "GET /owners/{ownerId}", "Archive.java", "archive")}})
}

func TestTraceThroughAGateway(t *testing.T) {
	server := gatewayBed(t)
	res, err := TraceRoute(context.Background(), server, "GET /page", TraceOptions{Down: true})
	if err != nil {
		t.Fatal(err)
	}
	out := res.Text()
	t.Log(out)
	if !strings.Contains(out, "served by example.org/pets/customers@") || strings.Contains(out, "example.org/pets/archive@") ||
		!strings.Contains(out, "[through the gateway rule at example.org/pets/gateway:application.yml:10, to service customers]") {
		t.Fatalf("down:\n%s", out)
	}
	res, err = TraceRoute(context.Background(), server, "GET /owners/{id}", TraceOptions{Up: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(res.Text())
	if len(res.Roots) != 2 {
		t.Fatalf("%d roots", len(res.Roots))
	}
	for _, n := range res.Roots {
		var lines []int
		for _, c := range n.CalledBy {
			lines = append(lines, c.Call.Line)
		}
		switch n.Repo {
		case "example.org/pets/customers":
			if len(lines) != 1 || lines[0] != 5 || n.CalledBy[0].Route != "GET /page" {
				t.Fatalf("customers is called at lines %v, want 5 inside GET /page", lines)
			}
		case "example.org/pets/archive":
			if len(lines) != 2 || lines[0]+lines[1] != 13 {
				t.Fatalf("archive is called at lines %v, want 6 and 7", lines)
			}
		}
	}
}

func TestLookupAndCallersThroughAGateway(t *testing.T) {
	server := gatewayBed(t)
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	out := h.serverRoute(context.Background(), "GET /api/customer/owners/{ownerId}")
	t.Log(out)
	if !strings.Contains(out, "GET /api/customer/owners/{} goes through a gateway to customers as GET /owners/{} (rule at example.org/pets/gateway:application.yml:10") ||
		!strings.Contains(out, "is served by example.org/pets/customers@") || strings.Contains(out, "is served by example.org/pets/archive@") {
		t.Fatalf("lookup of a gateway's path:\n%s", out)
	}
	if short := h.serverRoute(context.Background(), "GET api/customer/owners/{ownerId}"); short != out {
		t.Fatalf("without the first slash:\n%s", short)
	}
	if out := h.serverRoute(context.Background(), "/api/customer/nothing"); out != "" {
		t.Fatalf("a path alone that leads nowhere got an answer:\n%s", out)
	}
	if out := h.serverRoute(context.Background(), "GET /api/customer/nothing"); !strings.Contains(out, "no uploaded repository serves that route") {
		t.Fatalf("a route behind the gateway that nobody serves:\n%s", out)
	}
	lines, _, scope := h.routeCallers(context.Background(), server, []servedRoute{{Key: "http:GET /owners/{}", Name: "GET /owners/{ownerId}", Handler: "Owner.find", Service: "customers"}})
	text := strings.Join(lines, "\n")
	t.Log(text, "\n", scope)
	if !strings.Contains(text, "page.js:5") || strings.Contains(text, "page.js:6") || strings.Contains(text, "page.js:7") ||
		!strings.Contains(text, "as /api/customer/owners/{} through the gateway rule at example.org/pets/gateway:application.yml:10") || !strings.Contains(scope, "1 call(s) in 1 of 4") {
		t.Fatalf("callers:\n%s\n%s", text, scope)
	}
}

// A service takes an order over HTTP and sends a message; another takes it.
func TestTraceAndImpactAcrossAQueue(t *testing.T) {
	const post, topic = "http:POST /orders", "topic:orders.new"
	send := linkserver.Site{Key: topic, File: "shop.js", Line: 9, Text: "send()", Via: "kafka", From: "place", Reached: []string{post}}
	take := linkserver.Def{Key: topic, Kind: "message-consumer", Name: "topic orders.new", File: "ship.py", Line: 4, Via: "kafka", Symbol: "#ship"}
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/shop", Refs: []linkserver.Site{send},
			Defs: []linkserver.Def{route(post, "POST /orders", "shop.js", "shop", linkserver.Reach{Key: topic, File: "shop.js", Line: 9})}},
		linkserver.Bundle{Repo: "example.org/shipping", Defs: []linkserver.Def{take}})
	res, err := TraceRoute(context.Background(), server, "POST /orders", TraceOptions{Down: true})
	if err != nil {
		t.Fatal(err)
	}
	if out := res.Text(); !strings.Contains(out, "-> topic orders.new  sent at example.org/shop:shop.js:9  [queue or topic name]") || !strings.Contains(out, "taken by example.org/shipping@0123abc  ship  ship.py:4") {
		t.Fatalf("down:\n%s", out)
	}
	res, err = TraceRoute(context.Background(), server, "queue Orders.New", TraceOptions{Up: true})
	if err != nil {
		t.Fatal(err)
	}
	if out := res.Text(); !strings.Contains(out, "sent by:") || !strings.Contains(out, "inside POST /orders  served by example.org/shop@") {
		t.Fatalf("up:\n%s", out)
	}
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	lines, repos, scope := h.messageEnds(context.Background(), server, []servedRoute{{Key: topic, Name: "topic orders.new", Handler: "place", Message: true, Sends: true}})
	if text := strings.Join(lines, "\n"); !strings.Contains(text, "// receivers of topic orders.new (sent by place)") || !strings.Contains(text, "ship.py:4") || strings.Contains(text, "senders") || len(repos) != 1 || scope != "receivers of topic orders.new: 1" {
		t.Fatalf("receivers:\n%s\n%s", text, scope)
	}
	// A class that is no message says nothing.
	if lines, _, scope := h.messageEnds(context.Background(), server, []servedRoute{{Key: "event:order", Name: "message Order", Message: true}}); len(lines) != 0 || scope != "" {
		t.Fatalf("an ordinary class: %v %q", lines, scope)
	}
}

// A use counts when its file sees the namespace the library declares the
// type in: another library's Money is another type.
func TestCSharpUsesNeedTheNamespace(t *testing.T) {
	use := func(file string, line int, name string) linkserver.Site {
		return linkserver.Site{Key: "csuse:" + name, File: file, Line: line, Text: name}
	}
	see := func(file, ns string) linkserver.Site { return linkserver.Site{Key: "csns:" + ns, File: file, Line: 1} }
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/app", Refs: []linkserver.Site{
			see("a.cs", "Acme.Shared"), use("a.cs", 5, "Money"), use("a.cs", 5, "Money.Add"), use("a.cs", 9, "Money.Money"), use("a.cs", 11, "~Round"),
			see("b.cs", "Other.Lib"), use("b.cs", 7, "Money")}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	ask := func(names ...string) string {
		lines, _, scope := h.csharpUses(context.Background(), server, []linkTarget{{Namespace: "Acme.Shared", Uses: names}})
		return strings.Join(lines, "\n") + "\n" + scope
	}
	if out := ask("Money", "Money.Money"); !strings.Contains(out, "a.cs:5") || !strings.Contains(out, "a.cs:9") || strings.Contains(out, "b.cs") || !strings.Contains(out, "2 C# use(s) in 1 of 1") {
		t.Fatalf("the type:\n%s", out)
	}
	if out := ask("MoneyMath.Round", "~Round"); !strings.Contains(out, "a.cs:11") || !strings.Contains(out, "[extension method, by its name]") {
		t.Fatalf("an extension method:\n%s", out)
	}
	if out := ask("Money.Subtract"); !strings.Contains(out, "0 C# use(s)") {
		t.Fatalf("a member nobody uses:\n%s", out)
	}
}

// Two services with an orders table each: what is known to be another
// database is left out, and what is not known is shown as that.
func TestTableUsesByDatabase(t *testing.T) {
	at := func(file, db string) linkserver.Site {
		return linkserver.Site{Key: "table:orders", File: file, Line: 3, Via: "sql read", Target: db}
	}
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/same", Refs: []linkserver.Site{at("same.go", "database shop"), {Key: "table:orders", File: "same.go", Line: 8, Via: "sql write", Target: "database shop", From: "save"}}},
		linkserver.Bundle{Repo: "example.org/other", Refs: []linkserver.Site{at("other.go", "database crm")}},
		linkserver.Bundle{Repo: "example.org/unknown", Refs: []linkserver.Site{at("unknown.go", "")}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	lines, repos, scope := h.tableUses(context.Background(), server, []servedRoute{{Key: "table:orders", Name: "table orders", Handler: "Order", Table: true, Database: "database shop"}})
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "example.org/same:same.go:3,8  [sql read, sql write; database shop]  in save") || !strings.Contains(text, "unknown.go:3  [sql read]") || strings.Contains(text, "other.go") || len(repos) != 2 || !strings.Contains(scope, "2 file(s) in 2 of 3") {
		t.Fatalf("%s\n%s", text, scope)
	}
}

// Asked for by name, a table and a program list who uses them, also when no
// repository declares them. A changed COBOL program lists its callers.
func TestNamedThingsListTheirUses(t *testing.T) {
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/policy", Defs: []linkserver.Def{{Key: "program:lgipol01", Kind: "program", Name: "program LGIPOL01", File: "lgipol01.cbl", Line: 13, Via: "cobol"}}},
		linkserver.Bundle{Repo: "example.org/screens", Refs: []linkserver.Site{
			{Key: "program:lgipol01", File: "lgtestp1.cbl", Line: 72, Text: "EXEC CICS LINK PROGRAM('LGIPOL01')", Via: "cics-link", From: "LGTESTP1.A-GAIN"},
			{Key: "table:customer", File: "lgicdb01.cbl", Line: 188, Text: "FROM CUSTOMER", Via: "db2 read"}}},
		linkserver.Bundle{Repo: "example.org/queue", Defs: []linkserver.Def{{Key: "topic:shipping-task", Kind: "message-consumer", Name: "topic shipping-task", File: "Q.java", Line: 4, Via: "rabbitmq"}},
			Refs: []linkserver.Site{{Key: "topic:shipping-task", File: "S.java", Line: 9, Text: "send(s)", Via: "rabbitmq"}}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	ctx := context.Background()
	for asked, want := range map[string][]string{
		"program LGIPOL01":      {"is defined by example.org/policy@", "example.org/screens:lgtestp1.cbl:72: EXEC CICS LINK PROGRAM('LGIPOL01')", "[calls the program, cics-link]", "1 in 1 of 3 uploaded"},
		"table customer":        {"uses of table customer in other repositories", "example.org/screens:lgicdb01.cbl:188  [db2 read]"},
		"queue shipping-task":   {"is taken by example.org/queue@", "S.java:9", "[sends the message, rabbitmq]"},
		"message shipping-task": {"is taken by example.org/queue@", "S.java:9"},
		"table nothing":         {"No uploaded repository has table nothing"},
	} {
		out := h.serverRoute(ctx, asked)
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: no %q in\n%s", asked, w, out)
			}
		}
	}
	ans := linkedAnswer{scope: "0 resolved site(s) in 0 of 1 linked repositories; " + serverNotAsked}
	if !h.addRouteCallers(ctx, &ans, []grove.SymbolRecord{{Name: "LGIPOL01", Kind: "program", Language: "cobol", FilePath: "lgipol01.cbl"}}, nil) {
		t.Fatal("the server was not asked about a program")
	}
	if text := strings.Join(ans.lines, "\n"); !strings.Contains(text, "callers of program LGIPOL01") || !strings.Contains(text, "lgtestp1.cbl:72") ||
		strings.Contains(ans.scope, "not asked") || !strings.HasPrefix(ans.scope, "0 resolved site(s) in 0 of 1 linked repositories; callers of program LGIPOL01: 1 in 1 of 3") {
		t.Fatalf("%s\n%s", text, ans.scope)
	}
}

// The configuration repository puts the service under /accounts. The
// gateway asks for it there, and the service's own code says /current.
func TestBasePathFromAConfigurationRepository(t *testing.T) {
	const served, asked = "http:PUT /current", "http:PUT /api/accounts/current"
	base := forward("/accounts", "/", "account-service", 18)
	for i := range base {
		base[i].File, base[i].Via = "shared/account-service.yml", boundary.BasePathVia
	}
	rules := forward("/api/accounts", "/accounts", "account-service", 24)
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/config", Defs: append(base, rules...)},
		linkserver.Bundle{Repo: "example.org/web", Refs: []linkserver.Site{
			{Key: asked, File: "main.js", Line: 870, Text: "$.ajax({", Via: "jquery"},
			{Key: "http:PUT /accounts/current", File: "Client.java", Line: 12, Text: "save(a)", Via: "feign", Target: "account-service"}}},
		linkserver.Bundle{Repo: "example.org/accounts", Defs: []linkserver.Def{route(served, "PUT /current", "Account.java", "account-service")}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	ctx := context.Background()
	lines, _, _ := h.routeCallers(ctx, server, []servedRoute{{Key: served, Name: "PUT /current", Handler: "Account.save", Service: "account-service"}})
	text := strings.Join(lines, "\n")
	for _, want := range []string{"main.js:870", "as /api/accounts/current through the gateway rule at example.org/config:application.yml:24",
		"Client.java:12", "as /accounts/current under the base path set at example.org/config:shared/account-service.yml:18"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for _, path := range []string{"PUT /api/accounts/current", "PUT /accounts/current"} {
		if out := h.serverRoute(ctx, path); !strings.Contains(out, "is served by example.org/accounts@") || strings.Contains(out, "no uploaded repository serves") {
			t.Errorf("%s:\n%s", path, out)
		}
	}
	res, err := TraceRoute(ctx, server, "PUT accounts/current", TraceOptions{Up: true})
	if err != nil || !strings.Contains(res.Text(), "main.js:870") || !strings.Contains(res.Text(), "asked for as PUT /accounts/current, under the base path set at example.org/config:shared/account-service.yml:18") {
		t.Errorf("%v\n%s", err, res.Text())
	}
}

// The page posts to its own server, which posts to the orders service. Both
// serve POST /orders, and only the second call is one to the service.
func TestACallToTheOwnServerIsNoCallToAnother(t *testing.T) {
	const orders = "http:POST /orders"
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/web", Defs: []linkserver.Def{route(orders, "POST /orders", "api.js", "web", linkserver.Reach{Key: orders, Target: "orders", File: "api.js", Line: 128})},
			Refs: []linkserver.Site{
				{Key: orders, File: "page.js", Line: 94, Text: "$.ajax({", Via: "jquery", Own: true},
				{Key: orders, File: "api.js", Line: 128, Text: "request(options)", Via: "request", Target: "orders", Reached: []string{orders}}}},
		linkserver.Bundle{Repo: "example.org/orders", Defs: []linkserver.Def{route(orders, "POST /orders", "Orders.java", "orders")}})
	h := &Handler{Root: t.TempDir(), Cfg: &config.Config{WorkspaceServer: server}}
	lines, _, scope := h.routeCallers(context.Background(), server, []servedRoute{{Key: orders, Name: "POST /orders", Handler: "Orders.create", Service: "orders"}})
	if text := strings.Join(lines, "\n"); !strings.Contains(text, "api.js:128") || strings.Contains(text, "page.js:94") || !strings.Contains(scope, "1 call(s) in 1 of 2") {
		t.Fatalf("%s\n%s", text, scope)
	}
	res, err := TraceRoute(context.Background(), server, "POST /orders", TraceOptions{Up: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range res.Roots {
		if root.Repo == "example.org/orders" {
			if len(root.CalledBy) != 1 || root.CalledBy[0].Call.Line != 128 || len(root.CalledBy[0].CalledBy) != 1 || root.CalledBy[0].CalledBy[0].Call.Line != 94 {
				t.Fatalf("%s", res.Text())
			}
		}
	}
}
