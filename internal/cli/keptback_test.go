package cli

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
)

var keptBackFiles = map[string]string{
	"go.mod": "module example.org/shop\n\ngo 1.22\n",
	"private/handler.go": `package private

import "net/http"

// Order is what the vermilion desk takes in, parcel by parcel.
type Order struct {
	Total string // the magenta sum
}

// Publish sends a parcel on, as the vermilion desk wants it done.
func Publish(ceruleanParam int) string { return "demo" }

func Setup() { http.HandleFunc("/orders", Receive) }

func Receive(w http.ResponseWriter, r *http.Request) { Publish(424242) }
`,
	"private/notes.md":        "# Desk\n\nThe ochre paragraph.\n",
	"private/application.yml": "desk:\n  # the umber remark\n  url: https://sienna.example.org\n",
	// The names of folders of a router: brackets that are no pattern.
	"private/[id]/page.md": "# Page\n\nThe cinnabar paragraph.\n",
	"private/[id]/Slot.cs": "namespace Shop.Slots;\n\npublic class Slot\n{\n    public string Fill(string xanthicParam) { return null; }\n}\n",
	"private/tool.py":      "import argparse\np.add_argument(\"--taupe\", help=\"the mauve help\")\n",
	"open/a.go": `package open

import (
	"net/http"

	"example.org/shop/private"
)

// Serve hands every parcel to the walnut desk of the shop.
func Serve(o private.Order) { http.HandleFunc("/open", private.Receive); private.Publish(7) }
`,
	"open/notes.md": "# Open\n\nThe walnut paragraph.\n",
	// What a route of an open file takes is declared in the folder: a
	// message of a contract, and a type.
	"private/cart.proto": `syntax = "proto3";
package shop.v1;
service CartService {
  rpc AddItem(AddItemRequest) returns (Empty);
}
message AddItemRequest { string heliotrope_note = 1; }
message Empty {}
`,
	"open/CartService.cs": `public class CartService : Shop.V1.CartService.CartServiceBase
{
    public override Task<Empty> AddItem(AddItemRequest request, ServerCallContext context) { return null; }
}
`,
	"private/CreateOrderRequest.cs": `namespace Shop.Model;

public record CreateOrderRequest(
    string UserId,
    List<PuceUnknown> Items = null);
`,
	"open/OrdersApi.cs": `public static class OrdersApi
{
    public static RouteGroupBuilder MapOrdersApi(this IEndpointRouteBuilder app)
    {
        var api = app.MapGroup("api/orders");
        api.MapPost("/", CreateOrderAsync);
        return api;
    }

    public static async Task<Ok> CreateOrderAsync(CreateOrderRequest request)
    {
        return TypedResults.Ok();
    }
}
`,
	"shop.csproj": "<Project Sdk=\"Microsoft.NET.Sdk\"></Project>\n",
	// An API document that is open, with two types that are files of their
	// own: one in the folder, and one that is sensitive by its name.
	"open/ramls/shelves.raml": `#%RAML 1.0
title: Shelves
types:
  shelf: !include ../../private/shelf.json
  login: !include schemas/credentials.json
/shelves:
  post:
    body:
      application/json:
        type: shelf
    responses:
      201:
        body:
          application/json:
            type: login
`,
	"private/shelf.json":                  `{"properties": {"celadon_id": {"type": "string"}}}`,
	"open/ramls/schemas/credentials.json": `{"description": "the saffron login", "properties": {"saffron_user": {"type": "string", "example": "saffron"}}}`,
	"open/src/main/java/com/acme/shelves/ShelvesAPI.java": `package com.acme.shelves;

public class ShelvesAPI implements Shelves {
    @Override
    public void postShelves(Object entity) { }
}
`,
}

// keptBack are words that only the files in private/ have, each in a place
// that the links give of an open file: a signature, a line, a field.
var keptBack = strings.Fields("cerulean 424242 heliotrope celadon xanthic")

// neverSent are words of the same files in comments, documents and values.
// The links have these of no file, whatever the settings say.
var neverSent = strings.Fields("vermilion magenta ochre umber taupe mauve cinnabar walnut")

