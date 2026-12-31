package boundary

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

const shopProto = `syntax = "proto3";

package shop.v1; // the wire name is shop.v1.CartService

option go_package = "example.com/shop/pb";

/* A cart.
   rpc Hidden(Empty) returns (Empty) {} */
service CartService {
    rpc AddItem(AddItemRequest) returns (Empty) {}
    rpc GetCart (GetCartRequest)
        returns (Cart);
    // rpc Commented(Empty) returns (Empty) {}
    rpc Watch(stream shop.v1.WatchRequest) returns (stream Cart) {
        option deadline = 5;
    }
}

message Cart { string id = 1; }

service PaymentService {
    rpc Charge(ChargeRequest) returns (ChargeResponse) {}
}
`

func TestProtoServicesAreRead(t *testing.T) {
	var got []string
	for _, s := range readProto("api/shop.proto", strings.Split(shopProto, "\n")) {
		for _, r := range s.rpcs {
			got = append(got, fmt.Sprintf("%s/%s(%s)%s@%d", s.contract(), r.name, r.req, r.resp, r.line))
		}
	}
	want := "shop.v1.CartService/AddItem(AddItemRequest)Empty@10|shop.v1.CartService/GetCart(GetCartRequest)Cart@11|" +
		"shop.v1.CartService/Watch(WatchRequest)Cart@14|shop.v1.PaymentService/Charge(ChargeRequest)ChargeResponse@22"
	if strings.Join(got, "|") != want {
		t.Fatalf("rpcs:\n got %s\nwant %s", strings.Join(got, "|"), want)
	}
}

// grpcFixture is a repository given as files, with the symbols an index
// would hold for them written by hand: "kind Qualified line end".
type grpcFixture struct {
	files map[string][]string
	kept  map[string]bool // the text of these is not shown
	syms  []Symbol
	refs  []Ref
}

func (f *grpcFixture) file(name, src string, syms ...string) {
	if f.files == nil {
		f.files = map[string][]string{}
	}
	f.files[name] = strings.Split(src, "\n")
	for _, s := range syms {
		var kind, qualified string
		var line, end int
		fmt.Sscanf(s, "%s %s %d %d", &kind, &qualified, &line, &end)
		sym := Symbol{Kind: kind, Qualified: qualified, Name: qualified, File: name, Line: line, End: end, Key: "k:" + qualified}
		if i := strings.LastIndexByte(qualified, '.'); i >= 0 {
			sym.Name, sym.Parent = qualified[i+1:], qualified[:i]
		}
		if kind == "method" && strings.HasSuffix(name, ".java") {
			sym.Annotations = []string{"Override"}
		}
		f.syms = append(f.syms, sym)
	}
}

func (f *grpcFixture) run(partial bool, only ...string) Result {
	var files []string
	contract := func(name string) bool { return strings.HasSuffix(name, ".proto") || grpcLang(name) == "" }
	for name := range f.files {
		if !contract(name) && (len(only) == 0 || only[0] == name) {
			files = append(files, name)
		}
	}
	protos := func() (protos []string) {
		for name := range f.files {
			if contract(name) {
				protos = append(protos, name)
			}
		}
		sort.Strings(protos)
		return protos
	}
	read := func(file string) []string { return f.files[file] }
	text := func(file string) []string {
		if f.kept[file] {
			return nil
		}
		return f.files[file]
	}
	return GRPC(protos, files, f.syms, f.refs, read, text, partial)
}

func showGRPC(r Result) string {
	var b strings.Builder
	for _, e := range r.Endpoints {
		fmt.Fprintf(&b, "%s %s | %s | %s | %s:%d %s\n", e.Role, e.Key, e.Contract, e.Framework, e.File, e.Line, e.From)
	}
	return b.String()
}

func checkGRPC(t *testing.T, got Result, want string) {
	t.Helper()
	w := strings.TrimSpace(strings.ReplaceAll(want, "\t", "")) + "\n"
	if g := showGRPC(got); g != w {
		t.Fatalf("got:\n%s\nwant:\n%s", g, w)
	}
}

