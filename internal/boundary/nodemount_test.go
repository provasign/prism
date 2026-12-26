package boundary

import (
	"strings"
	"testing"
)

// routesOf lists what the fixture serves: "GET /path file:line".
func (f *jsFixture) routesOf(only ...string) string {
	res := f.run(only...)
	var out []string
	for _, e := range res.Endpoints {
		if e.Role == Serves {
			out = append(out, e.Method+" "+e.Path+" "+e.File+":"+itoa(e.Line))
		}
	}
	for _, g := range res.Gaps {
		out = append(out, "gap "+g.File+":"+itoa(g.Line)+" "+g.Why)
	}
	return strings.Join(out, "\n")
}

func expectRoutes(t *testing.T, got, want string) {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(want, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if want = strings.Join(lines, "\n"); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// A router a function makes is mounted by calling the function.
func TestNodeRouterFactories(t *testing.T) {
	var f jsFixture
	f.file("shop/server.ts", `import express, { type Request } from 'express';
import { createOrdersRouter, createAdminRouter as admin } from './orders/routes.js';
import createHealth from './health';
import { auditRouter } from './routers';

const BASE = '/v2';
export function createServer(db: Db) {
  const app = express();
  app.use(express.json());
  app.use('/sales/v2', createOrdersRouter());
  app.use('/admin', requireRole('admin'), admin(db));
  app.use(createHealth());
  app.use(BASE, auditRouter);
  const users = createUsers(db);
  app.use('/users', users);
  app.get('/ready', (req, res) => { res.send('ok'); });
  return app;
}

function createUsers(db: Db): Router {
  const router: Router = express.Router();
  router.get('/:id', (req, res) => { res.json(db.user(req.params.id)); });
  return router;
}`)
	f.file("shop/orders/routes.ts", `import { Router } from 'express';
export function createOrdersRouter(): Router {
  const router = Router();
  const lines = Router();
  router.get('/', (_req, res) => { res.json([]); });
  router.post('/search', async (req, res) => { res.json({}); });
  router.use('/lines', lines);
  lines.put('/:n', (req, res) => {});
  return router;
}
export const createAdminRouter = (db: Db): Router => {
  const router = Router();
  router.delete('/cache', (req, res) => {});
  return router;
};`)
	f.file("shop/health.ts", `import { Router } from 'express';
export default function () {
  const router = Router();
  router.get('/health', (req, res) => {});
  return router;
}`)
	f.file("shop/routers/index.ts", `export { auditRouter } from './audit';
export * from './other';`)
	f.file("shop/routers/audit.ts", `import { Router } from 'express';
export const auditRouter = Router();
auditRouter.get('/audit', (req, res) => {});`)
	f.file("shop/routers/other.ts", `import { Router } from 'express';
export const otherRouter = Router();
otherRouter.get('/other', (req, res) => {});`)
	want := `
	GET /health shop/health.ts:4
	GET /sales/v2 shop/orders/routes.ts:5
	POST /sales/v2/search shop/orders/routes.ts:6
	PUT /sales/v2/lines/:n shop/orders/routes.ts:8
	DELETE /admin/cache shop/orders/routes.ts:13
	GET /v2/audit shop/routers/audit.ts:3
	GET /ready shop/server.ts:16
	GET /users/:id shop/server.ts:22
	gap shop/routers/other.ts:3 a route of a router that nothing here is seen to mount`
	expectRoutes(t, f.routesOf(), want)

	// One file, on a laptop: the rest is read to find where it is mounted.
	read := func(file string) []string { return f.files[file] }
	var all []string
	for name := range f.files {
		all = append(all, name)
	}
	res := NodePartial([]string{"shop/orders/routes.ts"}, func() []string { return all }, nil, nil, read)
	if len(res.Endpoints) != 4 || res.Endpoints[1].Path != "/sales/v2/search" || len(res.Gaps) != 0 {
		t.Fatalf("one file: %+v %+v", res.Endpoints, res.Gaps)
	}
}

// A router mounted at a path that is not written here has no path, and one
// mounted twice has two.
func TestNodeRouterPrefixIsNotKnown(t *testing.T) {
	var f jsFixture
	f.file("app.js", `const express = require('express');
const config = require('config');
const { orders, users } = require('./routers');
const app = express();
app.use(config.basePath, orders);
app.use(`+"`/${tenant}/x`"+`, users);
app.use('/a', require('./both'));
app.use(['/b', '/c'], cors(), require('./both'));
app.use(auth, require('./plain'));`)
	f.file("routers.js", `const orders = require('express').Router();
const users = require('express').Router();
orders.get('/orders', h);
users.get('/users', h);
module.exports = { orders, users };`)
	f.file("both.js", `const router = require('express').Router();
router.get('/x', h);
module.exports = router;`)
	f.file("plain.js", `const router = require('express').Router();
router.get('/plain', h);
module.exports = router;`)
	expectRoutes(t, f.routesOf(), `
	GET /a/x both.js:2
	GET /b/x both.js:2
	GET /c/x both.js:2
	GET /plain plain.js:2
	gap routers.js:3 a route of a router mounted at a path that is not written out
	gap routers.js:4 a route of a router mounted at a path that is not written out`)
}

// A function given the application, or a router, fills it.
func TestNodeRegistrars(t *testing.T) {
	var f jsFixture
	f.file("src/index.ts", `import express from 'express';
import { registerUsers } from '@/users';
import * as reports from './reports';
const app = express();
const api = express.Router();
app.use('/api', api);
registerUsers(api, db);
reports.register(db, api);
require('./legacy')(app);
app.use('/made', makeRouter(app));
app.listen(80);`)
	f.file("src/users.ts", `import { Router } from 'express';
export function registerUsers(r: Router, db: Db) {
  r.get('/users', (req, res) => {});
}`)
	f.file("src/reports.ts", `export function register(db: Db, router: Router) {
  router.get('/reports', (req, res) => {});
}`)
	f.file("src/legacy.js", `module.exports = function (app) {
  app.get('/legacy', (req, res) => {});
};`)
	f.file("src/koa.js", `const Router = require('koa-router');
const router = new Router({ prefix: '/koa' });
router.get('/x', handler);
app.use(router.routes());`)
	expectRoutes(t, f.routesOf(), `
	GET /koa/x src/koa.js:3
	GET /legacy src/legacy.js:2
	GET /api/reports src/reports.ts:2
	GET /api/users src/users.ts:3`)
}

// Routers listed in an array and mounted in a loop; routes in a chain; a
// path from a nested setting; an index file that hands a module on; koa's
// mount.
func TestNodeRouterLists(t *testing.T) {
	var f jsFixture
	f.file("src/index.js", `const express = require('express');
const config = require('./config');
const { all } = require('./lists');
const extra = require('./extra');
const app = express();
const list = [
  { path: '/auth', route: require('./auth') },
  // only in development
  { path: '/users', route: require('./users') },
];
list.forEach((r) => {
  app.use(r.path, r.route);
});
for (const router of all) app.use(router.routes());
for (const { prefix, router } of extra.items) { app.use(prefix, router); }
app.use(config.api.prefix, require('./account'));
app.use(mount('/m', require('./mounted')));`)
	f.file("src/config.js", `module.exports = {
  web: { prefix: '/web' },
  api: {
    port: 80,
    prefix: '/api',
  },
};`)
	router := func(path string) string {
		return `const router = require('express').Router();
router.get('` + path + `', h);
module.exports = router;`
	}
	f.file("src/auth.js", router("/login"))
	f.file("src/users.js", `const router = require('express').Router();
router
  .get('/', h)
  .use(check)
  .post('/', validate({ a: [1, 2] }), h)
  .delete('/:id', h);
module.exports = router;`)
	f.file("src/lists.js", `const a = require('./a');
const all = [a];
module.exports = { all };`)
	f.file("src/a.js", router("/a"))
	f.file("src/extra.js", `module.exports = { items: [] };`)
	f.file("src/account/index.js", `module.exports = require('./routes');`)
	f.file("src/account/routes.js", `module.exports = function accountRoutes() {
  const router = require('express').Router();
  router.get('/me', h);
  return router;
};`)
	f.file("src/mounted.js", router("/x"))
	expectRoutes(t, f.routesOf(), `
	GET /a src/a.js:2
	GET /api/me src/account/routes.js:3
	GET /auth/login src/auth.js:2
	GET /m/x src/mounted.js:2
	GET /users src/users.js:2
	POST /users src/users.js:5
	DELETE /users/:id src/users.js:6`)
}
