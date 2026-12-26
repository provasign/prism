package boundary

import "testing"

const envHelper = "export function env(n: string, d?: string): string { const v = process.env[n] ?? d; if (!v) throw new Error(n); return v; }"

// The address is a field of a configuration object before a client gets it.
func TestNodeAddressInAConfigObject(t *testing.T) {
	const client = "export function ordersClient(baseUrl: string) {\n  return { list: () => fetch(`${baseUrl}/items`) };\n}"
	const imports = "import { config, loadConfig } from './config';\nimport { ordersClient } from './c';\n"
	const orders, unknown = "GET /items -> ${ORDERS_URL}", "GET /items -> "
	for name, c := range map[string]struct{ want, app, config string }{
		"written out":      {orders, "ordersClient(config.ordersUrl);", "export const config = { port: 1, ordersUrl: env('ORDERS_URL') };"},
		"of any name":      {orders, "ordersClient(config.orders);", "export const config = { port: 1, orders: env('ORDERS_URL') };"},
		"trimmed":          {orders, "ordersClient(config.ordersUrl);", "export const config = { ordersUrl: env('ORDERS_URL').replace(/\\/$/, '') };"},
		"loaded":           {orders, "const cfg = loadConfig();\nordersClient(cfg.orders.url);", "export function loadConfig(): Config {\n  return { port: 1, orders: { url: env('ORDERS_URL'), t: 2 } };\n}"},
		"loaded, in place": {orders, "ordersClient(loadConfig().orders.url);", "export const loadConfig = (): Config => ({\n  // where orders are\n  orders: { url: env('ORDERS_URL') },\n});"},
		"taken out":        {orders, "const cfg = await loadConfig();\nconst { ordersUrl, port } = cfg;\nordersClient(ordersUrl);", "export async function loadConfig(): Promise<Config> {\n  const c = { ordersUrl: env('ORDERS_URL') };\n  return c;\n}"},
		"a getter":         {orders, "ordersClient(config.ordersUrl);", "export const config = {\n  get ordersUrl() { return env('ORDERS_URL'); },\n};"},
		"spread":           {orders, "ordersClient(config.orders.url);", "const base = { orders: { url: env('ORDERS_URL') } };\nexport const config = Object.freeze({ ...base, port: 1 });"},
		"handed on":        {orders, "function serve(c: Config) {\n  return ordersClient(c.orders.url);\n}\nserve(loadConfig());", "export function loadConfig(): Config {\n  return { orders: { url: env('ORDERS_URL') } };\n}"},
		"another field":    {unknown, "const cfg = loadConfig();\nordersClient(cfg.stock.url);", "export function loadConfig(): Config {\n  return { stock: { port: 1 }, orders: { url: env('ORDERS_URL') } };\n}"},
		"two callers":      {unknown, "ordersClient(config.a.url);\nordersClient(config.b.url);", "export const config = { a: { url: env('ORDERS_URL') }, b: { url: env('STOCK_URL') } };"},
	} {
		var f jsFixture
		f.file("a.ts", imports+c.app)
		f.file("config.ts", "import { env } from './env';\n"+c.config)
		f.file("c.ts", client)
		f.file("env.ts", envHelper)
		if got := targets(f.run()); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// The method of a request is an argument of the application's own function.
func TestNodeMethodFromTheCaller(t *testing.T) {
	const body = "`${process.env.G}/api${path}`"
	for name, c := range map[string]struct {
		want, src string
		end       string
	}{
		"beside the path":      {"POST /api/mr -> ${G}", "async function call(path: string, method: string) {\n  return fetch(" + body + ", { method });\n}\ncall('/mr', 'POST');", "3"},
		"the URL in a const":   {"POST /api/mr -> ${G}", "async function call(path: string, method: string) {\n  const url = " + body + ";\n  return fetch(url, { method });\n}\ncall('/mr', 'POST');", "4"},
		"the path is its own":  {"DELETE /p/{}/mr -> ${G}\nPOST /p/{}/mr -> ${G}", "async function call(id: string, method: string) {\n  return fetch(`${process.env.G}/p/${id}/mr`, { method });\n}\ncall('1', 'POST');\ncall('2', 'DELETE');", "3"},
		"a default":            {"POST /p/{} -> ${G}", "async function call(id: string, method = 'POST') {\n  return fetch(`${process.env.G}/p/${id}`, { method });\n}\ncall('1');", "3"},
		"an object":            {"GET /api/a -> ${G}\nPOST /api/mr -> ${G}", "async function call(o: Req) {\n  return fetch(`${process.env.G}/api${o.path}`, { method: o.method });\n}\ncall({ path: '/a' });\ncall({ path: '/mr', method: 'POST' });", "3"},
		"an object, taken out": {"PUT /api/mr -> ${G}", "async function call({ path, method = 'GET' }: Req) {\n  return fetch(" + body + ", { method });\n}\ncall({ path: '/mr', method: 'PUT' });", "3"},
	} {
		var f jsFixture
		f.file("a.ts", c.src, "function call 1 "+c.end)
		if got := targets(f.run()); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestEnvironmentsOfASetting(t *testing.T) {
	for file, want := range map[string]int{"config/PROD.properties": 0, "example.org/live/x:conf/app.properties": 1, "appsettings.Production.json": 0, "app-nonprod.yml": 3, "app-non-prod.yml": 3,
		"env/DR1.properties": 2, "prod-dr/values.yaml": 2, "values-uat2.yaml": 3, "products/values.yaml": 1} {
		if got := environment(file); got != want {
			t.Errorf("environment(%q) = %d, want %d", file, got, want)
		}
	}
	for _, c := range []struct {
		a, b string
		want bool
	}{{"orders.example.com", "orders-uat.example.com", true}, {"orders.example.com", "orders.uat2.example.com", true}, {"orders-pre-prod.example.com", "orders-dr1.example.com", true},
		{"orders.example.com", "stock.example.com", false}, {"uat.example.com", "example.com", false}, {"a.example.net", "a.example.org", false},
		{"orders-prod", "orders-dev", true}, {"orders", "stock-dev", false}, {"dev", "prod", false}} {
		if got := SameButForEnvironment(c.a, c.b); got != c.want {
			t.Errorf("SameButForEnvironment(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
