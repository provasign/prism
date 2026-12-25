package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

// An Express service and a JavaScript application share no code. Change
// impact on a handler of the service lists the application's calls to
// it, from the link server. The route is declared in another file than
// the handler, and mounted under a prefix in a third.
func TestLinkServerNodeRouteCallers(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	repo := func(name, yaml string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\nnode_modules/\n")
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
	orders := repo("orders", "version: 2\nworkspace_server: "+server+"\n", map[string]string{
		"package.json": `{ "name": "orders", "version": "1.0.0", "main": "src/app.js" }` + "\n",
		"src/app.js": `const express = require('express');
const ordersRouter = require('./routes/orders');

const app = express();
app.use('/api/orders', ordersRouter);

app.get('/health', function health(req, res) {
  res.send('ok');
});

module.exports = app;
`,
		"src/routes/orders.js": `const { Router } = require('express');
const orders = require('../controllers/orders');

const router = Router();
router.get('/:id', orders.get);
router.post('/', orders.create);

module.exports = router;
`,
		"src/controllers/orders.js": `function get(req, res) {
  res.json(load(req.params.id));
}

function create(req, res) {
  res.status(201).end();
}

function load(id) {
  return { id };
}

module.exports = { get, create };
`})
	web := repo("web", "version: 2\n", map[string]string{
		"package.json": `{ "name": "web", "version": "1.0.0" }` + "\n",
		"src/config.js": `module.exports = {
  ordersUrl: process.env.ORDERS_URL || 'http://orders:8080',
};
`,
		"src/orders.js": `const axios = require('axios');
const config = require('./config');

async function show(id) {
  return axios.get(config.ordersUrl + '/api/orders/' + id);
}

async function place(order) {
  return fetch(` + "`${config.ordersUrl}/api/orders`" + `, { method: 'POST', body: JSON.stringify(order) });
}

module.exports = { show, place };
`})
	b := pushConsumer(t, web, server, "example.org/shop/web")
	if !bundleHasKey(b, "http:GET /api/orders/{}") {
		t.Fatalf("the web bundle has no call to the route: %+v", b.Refs)
	}
	out := libraryImpact(t, orders, "get")
	requireLines(t, out,
		"// HTTP callers of GET /api/orders/:id (served by get), matched by service name or by method and path, not resolved by a compiler:",
		"example.org/shop/web:src/orders.js:5: return axios.get(config.ordersUrl + '/api/orders/' + id);  [in show]  [HTTP call, axios, to orders, this service]",
		"HTTP callers of GET /api/orders/:id: 1 call(s) in 1 of 1 uploaded repositories",
	)
	out = libraryImpact(t, orders, "create")
	requireLines(t, out, "example.org/shop/web:src/orders.js:9: return fetch(`${config.ordersUrl}/api/orders`, { method: 'POST', body: JSON.stringify(order) });  [in place]  [HTTP call, fetch, to orders, this service]")
	// A function that serves nothing.
	out = libraryImpact(t, orders, "load")
	if strings.Contains(out, "HTTP callers") {
		t.Fatalf("a function that serves no route got HTTP callers:\n%s", out)
	}
}