// crossing are routes of open files that take a type of the folder, with
// the fields that the type has.
var crossing = map[string]string{"grpc:CartService/AddItem": "string heliotrope_note", "http:POST /api/orders": "List<PuceUnknown> Items", "http:POST /shelves": "celadon_id: string"}

func defOf(t *testing.T, links, key string) linkserver.Def {
	t.Helper()
	var all linkserver.Bundle
	if err := json.Unmarshal([]byte(links), &all); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all.Defs, func(d linkserver.Def) bool { return d.Key == key })
	if i < 0 {
		t.Fatalf("no %s", key)
	}
	return all.Defs[i]
}

// Whatever the settings keep back is in nothing that leaves the machine:
// the links have none of it. Where the settings are, whether they are
// committed, how they are written and where the command runs make no
// difference.
func TestKeptBackEverywhere(t *testing.T) {
	base := t.TempDir()
	t.Setenv("PRISM_STATE_DIR", t.TempDir())
	dir := filepath.Join(base, "shop")
	for f, text := range keptBackFiles {
		writeCLIFile(t, dir, f, text)
	}
	commitAll(t, dir)
	run := func(from string) string {
		t.Helper()
		t.Chdir(filepath.Join(dir, from))
		out := filepath.Join(t.TempDir(), "out.json")
		rc := -1
		said := captureStderr(func() { captureStdout(func() { rc = cmdWorkspace([]string{"export", "-o", out}) }) })
		if rc != 0 {
			t.Fatalf("export from %s: rc %d\n%s", from, rc, said)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	links := run(".")
	// The two that go from a file of the folder into the record of an open one.
	for key, fields := range crossing {
		if d := defOf(t, links, key); !strings.HasPrefix(d.File, "open/") || !strings.Contains(fmt.Sprint(d.Types), fields) {
			t.Fatalf("%s does not say what it takes, so the test shows nothing: %+v", key, d)
		}
	}
	for _, word := range neverSent {
		if strings.Contains(links, word) {
			t.Errorf("the links have %q, of a comment, a document or a value", word)
		}
	}
	if strings.Contains(links, "saffron") {
		t.Error("a file that is sensitive by its name gives its text")
	}
	for _, word := range keptBack {
		if !strings.Contains(links, word) {
			t.Errorf("%s is not there to begin with, so the test shows nothing", word)
		}
	}
	for _, c := range []struct {
		name, file, text string
		committed        bool
	}{
		{"at the root", "prism.yaml", "sensitive_paths: private/\n", false},
		{"at the root, a list in quotes", "prism.yaml", "sensitive_paths:\n  - \"private/**\"\n", false},
		{"at the root, each file", "prism.yaml", "sensitive_paths: ['private/handler.go', \"notes.md\", private/application.yml] # why\nsensitive_paths: tool.py, \"*.proto\", CreateOrderRequest.cs, private/shelf.json, \"private/[id]/page.md\", private/[id]/*.cs\n", false},
		{"at the root, no slash", "prism.yaml", "sensitive_paths: private\n", false},
		{"at the root, one of two", "prism.yaml", "sensitive_paths: \"{private,secret}/**\"\n", false},
		{"in the folder, no pattern", "private/prism.yaml", "sensitive_paths: \"handler[.go\"\n", false},
		{"in the folder", "private/prism.yaml", "sensitive_paths: \"*\"\n", false},
		{"in the folder, misnamed", "private/prism.yml", "sensitive_paths: ['*']\n", false},
		{"in the folder, not clear", "private/prism.yaml", "sensitive-paths: x\n", false},
		{"in the folder, not read for sure", "private/prism.yaml", "sensitive_paths: !keep handler.go\n", false},
		{"in the folder, a link to nowhere", "private/prism.yaml", "", false},
		{"above the repository", "../prism.yaml", "sensitive_paths: shop/private/\n", false},
		{"committed", "prism.yaml", "sensitive_paths: private/\n", true},
		{"committed in the folder", "private/prism.yaml", "sensitive_paths: \"*\"\n", true},
	} {
		file := filepath.Join(dir, filepath.FromSlash(c.file))
		if c.text == "" {
			if err := os.Symlink("gone", file); err != nil {
				t.Skip(err)
			}
		} else {
			writeCLIFile(t, dir, c.file, c.text)
		}
		if c.committed {
			commitAll(t, dir)
		}
		for _, from := range []string{".", "private", "open"} {
			links := run(from)
			for _, word := range append([]string{"saffron"}, keptBack...) {
				if strings.Contains(links, word) {
					t.Errorf("%s, from %s: the links have %q", c.name, from, word)
				}
			}
			if !strings.Contains(links, "open/a.go") {
				t.Errorf("%s, from %s: the links have nothing of the open folder", c.name, from)
			}
			// A route of an open file does not say what a type of the folder
			// is made of. The names in it are names that the links have.
			for key := range crossing {
				for _, typ := range defOf(t, links, key).Types {
					if len(typ.Fields) > 0 && typ.Name != "Empty" {
						t.Errorf("%s, from %s: %s has the fields of %s: %v", c.name, from, key, typ.Name, typ.Fields)
					}
				}
			}
			// The links still say what is where, and which address a setting
			// names: links to other repositories are made of these.
			for _, key := range []string{`"key": "go:example.org/shop/private#Publish"`, `"key": "go:example.org/shop/private#Order.Total"`, `"key": "http:* /orders"`, `"file": "private/handler.go"`,
				`"key": "settingto:sienna.example.org"`, `"key": "grpc:CartService/AddItem"`, `"key": "http:POST /api/orders"`} {
				if !strings.Contains(links, key) {
					t.Errorf("%s, from %s: the links lack %s", c.name, from, key)
				}
			}
		}
		if c.committed {
			gitIn(t, dir, "rm", "-q", "-f", c.file)
			gitIn(t, dir, "commit", "-q", "-m", "without")
		} else if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(run("."), "cerulean") {
		t.Error("it does not come back")
	}
}

// Settings that are in no commit change what the server holds of a commit
// that it has: the push reads and sends again, and the earlier text is gone
// from the store.
func TestPushAfterTheSettingsChange(t *testing.T) {
	base := t.TempDir()
	t.Setenv("PRISM_STATE_DIR", t.TempDir())
	var sent bytes.Buffer
	var storeDir, url string
	var store *linkserver.Store
	server := func() func() { // a new one, with nothing in it
		t.Helper()
		var err error
		storeDir = t.TempDir()
		if store, err = linkserver.Open(storeDir); err != nil {
			t.Fatal(err)
		}
		h := linkserver.NewServer(store, linkserver.ServerOptions{}).Handler()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			sent.Write(gunzipped(body))
			h.ServeHTTP(w, r)
		}))
		url = srv.URL
		return srv.Close
	}
	dir := filepath.Join(base, "shop")
	for f, text := range keptBackFiles {
		writeCLIFile(t, dir, f, text)
	}
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\nprism.yaml\n")
	commitAll(t, dir)
	gitIn(t, dir, "remote", "add", "origin", "https://example.org/team/shop.git")
	t.Chdir(dir)
	stored := func() string { // all that the store has
		t.Helper()
		var all bytes.Buffer
		err := filepath.WalkDir(storeDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(p)
			all.Write(gunzipped(data))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return all.String()
	}
	has := func(text string) (words []string) {
		for _, word := range keptBack {
			if strings.Contains(text, word) {
				words = append(words, word)
			}
		}
		return words
	}
	push := func(args ...string) string {
		t.Helper()
		rc, out := -1, ""
		sent.Reset()
		said := captureStderr(func() {
			out = captureStdout(func() { rc = cmdWorkspace(append([]string{"push", "--server", url, "--ref", "main"}, args...)) })
		})
		if rc != 0 {
			t.Fatalf("push %v: rc %d\n%s%s", args, rc, out, said)
		}
		return out + said
	}
	for _, how := range [][]string{{"--missing-only"}, {}} {
		for _, settings := range []string{"prism.yaml", "private/prism.yaml"} {
			stop := server()
			push(how...)
			if len(has(stored())) < 2 {
				t.Fatalf("%v: the store has %v to begin with, so the test shows nothing", how, has(stored()))
			}
			text := "sensitive_paths: private/\n"
			if settings != "prism.yaml" {
				text = "sensitive_paths:\n  - \"*.go\"\n  - 'application.yml'\n  - tool.py\n  - \"*.proto\"\n  - CreateOrderRequest.cs\n  - shelf.json\n  - \"[id]/Slot.cs\"\n"
			}
			writeCLIFile(t, dir, settings, text)
			out := push(how...)
			if words := has(sent.String()); len(words) > 0 {
				t.Errorf("%v, %s: sent %v", how, settings, words)
			}
			if words := has(stored()); len(words) > 0 {
				t.Errorf("%v, %s: the store still has %v\n%s", how, settings, words, out)
			}
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(settings))); err != nil {
				t.Fatal(err)
			}
			// And back, at the same commit.
			push(how...)
			if len(has(stored())) < 2 {
				t.Errorf("%v, %s: it does not come back: %v", how, settings, has(stored()))
			}
			stop()
		}
	}
}

