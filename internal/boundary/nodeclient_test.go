package boundary

import "testing"

// A client is a client wherever it is kept.
func TestNodeClientsKeptElsewhere(t *testing.T) {
	const made = "axios.create({ baseURL: process.env.ORDERS_URL })"
	const lib = "import axios, { AxiosInstance } from 'axios';\n"
	const orders, unknown = "GET /x -> ${ORDERS_URL}", "GET /x -> "
	for name, c := range map[string]struct {
		want  string
		files []string
	}{
		"a typed variable":      {orders, []string{"a.ts", lib + "const http: AxiosInstance = " + made + ";\nhttp.get('/x');"}},
		"a field, filled":       {orders, []string{"a.ts", lib + "class C { private http: AxiosInstance;\n constructor() { this.http = " + made + "; }\n x() { return this.http.get('/x'); } }"}},
		"filled below":          {orders, []string{"a.ts", lib + "class C { private http: AxiosInstance;\n x() { return this.http.get('/x'); }\n constructor() { this.http = " + made + "; } }"}},
		"a field, made":         {orders, []string{"a.ts", lib + "class C { private readonly http = " + made + ";\n x() { return this.http.get<Foo[]>('/x'); } }"}},
		"request(config)":       {orders, []string{"a.ts", lib + "class C { #http = " + made + ";\n x() { return this.#http.request({ method: 'GET', url: '/x' }); } }"}},
		"handed over, unknown":  {unknown, []string{"a.ts", lib + "class C { constructor(private http: AxiosInstance) {}\n x() { return this.http.get('/x'); } }"}},
		"handed over":           {orders, []string{"a.ts", lib + "export class C { constructor(private http: AxiosInstance) {}\n x() { return this.http.get('/x'); } }", "b.ts", lib + "import { C } from './a';\nexport const c = new C(" + made + ");"}},
		"handed over and kept":  {orders, []string{"a.ts", lib + "export class C { private http: AxiosInstance;\n constructor(client: AxiosInstance) { this.http = client; }\n x() { return this.http.get('/x'); } }", "b.ts", lib + "import { C } from './a';\nconst one = " + made + ";\nexport const c = new C(one);"}},
		"handed two":            {unknown, []string{"a.ts", lib + "export class C { constructor(private http: AxiosInstance) {}\n x() { return this.http.get('/x'); } }", "b.ts", lib + "import { C } from './a';\nnew C(" + made + ");\nnew C(axios.create({ baseURL: process.env.STOCK_URL }));"}},
		"a function's argument": {unknown, []string{"a.ts", lib + "export const api = (http: AxiosInstance) => ({ x: () => http.get('/x') });"}},
		"imported":              {orders, []string{"a.ts", "import { http } from './h';\nhttp.get('/x');", "h.ts", lib + "export const http = " + made + ";"}},
		"imported by default":   {orders, []string{"a.ts", "import http from './h';\nhttp.get('/x');", "h.ts", lib + "const http = " + made + ";\nhttp.interceptors.request.use(c => { return c; });\nexport default http;"}},
		"made as the default":   {orders, []string{"a.js", "const http = require('./h');\nhttp.get('/x');", "h.js", "const axios = require('axios');\nmodule.exports = " + made + ";"}},
		"through an index":      {orders, []string{"a.ts", "import { orders } from './lib';\norders.get('/x');", "lib/index.ts", "export { http as orders } from './h';", "lib/h.ts", lib + "export const http = " + made + ";"}},
		"made by a function": {orders, []string{"a.ts", "import { make } from './h';\nconst http = make(process.env.ORDERS_URL!), other = make(process.env.STOCK_URL!);\nhttp.get('/x');",
			"h.ts", lib + "export function make(url: string) {\n const c = axios.create({ baseURL: url, timeout: 5 });\n c.interceptors.request.use((r) => { return r; });\n return c;\n}"}},
		"by a hook, handed on": {orders, []string{"a.ts", "import useApi from './u';\nexport const useOrders = () => {\n const api = useApi();\n return { x: () => api.get<X>('/x') };\n};",
			"u.ts", "import { CustomAxios } from './h';\nexport const useApi = () => {\n const a = useState();\n return CustomAxios({ baseURL: process.env.ORDERS_URL });\n};\nexport default useApi;",
			"h.ts", lib + "export const CustomAxios = ({ baseURL, on }: { baseURL?: string; on?: X } = {}) => {\n const instance = axios.create({ baseURL });\n return instance;\n};"}},
		"kept by React": {orders, []string{"a.ts", "import { useApi } from './u';\nconst useOrders = () => {\n const api = useApi();\n api.get('/x');\n};",
			"u.ts", lib + "export const useApi = (o: Options = {}) => {\n return useMemo(() => {\n  const c = " + made + ";\n  return c;\n }, [o]);\n};"}},
		"kept by React, at once": {orders, []string{"a.ts", lib + "const useOrders = () => {\n const api = React.useMemo(() => " + made + ", []);\n api.get('/x');\n};"}},
		"by a default function":  {orders, []string{"a.ts", "import make from './h';\nconst api = make();\napi.get('/x');", "h.ts", lib + "export default function client() {\n return " + made + ";\n}"}},
		"exported as another":    {orders, []string{"a.ts", "import { Http } from './lib';\nHttp.get('/x');", "lib/index.ts", "export * from './h';", "lib/h.ts", lib + "const instance = " + made + ";\nexport { instance as Http }"}},
		"by an arrow":            {orders, []string{"a.ts", "import { make } from './h';\nclass C { private http = make({ url: process.env.ORDERS_URL });\n x() { return this.http.get('/x'); } }", "h.ts", lib + "export const make = (o: Options) => axios.create({ baseURL: o.url });"}},
		"from its base class":    {orders, []string{"a.ts", "import { Base } from './h';\nclass C extends Base { constructor() { super(process.env.ORDERS_URL!); }\n x() { return this.http.get('/x'); } }", "h.ts", lib + "export abstract class Base { protected readonly http: AxiosInstance;\n constructor(baseURL: string) { this.http = axios.create({ baseURL }); } }"}},
		"Nest":                   {orders, []string{"a.ts", "import { HttpService } from '@nestjs/axios';\nclass C { constructor(private readonly client: HttpService) {}\n x() { return this.client.get(`${process.env.ORDERS_URL}/x`); } }"}},
		"Nest's axios":           {orders, []string{"a.ts", "import { HttpService } from '@nestjs/axios';\nclass C { constructor(private readonly http: HttpService) {}\n x() { return this.http.axiosRef.get(`${process.env.ORDERS_URL}/x`); } }"}},
		"Angular":                {unknown, []string{"a.ts", "import { HttpClient } from '@angular/common/http';\nclass C { constructor(private client: HttpClient) {}\n x() { return this.client.get('/x'); } }"}},
		"Angular, injected":      {unknown, []string{"a.ts", "import { HttpClient } from '@angular/common/http';\nclass C { private readonly api = inject(HttpClient);\n x() { return this.api.get('/x'); } }"}},
		"two in a file":          {"GET /x -> ${ORDERS_URL}\nGET /y -> ${STOCK_URL}", []string{"a.ts", lib + "class A { private http = " + made + ";\n x() { return this.http.get('/x'); } }\nclass B { private http = axios.create({ baseURL: process.env.STOCK_URL });\n y() { return this.http.get('/y'); } }"}},
		"a whole URL":            {"GET /x -> stock", []string{"a.ts", lib + "const http: AxiosInstance = " + made + ";\nhttp.get('http://stock/x');"}},

		// Not clients.
		"a cache":          {"", []string{"a.ts", lib + "class C { constructor(private cache: Cache, private http: AxiosInstance) {}\n x() { return this.cache.get('/x'); } }"}},
		"another make":     {"", []string{"a.ts", "import { make } from './h';\nconst cache = make();\ncache.get('/x');", "h.ts", lib + "const http = " + made + ";\nexport function make() { return new Map(); }"}},
		"a method's name":  {"", []string{"a.ts", "import request from 'request';\nclass C { x() { return this.request('/x'); } }"}},
		"another's client": {"", []string{"a.ts", "class C { constructor(private client: HttpClient) {}\n x() { return this.client.get('/x'); } }"}},
		"an answer":        {"GET /x -> orders", []string{"a.ts", lib + "const r = await axios('http://orders/x');\nr.get('/y');"}},
	} {
		var f jsFixture
		for i := 0; i < len(c.files); i += 2 {
			f.file(c.files[i], c.files[i+1])
		}
		if got := targets(f.run()); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
