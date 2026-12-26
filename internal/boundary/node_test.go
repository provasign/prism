package boundary

import (
	"fmt"
	"strings"
	"testing"
)

type jsFixture struct {
	files    map[string][]string
	syms     []Symbol
	packages []string
}

func (f *jsFixture) file(name, src string, syms ...string) {
	if f.files == nil {
		f.files = map[string][]string{}
	}
	f.files[name] = strings.Split(src, "\n")
	if strings.HasSuffix(name, "package.json") {
		f.packages = append(f.packages, name)
	}
	for _, s := range syms {
		var kind, qualified string
		var line, end int
		fmt.Sscanf(s, "%s %s %d %d", &kind, &qualified, &line, &end)
		sym := Symbol{Kind: kind, Qualified: qualified, Name: qualified, File: name, Line: line, End: end, Key: "npm:" + qualified}
		if i := strings.LastIndexByte(qualified, '.'); i >= 0 {
			sym.Name, sym.Parent = qualified[i+1:], qualified[:i]
		}
		f.syms = append(f.syms, sym)
	}
}

func (f *jsFixture) run(only ...string) Result {
	var files []string
	for name := range f.files {
		if !strings.HasSuffix(name, ".json") && (len(only) == 0 || only[0] == name) {
			files = append(files, name)
		}
	}
	return Node(files, func() []string { return f.packages }, f.syms, func(file string) []string { return f.files[file] })
}

func TestNodeExpressRoutes(t *testing.T) {
	var f jsFixture
	f.file("orders/package.json", `{ "name": "@acme/orders-service", "version": "1.0.0" }`)
	f.file("orders/src/app.js", `const express = require('express')
  , usersRouter = require('./routes/users');
const app = express();
const admin = express.Router();

app.use(express.json());
app.use('/api/users', authenticate, usersRouter);
app.use('/admin', admin);
admin.delete('/cache', (req, res) => res.end());
app.get('/health', (req, res) => res.send('ok'));
app.get('env');
// app.get('/old', gone);
app.all('/proxy/*', forward);
app.route('/books')
  .get(listBooks)
  .post(addBook);
module.exports = app;`)
	f.file("orders/src/routes/users.js", `const { Router } = require('express');
const users = require('../controllers/users');
const axios = require('axios');
const router = Router();

router.get('/', users.list);
router.get('/:id', users.get);
router.post('/', validate(schema), users.create);
router.put(PATHS.update, users.update);
axios.get('/not-a-route', handler);

module.exports = router;`)
	f.file("orders/src/controllers/users.js", `async function list(req, res) {}
async function get(req, res) {}
async function create(req, res) {}
module.exports = { list, get, create };`, "function list 1 1", "function get 2 2", "function create 3 3")
	checkHTTP(t, f.run(), `
	serves http:DELETE /admin/cache | DELETE /admin/cache of orders-service | node | orders/src/app.js:9 
	serves http:GET /health | GET /health of orders-service | node | orders/src/app.js:10 
	serves http:* /proxy/{} | * /proxy/* of orders-service | node | orders/src/app.js:13 
	serves http:GET /books | GET /books of orders-service | node | orders/src/app.js:14 
	serves http:POST /books | POST /books of orders-service | node | orders/src/app.js:14 
	serves http:GET /api/users | GET /api/users of orders-service | node | orders/src/routes/users.js:6 list
	serves http:GET /api/users/{} | GET /api/users/:id of orders-service | node | orders/src/routes/users.js:7 get
	serves http:POST /api/users | POST /api/users of orders-service | node | orders/src/routes/users.js:8 create
	calls http:GET /not-a-route | GET /not-a-route | axios | orders/src/routes/users.js:10 
	gap orders/src/routes/users.js:9 a route that is not written in this file`)
}