func TestGRPCHandlersInFiveLanguages(t *testing.T) {
	var f grpcFixture
	f.files = map[string][]string{"api/shop.proto": strings.Split(shopProto, "\n"),
		"vendor-protos/health.proto": strings.Split("package grpc.health.v1;\nservice Health {\n  rpc Check(Req) returns (Resp);\n}\n", "\n")}
	f.file("go/server.go", `package main

type cart struct{}

func (c *cart) AddItem(ctx context.Context, in *pb.AddItemRequest) (*pb.Empty, error) { return nil, nil }

func (c *cart) GetCart(
	ctx context.Context, in *pb.GetCartRequest,
) (*pb.Cart, error) {
	return nil, nil
}

// Same name, not the rpc: it takes something else.
func (c *cache) AddItem(key string) {}

type CartAPI interface {
	GetCart(ctx context.Context, in *pb.GetCartRequest) (*pb.Cart, error)
}

func (m *mockClient) GetCart(ctx context.Context, in *pb.GetCartRequest, opts ...grpc.CallOption) (*pb.Cart, error) { return nil, nil }

func main() {
	pb.RegisterCartServiceServer(srv, &cart{})
	healthpb.RegisterHealthServer(srv, h)
}`, "method cart.AddItem 5 5", "method cart.GetCart 7 11", "method cache.AddItem 14 14",
		"method CartAPI.GetCart 17 17", "method mockClient.GetCart 20 20", "function main 22 25")
	f.file("java/CartImpl.java", `package shop;
final class CartImpl extends CartServiceGrpc.CartServiceImplBase {
    @Override
    public void addItem(AddItemRequest req, StreamObserver<Empty> out) {}
    private void helper() {}
}`, "class CartImpl 2 6", "method CartImpl.addItem 3 4", "method CartImpl.helper 5 5")
	f.file("cs/CartService.cs", `namespace shop {
    public class CartService(
        ICartStore store,
        ILogger<CartService> logger) : Shop.V1.CartService.CartServiceBase
    {
        public override Task<Empty> AddItem(AddItemRequest request, ServerCallContext context) { return null; }
        public override Task<Cart> GetCart(GetCartRequest request, ServerCallContext context) { return null; }
        private void Log() {}
    }
}`, "class CartService 2 9", "method CartService.AddItem 6 6", "method CartService.GetCart 7 7", "method CartService.Log 8 8")
	f.file("py/server.py", `class Base(shop_pb2_grpc.PaymentServiceServicer, health_pb2_grpc.HealthServicer):
    def Check(self, request, context):
        pass

class Payments(Base):
    def Charge(self, request, context):
        pass
`, "class Base 1 3", "method Base.Check 2 3", "class Payments 5 7", "method Payments.Charge 6 7")
	f.file("node/server.js", `function getCart(call, callback) {}
class Server {
  static AddHandler(call, callback) {}
  start() {
    this.server.addService(shop.CartService.service, {
      addItem: Server.AddHandler.bind(this),
      getCart,
    });
    this.server.addService(health.Health.service, {check});
  }
}`, "function getCart 1 1", "class Server 2 11", "method Server.AddHandler 3 3", "method Server.start 4 10")
	checkGRPC(t, f.run(false), `
	serves grpc:CartService/AddItem | shop.v1.CartService | grpc-dotnet | cs/CartService.cs:6 CartService.AddItem
	serves grpc:CartService/GetCart | shop.v1.CartService | grpc-dotnet | cs/CartService.cs:7 CartService.GetCart
	serves grpc:CartService/AddItem | shop.v1.CartService | grpc-go | go/server.go:5 cart.AddItem
	serves grpc:CartService/GetCart | shop.v1.CartService | grpc-go | go/server.go:7 cart.GetCart
	serves grpc:CartService/AddItem | shop.v1.CartService | grpc-java | java/CartImpl.java:3 CartImpl.addItem
	serves grpc:CartService/GetCart | shop.v1.CartService | grpc-node | node/server.js:1 getCart
	serves grpc:CartService/AddItem | shop.v1.CartService | grpc-node | node/server.js:3 Server.AddHandler
	serves grpc:PaymentService/Charge | shop.v1.PaymentService | grpc-python | py/server.py:6 Payments.Charge`)

	// One file on a laptop: a Go handler is found without the file that
	// registers its service.
	checkGRPC(t, f.run(true, "go/server.go"), `
	serves grpc:CartService/AddItem | shop.v1.CartService | grpc-go | go/server.go:5 cart.AddItem
	serves grpc:CartService/GetCart | shop.v1.CartService | grpc-go | go/server.go:7 cart.GetCart`)
}

