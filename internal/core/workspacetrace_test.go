package core

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
)

// traceServer serves the given uploads and returns the server's address.
func traceServer(t *testing.T, bundles ...linkserver.Bundle) string {
	t.Helper()
	store, err := linkserver.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bundles {
		b.Format, b.SHA, b.Ref = linkserver.FormatVersion, "0123abc", "main"
		if err := store.Put(b); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(store.Handler("s3cret"))
	t.Cleanup(srv.Close)
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	return srv.URL
}

func route(key, name, file, service string, reaches ...linkserver.Reach) linkserver.Def {
	return linkserver.Def{Key: key, Kind: "http-route", Name: name, File: file, Line: 3, Via: "node", Service: service, Reaches: reaches}
}

// call is a call that names a service, as an upload records it: once under
// the route's key and once under the service's.
func call(key, target, file string, line int, reached ...string) []linkserver.Site {
	site := linkserver.Site{Key: key, File: file, Line: line, Text: "call()", Target: target, Via: "axios", Reached: reached}
	named := site
	named.Key, named.Route = "httpsvc:"+target, key
	return []linkserver.Site{site, named}
}

// A web application serves POST /orders and, inside it, calls the orders
// service's POST /orders. The two routes have one key. The call names
// orders, so it is a call to orders and not the application calling itself.
func TestTraceDoesNotMatchACallToAnotherServiceByPath(t *testing.T) {
	const key = "http:POST /orders"
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/shop/web",
			Defs: []linkserver.Def{route(key, "POST /orders", "api/orders.js", "web", linkserver.Reach{Key: key, Target: "orders", File: "api/orders.js", Line: 9})},
			Refs: call(key, "orders", "api/orders.js", 9, key)},
		linkserver.Bundle{Repo: "example.org/shop/orders", Defs: []linkserver.Def{route(key, "POST /orders", "src/orders.js", "orders")}})
	res, err := TraceRoute(context.Background(), server, "POST /orders", TraceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	out := res.Text()
	t.Log(out)
	if len(res.Roots) != 2 {
		t.Fatalf("%d roots, want the two repositories that serve it", len(res.Roots))
	}
	for _, n := range res.Roots {
		switch n.Repo {
		case "example.org/shop/web":
			if len(n.CalledBy) != 0 || len(n.Calls) != 1 || n.Calls[0].Repo != "example.org/shop/orders" || n.Calls[0].Match != "service orders" {
				t.Fatalf("web: calls %+v, called by %+v", n.Calls, n.CalledBy)
			}
		case "example.org/shop/orders":
			if len(n.Calls) != 0 || len(n.CalledBy) != 1 || n.CalledBy[0].Repo != "example.org/shop/web" || n.CalledBy[0].Call.File != "api/orders.js" {
				t.Fatalf("orders: calls %+v, called by %+v", n.Calls, n.CalledBy)
			}
		default:
			t.Fatalf("root %q", n.Repo)
		}
	}
}

// A gateway puts /uaa before the path the service declares; two services
// call each other; a trace ends where it has been and at its depth.
func TestTracePrefixCycleAndDepth(t *testing.T) {
	const (
		users    = "http:POST /users"
		uaaUsers = "http:POST /uaa/users"
		create   = "http:POST /accounts"
		notify   = "http:POST /notify"
	)
	server := traceServer(t,
		linkserver.Bundle{Repo: "example.org/bank/account",
			Defs: []linkserver.Def{route(create, "POST /accounts", "a.js", "account-service", linkserver.Reach{Key: uaaUsers, Target: "auth-service", File: "a.js", Line: 7})},
			Refs: call(uaaUsers, "auth-service", "a.js", 7, create)},
		linkserver.Bundle{Repo: "example.org/bank/auth",
			Defs: []linkserver.Def{route(users, "POST users", "u.js", "auth-service", linkserver.Reach{Key: notify, Target: "notifier", File: "u.js", Line: 8})},
			Refs: call(notify, "notifier", "u.js", 8, users)},
		linkserver.Bundle{Repo: "example.org/bank/notifier",
			Defs: []linkserver.Def{route(notify, "POST /notify", "n.js", "notifier", linkserver.Reach{Key: create, Target: "account-service", File: "n.js", Line: 5})},
			Refs: call(create, "account-service", "n.js", 5, notify)})
	res, err := TraceRoute(context.Background(), server, "POST /accounts", TraceOptions{Down: true})
	if err != nil {
		t.Fatal(err)
	}
	out := res.Text()
	t.Log(out)
	for _, want := range []string{
		"-> POST /users  called at example.org/bank/account:a.js:7  [service auth-service, under /uaa]",
		"-> POST /notify  called at example.org/bank/auth:u.js:8  [service notifier]",
		"-> POST /accounts  called at example.org/bank/notifier:n.js:5  [service account-service]",
		"(shown above)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("trace is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "called by") || strings.Count(out, "served by example.org/bank/account@") != 2 {
		t.Fatalf("a cycle was followed round, or the other direction printed:\n%s", out)
	}
	// Up from the far end, one service away.
	res, err = TraceRoute(context.Background(), server, "POST /users", TraceOptions{Up: true, Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	out = res.Text()
	t.Log(out)
	if !strings.Contains(out, "inside POST /accounts  served by example.org/bank/account@") || strings.Contains(out, "example.org/bank/notifier") {
		t.Fatalf("up, depth 1:\n%s", out)
	}
	if _, err := TraceRoute(context.Background(), server, "accounts", TraceOptions{}); err == nil {
		t.Fatal("a name that is no route gave no error")
	}
}
