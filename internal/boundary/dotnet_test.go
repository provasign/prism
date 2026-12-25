package boundary

import (
	"fmt"
	"strings"
	"testing"
)

// csFixture is a C# repository given as files, with the symbols an index
// would hold for them written by hand: "kind Qualified line end".
type csFixture struct {
	files    map[string][]string
	syms     []Symbol
	projects []string
}

func (f *csFixture) file(name, src string, syms ...string) {
	if f.files == nil {
		f.files = map[string][]string{}
	}
	f.files[name] = strings.Split(src, "\n")
	for _, s := range syms {
		var kind, qualified string
		var line, end int
		fmt.Sscanf(s, "%s %s %d %d", &kind, &qualified, &line, &end)
		sym := Symbol{Kind: kind, Qualified: qualified, Name: qualified, File: name, Line: line, End: end, Key: "cs:" + qualified}
		if i := strings.LastIndexByte(qualified, '.'); i >= 0 {
			sym.Name, sym.Parent = qualified[i+1:], qualified[:i]
		}
		f.syms = append(f.syms, sym)
	}
}

func (f *csFixture) run(only ...string) Result {
	var files []string
	for name := range f.files {
		if len(only) == 0 || only[0] == name {
			files = append(files, name)
		}
	}
	return DotNet(files, func() []string { return f.projects }, f.syms, func(file string) []string { return f.files[file] })
}

func showHTTP(r Result) string {
	var b strings.Builder
	for _, e := range r.Endpoints {
		to := ""
		if e.Target != "" {
			to = " to " + e.Target
		}
		if e.Service != "" {
			to = " of " + e.Service
		}
		fmt.Fprintf(&b, "%s %s | %s %s%s | %s | %s:%d %s\n", e.Role, e.Key, e.Method, e.Path, to, e.Framework, e.File, e.Line, e.From)
	}
	for _, g := range r.Gaps {
		fmt.Fprintf(&b, "gap %s:%d %s\n", g.File, g.Line, g.Why)
	}
	return b.String()
}

func checkHTTP(t *testing.T, got Result, want string) {
	t.Helper()
	w := strings.TrimSpace(strings.ReplaceAll(want, "\t", "")) + "\n"
	if g := showHTTP(got); g != w {
		t.Fatalf("got:\n%s\nwant:\n%s", g, w)
	}
}

