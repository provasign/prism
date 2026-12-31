package boundary

import (
	"sort"
	"strings"
	"testing"
)

const shelvesRAML = `#%RAML 1.0
title: Shelves
baseUri: http://github.com/org/acme/mod-shelves
documentation:
  - title: About
    content: |
      /not-a-resource:
        get:
types:
  shelf: !include schemas/shelf.json
  outside: !include ../../secret.json
resourceTypes:
  item: !include util/item.raml
/shelf-storage:
  /shelves:
    get:
      description: |
        get: not a method
      queryParameters:
        get:
          type: string
      responses:
        200:
          body:
            application/json:
              type: shelf
        404:
          body:
            text/plain:
              type: missing
    post:
      is: [validate,
        searchable: {description: "x",
                     example: "/y"}
      ]
      body:
        application/json:
          type: shelf
    /{shelfId}:
      type:
        item:
          schema: shelf
      get:
      /books/{bookId}/move:
        post:
          body:
            application/json:
              type: outside
  /unwritten:
    get:
/shelf-summary/{userId}:
  get:
`

func TestRAMLRoutesAreTiedToTheirHandlers(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/ShelvesAPI.java", `package com.acme;
public class ShelvesAPI extends Base<Shelf, String>
    implements Closeable, ShelfStorage {
    @Override
    public void getShelfStorageShelves(String q, Handler h) {}
    public void postShelfStorageShelves(Shelf entity, Handler h) {}
    public void postShelfStorageShelves(Shelf entity) {}
    public void getShelfStorageShelvesByShelfId(String id, Handler h) {}
    public void putShelfStorageShelvesByShelfId(String id, Shelf s, Handler h) {}
    public void postShelfStorageShelvesBooksMoveByShelfIdAndBookId(String a, String b) {}
    public void getSomethingElse() {}
}`)
	f.add("src/main/java/com/acme/SummaryAPI.java", `package com.acme;
public class SummaryAPI implements ShelfSummaryUserId {
    public void getShelfSummaryByUserId(String userId, Handler h) {}
}`)
	// The same names in a class that implements another interface.
	f.add("src/main/java/com/acme/ShelfClient.java", `package com.acme;
public class ShelfClient implements Client {
    public void getShelfStorageUnwritten(Handler h) {}
}`)
	f.files["ramls/shelves.raml"] = strings.Split(shelvesRAML, "\n")
	f.files["ramls/util/item.raml"] = []string{"#%RAML 1.0 ResourceType", "get:", "put:", "  body:", "delete?:", "/x:", "  get:"}
	f.files["ramls/schemas/shelf.json"] = []string{`{"properties": {"id": {"type": "string", "format": "uuid"},`,
		`"books": {"type": "array", "items": {"$ref": "book.json"}}, "meta": {"$ref": "util/meta.schema"}}}`}
	f.files["../secret.json"] = []string{`{"properties": {"leak": {"type": "string"}}}`}
	read := func(file string) []string { return f.files[file] }
	docs := func() []string { return []string{"ramls/shelves.raml", "ramls/util/item.raml"} }
	res := RAML(docs, f.syms, read, read)
	check(t, res, `
	serves http:GET /shelf-storage/shelves | /shelf-storage/shelves | target= | raml | ramls/shelves.raml:16 ShelvesAPI.getShelfStorageShelves
	serves http:POST /shelf-storage/shelves | /shelf-storage/shelves | target= | raml | ramls/shelves.raml:31 ShelvesAPI.postShelfStorageShelves
	serves http:PUT /shelf-storage/shelves/{} | /shelf-storage/shelves/{shelfId} | target= | raml | ramls/shelves.raml:39 ShelvesAPI.putShelfStorageShelvesByShelfId
	serves http:GET /shelf-storage/shelves/{} | /shelf-storage/shelves/{shelfId} | target= | raml | ramls/shelves.raml:43 ShelvesAPI.getShelfStorageShelvesByShelfId
	serves http:POST /shelf-storage/shelves/{}/books/{}/move | /shelf-storage/shelves/{shelfId}/books/{bookId}/move | target= | raml | ramls/shelves.raml:45 ShelvesAPI.postShelfStorageShelvesBooksMoveByShelfIdAndBookId
	serves http:GET /shelf-summary/{} | /shelf-summary/{userId} | target= | raml | ramls/shelves.raml:52 SummaryAPI.getShelfSummaryByUserId
	gap ramls/shelves.raml:1 1 of 7 operation(s) have no handler in this repository that implements the generated interface: an API it calls, or handlers that are registered in code`)

	get, post, move := res.Endpoints[0].Shape, res.Endpoints[1].Shape, res.Endpoints[4].Shape
	if get == nil || get.Response != "shelf" || get.Request != "" || len(get.Types) != 1 ||
		strings.Join(get.Types[0].Fields, "; ") != "books: array of book; id: string(uuid); meta: meta" {
		t.Errorf("GET: %+v", get)
	}
	if post == nil || post.Request != "shelf" || post.Response != "" {
		t.Errorf("POST: %+v", post)
	}
	// A schema whose text is kept back gives no field.
	without := func(kept string) func(string) []string {
		return func(file string) []string {
			if file == kept {
				return nil
			}
			return read(file)
		}
	}
	if r := RAML(docs, f.syms, read, without("ramls/schemas/shelf.json")); len(r.Endpoints) != len(res.Endpoints) || r.Endpoints[0].Shape == nil ||
		r.Endpoints[0].Shape.Response != "shelf" || len(r.Endpoints[0].Shape.Types) != 0 {
		t.Errorf("without the schema: %+v", r.Endpoints[0].Shape)
	}
	// A schema outside the checkout is not read.
	if move == nil || move.Request != "outside" {
		t.Fatalf("move: %+v", move)
	}
	for _, typ := range move.Types {
		if len(typ.Fields) > 0 {
			t.Errorf("read a file outside the checkout: %+v", typ)
		}
	}

	// No class has a method named as the generator does: nothing is listed.
	var other fixture
	other.add("src/main/java/com/acme/Plain.java", "package com.acme;\npublic class Plain implements ShelfStorage {\n    public void getaway() {}\n}")
	if r := RAML(func() []string { t.Fatal("documents listed"); return nil }, other.syms, read, read); len(r.Endpoints)+len(r.Gaps) != 0 {
		t.Fatalf("%+v", r)
	}
}

// A method the document does not give a resource is no route, whatever a
// class calls its helpers.
func TestRAMLRoutesAreDeclaredAndPublic(t *testing.T) {
	routes := func(f fixture, docs ...string) (string, []Gap) {
		r := RAML(func() []string { return docs }, f.syms, f.read, f.read)
		var out []string
		for _, e := range r.Endpoints {
			out = append(out, e.Method+" "+e.Path+" "+e.File)
		}
		sort.Strings(out)
		return strings.Join(out, "\n"), r.Gaps
	}
	const class = `package example;
public class BooksAPI implements Books {
    public void getBooks() {}
    private void deleteBooks() {}
    void putBooks() {}
    public static void patchBooks() {}
    public void headBooks() {}
    public void optionsBooks() {}
    public void postBooks() {}
}`
	for name, c := range map[string]struct{ raml, want string }{
		"in the document": {"resourceTypes:\n  readOnly:\n    get:\n    post?:\n/books:\n  type: readOnly\n  head:\n", "GET /books b.raml\nHEAD /books b.raml"},
		"a list":          {"resourceTypes:\n  - readOnly:\n      get:\n/books:\n  type: readOnly\n", "GET /books b.raml"},
		"in a file":       {"resourceTypes:\n  readOnly: !include types/ro.raml\n/books:\n  type:\n    readOnly:\n      schema: x\n", "GET /books b.raml"},
		"with a base":     {"resourceTypes:\n  base:\n    get:\n  readOnly:\n    type: base\n    options:\n/books:\n  type: { readOnly: { schema: x } }\n", "GET /books b.raml\nOPTIONS /books b.raml"},
		"no type":         {"/books:\n  get:\n", "GET /books b.raml"},
	} {
		var f fixture
		f.add("src/main/java/example/BooksAPI.java", class)
		f.files["b.raml"] = strings.Split("#%RAML 1.0\ntitle: Books\n"+c.raml, "\n")
		f.files["types/ro.raml"] = []string{"#%RAML 1.0 ResourceType", "get:", "  responses:", "    200:"}
		if got, gaps := routes(f, "b.raml"); got != c.want || len(gaps) != 0 {
			t.Errorf("%s: got\n%s\n%v", name, got, gaps)
		}
	}
	// The type is in a repository that is not checked out: the public
	// methods stand for it, and that is said.
	var f fixture
	f.add("src/main/java/example/BooksAPI.java", class)
	f.files["b.raml"] = strings.Split("#%RAML 1.0\ntitle: Books\nresourceTypes:\n  ro: !include missing/ro.raml\n/books:\n  type: ro\n  get:\n", "\n")
	got, gaps := routes(f, "b.raml")
	if got != "GET /books b.raml\nHEAD /books b.raml\nOPTIONS /books b.raml\nPOST /books b.raml" || len(gaps) != 1 || !strings.Contains(gaps[0].Why, "3 route(s)") {
		t.Errorf("missing type: %s %v", got, gaps)
	}

	// Two modules with the same resource: each handler has its own document.
	var two fixture
	for _, m := range []string{"one", "two"} {
		two.add(m+"/src/main/java/example/BooksAPI.java", class)
		two.files[m+"/ramls/b.raml"] = strings.Split("#%RAML 1.0\ntitle: Books\n/books:\n  get:\n", "\n")
	}
	if got, _ := routes(two, "one/ramls/b.raml", "two/ramls/b.raml"); got != "GET /books one/ramls/b.raml\nGET /books two/ramls/b.raml" {
		t.Errorf("modules:\n%s", got)
	}
}
