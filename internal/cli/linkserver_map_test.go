package cli

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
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