func TestGRPCCallsInFiveLanguages(t *testing.T) {
	var f grpcFixture
	f.files = map[string][]string{"api/shop.proto": strings.Split(shopProto, "\n")}
	f.file("go/client.go", `package main

type app struct {
	carts pb.CartServiceClient
	http  *http.Client
}

func (a *app) run(ctx context.Context) {
	cart, err := pb.NewCartServiceClient(a.conn).GetCart(ctx, &pb.GetCartRequest{})
	_, err = pb.NewPaymentServiceClient(a.conn).
		Charge(ctx, &pb.ChargeRequest{})
	cl := pb.NewCartServiceClient(a.conn)
	cl.AddItem(ctx, nil)
	a.carts.GetCart(ctx, nil)
	a.http.Get("http://x")
	s3 := NewS3Client(cfg)
	s3.GetCart(ctx)
}`, "method app.run 8 17")
	f.file("java/Checkout.java", `class Checkout {
    private final CartServiceGrpc.CartServiceBlockingStub carts;
    Checkout(Channel ch) {
        carts = CartServiceGrpc.newBlockingStub(ch);
    }
    void pay() {
        carts.withDeadlineAfter(2, TimeUnit.SECONDS).addItem(req);
        carts.getChannel();
        var payments = PaymentServiceGrpc.newFutureStub(ch);
        payments.charge(req);
    }
}`, "class Checkout 1 12", "constructor Checkout.Checkout 3 5", "method Checkout.pay 6 11")
	f.file("cs/Tests.cs", `using Payments = Shop.V1.PaymentService.PaymentServiceClient;
class Tests(Payments payments) {
    void Run() {
        var client = new CartService.CartServiceClient(channel);
        await client.AddItemAsync(request);
        client.GetCart(request);
        var http = new HttpClient();
        http.GetCart(request);
        await Carts()
            .GetCartAsync(request);
        payments.ChargeAsync(request);
    }
    CartService.CartServiceClient Carts() { return null; }
}`, "class Tests 2 14", "method Tests.Run 3 12", "method Tests.Carts 13 13")
	f.file("py/client.py", `stub = shop_pb2_grpc.PaymentServiceStub(channel)

def pay():
    stub.Charge(request)
    stub.Charge.future(request)
    stub.close()
`, "function pay 3 6")
	f.file("node/client.js", `const client = new shop.CartService('localhost:7000', creds);
client.getCart(request, (err, response) => {});
client.close();
`)
	checkGRPC(t, f.run(false), `
	calls grpc:CartService/AddItem | shop.v1.CartService | grpc-dotnet | cs/Tests.cs:5 Tests.Run
	calls grpc:CartService/GetCart | shop.v1.CartService | grpc-dotnet | cs/Tests.cs:6 Tests.Run
	calls grpc:CartService/GetCart | shop.v1.CartService | grpc-dotnet | cs/Tests.cs:10 Tests.Run
	calls grpc:PaymentService/Charge | shop.v1.PaymentService | grpc-dotnet | cs/Tests.cs:11 Tests.Run
	calls grpc:CartService/GetCart | shop.v1.CartService | grpc-go | go/client.go:9 app.run
	calls grpc:PaymentService/Charge | shop.v1.PaymentService | grpc-go | go/client.go:11 app.run
	calls grpc:CartService/AddItem | shop.v1.CartService | grpc-go | go/client.go:13 app.run
	calls grpc:CartService/GetCart | shop.v1.CartService | grpc-go | go/client.go:14 app.run
	calls grpc:CartService/AddItem | shop.v1.CartService | grpc-java | java/Checkout.java:7 Checkout.pay
	calls grpc:PaymentService/Charge | shop.v1.PaymentService | grpc-java | java/Checkout.java:10 Checkout.pay
	calls grpc:CartService/GetCart | shop.v1.CartService | grpc-node | node/client.js:2 
	calls grpc:PaymentService/Charge | shop.v1.PaymentService | grpc-python | py/client.py:4 pay
	calls grpc:PaymentService/Charge | shop.v1.PaymentService | grpc-python | py/client.py:5 pay`)
}

