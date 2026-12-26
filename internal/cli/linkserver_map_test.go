package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// What no code says, the organisation's service map does: which service a
// public host is, which repository it is in, whose the other hosts are,
// and which names are one queue. It counts from one repository only.
func TestServiceMapOfTheOrganisation(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	store, err := linkserver.Open(filepath.Join(base, "store"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(linkserver.NewServer(store, linkserver.ServerOptions{ServiceMap: "example.org/platform/services"}).Handler())
	defer srv.Close()
	push := func(name string, files map[string]string) (dir, errOut string) {
		t.Helper()
		dir = filepath.Join(base, strings.ReplaceAll(name, "/", "_"))
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
		writeCLIFile(t, dir, "prism.yaml", "version: 2\nworkspace_server: "+srv.URL+"\n")
		for rel, src := range files {
			writeCLIFile(t, dir, rel, src)
		}
		commitAll(t, dir)
		gitIn(t, dir, "remote", "add", "origin", "https://example.org/"+name+".git")
		t.Chdir(dir)
		var rc int
		errOut = captureStderr(func() {
			captureStdout(func() { cmdIndex([]string{dir}); rc = workspaceExport(true, nil) })
		})
		if rc != 0 {
			t.Fatalf("push %s: %s", name, errOut)
		}
		return dir, errOut
	}
	orders, _ := push("old/om-backend", map[string]string{"package.json": `{ "name": "om" }`,
		"app.js": "const app = require('express')();\nfunction listOrders(req, res) { res.end(); }\napp.get('/orders', listOrders);\n"})
	push("other/copy", map[string]string{"package.json": `{ "name": "copy" }`,
		"app.js": "const app = require('express')();\nfunction listCopies(req, res) { res.end(); }\napp.get('/orders', listCopies);\n"})
	push("shop/web", map[string]string{"package.json": `{ "name": "web" }`, "app.js": `const app = require('express')();
const amqp = require('amqplib');
app.get('/page', async function page(req, res) {
  await fetch('https://orders.example.com/orders');
  await fetch(` + "`${process.env.LEGACY_HOST}/orders`" + `);
  await fetch('https://api.partner.com/pay');
  await fetch('https://nobody.example.net/x');
  channel.sendToQueue(process.env.PAYMENT_QUEUE, Buffer.from('x'));
});
`})
	push("pay/worker", map[string]string{"package.json": `{ "name": "worker" }`,
		"worker.js": "const amqp = require('amqplib');\nfunction take(msg) {}\nchannel.consume('PAYMENT.REQUEST', take);\n"})
	const theMap = `services:
  orders:
    repository: example.org/old/om-backend
    hosts: [orders.example.com]
    settings: [LEGACY_HOST]
external: ["*.partner.com"]
queues:
  PAYMENT.REQUEST: ["${PAYMENT_QUEUE}"]
`
	trace := func(args ...string) string {
		t.Helper()
		var rc int
		out := captureStdout(func() { rc = workspaceTrace(append(args, "--server", srv.URL)) })
		if rc != 0 {
			t.Fatalf("trace %v rc=%d\n%s", args, rc, out)
		}
		return out
	}
	// A map in another repository is not taken, and its owner is told.
	if _, said := push("rogue/map", map[string]string{"prism-services.yaml": strings.Replace(theMap, "old/om-backend", "other/copy", 1)}); !strings.Contains(said, "did not take this repository's prism-services.yaml") {
		t.Fatalf("a map from a repository the operator did not name: %s", said)
	}
	if out := trace("GET /page", "--down"); strings.Contains(out, "prism-services.yaml") {
		t.Fatalf("a rogue map was used:\n%s", out)
	}
	if _, said := push("platform/services", map[string]string{"prism-services.yaml": theMap + "teams: [a]\n"}); strings.Contains(said, "did not take") || !strings.Contains(said, `"teams" is not read`) {
		t.Fatalf("the organisation's map: %s", said)
	}
	down := trace("GET /page", "--down")
	requireLines(t, down,
		"[service orders by orders.example.com, set at example.org/platform/services:prism-services.yaml:4]",
		"[service orders by LEGACY_HOST, set at example.org/platform/services:prism-services.yaml:5]",
		"served by example.org/old/om-backend@",
		"outside the organisation: api.partner.com, as example.org/platform/services:prism-services.yaml:6 says",
		"no uploaded repository serves it",
		"taken by example.org/pay/worker@",
	)
	if strings.Contains(down, "example.org/other/copy") {
		t.Fatalf("the route of another service with the same path was followed:\n%s", down)
	}
	// Up, from the route and from the queue.
	up := trace("GET /orders", "--up")
	_, mine, _ := strings.Cut(up, "served by example.org/old/om-backend@")
	mine, _, _ = strings.Cut(mine, "served by example.org/other/copy@")
	if strings.Count(mine, "<- example.org/shop/web:app.js:") != 2 {
		t.Fatalf("callers of orders:\n%s", up)
	}
	if out := trace("topic PAYMENT.REQUEST", "--up"); !strings.Contains(out, "<- example.org/shop/web:app.js:8") {
		t.Fatalf("senders under the queue's other name:\n%s", out)
	}
	t.Chdir(orders)
	impact := captureStdout(func() { cmdChangeImpact([]string{"listOrders", "--format", "text"}) })
	requireLines(t, impact,
		"to orders, this service by orders.example.com, set at example.org/platform/services:prism-services.yaml:4",
		"to orders, this service by LEGACY_HOST, set at example.org/platform/services:prism-services.yaml:5")
}

// A server that takes few requests is waited for, nothing is told to have
// no answer, a proxy is no call, and a client that is handed its address
// goes where the deployment says.
func TestTraceUnderARateLimit(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	store, err := linkserver.Open(filepath.Join(base, "store"))
	if err != nil {
		t.Fatal(err)
	}
	var refused, asked, single atomic.Int64
	oldServer := atomic.Bool{}
	h := linkserver.NewServer(store, linkserver.ServerOptions{ServiceMap: "example.org/platform/map"}).Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if oldServer.Load() && r.URL.Path == "/link/define" { // one key at a time
			body, _ := io.ReadAll(r.Body)
			body = bytes.Replace(body, []byte(`"keys"`), []byte(`"unread"`), 1)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
			single.Add(1)
		}
		rec := &statusOf{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		if rec.code == http.StatusTooManyRequests {
			refused.Add(1)
		}
	}))
	defer srv.Close()
	push := func(name string, files map[string]string) {
		t.Helper()
		dir := filepath.Join(base, strings.ReplaceAll(name, "/", "_"))
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
		writeCLIFile(t, dir, "prism.yaml", "version: 2\nworkspace_server: "+srv.URL+"\n")
		for rel, src := range files {
			writeCLIFile(t, dir, rel, src)
		}
		commitAll(t, dir)
		gitIn(t, dir, "remote", "add", "origin", "https://example.org/"+name+".git")
		t.Chdir(dir)
		rc := 1
		said := captureStderr(func() { captureStdout(func() { cmdIndex([]string{dir}); rc = workspaceExport(true, nil) }) })
		if rc != 0 {
			t.Fatalf("push %s: %s", name, said)
		}
	}
	const server = "const app = require('express')();\n"
	push("shop/orders", map[string]string{"package.json": `{ "name": "orders" }`, "app.js": server +
		"app.get('/', function root(req, res) { res.end(); });\napp.get('/health', function health(req, res) { res.end(); });\napp.get('/v2/orders', function list(req, res) { res.end(); });\n"})
	push("shop/deploy", map[string]string{"web.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  template:\n    spec:\n      containers:\n        - name: web\n          env:\n            - name: ORDERS_URL\n              value: http://orders:8080\n"})
	push("platform/map", map[string]string{"prism-services.yaml": "services:\n  billing:\n    hosts: [billing.example.com]\nexternal: [\"*.partner.com\"]\n"})
	calls := ""
	for i := range 12 {
		calls += "  await fetch('https://api.partner.com/pay" + strconv.Itoa(i) + "');\n"
	}
	push("shop/web", map[string]string{"package.json": `{ "name": "web" }`,
		"env.js":    "export function env(name) { const v = process.env[name]; if (!v) throw new Error(name); return v; }\n",
		"client.js": "export function ordersClient(url) {\n  return { list: () => fetch(`${url}/v2/orders`) };\n}\n",
		"app.js": "import { ProxyAgent, setGlobalDispatcher } from 'undici';\nimport { ordersClient } from './client';\nimport { env } from './env';\n" + server +
			"setGlobalDispatcher(new ProxyAgent(process.env.HTTPS_PROXY));\nconst orders = ordersClient(env('ORDERS_URL'));\n" +
			"app.get('/page', async function page(req, res) {\n" + calls + "  await fetch(`${process.env.OTHER_URL}/health`);\n});\n"})
	trace := func(args ...string) string {
		t.Helper()
		rc := 1
		out := captureStdout(func() { rc = workspaceTrace(append(args, "--server", srv.URL)) })
		if rc != 0 {
			t.Fatalf("trace %v rc=%d\n%s", args, rc, out)
		}
		return out
	}
	// An older application: its own class for its settings, the whole URL in
	// one of them, and Java's own client.
	push("old/batch", map[string]string{"src/main/java/com/acme/Batch.java": `package com.acme;
import java.net.HttpURLConnection;
import java.net.URL;
public class Batch {
    void run() throws Exception {
        URL url = new URL(Settings.get("batch.orders.url"));
        HttpURLConnection c = (HttpURLConnection) url.openConnection();
        c.getResponseCode();
    }
}
`, "src/main/resources/partners.properties": "batch.orders.url=http://orders:8080/v2/orders\n"})
	h = linkserver.NewServer(store, linkserver.ServerOptions{ServiceMap: "example.org/platform/map", Rate: 4}).Handler()
	asked.Store(0)
	down := trace("GET /page", "--down")
	if n := strings.Count(down, "outside the organisation: api.partner.com"); n != 12 || strings.Contains(down, "not known") || strings.Contains(down, "example.org/shop/orders") {
		t.Fatalf("%d of 12 calls are outside; none is unknown, and none to another service's /health:\n%s", n, down)
	}
	if n := asked.Load() - refused.Load(); n > 12 {
		t.Errorf("a trace of 13 calls asked the server %d times", n)
	}
	if up := trace("GET /", "--up"); strings.Contains(up, "shop/web") {
		t.Fatalf("a proxy is a call of every service's root:\n%s", up)
	}
	if up := trace("GET /health", "--up"); strings.Contains(up, "shop/web") {
		t.Fatalf("a call to some service's /health is not to this one:\n%s", up)
	}
	if up := trace("GET /v2/orders", "--up"); !strings.Contains(up, "<- example.org/shop/web:client.js:2") || !strings.Contains(up, "by ORDERS_URL, set at example.org/shop/deploy:web.yaml:") {
		t.Fatalf("a client that is handed its address:\n%s", up)
	} else if !strings.Contains(up, "<- example.org/old/batch:src/main/java/com/acme/Batch.java:6") {
		t.Fatalf("a call whose whole URL is a setting:\n%s", up)
	}
	if up := trace("GET /pay1", "--up"); !strings.Contains(up, "outside the organisation: api.partner.com") {
		t.Fatalf("up, a route of somebody else's:\n%s", up)
	}
	// An older server answers one key at a time, to the same end.
	oldServer.Store(true)
	h = linkserver.NewServer(store, linkserver.ServerOptions{ServiceMap: "example.org/platform/map"}).Handler()
	if again := trace("GET /page", "--down"); again != down || single.Load() < 5 {
		t.Errorf("an older server, %d requests:\n%s\nwant\n%s", single.Load(), again, down)
	}
	if refused.Load() == 0 {
		t.Error("the server refused nothing: the limit was not tried")
	}
}

type statusOf struct {
	http.ResponseWriter
	code int
}

func (s *statusOf) WriteHeader(code int) { s.code = code; s.ResponseWriter.WriteHeader(code) }