func TestDotNetControllers(t *testing.T) {
	var f csFixture
	f.projects = []string{"src/Orders.API/Orders.API.csproj"}
	f.file("src/Orders.API/Controllers/OrdersController.cs", `namespace Shop;

[ApiController]
[Route("api/v1/[controller]")]
public class OrdersController : ControllerBase
{
    private const string Items = "{id:int}/items";

    [HttpGet]
    public IActionResult List() => Ok();

    [HttpGet("{id:int}", Name = "GetOrder")]
    [Authorize]
    public IActionResult Get(int id) => Ok();

    [HttpPost, Route("draft")]
    public IActionResult Draft() => Ok();

    [HttpGet(Items)]
    [HttpGet("/legacy/orders/{id}/lines")]
    public IActionResult Lines(int id) => Ok();

    [HttpDelete("~/api/admin/orders/{id}")]
    public IActionResult Remove(int id) => Ok();

    [HttpPut(Routes.Elsewhere)]
    public IActionResult Elsewhere() => Ok();

    [NonAction]
    public void Helper() {}
}`, "class OrdersController 3 31", "method OrdersController.List 9 10", "method OrdersController.Get 12 14",
		"method OrdersController.Draft 16 17", "method OrdersController.Lines 19 21", "method OrdersController.Remove 23 24",
		"method OrdersController.Elsewhere 26 27", "method OrdersController.Helper 29 30")
	// MVC with no route attribute: /Controller/Action.
	f.file("src/Orders.API/Controllers/AccountController.cs", `public class AccountController : Controller
{
    [HttpGet]
    public IActionResult Login(string returnUrl) => View();

    public IActionResult Unmarked() => View();
}
public class NotAController
{
    [HttpGet]
    public void Get() {}
}`, "class AccountController 1 7", "method AccountController.Login 3 4", "method AccountController.Unmarked 6 6",
		"class NotAController 8 12", "method NotAController.Get 10 11")
	checkHTTP(t, f.run(), `
	serves http:GET /account/login | GET /Account/Login of orders-api | aspnet-mvc | src/Orders.API/Controllers/AccountController.cs:3 AccountController.Login
	serves http:GET /api/v1/orders | GET /api/v1/Orders of orders-api | aspnet | src/Orders.API/Controllers/OrdersController.cs:9 OrdersController.List
	serves http:GET /api/v1/orders/{} | GET /api/v1/Orders/{id:int} of orders-api | aspnet | src/Orders.API/Controllers/OrdersController.cs:12 OrdersController.Get
	serves http:POST /api/v1/orders/draft | POST /api/v1/Orders/draft of orders-api | aspnet | src/Orders.API/Controllers/OrdersController.cs:16 OrdersController.Draft
	serves http:GET /api/v1/orders/{}/items | GET /api/v1/Orders/{id:int}/items of orders-api | aspnet | src/Orders.API/Controllers/OrdersController.cs:19 OrdersController.Lines
	serves http:GET /legacy/orders/{}/lines | GET /legacy/orders/{id}/lines of orders-api | aspnet | src/Orders.API/Controllers/OrdersController.cs:19 OrdersController.Lines
	serves http:DELETE /api/admin/orders/{} | DELETE /api/admin/orders/{id} of orders-api | aspnet | src/Orders.API/Controllers/OrdersController.cs:23 OrdersController.Remove
	gap src/Orders.API/Controllers/OrdersController.cs:26 a route that is not written in this file`)
	if got := f.run().Services; len(got) != 1 || got[0].Name != "orders-api" || got[0].Dir != "src/Orders.API" {
		t.Fatalf("services: %+v", got)
	}
}