// A Java repository that gets its generated classes from a library has no
// .proto. The compiler's references to the stub still say what is called,
// and the class that extends the generated base still says what is served.
func TestGRPCJavaWithoutTheProto(t *testing.T) {
	var f grpcFixture
	f.file("src/Ads.java", `class Ads extends com.acme.ads.AdServiceGrpc.AdServiceImplBase {
    @Override
    public void getAds(AdRequest req, StreamObserver<AdResponse> out) {}
}
class Caller {
    void run() {
        stub.getAds(req);
    }
}`, "class Ads 1 4", "method Ads.getAds 2 3", "class Caller 5 9", "method Caller.run 6 8")
	f.refs = []Ref{
		// The key of a nested class's member, as the Java pass writes it.
		{Key: "jvm:com.acme.pay.PaymentServiceGrpc#PaymentServiceBlockingStub.charge", File: "src/Ads.java", From: "Caller.run", Line: 7},
		{Key: "jvm:com.acme.pay.PaymentServiceGrpc#PaymentServiceBlockingStub.withDeadlineAfter", File: "src/Ads.java", From: "Caller.run", Line: 7},
		{Key: "jvm:com.acme.pay.PaymentServiceGrpc#PaymentServiceBlockingStub", File: "src/Ads.java", From: "Caller.run", Line: 7},
		{Key: "jvm:com.acme.pay#PaymentServiceGrpc.newBlockingStub", File: "src/Ads.java", From: "Caller.run", Line: 7},
		{Key: "jvm:java.util#List.add", File: "src/Ads.java", From: "Caller.run", Line: 7},
	}
	checkGRPC(t, f.run(false), `
	serves grpc:AdService/GetAds |  | grpc-java | src/Ads.java:2 Ads.getAds
	calls grpc:PaymentService/Charge |  | grpc-java | src/Ads.java:7 Caller.run`)
}

// Generated code checked in, and no .proto: the contract is read from it.
func TestGRPCContractFromGeneratedCode(t *testing.T) {
	var got []string
	show := func(file, src string) {
		for _, s := range readGenerated(file, strings.Split(src, "\n")) {
			for _, r := range s.rpcs {
				got = append(got, s.contract()+"/"+r.name)
			}
		}
	}
	show("pb/shop_grpc.pb.go", "const (\n\tCartService_AddItem_FullMethodName = \"/shop.v1.CartService/AddItem\"\n)\n"+
		"err := c.cc.Invoke(ctx, \"/shop.v1.CartService/GetCart\", in, out, opts...)\n")
	show("shop_pb2_grpc.py", "self.Charge = channel.unary_unary(\n    '/shop.v1.PaymentService/Charge',\n")
	show("build/AdServiceGrpc.java", "public static final String SERVICE_NAME = \"hipstershop.AdService\";\n"+
		"  .setFullMethodName(generateFullMethodName(SERVICE_NAME, \"GetAds\"))\n")
	show("Shop/CartGrpc.cs", "static readonly string __ServiceName = \"shop.v1.CartService\";\n"+
		"  grpc::MethodType.Unary,\n  __ServiceName,\n  \"EmptyCart\",\n new grpc::Method<A, B>(grpc::MethodType.Unary, __ServiceName, \"GetCart\", x, y);\n")
	show("no_package_grpc_pb.js", "path: '/Greeter/SayHello',\n")
	want := "shop.v1.CartService/AddItem shop.v1.CartService/GetCart shop.v1.PaymentService/Charge hipstershop.AdService/GetAds " +
		"shop.v1.CartService/GetCart Greeter/SayHello"
	if strings.Join(got, " ") != want {
		t.Fatalf("\n got %s\nwant %s", strings.Join(got, " "), want)
	}

	var f grpcFixture
	f.files = map[string][]string{"pb/shop_grpc.pb.go": strings.Split("const CartService_AddItem_FullMethodName = \"/shop.v1.CartService/AddItem\"\n", "\n")}
	f.file("main.go", `package main

type cart struct{}

func (c *cart) AddItem(ctx context.Context, in *pb.AddItemRequest) (*pb.Empty, error) { return nil, nil }
func (c *cart) Other(ctx context.Context, in *pb.AddItemRequest) (*pb.Empty, error)   { return nil, nil }

func main() {
	pb.RegisterCartServiceServer(srv, &cart{})
	pb.NewCartServiceClient(conn).AddItem(ctx, nil)
}`, "method cart.AddItem 5 5", "method cart.Other 6 6", "function main 8 11")
	checkGRPC(t, f.run(false), `
	serves grpc:CartService/AddItem | shop.v1.CartService | grpc-go | main.go:5 cart.AddItem
	calls grpc:CartService/AddItem | shop.v1.CartService | grpc-go | main.go:10 main`)
}

