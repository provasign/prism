package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/testtool"
)

// Three repositories in three languages share one .proto contract and no
// code. Change impact on the Go handler lists the Java and Python calls,
// from the link server, matched by the contract's service and method.
func TestLinkServerGRPCCallers(t *testing.T) {
	testtool.Require(t, "git")
	base, server := linkServerFixture(t)
	const proto = `syntax = "proto3";
package shop.v1;

service CartService {
  rpc AddItem(AddItemRequest) returns (Empty) {}
  rpc GetCart(GetCartRequest) returns (Cart) {}
}
`
	repo := func(name, yaml string, files map[string]string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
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
	cart := repo("cart", "version: 2\nworkspace_server: "+server+"\n", map[string]string{
		"go.mod":           "module example.org/shop/cart\n\ngo 1.26\n",
		"proto/shop.proto": proto,
		// Generated code, as it would be checked in: not read for handlers.
		"pb/shop.pb.go": `package pb

import "context"

type AddItemRequest struct{}
type GetCartRequest struct{}
type Empty struct{}
type Cart struct{}

type CartServiceServer interface {
	AddItem(context.Context, *AddItemRequest) (*Empty, error)
	GetCart(context.Context, *GetCartRequest) (*Cart, error)
}

func RegisterCartServiceServer(s any, impl CartServiceServer) {}
`,
		"main.go": `package main

import (
	"context"

	"example.org/shop/cart/pb"
)

type cart struct{}

func (c *cart) AddItem(ctx context.Context, in *pb.AddItemRequest) (*pb.Empty, error) {
	return &pb.Empty{}, nil
}

func (c *cart) GetCart(ctx context.Context, in *pb.GetCartRequest) (*pb.Cart, error) {
	return c.load(), nil
}

func (c *cart) load() *pb.Cart { return &pb.Cart{} }

func main() {
	pb.RegisterCartServiceServer(nil, &cart{})
}
`})
	// A Java caller with the contract in its repository.
	checkout := repo("checkout", "version: 2\n", map[string]string{
		"pom.xml":                   "<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>checkout</artifactId><version>1.0</version></project>\n",
		"src/main/proto/shop.proto": proto,
		"src/main/java/com/acme/checkout/Checkout.java": `package com.acme.checkout;

public class Checkout {
    private final CartServiceGrpc.CartServiceBlockingStub carts;

    Checkout(io.grpc.Channel channel) {
        carts = CartServiceGrpc.newBlockingStub(channel);
    }

    void order(AddItemRequest request) {
        carts.withDeadlineAfter(2, java.util.concurrent.TimeUnit.SECONDS).addItem(request);
    }
}
`})
	// A Python caller whose generated code comes from a package: no .proto here.
	// And one whose CartService is another contract.
	web := repo("web", "version: 2\n", map[string]string{
		"pyproject.toml": "[project]\nname = \"web\"\nversion = \"1.0\"\n",
		"web/cart.py": `import shop_pb2_grpc

stub = shop_pb2_grpc.CartServiceStub(channel)


def show(request):
    return stub.GetCart(request)
`})
	legacy := repo("legacy", "version: 2\n", map[string]string{
		"pyproject.toml":     "[project]\nname = \"legacy\"\nversion = \"1.0\"\n",
		"protos/store.proto": "syntax = \"proto3\";\npackage store.old;\n\nservice CartService {\n  rpc AddItem(Item) returns (Empty) {}\n}\n",
		"legacy/client.py":   "stub = store_pb2_grpc.CartServiceStub(channel)\n\n\ndef add(item):\n    return stub.AddItem(item)\n",
	})
	// A Go caller whose generated code is another module: no .proto, no
	// generated file. The compiler's references name the client.
	writeCLIFile(t, base, "pb/go.mod", "module example.org/shop/pb\n\ngo 1.26\n")
	writeCLIFile(t, base, "pb/shop_grpc.pb.go", `package pb

import "context"

type GetCartRequest struct{}
type Cart struct{}

type CartServiceClient interface {
	GetCart(ctx context.Context, in *GetCartRequest) (*Cart, error)
}

type cartServiceClient struct{}

func NewCartServiceClient(conn any) CartServiceClient { return &cartServiceClient{} }

func (c *cartServiceClient) GetCart(ctx context.Context, in *GetCartRequest) (*Cart, error) {
	return &Cart{}, nil
}
`)
	store := repo("store", "version: 2\n", map[string]string{
		"go.mod": "module example.org/shop/store\n\ngo 1.26\n\nrequire example.org/shop/pb v0.1.0\n\nreplace example.org/shop/pb => ../pb\n",
		"store.go": `package store

import (
	"context"

	"example.org/shop/pb"
)

type Store struct{ carts pb.CartServiceClient }

func New() *Store { return &Store{carts: pb.NewCartServiceClient(nil)} }

func (s *Store) Show(ctx context.Context) (*pb.Cart, error) {
	return s.carts.GetCart(ctx, &pb.GetCartRequest{})
}
`})
	pushConsumer(t, store, server, "example.org/shop/store")
	b := pushConsumer(t, checkout, server, "example.org/shop/checkout")
	if !bundleHasKey(b, "grpc:CartService/AddItem") {
		t.Fatalf("the checkout bundle has no call to the method: %+v", b.Refs)
	}
	pushConsumer(t, web, server, "example.org/shop/web")
	pushConsumer(t, legacy, server, "example.org/shop/legacy")

	out := libraryImpact(t, cart, "cart.AddItem")
	requireLines(t, out,
		"// gRPC callers of shop.v1.CartService/AddItem (served by cart.AddItem), matched by the contract's service and method name, not resolved by a compiler:",
		"example.org/shop/checkout:src/main/java/com/acme/checkout/Checkout.java:11: carts.withDeadlineAfter(2, java.util.concurrent.TimeUnit.SECONDS).addItem(request);  [in Checkout.order]  [gRPC call, grpc-java, this contract]",
		"gRPC callers of shop.v1.CartService/AddItem: 1 call(s) in 1 of 4 uploaded repositories, matched by the contract's service and method name",
	)
	// The other package's CartService is another service.
	if strings.Contains(out, "legacy") {
		t.Fatalf("a call to another contract's CartService is listed:\n%s", out)
	}
	// Callers with no contract in their repository: matched by name.
	out = libraryImpact(t, cart, "cart.GetCart")
	requireLines(t, out,
		"example.org/shop/store:store.go:14: return s.carts.GetCart(ctx, &pb.GetCartRequest{})  [in Store.Show]  [gRPC call, grpc-go, by service and method name]",
		"example.org/shop/web:web/cart.py:7: return stub.GetCart(request)  [in show]  [gRPC call, grpc-python, by service and method name]",
		"gRPC callers of shop.v1.CartService/GetCart: 2 call(s) in 2 of 4 uploaded repositories")
	// A method that is not an rpc.
	out = libraryImpact(t, cart, "cart.load")
	if strings.Contains(out, "gRPC") {
		t.Fatalf("a method that is not an rpc got a gRPC answer:\n%s", out)
	}
}
