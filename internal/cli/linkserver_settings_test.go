package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// The code calls "${ORDERS_ADDR}/orders", and a repository of deployment
// files says where that is. Two systems each have a web, an API_URL and a
// deployment: neither's addresses are the other's.
func TestCallsThroughSettingsOfAnotherRepository(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	repo := func(name string, files map[string]string) string {
		dir := filepath.Join(base, strings.ReplaceAll(name, "/", "_"))
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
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
	service := func(name string, routes string) map[string]string {
		return map[string]string{"package.json": `{ "name": "` + name + `" }`, "app.js": "const app = require('express')();\n" + routes}
	}
	const handler = "', function get(req, res) { res.end(); });\n"
	orders := repo("shop/orders", service("orders", "function listOrders(req, res) { res.end(); }\napp.get('/orders', listOrders);\n"))
	billing := repo("bank/billing", service("billing", "app.get('/bills"+handler+"app.get('/orders"+handler))
	web := func(calls string) map[string]string {
		return service("web", "app.get('/page', async function page(req, res) {\n"+calls+"});\n")
	}
	shopWeb := repo("shop/web", web("  await fetch(`${process.env.ORDERS_ADDR}/orders`);\n  await fetch(`${process.env.API_URL}/orders`);\n"))
	bankWeb := repo("bank/web", web("  await fetch(`${process.env.API_URL}/bills`);\n  await fetch(`${process.env.API_URL}/orders`);\n  await fetch(`${process.env.NOWHERE_URL}/bills`);\n"))
	deploy := func(env string) map[string]string {
		return map[string]string{"web.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  template:\n    spec:\n      containers:\n        - name: web\n          env:\n" + env}
	}
	shopDeploy := repo("shop/deploy", deploy("            - name: ORDERS_ADDR\n              value: http://orders:8080\n            - name: API_URL\n              value: http://orders:8080\n            - name: PARTNER_TOKEN\n              value: s3cret-value\n"))
	bankDeploy := repo("bank/deploy", deploy("            - name: API_URL\n              value: http://billing.bank.svc.cluster.local/\n"))
	push := func(dir, name string) {
		t.Helper()
		t.Chdir(dir)
		var rc int
		errOut := captureStderr(func() {
			captureStdout(func() { rc = workspaceExport(true, []string{"--repo", "example.org/" + name}) })
		})
		if rc != 0 {
			t.Fatalf("push %s: %s", name, errOut)
		}
	}
	for dir, name := range map[string]string{orders: "shop/orders", billing: "bank/billing", shopWeb: "shop/web", bankWeb: "bank/web", shopDeploy: "shop/deploy", bankDeploy: "bank/deploy"} {
		push(dir, name)
	}
	trace := func(args ...string) string {
		t.Helper()
		var rc int
		out := captureStdout(func() { rc = workspaceTrace(append(args, "--server", server)) })
		if rc != 0 {
			t.Fatalf("trace %v rc=%d\n%s", args, rc, out)
		}
		return out
	}
	// Down: each web's API_URL is its own system's.
	down := trace("GET /page", "--down")
	shop, bank, ok := strings.Cut(down, "served by example.org/shop/web@")
	if !ok {
		t.Fatalf("no trace of the shop's page:\n%s", down)
	}
	if strings.Contains(shop, "example.org/shop/orders@") { // printed first or second: order the halves
		shop, bank = bank, shop
	}
	if !strings.Contains(down, "[service orders by ORDERS_ADDR, set at example.org/shop/deploy:web.yaml:11]") ||
		!strings.Contains(down, "[service billing by API_URL, set at example.org/bank/deploy:web.yaml:11]") {
		t.Fatalf("settings of another repository were not followed:\n%s", down)
	}
	// Up: who calls the shop's orders. The bank's call to the same method
	// and path goes to billing, and is not listed.
	up := trace("GET /orders", "--up")
	at := strings.Index(up, "served by example.org/shop/orders@")
	if at < 0 {
		t.Fatalf("no trace of orders:\n%s", up)
	}
	mine := up[at:]
	if i := strings.Index(mine, "served by example.org/bank/billing@"); i >= 0 {
		mine = mine[:i]
	}
	if n := strings.Count(mine, "<- example.org/shop/web:app.js:"); n != 2 || strings.Contains(mine, "<- example.org/bank/web") {
		t.Fatalf("callers of the shop's orders: %d of its own web, want 2 and none of the bank's:\n%s", n, mine)
	}
	// A setting nobody gives an address is matched by its path, as before.
	if bills := trace("GET /bills", "--up"); !strings.Contains(bills, "example.org/bank/web:app.js:5") || strings.Contains(bills, "NOWHERE_URL, set") {
		t.Fatalf("a setting with no address:\n%s", bills)
	}
	// change-impact says the same.
	t.Chdir(orders)
	impact := captureStdout(func() { cmdChangeImpact([]string{"listOrders", "--format", "text"}) })
	if !strings.Contains(impact, "to orders, this service by ORDERS_ADDR, set at example.org/shop/deploy:web.yaml:11") {
		t.Fatalf("change-impact does not name the setting:\n%s", impact)
	}
	// Nothing but addresses is in the upload.
	t.Chdir(shopDeploy)
	out := captureStdout(func() { workspaceExport(false, nil) })
	var b linkserver.Bundle
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "s3cret") || strings.Contains(out, "PARTNER_TOKEN") || b.Boundaries.Settings != 2 {
		t.Fatalf("the upload of a deployment repository holds more than addresses:\n%s", out)
	}
	if b.Downgrade(7); strings.Contains(string(mustJSON(t, b)), "setting:") {
		t.Fatal("a format 7 bundle holds settings")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