// No .proto and no generated code in the repository: the generated code
// is a library. The service is read where the code itself names it.
func TestGRPCWithoutAContract(t *testing.T) {
	var f grpcFixture
	f.file("go/server.go", `package main

type cart struct {
	pb.UnimplementedCartServiceServer
	healthpb.UnimplementedHealthServer
	db *sql.DB
}

func (c *cart) AddItem(ctx context.Context, in *pb.AddItemRequest) (*pb.Empty, error) { return nil, nil }
func (c *cart) Watch(in *pb.WatchRequest, stream pb.CartService_WatchServer) error      { return nil }
func (c *cart) Close() error                                                             { return nil }
func (c *cart) save(ctx context.Context) error                                           { return nil }

type other struct{ n int }

func (o *other) AddItem(ctx context.Context, in *pb.AddItemRequest) (*pb.Empty, error) { return nil, nil }
`, "method cart.AddItem 9 9", "method cart.Watch 10 10", "method cart.Close 11 11", "method cart.save 12 12", "method other.AddItem 16 16")
	f.file("go/client.go", "package main\n\nfunc run() {\n\tc.GetCart(ctx, nil)\n\th.Do(req)\n}\n", "function run 3 6")
	f.refs = []Ref{
		{Key: "go:example.com/shop/pb#NewCartServiceClient", File: "go/client.go", From: "run", Line: 3},
		{Key: "go:example.com/shop/pb#CartServiceClient.GetCart", File: "go/client.go", From: "run", Line: 4},
		// A client that is not a generated one: no constructor of that shape.
		{Key: "go:example.com/web#HTTPClient.Do", File: "go/client.go", From: "run", Line: 5},
		{Key: "go:example.com/shop/pb#NewHealthClient", File: "go/client.go", From: "run", Line: 3},
		{Key: "go:example.com/shop/pb#HealthClient.Check", File: "go/client.go", From: "run", Line: 5},
	}
	f.file("cs/Cart.cs", `public class CartImpl : CartService.CartServiceBase
{
    public override Task<Empty> AddItem(AddItemRequest request, ServerCallContext context) { return null; }
    public override string ToString() { return ""; }
    void Run() {
        var payments = new Shop.PaymentService.PaymentServiceClient(channel);
        payments.ChargeAsync(request);
        var http = new HttpClient();
        http.GetAsync(url);
    }
}`, "class CartImpl 1 11", "method CartImpl.AddItem 3 3", "method CartImpl.ToString 4 4", "method CartImpl.Run 5 10")
	f.file("py/app.py", `import shop_pb2_grpc

class Payments(shop_pb2_grpc.PaymentServiceServicer):
    def Charge(self, request, context):
        stub = shop_pb2_grpc.CartServiceStub(channel)
        return stub.GetCart(request)

    def _audit(self):
        pass
`, "class Payments 3 9", "method Payments.Charge 4 6", "method Payments._audit 8 9")
	// The same names in a file that uses no generated module are not gRPC.
	f.file("py/other.py", "class Fake(CartServiceServicer):\n    def Go(self):\n        stub = CartServiceStub(x)\n        stub.Go()\n",
		"class Fake 1 4", "method Fake.Go 2 4")
	f.file("node/server.js", `function charge(call, callback) {}
server.addService(shop.PaymentService.service, { charge });
server.addService(health.Health.service, { check });
`, "function charge 1 1")
	checkGRPC(t, f.run(false), `
	serves grpc:CartService/AddItem |  | grpc-dotnet | cs/Cart.cs:3 CartImpl.AddItem
	calls grpc:PaymentService/Charge |  | grpc-dotnet | cs/Cart.cs:7 CartImpl.Run
	calls grpc:CartService/GetCart |  | grpc-go | go/client.go:4 run
	serves grpc:CartService/AddItem |  | grpc-go | go/server.go:9 cart.AddItem
	serves grpc:CartService/Watch |  | grpc-go | go/server.go:10 cart.Watch
	serves grpc:PaymentService/Charge |  | grpc-node | node/server.js:1 charge
	serves grpc:PaymentService/Charge |  | grpc-python | py/app.py:4 Payments.Charge
	calls grpc:CartService/GetCart |  | grpc-python | py/app.py:6 Payments.Charge`)
}