func TestNodeFastifyAndNestRoutes(t *testing.T) {
	var f jsFixture
	f.file("svc/package.json", `{"name": "order-service"}`)
	f.file("svc/app.js", `const AutoLoad = require('@fastify/autoload')
module.exports = async function (fastify, opts) {
  fastify.register(AutoLoad, { dir: path.join(__dirname, 'routes') })
  fastify.register(require('./plugins/reports'), { prefix: '/reports' })
}`)
	f.file("svc/routes/root.js", `module.exports = async function (fastify, opts) {
  fastify.post('/', async function (request, reply) {
    return request.body
  })
  fastify.route({
    method: 'GET',
    url: '/hugs/:id',
    handler: hugs
  })
}
async function hugs(request, reply) {}`, "function hugs 10 10")
	f.file("svc/routes/example/index.js", `module.exports = async function (fastify, opts) {
  fastify.get('/', async function (request, reply) { return 'x' })
}`)
	f.file("svc/plugins/reports.js", `module.exports = async function (fastify) {
  fastify.get('/daily', daily)
}
function daily() {}`, "function daily 4 4")
	f.file("api/src/main.ts", `async function bootstrap() {
  const app = await NestFactory.create(AppModule);
  app.setGlobalPrefix('api/v1');
}`)
	f.file("api/src/cats/cats.controller.ts", `@Controller('cats')
export class CatsController {
  @Get()
  findAll(): string { return ''; }

  @Get(':id')
  @UseGuards(AuthGuard)
  findOne(@Param('id') id: string) { return id; }

  @Post()
  @HttpCode(204)
  create(@Body() dto: CreateCatDto) {}

  helper() {}
}

@Controller({ path: 'dogs', version: '1' })
export class DogsController {
  @Delete(':id')
  remove() {}
}`, "class CatsController 1 15", "method CatsController.findAll 3 4", "method CatsController.findOne 6 8",
		"method CatsController.create 10 12", "method CatsController.helper 14 14",
		"class DogsController 17 21", "method DogsController.remove 19 20")
	checkHTTP(t, f.run(), `
	serves http:GET /api/v1/cats | GET /api/v1/cats | nestjs | api/src/cats/cats.controller.ts:3 CatsController.findAll
	serves http:GET /api/v1/cats/{} | GET /api/v1/cats/:id | nestjs | api/src/cats/cats.controller.ts:6 CatsController.findOne
	serves http:POST /api/v1/cats | POST /api/v1/cats | nestjs | api/src/cats/cats.controller.ts:10 CatsController.create
	serves http:DELETE /api/v1/dogs/{} | DELETE /api/v1/dogs/:id | nestjs | api/src/cats/cats.controller.ts:19 DogsController.remove
	serves http:GET /reports/daily | GET /reports/daily of order-service | node | svc/plugins/reports.js:2 daily
	serves http:GET /example | GET /example of order-service | node | svc/routes/example/index.js:2 
	serves http:POST / | POST / of order-service | node | svc/routes/root.js:2 
	serves http:GET /hugs/{} | GET /hugs/:id of order-service | node | svc/routes/root.js:5 hugs`)
}

func TestNodeHTTPCalls(t *testing.T) {
	var f jsFixture
	f.file("web/config/endpoints.js", `var util = require('util');
module.exports = {
  cartsUrl:  util.format("http://carts%s/carts", domain),
  ordersUrl: process.env.ORDERS_URL || 'http://orders:8080',
  usersUrl:  process.env.USERS_URL
};`)
	f.file("web/api/cart.js", `var async = require("async")
  , request = require("request")
  , endpoints = require("../config/endpoints");

function items(custId, cb) {
  request(endpoints.cartsUrl + "/" + custId + "/items", function (error, response, body) {});
}

function add(custId, item) {
  var options = {
    uri: endpoints.cartsUrl + "/" + custId + "/items",
    method: 'POST',
    json: true,
    body: item
  };
  request(options, function (error, response, body) {});
}

function order(body) {
  request.post({ url: endpoints.ordersUrl + "/orders", json: body }, done);
  request.get(endpoints.usersUrl + '/customers/' + body.customer);
  request.get(body.link, done);
  request.get(endpoints.ordersUrl + req.url.toString()).pipe(res);
}`, "function items 5 7", "function add 9 17", "function order 19 24")
	f.file("web/src/api.ts", `import axios from 'axios'
import ky from 'ky'

const BASE = import.meta.env.VITE_API_URL
const PRODUCTS = process.env.PRODUCT_SERVICE_URL || "http://localhost:3002/"
const api = axios.create({ baseURL: 'http://inventory/api', timeout: 500 })

export async function load(id: string) {
  const a = await fetch('/api/products')
  const b = await fetch(`+"`${PRODUCTS}ai/health`"+`)
  const c = await fetch(`+"`${BASE}/orders/${id}?expand=lines`"+`, { method: 'DELETE' })
  const d = await api.get(`+"`/stock/${id}`"+`)
  const e = await axios.post('http://billing.pay.svc.cluster.local/invoices', {})
  const g = await axios({ method: 'put', url: `+"`${baseUrl}/users/${id}`"+` })
  const h = await ky.get(somewhere)
  return fetch(url, options)
}`, "function load 8 17")
	f.file("web/src/users.service.ts", `@Injectable()
export class UsersService {
  private base = '/api/users';
  constructor(private http: HttpClient, private cache: Cache) {}

  list() { return this.http.get<User[]>(this.base); }
  rename(id: string) { return this.http.patch<User>(`+"`${this.base}/${id}`"+`, {}); }
  cached() { return this.cache.get('/api/users'); }
}`, "class UsersService 1 9", "method UsersService.list 6 6", "method UsersService.rename 7 7", "method UsersService.cached 8 8")
	checkHTTP(t, f.run(), `
	calls http:GET /carts/{}/items | GET /carts/{}/items to carts | request | web/api/cart.js:6 items
	calls http:POST /carts/{}/items | POST /carts/{}/items to carts | request | web/api/cart.js:16 add
	calls http:POST /orders | POST /orders to orders | request | web/api/cart.js:20 order
	calls http:GET /customers/{} | GET /customers/{} to ${USERS_URL} | request | web/api/cart.js:21 order
	calls http:GET /api/products | GET /api/products | fetch | web/src/api.ts:9 load
	calls http:GET /ai/health | GET /ai/health to ${PRODUCT_SERVICE_URL} | fetch | web/src/api.ts:10 load
	calls http:DELETE /orders/{} | DELETE /orders/{} to ${VITE_API_URL} | fetch | web/src/api.ts:11 load
	calls http:GET /api/stock/{} | GET /api/stock/{} to inventory | axios | web/src/api.ts:12 load
	calls http:POST /invoices | POST /invoices to billing.pay.svc.cluster.local | axios | web/src/api.ts:13 load
	calls http:PUT /users/{} | PUT /users/{} | axios | web/src/api.ts:14 load
	calls http:GET /api/users | GET /api/users | angular | web/src/users.service.ts:6 UsersService.list
	calls http:PATCH /api/users/{} | PATCH /api/users/{} | angular | web/src/users.service.ts:7 UsersService.rename
	gap web/api/cart.js:22 a URL built at run time
	gap web/api/cart.js:23 a URL built at run time
	gap web/src/api.ts:15 a URL built at run time
	gap web/src/api.ts:16 a URL built at run time`)
}