func TestDotNetMinimalAPIs(t *testing.T) {
	var f csFixture
	f.file("src/Catalog.API/Program.cs", `var app = builder.Build();
var admin = app.MapGroup("/admin");
admin.MapAdminApi();
app.MapGet("/health/live", () => "ok");
// app.MapGet("/old", () => "gone");
app.Run();`)
	f.file("src/Catalog.API/Apis/CatalogApi.cs", `public static class CatalogApi
{
    public static IEndpointRouteBuilder MapCatalogApi(this IEndpointRouteBuilder app)
    {
        var vApi = app.NewVersionedApi("Catalog");
        var api = vApi.MapGroup("api/catalog").HasApiVersion(1, 0);
        var items = api.MapGroup("/items");

        api.MapGet("/items/{id:int}", GetItemById)
            .WithName("GetItem");
        items.MapPut("{id:int}/pic/{size:int?}", CatalogApi.UpdatePicture);
        api.MapGet("/catalogtypes",
            [ProducesResponseType<ProblemDetails>(400)]
            async (CatalogContext context) => await context.Types.ToListAsync());
        app.MapGroup("api/v2/catalog").WithTags("v2").MapDelete("/items/{id}", DeleteItem);
        app.MapPost(Configured, GetItemById);
        return app;
    }

    public static async Task<Ok<Item>> GetItemById(int id) { return null; }
    public static void UpdatePicture(int id) {}
    public static void DeleteItem(int id) {}
}`, "class CatalogApi 1 23", "method CatalogApi.MapCatalogApi 3 18", "method CatalogApi.GetItemById 20 20",
		"method CatalogApi.UpdatePicture 21 21", "method CatalogApi.DeleteItem 22 22")
	// Mapped under a group that another file creates.
	f.file("src/Catalog.API/Apis/AdminApi.cs", `public static class AdminApi
{
    public static void MapAdminApi(this IEndpointRouteBuilder routes)
    {
        routes.MapPost("/reindex", Reindex);
    }
    static void Reindex() {}
}`, "class AdminApi 1 8", "method AdminApi.MapAdminApi 3 6", "method AdminApi.Reindex 7 7")
	checkHTTP(t, f.run(), `
	serves http:POST /admin/reindex | POST /admin/reindex | aspnet-minimal | src/Catalog.API/Apis/AdminApi.cs:5 AdminApi.Reindex
	serves http:GET /api/catalog/items/{} | GET /api/catalog/items/{id:int} | aspnet-minimal | src/Catalog.API/Apis/CatalogApi.cs:9 CatalogApi.GetItemById
	serves http:PUT /api/catalog/items/{}/pic/{} | PUT /api/catalog/items/{id:int}/pic/{size:int?} | aspnet-minimal | src/Catalog.API/Apis/CatalogApi.cs:11 CatalogApi.UpdatePicture
	serves http:GET /api/catalog/catalogtypes | GET /api/catalog/catalogtypes | aspnet-minimal | src/Catalog.API/Apis/CatalogApi.cs:12 CatalogApi.MapCatalogApi
	serves http:DELETE /api/v2/catalog/items/{} | DELETE /api/v2/catalog/items/{id} | aspnet-minimal | src/Catalog.API/Apis/CatalogApi.cs:15 CatalogApi.DeleteItem
	serves http:GET /health/live | GET /health/live | aspnet-minimal | src/Catalog.API/Program.cs:4 
	gap src/Catalog.API/Apis/CatalogApi.cs:16 a route that is not written in this file`)

	// One file, on a laptop: the group another file creates is still found.
	read := func(file string) []string { return f.files[file] }
	listed := 0
	others := func() []string {
		listed++
		return []string{"src/Catalog.API/Program.cs", "src/Catalog.API/Apis/CatalogApi.cs", "src/Catalog.API/Apis/AdminApi.cs"}
	}
	checkHTTP(t, DotNetPartial([]string{"src/Catalog.API/Apis/AdminApi.cs"}, others, nil, f.syms, read), `
	serves http:POST /admin/reindex | POST /admin/reindex | aspnet-minimal | src/Catalog.API/Apis/AdminApi.cs:5 AdminApi.Reindex`)
	if listed != 1 {
		t.Fatalf("the other files were listed %d times", listed)
	}
	// A file whose routes are on a group it declares itself reads no other file.
	f.file("src/Catalog.API/Apis/Local.cs", `public static class Local
{
    public static void Map(WebApplication app)
    {
        var g = app.MapGroup("/local");
        g.MapGet("/x", () => 1);
    }
}`, "class Local 1 8", "method Local.Map 3 7")
	listed = 0
	checkHTTP(t, DotNetPartial([]string{"src/Catalog.API/Apis/Local.cs"}, others, nil, f.syms, read), `
	serves http:GET /local/x | GET /local/x | aspnet-minimal | src/Catalog.API/Apis/Local.cs:6 Local.Map`)
	if listed != 0 {
		t.Fatal("the other files were read for a route that needs none")
	}
}

