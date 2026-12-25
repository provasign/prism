package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

// An ASP.NET service and a C# web application share no code. Change
// impact on a handler of the service lists the application's HttpClient
// calls to it, from the link server.
func TestLinkServerDotNetRouteCallers(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	repo := func(name, yaml string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\nbin/\nobj/\n")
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
	const csproj = "<Project Sdk=\"Microsoft.NET.Sdk.Web\"><PropertyGroup><TargetFramework>net9.0</TargetFramework></PropertyGroup></Project>\n"
	catalog := repo("catalog", "version: 2\nworkspace_server: "+server+"\n", map[string]string{
		"src/Catalog.API/Catalog.API.csproj": csproj,
		"src/Catalog.API/Apis/CatalogApi.cs": `namespace Shop.Catalog.Apis;

public static class CatalogApi
{
    public static IEndpointRouteBuilder MapCatalogApi(this IEndpointRouteBuilder app)
    {
        var api = app.MapGroup("api/catalog");
        api.MapGet("/items/{id:int}", GetItemById);
        api.MapGet("/catalogBrands", GetBrands);
        return app;
    }

    public static string GetItemById(int id)
    {
        return Load(id);
    }

    public static string GetBrands()
    {
        return "";
    }

    private static string Load(int id)
    {
        return "";
    }
}
`,
		"src/Catalog.API/Controllers/StockController.cs": `namespace Shop.Catalog.Controllers;

[ApiController]
[Route("api/[controller]")]
public class StockController : ControllerBase
{
    [HttpPut("{sku}")]
    public string Set(string sku)
    {
        return sku;
    }
}
`})
	web := repo("web", "version: 2\n", map[string]string{
		"src/WebApp/WebApp.csproj": csproj,
		"src/WebApp/Extensions.cs": `namespace Shop.Web;

public static class Extensions
{
    public static void AddClients(this IHostApplicationBuilder builder)
    {
        builder.Services.AddHttpClient<CatalogService>(o => o.BaseAddress = new("https+http://catalog-api"));
    }
}
`,
		"src/WebApp/CatalogService.cs": `namespace Shop.Web;

public class CatalogService(HttpClient httpClient)
{
    private readonly string remoteServiceBaseUrl = "api/catalog/";

    public Task<string?> GetCatalogItem(int id)
    {
        var uri = $"{remoteServiceBaseUrl}items/{id}";
        return httpClient.GetFromJsonAsync<string>(uri);
    }

    public Task<string?> Brands()
    {
        return httpClient.GetFromJsonAsync<string>($"{remoteServiceBaseUrl}catalogbrands?api-version=2.0");
    }

    public Task Restock(string sku)
    {
        return httpClient.PutAsJsonAsync("/API/Stock/" + sku, 1);
    }
}
`})
	b := pushConsumer(t, web, server, "example.org/shop/web")
	if !bundleHasKey(b, "http:GET /api/catalog/items/{}") {
		t.Fatalf("the web bundle has no call to the route: %+v", b.Refs)
	}
	out := libraryImpact(t, catalog, "CatalogApi.GetItemById")
	requireLines(t, out,
		"// HTTP callers of GET /api/catalog/items/{id:int} (served by CatalogApi.GetItemById), matched by service name or by method and path, not resolved by a compiler:",
		"example.org/shop/web:src/WebApp/CatalogService.cs:10: return httpClient.GetFromJsonAsync<string>(uri);  [in CatalogService.GetCatalogItem]  [HTTP call, httpclient, to catalog-api, this service]",
		"HTTP callers of GET /api/catalog/items/{id:int}: 1 call(s) in 1 of 1 uploaded repositories",
	)
	// ASP.NET matches without regard to case: catalogBrands is served, catalogbrands called.
	out = libraryImpact(t, catalog, "CatalogApi.GetBrands")
	requireLines(t, out, "example.org/shop/web:src/WebApp/CatalogService.cs:15: return httpClient.GetFromJsonAsync<string>($\"{remoteServiceBaseUrl}catalogbrands?api-version=2.0\");  [in CatalogService.Brands]  [HTTP call, httpclient, to catalog-api, this service]")
	// A controller action.
	out = libraryImpact(t, catalog, "StockController.Set")
	requireLines(t, out,
		"// HTTP callers of PUT /api/Stock/{sku} (served by StockController.Set)",
		"example.org/shop/web:src/WebApp/CatalogService.cs:20: return httpClient.PutAsJsonAsync(\"/API/Stock/\" + sku, 1);  [in CatalogService.Restock]  [HTTP call, httpclient, to catalog-api, this service]")
	// A method that serves nothing.
	out = libraryImpact(t, catalog, "CatalogApi.Load")
	if strings.Contains(out, "HTTP callers") {
		t.Fatalf("a method that serves no route got HTTP callers:\n%s", out)
	}
}