// jQuery names the method "type", and a page asks for a path beside it.
func TestJQuery(t *testing.T) {
	var f jsFixture
	f.file("static/js/main.js", `function save() {
  $.ajax({
    url: 'accounts/current',
    type: "put",
    data: JSON.stringify({ type: 'x' }),
    success: function () {}
  });
}
function load(id) {
  $.getJSON('/api/items/' + id, show);
  jQuery.post("/api/items", { type: "a" });
  $.ajax('/api/items/7', { method: 'DELETE' });
  $.ajax({ url: './list', data: { type: 'post' } });
  $.get('../up');
  $.ajax({ url: '/any', type: verb });
  $('#x').get(0);
}`, "function save 1 8", "function load 9 17")
	f.file("static/js/other.js", `import $ from 'cash-dom'
$.get('/not-jquery')`)
	checkHTTP(t, f.run(), `
	calls http:PUT /accounts/current | PUT /accounts/current | jquery | static/js/main.js:2 save
	calls http:GET /api/items/{} | GET /api/items/{} | jquery | static/js/main.js:10 load
	calls http:POST /api/items | POST /api/items | jquery | static/js/main.js:11 load
	calls http:DELETE /api/items/7 | DELETE /api/items/7 | jquery | static/js/main.js:12 load
	calls http:GET /list | GET /list | jquery | static/js/main.js:13 load
	gap static/js/main.js:14 a URL relative to the page
	gap static/js/main.js:15 a request whose method is not written out`)
}

// A page's relative URL goes to the server the page came from.
func TestOwnCalls(t *testing.T) {
	run := func(extra string) string {
		var f jsFixture
		f.file("server.js", `const app = require('express')();
app.post('/orders', h);
app.all('/any', h);`)
		f.file("public/page.js", `import axios from 'axios'
`+extra+`
fetch('/orders', { method: 'POST' });
$.post('orders');
fetch('/any');
fetch('/elsewhere');
fetch('http://orders/orders', { method: 'POST' });
fetch(`+"`${base}/orders`"+`, { method: 'POST' });
axios.post('/orders');`)
		res := f.run()
		own := res.OwnCalls()
		var out []string
		for _, e := range res.Endpoints {
			if own(e) {
				out = append(out, fmt.Sprint(e.Line))
			}
		}
		return strings.Join(out, " ")
	}
	if got := run(""); got != "3 4 5 9" {
		t.Errorf("own calls on lines %s", got)
	}
	if got := run("axios.defaults.baseURL = 'http://orders'"); got != "3 4 5" {
		t.Errorf("with a base for axios: %s", got)
	}
}
