package cli

import (
	"compress/gzip"
	"io"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// A setting has an address in each environment. Where they all lead to one
// place that is where the call goes; where they do not, they are listed.
func TestSettingsPerEnvironment(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	store, err := linkserver.Open(filepath.Join(base, "store"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(linkserver.NewServer(store, linkserver.ServerOptions{ServiceMap: "example.org/platform/map"}).Handler())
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
	push("shop/orders", map[string]string{"package.json": `{ "name": "orders" }`, "app.js": server + "app.get('/v1/orders', function list(req, res) { res.end(); });\n"})
	push("shop/portal", map[string]string{"package.json": `{ "name": "portal" }`, "app.js": server + "app.get('/portal/v1/jobs', function jobs(req, res) { res.end(); });\n"})
	push("platform/map", map[string]string{"prism-services.yaml": `services:
  orders:
    hosts: [orders.example.com, orders-uat.example.com]
  portal:
    settings:
      PORTAL_API_URL: /portal/v1
external: ["*.partner.com", "*.courier.net"]
`})
	env := func(notice, status, orders, mixed, rates string) string {
		return "partner.notice.url=" + notice + "\npartner.status.url=" + status + "\norders.url=" + orders + "\nmixed.url=" + mixed + "\nrates.url=" + rates + "\n"
	}
	push("shop/desk", map[string]string{"package.json": `{ "name": "desk" }`,
		"config/env/PROD.properties": env("https://notice.partner.com/notices/N1", "https://status.courier.net/s", "https://orders.example.com", "https://a.example.net", "https://rates.example.net/r"),
		"config/env/UAT.properties":  env("https://uat-notice.partner.com/notices/N1", "https://uat.partner.com/s", "https://orders-uat.example.com", "https://b.example.org", "https://rates-uat.example.net/r"),
		"config/env/DR.properties":   env("https://dr.partner.com/notices/N1", "https://dr.courier.net/s", "https://orders.example.com", "https://a.example.net", "https://rates-dr.example.net/r"),
		"app.js": server + `const config = require('config');
app.get('/desk', async function desk(req, res) {
  await fetch(config.get('partner.notice.url'), { method: 'POST' });
  await fetch(config.get('partner.status.url'), { method: 'POST' });
  await fetch(` + "`${config.get('orders.url')}/v1/orders`" + `);
  await fetch(config.get('mixed.url'), { method: 'POST' });
  await fetch(config.get('rates.url'), { method: 'POST' });
  await fetch(` + "`${process.env.PORTAL_API_URL}/jobs`" + `);
});
`})
	// A Helm chart names it by where it is in the values, and a webhook's
	// secret stays where it is.
	values := func(orders, hook string) string {
		return "generic-service:\n  env:\n    ORDERS_API_URL: " + orders + "\n    CHAT_WEBHOOK_URL: " + hook + "\n"
	}
	// A placeholder where an environment has no address says nothing, and
	// does not stand in the way of production's.
	push("shop/packing", map[string]string{"package.json": `{ "name": "packing" }`,
		"config/packing.properties":      "labels.url=https://unknown\n",
		"config/DR/packing.properties":   "labels.url=https://unknown\n",
		"config/PROD/packing.properties": "labels.url=https://labels.partner.com/print/Batch\n",
		"app.js": server + `const config = require('config');
app.get('/packing', async function packing(req, res) {
  await fetch(config.get('labels.url'), { method: 'POST' });
});
`})
	const secret = "aBcD1234efGH5678ijKL9012"
	push("shop/site", map[string]string{"package.json": `{ "name": "site" }`,
		"helm_deploy/values-dev.yaml":  values("https://orders-dev.example.com", "https://hooks.chat.example/services/T01ABCDEF/"+secret),
		"helm_deploy/values-prod.yaml": values("https://orders.example.com", "https://hooks.chat.example/services/T01ABCDEF/"+secret),
		"app.js": server + "app.get('/site', async function site(req, res) {\n  await fetch(`${process.env.ORDERS_API_URL}/v1/orders`);\n  await fetch(process.env.CHAT_WEBHOOK_URL, { method: 'POST' });\n" +
			"  await fetch('https://hooks.chat.example/services/T01ABCDEF/" + secret + "', { method: 'POST' });\n  await fetch('http://printer:9000/Print/{id}/Now');\n});\n"})
	filepath.WalkDir(filepath.Join(base, "store"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			f, _ := os.Open(p)
			defer f.Close()
			var r io.Reader = f
			if z, err := gzip.NewReader(f); err == nil {
				r = z
			} else {
				f.Seek(0, 0)
			}
			if data, _ := io.ReadAll(r); strings.Contains(strings.ToLower(string(data)), strings.ToLower(secret)) {
				t.Errorf("the server holds the secret of a webhook: %s", p)
			}
		}
		return nil
	})
	trace := func(args ...string) string {
		t.Helper()
		rc := 1
		out := captureStdout(func() { rc = workspaceTrace(append(args, "--server", srv.URL)) })
		if rc != 0 {
			t.Fatalf("trace %v rc=%d\n%s", args, rc, out)
		}
		return out
	}
	down := trace("GET /desk", "--down")
	const prod = "set at example.org/shop/desk:config/env/PROD.properties:"
	requireLines(t, down,
		"-> POST /notices/N1  called at example.org/shop/desk:app.js:4: outside the organisation: notice.partner.com, as example.org/platform/map:prism-services.yaml:7 says; by partner.notice.url, "+prod+"1",
		"-> POST /s  called at example.org/shop/desk:app.js:5: outside the organisation: status.courier.net,",
		"-> GET /v1/orders  called at example.org/shop/desk:app.js:6  [service orders by orders.url, set at example.org/platform/map:prism-services.yaml:3]",
		"mixed.url leads to different places: a.example.net (example.org/shop/desk:config/env/PROD.properties:4), b.example.org (example.org/shop/desk:config/env/UAT.properties:4)",
		"-> POST /r  called at example.org/shop/desk:app.js:8: no uploaded repository serves it; it goes to rates.example.net by rates.url, "+prod+"5",
		"-> GET /portal/v1/jobs  called at example.org/shop/desk:app.js:9  [service portal by PORTAL_API_URL, set at example.org/platform/map:prism-services.yaml:6]")
	requireLines(t, trace("GET /packing", "--down"),
		"-> POST /print/Batch  called at example.org/shop/packing:app.js:4: outside the organisation: labels.partner.com, as example.org/platform/map:prism-services.yaml:7 says; by labels.url, set at example.org/shop/packing:config/PROD/packing.properties:1")
	requireLines(t, trace("GET /site", "--down"),
		"-> GET /v1/orders  called at example.org/shop/site:app.js:3  [service orders by ORDERS_API_URL, set at example.org/platform/map:prism-services.yaml:3]",
		"-> POST /services/{}/{}", "-> GET /Print/{}/Now", "no uploaded repository serves it; it goes to printer")
	requireLines(t, trace("GET /v1/orders", "--up"), "<- example.org/shop/desk:app.js:6")
	requireLines(t, trace("GET /portal/v1/jobs", "--up"), "<- example.org/shop/desk:app.js:9")
}
