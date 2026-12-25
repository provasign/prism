package boundary

import (
	"strings"
	"testing"
)

const petsYAML = `openapi: 3.0.3
info:
  title: Pets
  version: "1"
servers:
  - url: https://api.example.com/v1
  - url: https://staging.example.com/v2
paths:
  /pets:
    get:
      operationId: listPets
      parameters:
        - name: limit
          in: query
      responses:
        '200':
          description: ok
    post:
      summary: Create
      operationId: create-pet
  "/pets/{petId}":
    parameters:
      - name: petId
        in: path
    get:
      operationId: showPetById
    delete:
      responses:
        '204':
          description: gone
  /owners/{id}/pets:
    get:
      operationId: petsOfOwner
components:
  schemas:
    Pet:
      type: object
      properties:
        get:
          type: string
`

const ledgerJSON = `{
  "swagger": "2.0",
  "basePath": "/ledger",
  "paths": {
    "/entries/{id}": {
      "get": { "operationId": "getEntry" },
      "parameters": []
    },
    "/entries": {
      "post": { "operationId": "postEntry" }
    }
  }
}`

func TestOpenAPIDocumentsAreRead(t *testing.T) {
	base, ops, ok := readSpec("api/pets.yaml", strings.Split(petsYAML, "\n"))
	if !ok || base != "/v1" {
		t.Fatalf("base %q, ok %v", base, ok)
	}
	var got []string
	for _, op := range ops {
		got = append(got, op.method+" "+op.path+" "+op.id)
	}
	want := "GET /pets listPets|POST /pets create-pet|GET /pets/{petId} showPetById|DELETE /pets/{petId} |GET /owners/{id}/pets petsOfOwner"
	if strings.Join(got, "|") != want {
		t.Fatalf("operations:\n got %s\nwant %s", strings.Join(got, "|"), want)
	}
	if ops[0].line != 10 || ops[2].line != 25 {
		t.Fatalf("lines: %d, %d", ops[0].line, ops[2].line)
	}
	base, ops, ok = readSpec("ledger.json", strings.Split(ledgerJSON, "\n"))
	if !ok || base != "/ledger" || len(ops) != 2 || ops[0].path != "/entries" || ops[0].id != "postEntry" || ops[0].line != 10 ||
		ops[1].method != "GET" || ops[1].line != 6 {
		t.Fatalf("json: base %q ok %v ops %+v", base, ok, ops)
	}
	if _, _, ok := readSpec("values.yaml", strings.Split("replicas: 2\npaths:\n  /x:\n    get: 1\n", "\n")); ok {
		t.Fatal("a YAML file that is not an OpenAPI document was read as one")
	}
	for head, want := range map[string]bool{"openapi: 3.1.0\n": true, "{\n  \"swagger\": \"2.0\",": true, "# c\n---\nopenapi: \"3.0.0\"": true,
		"apiVersion: v1\nkind: Service": false, "{\"name\":\"openapi\"}": false} {
		if looksLikeSpec([]byte(head)) != want {
			t.Errorf("looksLikeSpec(%q) = %v", head, !want)
		}
	}
}

// The handlers of a generated API carry no annotation: the document names
// the route and the operation, the operation names the method.
func TestOpenAPIRoutesAreTiedToTheirHandlers(t *testing.T) {
	var f fixture
	f.add("src/main/java/com/acme/PetsApiController.java", `package com.acme;
@RestController
public class PetsApiController implements PetsApi {
    public List<Pet> listPets(Integer limit) { return null; }
    public void createPet(Pet pet) {}
    public Pet showPetById(String petId) { return null; }
    void helper() {}
}`)
	f.add("src/main/java/com/acme/OwnersDelegate.java", `package com.acme;
@Service
public class OwnersDelegate
        implements OwnersApiDelegate {
    public List<Pet> petsOfOwner(String id) { return null; }
}`)
	// Not a handler class: the same name here is a client calling the API.
	f.add("src/main/java/com/acme/PetsFacade.java", `package com.acme;
public class PetsFacade {
    public Pet showPetById(String petId) { return null; }
    public void deletePet(String petId) {}
}`)
	f.files["api/pets.yaml"] = strings.Split(petsYAML, "\n")
	f.files["src/main/resources/application.properties"] = []string{"spring.application.name=pets", "server.servlet.context-path=/shop"}
	asked := 0
	res := OpenAPI(func() []string { asked++; return []string{"api/pets.yaml"} }, f.syms, func(file string) []string { return f.files[file] })
	check(t, res, `
	serves http:GET /shop/v1/pets | /shop/v1/pets | target= | openapi | api/pets.yaml:10 PetsApiController.listPets
	serves http:POST /shop/v1/pets | /shop/v1/pets | target= | openapi | api/pets.yaml:18 PetsApiController.createPet
	serves http:GET /shop/v1/pets/{} | /shop/v1/pets/{petId} | target= | openapi | api/pets.yaml:25 PetsApiController.showPetById
	serves http:GET /shop/v1/owners/{}/pets | /shop/v1/owners/{id}/pets | target= | openapi | api/pets.yaml:32 OwnersDelegate.petsOfOwner
	gap api/pets.yaml:1 1 of 5 operation(s) have no single handler in this repository: an API it calls, or handlers that are generated or named differently`)
	if res.Endpoints[0].Service != "pets" || res.Endpoints[0].Symbol != "jvm:com.acme#PetsApiController.listPets" || asked != 1 {
		t.Fatalf("service %q, symbol %q, documents listed %d time(s)", res.Endpoints[0].Service, res.Endpoints[0].Symbol, asked)
	}

	// A repository with no handler class never lists its documents.
	var client fixture
	client.add("src/main/java/com/acme/PetsFacade.java", `package com.acme;
public class PetsFacade {
    public Pet showPetById(String petId) { return null; }
}`)
	if r := OpenAPI(func() []string { t.Fatal("documents listed"); return nil }, client.syms, func(string) []string { return nil }); len(r.Endpoints)+len(r.Gaps) != 0 {
		t.Fatalf("a client got routes: %+v", r)
	}

	// An annotation in the code already says it: the document adds nothing.
	var both fixture
	both.add("src/main/java/com/acme/PetsApiController.java", `package com.acme;
@RestController
public class PetsApiController {
    @GetMapping("/v1/pets")
    public List<Pet> listPets(Integer limit) { return null; }
}`)
	both.files["api/pets.yaml"] = strings.Split(petsYAML, "\n")
	read := func(file string) []string { return both.files[file] }
	merged := Java(both.syms, nil, read)
	merged.Merge(OpenAPI(func() []string { return []string{"api/pets.yaml"} }, both.syms, read))
	if len(merged.Endpoints) != 1 || merged.Endpoints[0].Framework != "spring-mvc" {
		t.Fatalf("merged: %+v", merged.Endpoints)
	}
}