func TestDotNetHTTPClientCalls(t *testing.T) {
	var f csFixture
	f.file("src/WebApp/Extensions.cs", `public static class Extensions
{
    const string Bff = "http://mobile-bff/api/";
    public static void AddClients(this IHostApplicationBuilder builder)
    {
        builder.Services.AddHttpClient<CatalogService>(o => o.BaseAddress = new("https+http://catalog-api"))
            .AddApiVersion(2.0);
        builder.Services.AddHttpClient<IOrders, OrderingService>(o => o.BaseAddress = new Uri(Bff));
    }
}`, "class Extensions 1 10", "method Extensions.AddClients 4 9")
	f.file("src/WebApp/CatalogService.cs", `public class CatalogService(HttpClient httpClient) : ICatalogService
{
    private readonly string remoteServiceBaseUrl = "api/catalog/";

    public Task<CatalogItem?> GetCatalogItem(int id)
    {
        var uri = $"{remoteServiceBaseUrl}items/{id}";
        return httpClient.GetFromJsonAsync<CatalogItem>(uri);
    }

    public async Task<List<CatalogItem>> GetCatalogItems(IEnumerable<int> ids)
    {
        var uri = $"{remoteServiceBaseUrl}items/by?ids={string.Join("&ids=", ids)}";
        var result = await httpClient.GetFromJsonAsync<List<CatalogItem>>(uri);
        return result!;
    }

    public async Task<CatalogFacets> Facets(string filterQs)
    {
        var uri = $"{remoteServiceBaseUrl}items/facets?{filterQs}".TrimEnd('&', '?');
        return (await httpClient.GetFromJsonAsync<CatalogFacets>(uri))!;
    }

    public Task Page(int pageIndex)
    {
        var uri = BuildUri(remoteServiceBaseUrl, pageIndex);
        return httpClient.GetAsync(uri);
    }

    public Task Save(Item item) => httpClient.PutAsJsonAsync("/api/catalog/items/" + item.Id + "/pic", item);

    public Task Versioned(string uri) => httpClient.GetFromJsonAsync<Item>($"{uri}&api-version=2.0");
}`, "class CatalogService 1 33", "method CatalogService.Versioned 32 32", "method CatalogService.GetCatalogItem 5 9", "method CatalogService.GetCatalogItems 11 16",
		"method CatalogService.Facets 18 22", "method CatalogService.Page 24 28", "method CatalogService.Save 30 30")
	f.file("src/WebApp/OrderingService.cs", `public class OrderingService : IOrders
{
    private readonly HttpClient _http;
    private readonly IOrderRepository _orders;
    private readonly string remoteServiceBaseUrl = "/api/Orders/";

    public Task<OrderRecord[]> GetOrders() => _http.GetFromJsonAsync<OrderRecord[]>(remoteServiceBaseUrl)!;

    public Task Create(CreateOrderRequest request)
    {
        var requestMessage = new HttpRequestMessage(HttpMethod.Post, remoteServiceBaseUrl);
        return _http.SendAsync(requestMessage);
    }

    public Task Cancel(int id) => _http.DeleteAsync($"orders/{id}");

    // Not HTTP: a repository has a GetAsync too.
    public Task Load(int id) => _orders.GetAsync(id);
}
public interface IGitHubApi
{
    [Get("/users/{user}/repos")]
    Task<List<Repo>> Repos(string user);
}`, "class OrderingService 1 19", "method OrderingService.GetOrders 7 7", "method OrderingService.Create 9 13",
		"method OrderingService.Cancel 15 15", "method OrderingService.Load 18 18", "interface IGitHubApi 20 24", "method IGitHubApi.Repos 22 23")
	checkHTTP(t, f.run(), `
	calls http:GET /api/catalog/items/{} | GET /api/catalog/items/{} to catalog-api | httpclient | src/WebApp/CatalogService.cs:8 CatalogService.GetCatalogItem
	calls http:GET /api/catalog/items/by | GET /api/catalog/items/by to catalog-api | httpclient | src/WebApp/CatalogService.cs:14 CatalogService.GetCatalogItems
	calls http:GET /api/catalog/items/facets | GET /api/catalog/items/facets to catalog-api | httpclient | src/WebApp/CatalogService.cs:21 CatalogService.Facets
	calls http:PUT /api/catalog/items/{}/pic | PUT /api/catalog/items/{}/pic to catalog-api | httpclient | src/WebApp/CatalogService.cs:30 CatalogService.Save
	calls http:GET /api/orders | GET /api/Orders to mobile-bff | httpclient | src/WebApp/OrderingService.cs:7 OrderingService.GetOrders
	calls http:POST /api/orders | POST /api/Orders to mobile-bff | httpclient | src/WebApp/OrderingService.cs:11 OrderingService.Create
	calls http:DELETE /api/orders/{} | DELETE /api/orders/{} to mobile-bff | httpclient | src/WebApp/OrderingService.cs:15 OrderingService.Cancel
	calls http:GET /users/{}/repos | GET /users/{user}/repos | refit | src/WebApp/OrderingService.cs:22 IGitHubApi.Repos
	gap src/WebApp/CatalogService.cs:27 a URL built at run time
	gap src/WebApp/CatalogService.cs:32 a URL built at run time`)
}
