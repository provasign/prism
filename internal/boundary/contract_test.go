package boundary

import (
	"fmt"
	"strings"
	"testing"
)

func showShapes(r Result) string {
	var b strings.Builder
	for _, e := range r.Endpoints {
		if e.Role != Serves {
			continue
		}
		if e.Shape == nil {
			fmt.Fprintf(&b, "%s: not read\n", e.Key)
			continue
		}
		fmt.Fprintf(&b, "%s: takes %q gives %q\n", e.Key, e.Shape.Request, e.Shape.Response)
		for _, t := range e.Shape.Types {
			fmt.Fprintf(&b, "  %s { %s }\n", t.Name, strings.Join(t.Fields, "; "))
		}
	}
	return b.String()
}

func checkShapes(t *testing.T, got Result, want string) {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(want), "\n") {
		l = strings.TrimLeft(l, "\t")
		lines = append(lines, l)
	}
	if g, w := showShapes(got), strings.Join(lines, "\n")+"\n"; g != w {
		t.Fatalf("got:\n%s\nwant:\n%s", g, w)
	}
}

func TestShapesFromJavaHandlers(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/OrderController.java", `package com.acme;

@RestController
@RequestMapping("/api/orders")
public class OrderController {
    @PostMapping
    public ResponseEntity<Order> create(@Valid @RequestBody OrderRequest request, @RequestHeader("X-User") String user) {
        return null;
    }

    @GetMapping("/{id}")
    public Mono<Order> get(@PathVariable long id) { return null; }

    @GetMapping
    public List<Order> list(@RequestParam("limit") int limit) { return null; }

    @DeleteMapping("/{id}")
    public ResponseEntity<Void> delete(@PathVariable long id) { return null; }

    @PutMapping("/{id}/note")
    public void note(@PathVariable long id, @RequestBody String text) {}
}`)
	f.add("src/main/java/com/acme/OrderRequest.java", `package com.acme;

public class OrderRequest {
    private static final long serialVersionUID = 1L;

    @NotNull
    private String customerId;
    @JsonProperty("lines") private List<OrderLine> lines = new ArrayList<>();
    private final Map<String, String> tags;

    public String getCustomerId() { return customerId; }
    public void setCustomerId(String customerId) { this.customerId = customerId; }
}`)
	f.add("src/main/java/com/acme/Order.java", `package com.acme;

public class Order {
    private long id;
    private Status status;
}`)
	f.files["src/main/java/com/acme/OrderLine.java"] = strings.Split(`package com.acme;

public record OrderLine(String sku, @Min(1) int quantity) {}`, "\n")
	f.syms = append(f.syms, Symbol{Kind: "record", Name: "OrderLine", Qualified: "OrderLine", File: "src/main/java/com/acme/OrderLine.java", Line: 3, End: 3})
	f.add("src/main/java/com/acme/StockResource.java", `package com.acme;

@Path("/stock")
public class StockResource {
    @POST
    @Path("/{sku}")
    public Response adjust(@PathParam("sku") String sku, Adjustment adjustment) { return null; }

    @GET
    @Path("/{sku}")
    public Level level(@PathParam("sku") String sku) { return null; }

    @PUT
    @Path("/{sku}/level")
    public
    @Valid
    Level set(@PathParam("sku") String sku, Level level) { return null; }
}`)
	res := f.run()
	Shapes(&res, f.syms, func(file string) []string { return f.files[file] })
	checkShapes(t, res, `
	http:POST /api/orders: takes "OrderRequest" gives "Order"
	  OrderRequest { String customerId; List<OrderLine> lines; Map<String, String> tags }
	  Order { long id; Status status }
	  OrderLine { String sku; int quantity }
	http:GET /api/orders/{}: takes "" gives "Order"
	  Order { long id; Status status }
	http:GET /api/orders: takes "" gives "List<Order>"
	  Order { long id; Status status }
	http:DELETE /api/orders/{}: not read
	http:PUT /api/orders/{}/note: takes "String" gives ""
	http:POST /stock/{}: takes "Adjustment" gives ""
	http:GET /stock/{}: takes "" gives "Level"
	http:PUT /stock/{}/level: takes "Level" gives "Level"`)
	takes, gives := res.Endpoints[0].Shape.Carries("OrderRequest")
	if !takes || gives {
		t.Fatalf("POST /api/orders carries OrderRequest: takes %v gives %v", takes, gives)
	}
	if _, gives := res.Endpoints[2].Shape.Carries("Order"); !gives {
		t.Fatalf("GET /api/orders gives a list of Order")
	}
	if takes, gives := res.Endpoints[2].Shape.Carries("List"); !gives || takes {
		// The wrapper is named too; no class of the repository is called List.
		t.Fatalf("takes %v gives %v", takes, gives)
	}
}

func TestShapesFromCSharpAndTypeScriptHandlers(t *testing.T) {
	var f csFixture
	f.file("src/Ordering.API/Apis/OrdersApi.cs", `public static class OrdersApi
{
    public static RouteGroupBuilder MapOrdersApi(this IEndpointRouteBuilder app)
    {
        var api = app.MapGroup("api/orders");
        api.MapPost("/", CreateOrderAsync);
        api.MapGet("{orderId:int}", GetOrderAsync);
        api.MapPut("/ship", async (ShipOrderCommand command, IMediator mediator) => Results.Ok());
        return api;
    }

    public static async Task<Results<Ok, BadRequest<string>>> CreateOrderAsync(
        [FromHeader(Name = "x-requestid")] Guid requestId,
        OrderingContext context,
        CreateOrderRequest request,
        [AsParameters] OrderServices services)
    {
        return TypedResults.Ok();
    }

    public static async Task<Results<Ok<Order>, NotFound>> GetOrderAsync(int orderId, [AsParameters] OrderServices services)
    {
        return TypedResults.NotFound();
    }
}`, "class OrdersApi 1 24", "method OrdersApi.MapOrdersApi 3 10", "method OrdersApi.CreateOrderAsync 12 19", "method OrdersApi.GetOrderAsync 21 24")
	f.file("src/Ordering.API/Model/CreateOrderRequest.cs", `namespace Ordering.API.Model;

public record CreateOrderRequest(
    string UserId,
    [property: Required] string City,
    List<BasketItem> Items = null);

public class BasketItem
{
    public int ProductId { get; init; }
    public required string ProductName { get; set; }
    public decimal UnitPrice { get; set; } = 0m;
    private int hidden;
    public static int Count;
}`, "record CreateOrderRequest 3 6", "class BasketItem 8 15")
	f.file("src/Ordering.API/Infrastructure/OrderingContext.cs", `public class OrderingContext : DbContext
{
    public DbSet<Order> Orders { get; set; }
    public Task SaveEntitiesAsync() { return null; }
}`, "class OrderingContext 1 5", "method OrderingContext.SaveEntitiesAsync 4 4")
	// An entity has methods, and a second project declares a type of the
	// same name: the one beside the handler is the one read.
	f.file("src/Ordering.API/Model/Order.cs", `public class Order
{
    public int Id { get; set; }
    public Address Address { get; set; }
    public string BasketItem { get; set; }

    public void Ship() { }
}`, "class Order 1 8", "method Order.Ship 7 7")
	f.file("src/WebApp/Services/Order.cs", `public record Order(int Number, string Status);`, "class Order 1 1")
	f.file("src/Catalog.API/Controllers/CatalogController.cs", `[Route("api/v1/[controller]")]
[ApiController]
public class CatalogController : ControllerBase
{
    [HttpPut("items")]
    [ProducesResponseType(typeof(CatalogItem), 201)]
    public async Task<ActionResult<CatalogItem>> UpdateProductAsync([FromBody] CatalogItem product)
    {
        return null;
    }

    [HttpGet("items/{id}")]
    public async Task<IActionResult> ItemByIdAsync(int id) { return null; }
}`, "class CatalogController 3 14", "method CatalogController.UpdateProductAsync 5 10", "method CatalogController.ItemByIdAsync 12 13")
	res := f.run()

	var js jsFixture
	js.file("api/src/cats/cats.controller.ts", `@Controller('cats')
export class CatsController {
  @Post()
  @HttpCode(201)
  async create(@Body() dto: CreateCatDto, @Req() req: Request): Promise<Cat> { return null; }

  @Get(':id')
  findOne(@Param('id') id: string): Observable<Cat[]> { return null; }

  @Patch(':id')
  rename(@Param('id') id: string, @Body('name') name: string) {}
}`, "class CatsController 1 12", "method CatsController.create 3 5", "method CatsController.findOne 7 8", "method CatsController.rename 10 11")
	js.file("api/src/cats/dto/create-cat.dto.ts", `export class CreateCatDto {
  @IsString()
  readonly name: string;
  @IsInt() age?: number;
  tags: string[] = [];
  private secret: string;
}

export interface Cat {
  id: number;
  name: string;
  owner?: Owner;
}`, "class CreateCatDto 1 7", "interface Cat 9 13")
	res.Merge(js.run())
	syms := append(append([]Symbol{}, f.syms...), js.syms...)
	Shapes(&res, syms, func(file string) []string {
		if l := f.files[file]; l != nil {
			return l
		}
		return js.files[file]
	})
	checkShapes(t, res, `
	http:POST /cats: takes "CreateCatDto" gives "Cat"
	  CreateCatDto { name: string; age?: number; tags: string[] }
	  Cat { id: number; name: string; owner?: Owner }
	http:GET /cats/{}: takes "" gives "Cat[]"
	  Cat { id: number; name: string; owner?: Owner }
	http:PATCH /cats/{}: not read
	http:PUT /api/v1/catalog/items: takes "CatalogItem" gives "CatalogItem"
	http:GET /api/v1/catalog/items/{}: not read
	http:POST /api/orders: takes "CreateOrderRequest" gives ""
	  CreateOrderRequest { string UserId; string City; List<BasketItem> Items }
	  BasketItem { int ProductId; string ProductName; decimal UnitPrice }
	http:GET /api/orders/{}: takes "" gives "Order"
	  Order { int Id; Address Address; string BasketItem }
	http:PUT /api/orders/ship: not read`)
}

const cartProto = `syntax = "proto3";
package shop.v1;

// A cart.
service CartService {
  rpc AddItem(AddItemRequest) returns (Empty) {}
  rpc GetCart(GetCartRequest) returns (Cart);
  rpc Watch(stream GetCartRequest) returns (stream shop.v1.Cart) {
    option (google.api.http) = { get: "/v1/carts" };
  }
}

message AddItemRequest {
  string user_id = 1;
  CartItem item = 2; // the item
}
message GetCartRequest { string user_id = 1; }
message Empty {}
message Cart {
  string user_id = 1;
  repeated CartItem items = 2;
  map<string, string> labels = 3 [deprecated = true];
  oneof owner {
    string email = 4;
    int64 account = 5;
  }
  message Totals { int64 units = 1; }
  enum State { OPEN = 0; CLOSED = 1; }
}
message CartItem {
  string product_id = 1;
  optional int32 quantity = 2;
}
`

func TestShapesFromProto(t *testing.T) {
	var f grpcFixture
	f.file("protos/cart.proto", cartProto)
	f.file("src/cart/CartService.cs", `public class CartService : Shop.V1.CartService.CartServiceBase
{
    public override Task<Empty> AddItem(AddItemRequest request, ServerCallContext context) { return null; }
    public override Task<Cart> GetCart(GetCartRequest request, ServerCallContext context) { return null; }
}`, "class CartService 1 5", "method CartService.AddItem 3 3", "method CartService.GetCart 4 4")
	checkShapes(t, f.run(false), `
	grpc:CartService/AddItem: takes "AddItemRequest" gives "Empty"
	  AddItemRequest { string user_id; CartItem item }
	  CartItem { string product_id; optional int32 quantity }
	grpc:CartService/GetCart: takes "GetCartRequest" gives "Cart"
	  GetCartRequest { string user_id }
	  Cart { string user_id; repeated CartItem items; map<string, string> labels; string email; int64 account }
	  CartItem { string product_id; optional int32 quantity }`)
}

func TestShapesFromOpenAPI(t *testing.T) {
	yaml := `openapi: 3.0.3
paths:
  /pets:
    post:
      operationId: addPet
      requestBody:
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/NewPet'
      responses:
        '400':
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '201':
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Pet"
    get:
      operationId: listPets
      parameters:
        - $ref: '#/components/parameters/limit'
      responses:
        '200':
          content:
            application/json:
              schema:
                type: array
                items:
                  $ref: '#/components/schemas/Pet'
components:
  schemas:
    NewPet:
      type: object
      required: [name]
      properties:
        name:
          type: string
        tag:
          type: string
    Pet:
      type: object
      properties:
        id:
          type: integer
          format: int64
        name:
          type: string
        owner:
          $ref: '#/components/schemas/Owner'
        tags:
          type: array
          items:
            type: string
    Owner:
      properties:
        email:
          type: string
    Error:
      properties:
        code:
          type: integer
`
	ops, schemas := specShapes(strings.Split(yaml, "\n"))
	if got := fmt.Sprint(ops[[2]string{"POST", "/pets"}], ops[[2]string{"GET", "/pets"}]); got != "[NewPet Pet] [ array of Pet]" {
		t.Fatalf("operations: %s", got)
	}
	if got := strings.Join(schemas["Pet"], "; "); got != "id: integer(int64); name: string; owner: Owner; tags: array of string" {
		t.Fatalf("Pet: %s", got)
	}
	json := `{"swagger": "2.0", "paths": {"/entries": {"post": {"operationId": "postEntry",
	  "parameters": [{"in": "body", "name": "body", "schema": {"$ref": "#/definitions/Entry"}}],
	  "responses": {"200": {"schema": {"$ref": "#/definitions/Receipt"}}}}}},
	  "definitions": {"Entry": {"properties": {"amount": {"type": "number", "format": "double"}, "account": {"$ref": "#/definitions/Account"}}},
	    "Receipt": {"properties": {"id": {"type": "string"}}}}}`
	ops, schemas = specShapes(strings.Split(json, "\n"))
	if got := fmt.Sprint(ops[[2]string{"POST", "/entries"}], schemas["Entry"], schemas["Receipt"]); got != "[Entry Receipt] [account: Account amount: number(double)] [id: string]" {
		t.Fatalf("swagger 2: %s", got)
	}
}