func gunzipped(data []byte) []byte {
	if zr, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
		if out, err := io.ReadAll(zr); err == nil {
			return out
		}
	}
	return data
}

// The links say that a file uses something. A line of it they give only when
// the settings do not keep the file back.
func TestLinksGiveNoLineOfANamedFile(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"open/a.go", "kept/b.go"} {
		pkg, _, _ := strings.Cut(f, "/")
		writeCLIFile(t, dir, f, "package "+pkg+"\n\nimport \"net/http\"\n\nfunc Ask() { http.Get(\"https://stock.example.org/items\") } // walrus "+pkg+"\n\nfunc Serve() { http.HandleFunc(\"/"+pkg+"\", nil) } // badger "+pkg+"\n")
		writeCLIFile(t, dir, pkg+"/used.go", "package "+pkg+"\n\nimport \"example.org/lib\"\n\nfunc Use() { lib.Help(\""+pkg+" stoat\") }\n")
		writeCLIFile(t, dir, pkg+"/Used.cs", "using Acme.Lib;\n\nnamespace Shop."+pkg+";\n\npublic class Used\n{\n    public void Run() { new Helper().Go(\""+pkg+" otter\"); }\n}\n")
	}
	writeCLIFile(t, dir, "shop.csproj", "<Project Sdk=\"Microsoft.NET.Sdk\"><ItemGroup><PackageReference Include=\"Acme.Lib\" Version=\"1.0.0\" /></ItemGroup></Project>\n")
	writeCLIFile(t, dir, "go.mod", "module example.org/shop\n\ngo 1.22\n\nrequire example.org/lib v1.0.0\n\nreplace example.org/lib => ./lib\n")
	writeCLIFile(t, dir, "lib/go.mod", "module example.org/lib\n\ngo 1.22\n")
	writeCLIFile(t, dir, "lib/lib.go", "package lib\n\nfunc Help(string) {}\n")
	commitAll(t, dir)
	for _, settings := range [][2]string{{"prism.yaml", "sensitive_paths: kept/\n"}, {"prism.yaml", "sensitive_paths:\n  - \"kept/**\"\n"}, {"kept/prism.yaml", "sensitive_paths: ['*']\n"}, {"kept/prism.yaml", "sensitive_paths: [a.go\n"}} {
		writeCLIFile(t, dir, settings[0], settings[1]) // in no commit
		for _, from := range []string{dir, filepath.Join(dir, "kept"), filepath.Join(dir, "open")} {
			t.Chdir(from)
			linksWithoutLinesOfKept(t, settings[1])
		}
		if err := os.Remove(filepath.Join(dir, settings[0])); err != nil {
			t.Fatal(err)
		}
	}
}

func linksWithoutLinesOfKept(t *testing.T, settings string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "links.json")
	rc := -1
	captureStderr(func() { captureStdout(func() { rc = cmdWorkspace([]string{"export", "-o", file}) }) })
	if rc != 0 {
		t.Fatalf("rc %d", rc)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	for _, line := range []string{"kept stoat", "kept otter"} {
		if strings.Contains(out, line) || !strings.Contains(out, strings.Replace(line, "kept", "open", 1)) {
			t.Errorf("%q: %s:\n%s", settings, line, out)
		}
	}
	if strings.Contains(out, "walrus kept") || strings.Contains(out, "badger kept") || !strings.Contains(out, "walrus open") || strings.Count(out, `"key": "http:GET /items"`) != 2 {
		t.Errorf("%q:\n%s", settings, out)
	}
}
