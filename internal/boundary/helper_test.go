package boundary

import (
	"fmt"
	"strings"
	"testing"
)

func callsOf(r Result) string {
	var out []string
	for _, e := range r.Endpoints {
		if e.Role == Calls {
			out = append(out, fmt.Sprintf("%s to %q %s:%d %s", strings.TrimPrefix(e.Key, "http:"), e.Target, e.File, e.Line, e.From))
		}
	}
	for _, g := range r.Gaps {
		out = append(out, fmt.Sprintf("gap %s:%d %s", g.File, g.Line, g.Why))
	}
	return strings.Join(out, "\n")
}

// Every request of an application goes through its own function: the calls
// are where that function is called, not where fetch is.
func TestNodeHelperFunction(t *testing.T) {
	f := &jsFixture{}
	f.file("web/api/client.js", `export async function request(url, { signal, ...rest } = {}) {
  const response = await fetch(url, { ...rest, signal });
  return response.json();
}
export function jsonRequest(method, body) {
  return { method, body: JSON.stringify(body) };
}
export const post = (path, body) => fetch(`+"`${API_URL}/v1/${path}`"+`, { method: 'POST', body });
export function unused(url) {
  return fetch(url);
}
export function user(id) {
  return fetch('/api/users/' + id);
}
export function changed(url) {
  url = sign(url);
  return fetch(url);
}
`, "function request 1 4", "function jsonRequest 5 7", "function post 8 8", "function unused 9 11", "function user 12 14", "function changed 15 18")
	f.file("web/pages/owners.js", `import { request, jsonRequest, changed } from '../api/client.js';
import * as client from '../api/client.js';
import { post } from '../other.js';
export async function load(id, options) {
  await request('/api/customer/owners', { signal });
  const url = `+"`/api/customer/owners/${id}`"+`;
  await request(url, { ...jsonRequest(id ? 'PUT' : 'POST', x), signal });
  await client.post('invoices', x);
  await request('/api/opaque', options);
  await post('/not/this/one');
  await changed('/api/signed');
}
`, "function load 4 12")
	f.file("web/other.js", `export function post(x) { return x; }`, "function post 1 1")
	want := `GET /api/users/{} to "" web/api/client.js:13 user
GET /api/customer/owners to "" web/pages/owners.js:5 load
POST /api/customer/owners/{} to "" web/pages/owners.js:7 load
PUT /api/customer/owners/{} to "" web/pages/owners.js:7 load
POST /v1/invoices to "" web/pages/owners.js:8 load
gap web/api/client.js:10 a URL built at run time
gap web/api/client.js:17 a URL built at run time
gap web/pages/owners.js:9 a call whose method is not written out`
	if got := callsOf(f.run()); got != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
}

// A class that wraps HttpClient is called through its interface, with a
// base address from the settings.
func TestCSharpHelperClass(t *testing.T) {
	f := &csFixture{}
	f.file("App/RequestProvider.cs", `public class RequestProvider(HttpMessageHandler _handler) : IRequestProvider, IDisposable
{
    public async Task<T> GetAsync<T>(string uri, string token = "")
    {
        var httpClient = Create(token);
        HttpClient client = httpClient;
        using var response = await client.GetAsync(uri).ConfigureAwait(false);
        return await Read<T>(response);
    }
    public async Task<bool> SendAsync<T>(string uri, T data)
    {
        HttpClient client = Create("");
        await client.PostAsync(uri, Json(data));
    }
    public async Task DropAsync(string uri)
    {
        HttpClient client = Create("");
        await client.DeleteAsync(uri);
    }
}
`, "class RequestProvider 1 20", "method RequestProvider.GetAsync 3 9", "method RequestProvider.SendAsync 10 14", "method RequestProvider.DropAsync 15 19")
	f.file("App/OrderService.cs", `public class OrderService
{
    private readonly IRequestProvider _requestProvider;
    private const string ApiUrlBase = "api/orders";
    public async Task Create(Order o)
    {
        var uri = $"{UriHelper.CombineUri(_settings.GatewayBase, ApiUrlBase)}?{ApiVersion}";
        await _requestProvider.SendAsync(uri, o);
    }
    public async Task<Order> One(int id)
    {
        var uri = UriHelper.CombineUri(_settings.GatewayBase, $"{ApiUrlBase}/{id}");
        return await _requestProvider.GetAsync<Order>(uri, token);
    }
    public Task Cache() => _cache.GetAsync("api/not-http");
    public Task Built() => _requestProvider.GetAsync<X>(Build());
}
`, "class OrderService 1 17", "method OrderService.Create 5 9", "method OrderService.One 10 14", "method OrderService.Cache 15 15", "method OrderService.Built 16 16")
	want := `POST /api/orders to "" App/OrderService.cs:8 OrderService.Create
GET /api/orders/{} to "" App/OrderService.cs:13 OrderService.One
gap App/OrderService.cs:16 a URL built at run time
gap App/RequestProvider.cs:18 a URL built at run time`
	if got := callsOf(f.run()); got != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
}
