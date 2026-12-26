package boundary

import (
	"strings"
	"testing"
)

// A client is handed its address where it is made.
func TestNodeClientsGivenTheirAddress(t *testing.T) {
	var f jsFixture
	f.file("server/env.ts", `export function env(name: string, fallback?: string): string {
  const v = process.env[name];
  if (!v && fallback === undefined) throw new Error(name);
  return v ?? fallback!;
}`)
	f.file("server/main.ts", `import { env } from './env';
import { ordersClient, StockClient, BillClient } from './clients';
import { taxClient } from './tax';
const orders = ordersClient(env('ORDERS_URL'));
const stock = new StockClient({ baseUrl: env('STOCK_URL', 'http://localhost:9000/v1'), timeout: 5 });
const bills = new BillClient(process.env.BILLS_URL!, logger);
const a = taxClient('http://tax-a'), b = taxClient('http://tax-b');`)
	f.file("server/clients/index.ts", `export * from './orders';
export { StockClient } from './stock';
export { BillClient } from './bills';`)
	f.file("server/clients/orders.ts", `export function ordersClient(url: string) {
  async function call(who: Who, path: string, init?: Init) {
    return fetch(`+"`${url}/api${path}`"+`, { method: init?.method ?? 'GET', headers: { who } });
  }
  return {
    review: (who: Who) => call(who, '/review', { method: 'POST' }),
    job: (who: Who, id: string) => call(who, `+"`/jobs/${id}`"+`),
  };
}`, "function ordersClient 1 9", "function call 2 4", "function review 6 6", "function job 7 7")
	f.file("server/clients/stock.ts", `export class StockClient {
  private readonly base: string;
  constructor(options: Options) {
    this.base = options.baseUrl.replace(/\/$/, '');
  }
  list() { return fetch(`+"`${this.base}/stock`"+`); }
}`, "class StockClient 1 7", "method StockClient.list 6 6")
	f.file("server/clients/bills.ts", `export class BillClient {
  constructor(private readonly baseUrl: string, private log: Log) {}
  one(id: string) { return fetch(`+"`${this.baseUrl}/bills/${id}`"+`); }
}`, "class BillClient 1 4", "method BillClient.one 3 3")
	f.file("server/tax.ts", `export const taxClient = (url: string) => {
  return { rates: () => fetch(`+"`${url}/rates`"+`) };
};`)
	f.file("server/clients/orders.test.ts", `import { ordersClient } from './orders';
ordersClient('http://stub:1');`)
	want := `GET /bills/{} -> ${BILLS_URL}
POST /api/review -> ${ORDERS_URL}
GET /api/jobs/{} -> ${ORDERS_URL}
GET /v1/stock -> ${STOCK_URL}
GET /rates -> `
	if got := targets(f.run()); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// What a library exports beside its requests sends none.
func TestNodeAgentsAreNoCalls(t *testing.T) {
	var f jsFixture
	f.file("a.ts", `import { ProxyAgent, setGlobalDispatcher, request, fetch as send } from 'undici';
import axios, { AxiosError } from 'axios';
setGlobalDispatcher(new ProxyAgent(process.env.HTTPS_PROXY));
throw new AxiosError('/x');
await request('http://orders/a');
await send('http://orders/b');
await axios.get('http://orders/c');`)
	if got, want := targets(f.run()), "GET /a -> orders\nGET /b -> orders\nGET /c -> orders"; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

const restRef = " // ref: jvm:org.springframework.web.client#RestTemplate.getForObject"
const uriRef = " // ref: jvm:org.springframework.web.reactive.function.client#WebClient.UriSpec.uri"

// Spring's clients are made with their address in a configuration class.
func TestJavaClientBeans(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/Clients.java", `package com.acme;
@Configuration
public class Clients {
    @Bean
    public RestTemplate ordersRest(RestTemplateBuilder b, @Value("${orders.url}") String ordersUrl) {
        return b.rootUri(ordersUrl).setConnectTimeout(x).build();
    }
    @Bean("stock")
    WebClient webClient(StockProperties props) {
        return WebClient.builder().baseUrl(props.getStockUrl() + "/v2").build();
    }
    @Bean
    OrdersApi api() { return new OrdersApi(rest, props.getBillingUrl(), 5); }
}`)
	f.add("src/main/java/com/acme/A.java", `package com.acme;
public class A {
    private final RestTemplate ordersRest;
    void a() {
        ordersRest.getForObject("/orders", X.class);`+restRef+`
    }
}`)
	f.add("src/main/java/com/acme/B.java", `package com.acme;
public class B {
    @Qualifier("stock") private final WebClient web;
    void b() {
        web.get().uri("/items/{id}", id).retrieve();`+uriRef+`
    }
}`)
	f.add("src/main/java/com/acme/OrdersApi.java", `package com.acme;
public class OrdersApi {
    private final String base;
    public OrdersApi(RestTemplate rest, String billingUrl, int n) {
        this.base = billingUrl;
    }
    void c() {
        rest.getForObject(base + Paths.BILLS + "/" + id, X.class);`+restRef+`
    }
}`)
	f.add("src/main/java/com/acme/Paths.java", `package com.acme;
public final class Paths {
    static final String ROOT = "/api";
    public static final String BILLS = ROOT + "/bills";
}`)
	if got, want := targets(f.run()), `GET /orders -> ${orders.url}
GET /v2/items/{id} -> ${stockUrl}
GET /api/bills/{} -> ${billingUrl}`; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// Older code: the application's own class for its settings, and clients
// that are read from the source.
func TestJavaOlderClients(t *testing.T) {
	f := fixture{refs: []Ref{}} // a whole repository, no library reference resolved
	f.add("src/com/acme/Keys.java", `package com.acme;
public class Keys { public static final String TAX = "partner.tax.url"; }`)
	f.add("src/com/acme/Old.java", `package com.acme;
import java.net.HttpURLConnection;
import org.apache.http.client.methods.*;
public class Old {
    void a() {
        URL url = new URL(AppConfig.getInstance().getProperty("orders.url") + "/orders");
        HttpURLConnection c = (HttpURLConnection) url.openConnection();
        c.setRequestMethod("PUT");
    }
    void b(String id) {
        String u = AppConfig.get(Keys.TAX);
        HttpPost post = new HttpPost(u);
        HttpGet get = new HttpGet("http://stock:8080/items/" + id);
        HttpGet no = new HttpGet(build(id));
    }
    URL c() { return new URL("http://not-a-call/x"); }
}`)
	f.add("src/com/acme/New.java", `package com.acme;
import java.net.http.*;
import okhttp3.*;
import jakarta.ws.rs.client.*;
public class New {
    void a() {
        HttpRequest r = HttpRequest.newBuilder(URI.create("http://orders/a"))
            .POST(body).build();
        HttpRequest s = HttpRequest.newBuilder().uri(URI.create(System.getProperty("x.url") + "/b")).build();
        Request q = new Request.Builder().url("http://orders/c").delete().build();
        client.target("http://orders/d").path("e").path(id).request().get();
    }
}`)
	if got, want := targets(f.run()), `POST /a -> orders
GET /b -> ${x.url}
DELETE /c -> orders
GET /d/e/{} -> orders
PUT /orders -> ${orders.url}
POST / -> ${partner.tax.url}
GET /items/{} -> stock
gap 14`; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestOtherClientsGivenTheirAddress(t *testing.T) {
	src := map[string]string{
		"py/client.py": `import requests
class OrdersClient:
    def __init__(self, base_url, timeout=5):
        self.base_url = base_url
    def orders(self):
        return requests.get(f"{self.base_url}/orders")`,
		"py/app.py": `from client import OrdersClient
orders = OrdersClient(base_url=os.environ["ORDERS_URL"])`,
		"go/client/client.go": `package client
type Client struct { baseURL string }
func NewClient(baseURL string) *Client {
	return &Client{baseURL: baseURL}
}
func (c *Client) Bills() { http.Get(c.baseURL + "/bills") }`,
		"go/main.go": `package main
func main() {
	c := client.NewClient(os.Getenv("BILLS_URL"))
}`,
	}
	files := []string{"go/client/client.go", "go/main.go", "py/app.py", "py/client.py"}
	syms := []Symbol{
		{Kind: "class", Name: "OrdersClient", Qualified: "OrdersClient", File: "py/client.py", Line: 2, End: 6},
		{Kind: "method", Name: "__init__", Qualified: "OrdersClient.__init__", Parent: "OrdersClient", File: "py/client.py", Line: 3, End: 4},
		{Kind: "method", Name: "orders", Qualified: "OrdersClient.orders", Parent: "OrdersClient", File: "py/client.py", Line: 5, End: 6},
		{Kind: "function", Name: "NewClient", Qualified: "NewClient", File: "go/client/client.go", Line: 3, End: 5},
		{Kind: "method", Name: "Bills", Qualified: "Client.Bills", Parent: "Client", File: "go/client/client.go", Line: 6, End: 6},
		{Kind: "function", Name: "main", Qualified: "main", File: "go/main.go", Line: 2, End: 4},
	}
	got := targets(Scripts(files, func() []string { return nil }, syms, func(f string) []string { return strings.Split(src[f], "\n") }))
	if want := "GET /bills -> ${BILLS_URL}\nGET /orders -> ${ORDERS_URL}"; got != want {
		t.Errorf("Go, Python: got\n%s\nwant\n%s", got, want)
	}

	var cs csFixture
	cs.file("Web/Program.cs", `builder.Services.AddHttpClient("orders", c =>
{
    c.Timeout = TimeSpan.FromSeconds(5);
    c.BaseAddress = new Uri(builder.Configuration["Orders:Url"]);
});
builder.Services.AddHttpClient<StockService>((sp, c) =>
{
    var options = sp.GetRequiredService<IOptions<StockOptions>>().Value;
    c.BaseAddress = new Uri(options.StockUrl);
});`)
	cs.file("Web/A.cs", `public class A(IHttpClientFactory factory)
{
    public Task Get()
    {
        var http = factory.CreateClient("orders");
        return http.GetAsync("/orders");
    }
}`, "class A 1 8", "method A.Get 3 7")
	cs.file("Web/StockService.cs", `public class StockService(HttpClient http)
{
    public Task Get() => http.GetAsync("/stock");
}`, "class StockService 1 4", "method StockService.Get 3 3")
	cs.file("Web/Tax.cs", `public class Tax
{
    public Tax(HttpClient http, IConfiguration config) { _http = http; _http.BaseAddress = new Uri(config["Tax:Url"]); }
    HttpClient _http;
    public Task Get() => _http.GetAsync("/tax");
}`, "class Tax 1 6", "method Tax.Get 5 5")
	if got, want := targets(cs.run()), "GET /orders -> ${Orders:Url}\nGET /stock -> ${StockUrl}\nGET /tax -> ${Tax:Url}"; got != want {
		t.Errorf("C#: got\n%s\nwant\n%s", got, want)
	}
}

// The URL is put together by a method of another class, or by a builder.
func TestJavaAddressesBuiltElsewhere(t *testing.T) {
	f := fixture{refs: []Ref{}}
	f.add("src/com/acme/Params.java", `package com.acme;
public class Params {
    @Value("${drafts.host}")
    private String draftHost;
    private String billsUrl;
    public String draftURL(String id) {
        return draftHost + "/drafts/" + encode(id);
    }
    public String either(boolean b) {
        if (b) { return draftHost + "/a"; }
        return draftHost + "/b";
    }
    public String getBillsUrl() { return billsUrl; }
}`)
	f.add("src/com/acme/Uris.java", `package com.acme;
public class Uris {
    private final Params params;
    String cancel(Account account, String id) {
        String path = format("/v1/accounts/%s/bills/%s/cancel", account.id(), id);
        return build(path, Map.of());
    }
    private String build(String path) { return build(path, Map.of()); }
    private String build(String path, Map<String, String> query) {
        UriBuilder builder = UriBuilder.fromPath(params.getBillsUrl()).path(path);
        query.forEach((k, v) -> builder.queryParam(k, v));
        return builder.toString();
    }
}`)
	f.add("src/com/acme/A.java", `package com.acme;
import org.apache.http.client.methods.*;
public class A {
    private final Params params;
    private final Uris uris;
    private final String tax;
    A(Params params) {
        this.tax = params.getTaxUrl();
    }
    void t() { run(new HttpGet(tax + "/rates")); }
    void a(String id) { run(new HttpPut(params.draftURL(id))); }
    void b(String id) { run(new HttpPost(uris.cancel(account, id))); }
    void c() { run(new HttpGet(params.either(true))); }
    void d(String id) {
        String url = UriComponentsBuilder.fromHttpUrl("http://stock/items").pathSegment(id).queryParam("x", 1).toUriString();
        run(new HttpGet(url));
    }
}`)
	if got, want := targets(f.run()), `GET /rates -> ${taxUrl}
PUT /drafts/{} -> ${drafts.host}
POST /v1/accounts/{}/bills/{}/cancel -> ${billsUrl}
GET /items/{} -> stock
gap 13`; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// Every request goes through the application's own method.
func TestJavaOwnHelper(t *testing.T) {
	f := fixture{refs: []Ref{}}
	f.add("src/com/acme/Http.java", `package com.acme;
import java.net.HttpURLConnection;
public class Http {
    public static String post(String address, String body) {
        String r = send(address, body);
        return r;
    }
    static String send(String address, String body) {
        URL url = new URL(address);
        HttpURLConnection c = (HttpURLConnection) url.openConnection();
        c.setRequestMethod("POST");
        return read(c);
    }
}`)
	f.add("src/com/acme/B.java", `package com.acme;
public class B {
    @Value("${stock.url}") String stock;
    private X get(String path) {
        return rest.getForObject(stock + path, X.class);`+restRef+`
    }
    void c() { get("/items"); }
    void d(Event e) {
        rest.getForObject(e.getCallbackUrl(), X.class);`+restRef+`
        Map<String, Object> hostConfig = make();
        rest.getForObject(hostConfig.get("uri"), X.class);`+restRef+`
    }
    void a() {
        Http.post(Settings.get("orders.url") + "/orders", x);
    }
    void b() {
        Other.post("http://not/this", x);
    }
}`)
	res := f.run()
	if got, want := targets(res), "GET /items -> ${stock.url}\nPOST /orders -> ${orders.url}\ngap 9\ngap 11"; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if e := res.Endpoints[1]; e.From != "B.a" || e.Line != 14 {
		t.Errorf("the call is %s's, line %d", e.From, e.Line)
	}
}

// A method with a declared type is no call of itself.
func TestNodeTypedMethodsAreNotCalls(t *testing.T) {
	var f jsFixture
	f.file("a.ts", `import { HttpClient } from '@angular/common/http';
export class A {
  constructor(private readonly http: HttpClient) {}
  one(id: string): Observable<X> {
    return this.http.get<X>(`+"`/api/items?id=${id}`"+`);
  }
  two(path: string): Observable<X> {
    return this.http.get<X>(`+"`/api${path}`"+`);
  }
  three() { return this.two('/three'); }
  static readonly FOUR: string = '/four';
  four(id: string) { return this.http.get(`+"`${A.FOUR}/${id}`"+`); }
  five(id: string) { return this.http.put<X>(this.url(id), {}); }
  url(id: string): string {
    return `+"`${A.FOUR}/${id}/five`"+`;
  }
}`, "class A 2 17", "method A.one 4 6", "method A.two 7 9", "method A.three 10 10", "method A.four 12 12", "method A.five 13 13", "method A.url 14 16")
	if got, want := targets(f.run()), "GET /api/items -> \nGET /api/three -> \nGET /four/{} -> \nPUT /four/{}/five -> "; got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// A prefix of its own in a setting, between the address and the path.
func TestPrefixInASetting(t *testing.T) {
	var f jsFixture
	f.file("a.js", `const base = process.env.ORDERS_URL;
const prefix = process.env.ORDERS_PREFIX || '';
function client(url, before) {
  return { get: () => fetch(`+"`${url}${before}/three`"+`) };
}
client(process.env.STOCK_URL, process.env.STOCK_PREFIX ?? '');
fetch(`+"`${base}${prefix}/one`"+`);
fetch(base + prefix + '/two');
fetch(new URL('/four', base));`)
	if got, want := targets(f.run()), "GET /three -> ${STOCK_URL}\nGET /one -> ${ORDERS_URL}\nGET /two -> ${ORDERS_URL}\nGET /four -> ${ORDERS_URL}"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
