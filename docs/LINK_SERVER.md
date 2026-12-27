# Link server

A link server lets Prism answer "who uses this symbol?" for repositories that are not on your
machine. Each consuming repository's CI uploads a small record of where it uses other
repositories' symbols. When you run `change-impact`, `verify`, `test-plan` or `lookup`, Prism asks
the server and lists those sites next to the ones it found locally.

It is one of three ways to bring another repository into an answer
([docs/MULTI_REPO.md](MULTI_REPO.md) covers all three):

| Kind | Use it when | Source on your machine |
|---|---|---|
| Local checkout (`prism workspace add ../app`) | You have the repository checked out | Yes |
| Cache clone (`prism workspace add https://host/org/app.git@ref`) | You can clone it, but don't work in it | Yes, read-only, at one commit |
| Link server (`workspace_server:` in `prism.yaml`) | Many consumers, or ones you can't or shouldn't clone | No: one line per use, plus signatures |

The link server shipped in v1.4.0; this guide is current for Prism 2.2. Differences from
v1.3.x are marked; see also [Upgrading from v1.3](#upgrading-from-v13).

## Contents

- [How it works](#how-it-works)
- [Quick start on one machine](#quick-start-on-one-machine)
- [Who runs it](#who-runs-it)
- [What a repository uploads](#what-a-repository-uploads)
- [Credentials and access](#credentials-and-access)
- [Running the server](#running-the-server)
- [Storage and replicas](#storage-and-replicas)
- [TLS and mTLS](#tls-and-mtls)
- [Audit log](#audit-log)
- [Metrics and health](#metrics-and-health)
- [Limits and timeouts](#limits-and-timeouts)
- [Retention, deletion, integrity, backup](#retention-deletion-integrity-backup)
- [Deploying](#deploying)
- [Uploading from CI](#uploading-from-ci)
- [Asking the server](#asking-the-server)
- [Which commit is answered](#which-commit-is-answered)
- [Reading an answer](#reading-an-answer)
- [HTTP API](#http-api)
- [Sizing and performance](#sizing-and-performance)
- [Security model](#security-model)
- [Limits](#limits)
- [Upgrading to 2.24](#upgrading-to-224)
- [Upgrading to 2.1 or later](#upgrading-to-21-or-later)
- [Upgrading from v1.3](#upgrading-from-v13)
- [Troubleshooting](#troubleshooting)
- [What was tested](#what-was-tested)

## How it works

![Prism link server architecture](images/link-server-architecture.svg)

The same flow in text:

```
 consumer repositories (CI, on each merge to main)          shared host(s)
 ┌──────────────┐  prism index .                           ┌──────────────────────────────┐
 │ app          │  prism workspace push ── POST /link/bundle ──▶ prism-link-server        │
 │ svc          │  (one bundle per commit,                 │   token file: who may do what │
 └──────────────┘   a token scoped to the repository)      │   store: a directory, or an   │
                                                           │   S3 bucket shared by replicas│
 your machine, in the library                              └──────────────▲───────────────┘
 ┌──────────────────────────────────────────┐                             │
 │ prism.yaml:  workspace_server: https://… │  POST /link/consumers ──────┘
 │ prism change-impact Normalize            │  POST /link/define
 │   → local callers + every readable site  │  (a token scoped to what you may read)
 └──────────────────────────────────────────┘
```

- **Nothing is merged.** Each repository keeps its own index, and the server stores what each one
  uploaded. Prism asks at query time.
- **Symbols are matched by key**, such as `go:github.com/acme/lib#Normalize`: the ecosystem, the
  package, and the name. A consumer's reference is recorded under the key of the symbol it
  resolves to, so the match is exact, not a text search.
- **Each answer is at a commit.** Every site names the consumer's commit and upload date.
- **Every answer says what it did not cover:** repositories never uploaded, ones the token may not
  read, and a server that could not be reached.

## Quick start on one machine

```sh
# 1. Credentials: one token per CI pipeline, one for readers
prism-link-server token create --tokens tokens.json --name ci-app --upload github.com/acme/app > ci-app.token
prism-link-server token create --tokens tokens.json --name readers --read 'github.com/acme/*' > readers.token

# 2. Start a server
prism-link-server --dir ./link-store --tokens tokens.json --addr 127.0.0.1 --port 8890

# 3. In each consumer, index and upload (normally a CI step)
cd app && prism index . && PRISM_LINK_TOKEN=$(cat ../ci-app.token) prism workspace push --server http://127.0.0.1:8890
# pushed github.com/acme/app@68ba9726 (main) to http://127.0.0.1:8890: 1 reference(s), 1 declaration(s)

# 4. In the library, point Prism at the server and ask
cd lib && echo 'workspace_server: http://127.0.0.1:8890' >> prism.yaml
PRISM_LINK_TOKEN=$(cat ../readers.token) prism change-impact Normalize --format text
```

The answer lists the library's own sites, then:

```
consumers in other repositories:
// repo github.com/acme/app@68ba9726 (main)  from the server, not checked out  requires github.com/acme/lib v0.1.0  uploaded 2026-11-27
  github.com/acme/app:main.go:5:27: func main() { println(lib.Normalize("A")) }  [in main]
workspaceScope: server http://127.0.0.1:8890: 1 site(s) in 1 of 1 uploaded repositories, each at its uploaded commit; repositories neither linked nor uploaded are not covered
```

A consumer that builds the library from a local directory (a Go `replace => ../lib`) shows
`requires github.com/acme/lib v0.1.0, built against a local checkout when uploaded`.

## Who runs it

You do. Provasign does not host a link server. It is self-hosted inside your organization, like an
internal package registry. The server is a program of its own, `prism-link-server`: it holds no
parser, no index and no source, and links nothing but Go's standard library. It is published as a
container image with a Helm chart, and as a binary on the release page. Laptops and CI run `prism`,
which reads the code. Before v2.24 the server was started as `prism link-server`; see
[Upgrading to 2.24](#upgrading-to-224).

| Who | What they do |
|---|---|
| Platform or developer-tools team | Runs the server, owns the token file, the storage and its backups, reads the audit log |
| Each consuming repository | One CI step on merges to `main`, with a token that may upload only that repository |
| Library owners and their agents | Add `workspace_server:` to `prism.yaml` and use a read token for the repositories they may see |

## What a repository uploads

`prism workspace push` builds a bundle from the repository's existing index and sends it.
`prism workspace export -o bundle.json` writes the same bundle to a file, so you can inspect it
before uploading anything.

```json
{
  "format": 2,
  "repo": "github.com/acme/app",
  "sha": "68ba972628e85f3d795ba927a43260357fa9148d",
  "ref": "main",
  "created": "2026-11-27T17:15:46Z",
  "packages": [{ "ecosystem": "go", "name": "github.com/acme/app", "manifest": "go.mod", "dir": "" }],
  "requires": [{ "ecosystem": "go", "name": "github.com/acme/lib", "version": "v0.1.0", "manifest": "go.mod", "local": true }],
  "refs": [{
    "key": "go:github.com/acme/lib#Normalize",
    "file": "main.go", "from": "main", "line": 5, "col": 27,
    "text": "func main() { println(lib.Normalize(\"A\")) }"
  }],
  "defs": [{
    "key": "go:github.com/acme/app#main", "kind": "function", "name": "main",
    "signature": "func main()", "file": "main.go", "line": 5
  }],
  "index": { "head": "68ba972628e85f3d795ba927a43260357fa9148d", "ref": "main" },
  "coverage": [{ "language": "go", "files": 1, "state": "complete" }],
  "dependencies": [{ "scope": "go.mod", "ecosystem": "go", "name": "github.com/acme/lib", "version": "v0.1.0", "evidence": "declared", "direct": true }]
}
```

| Field | What it holds |
|---|---|
| `format` | The bundle format version: 6 since v2.19, 5 since v2.18, 4 since v2.17, 3 since v2.16, 2 since v2.1.0, 1 from v1.4.0 to v2.0.x. v1.3.x bundles have none and are read as 0 |
| `repo` | Stable name: `host/org/repo` from the `origin` remote, else the directory name. `--repo` overrides it |
| `sha`, `ref` | The commit, and the branch it was exported from (`--ref` overrides it) |
| `packages`, `requires` | What the repository's build manifests declare and require: ecosystem, name, pinned version and manifest file. `local: true` means the dependency was built from a local directory, so the pinned version is not what it was built against. The directory itself is not uploaded |
| `refs` | Each use of another repository's symbol: key, file, enclosing symbol, line, column, **the one source line**, and whether it is in a test file |
| `defs` | Each symbol the repository declares, with its signature, file and line |
| `index` | Format 2: the index snapshot the bundle was read from (commit, branch, and `stale` when the index could not be refreshed to the bundle's commit) |
| `coverage` | Format 2: per language, whether reference sites into dependencies were recorded (`complete`, `partial`, `import-scoped`, `absent`, `not-recorded`, `unsupported`), as `prism deps` reports it |
| `dependencies` | Format 2: each dependency instance a build unit resolves, with its version and how the version is known (`declared`, `locked`, `observed`, `unknown`); no machine-local path. Each entry of `refs` names its instance in `dep` (1-based), or `own` for the repository's own code |

**HTTP boundaries (format 3, v2.16).** Two services often share no code: one serves a route, the
other calls it. For Java, and from v2.17 for C#, JavaScript and TypeScript, a bundle also records
both, under a key that is the same on each side:

```json
"defs": [{ "key": "http:GET /api/accounts/{}", "kind": "http-route", "name": "GET /api/accounts/{accountId}",
           "signature": "@GetMapping(BY_ID)", "file": "src/main/java/…/AccountController.java", "line": 8,
           "symbol": "jvm:com.acme.accounts#AccountController.get", "via": "spring-mvc" }],
"refs": [{ "key": "http:GET /api/accounts/{}", "file": "src/main/java/…/AccountsClient.java", "line": 5,
           "from": "AccountsClient.account", "text": "@GetMapping(\"/accounts/{id}\")",
           "target": "accounts", "via": "feign" }],
"boundaries": { "serves": 1, "calls": 1, "services": ["accounts"], "gapCount": 0 }
```

- The key is the method and the path with every path variable written `{}`, so
  `/accounts/{accountId}` served and `/accounts/{id}` called are one key. A route that accepts any
  method has `*`. Query strings are dropped. From v2.17 the path in the key is lower case, because
  ASP.NET matches routes without regard to case and a caller cannot know what serves the other
  side; `name` keeps the path as written. A v2.16 upload whose path has a capital letter matches
  again once that repository is uploaded by v2.17.
- `POST /link/consumers` with that key lists the repositories that call the route;
  `POST /link/define` with it names the repository that serves it and the handler (`symbol`).
- `target` is what names the other side in the calling code: a Feign client's name, a host, or a
  `${property}`.
- **Service names.** The path in the calling code is not always the path in the serving code: a
  Spring Boot context path or a gateway adds a prefix. The name is what both sides share. So a
  module that serves routes is also declared under `httpsvc:<spring.application.name>` (kind
  `http-service`), and a call whose target is a plain name is recorded a second time under
  `httpsvc:<target>`, with `route` holding the call's own key. `consumers` of `httpsvc:accounts`
  is every recorded call into the service; `define` of it is the repository that runs it.
- A served route is written under `server.servlet.context-path` when the module's own
  `application` or `bootstrap` file sets it.
- ASP.NET has no service name in the code. A project that serves routes is named after its
  `.csproj`, lower case with each run of other characters a dash: `Catalog.API` is `catalog-api`,
  the name its callers most often address it by. A Node package that serves routes is named after
  its `package.json` (`@acme/orders-service` is `orders-service`). A caller that uses another name
  is still matched, by method and path.
- `boundaries.gaps` lists routes and calls that were seen and not understood, with file, line and
  the reason (a path that is not a literal or a constant of the same file, a URL built at run time).

| Found | From |
|---|---|
| Served routes | Spring MVC and WebFlux annotations (`@RequestMapping`, `@GetMapping`, …, class prefix joined, constants of the same file resolved, `${setting:default}` filled in from the module's Spring configuration); JAX-RS (`@Path` with `@GET`, …), under `@ApplicationPath`. A controller that implements an interface from a library takes the annotations written there (v2.20): the Java compiler reads them from the jar, so the build must resolve it. A Feign client that only extends such an interface calls each of its methods |
| Served routes, servlets (v2.20) | A class mapped in `web.xml` or with `@WebServlet`, one route for each of `doGet`, `doPost` and the like it or a superclass of the repository declares. `/x/*` is recorded as `/x` and one segment below. Struts 1 (`struts-config.xml`, under the pattern `web.xml` gives the `ActionServlet`, modules included) and Struts 2 (`struts.xml`). When `web.xml` maps Spring's `DispatcherServlet` or a JAX-RS servlet below the root, their routes go under that path |
| Served routes of a generated API | The repository's tracked OpenAPI or Swagger documents (YAML or JSON). An operation is recorded for the method of a controller, or of a class implementing a generated `…Api` or `…ApiDelegate` interface, that has the operation's name. When several classes implement the same generated interface, as the controllers of two API versions do, it is recorded for each (v2.20), under the path its class is mapped at, else under the document's first server path. With a document for each version, a class goes with the document of the version its name or package says. Operations with no such handler are counted in one gap per document: a repository also keeps the documents of APIs it calls |
| Calls | Feign clients; Spring HTTP interfaces (`@HttpExchange`, `@GetExchange`, …); `RestTemplate` and `WebClient`/`RestClient` calls; `HttpURLConnection`, `java.net.http`, Apache HttpClient, OkHttp and the JAX-RS client, read from the source. `RestTemplate` and `WebClient` need the Java compiler pass, so the build must resolve Spring's jars. When it does not, `workspace push` says those calls are not in the upload (v2.17) and uploads the rest |
| Served routes, ASP.NET (v2.17) | Controllers: `[Route]` on the class joined with `[HttpGet("…")]` and the other verb attributes on the method, `[controller]` and `[action]` filled in; a controller with no route attribute is `/Controller/Action`. Minimal APIs: `MapGet`, `MapPost`, `MapPut`, `MapDelete`, `MapPatch`, under the `MapGroup("…")` they are declared on, with the handler method they name |
| Calls, C# (v2.17) | `HttpClient`: `GetAsync`, `GetFromJsonAsync`, `PostAsJsonAsync` and the like, and `new HttpRequestMessage(HttpMethod.X, url)`. Refit interfaces (`[Get("/x")]`). The path is a literal, an interpolated string, or a variable or field of the same file that holds one. The target is the `BaseAddress` registered for the calling class (`AddHttpClient<CatalogService>(o => o.BaseAddress = new("http://catalog-api"))`) |

| Served routes, Node (v2.17) | Express, Fastify, Koa router and Hono: `app.get("/x", handler)`, `router.route("/x").get(…)`, `fastify.route({ method, url, handler })`, under the prefix the router is mounted at (`app.use("/api", router)`, `register(plugin, { prefix })`, the directory under `routes/` for a Fastify plugin). From v2.20 the mount is followed through a function that makes a router (`app.use("/orders", createOrdersRouter())`), one that is handed the application or a router, a list of `{ path, router }` mounted in a loop, index files and re-exports. A router mounted at two paths has both. NestJS: `@Controller("cats")` with `@Get(":id")` and the other verb decorators, under `setGlobalPrefix` |
| Calls, JavaScript and TypeScript (v2.17) | `fetch`, axios (and instances from `axios.create({ baseURL })`), got, ky, superagent, request, needle, Angular's `HttpClient`, NestJS's `HttpService`, and jQuery's `$.ajax`, `$.get`, `$.post` and `$.getJSON` (v2.19). The URL is a literal, a template literal, a concatenation, a variable of the file, a property of a configuration module the file imports, or the `url` of an options object. `process.env.ORDERS_URL \|\| "http://orders:8080"` is the target `orders`; `process.env.ORDERS_URL` alone is the target `${ORDERS_URL}`. `.vue` files are read. A relative URL of a route the repository serves itself is a call to that route, and is not listed as one to another service with the same path (v2.19) |
| Routes and calls, Go (v2.19) | `net/http` (with `GET /x` patterns; a handler that checks `r.Method` serves the methods it names), gorilla/mux, chi, gin, echo, fiber, httprouter, and a project's own router in one of those styles. Groups, sub-routers, mounts and routers passed to other functions are followed across packages. Calls: `net/http`, resty |
| Routes and calls, Python (v2.19) | Flask and blueprints, FastAPI and included routers, Django's `urls.py` with `include`, functions and class views. Calls: `requests`, `httpx`, `aiohttp` |
| Routes and calls, Rust (v2.19) | actix-web (attributes, scopes, resources, `configure`), axum (`route`, `nest`), Rocket (attributes under `mount`). Calls: `reqwest` |

- **Clients around a client (v2.19).** In Go, Python and Rust a call is followed out of the
  functions that build it, up to three steps: `c.Orders()` calls `c.get("/orders")` calls
  `c.do("GET", path)`. The call recorded is the one that gives the path.
- **Service names in Go, Python and Rust.** The code does not say one. A route is named after the
  directory of its module (`services/orders/go.mod` is `orders`), or at the repository's root after
  the repository. Such a name can link a call to the service. It is never a reason to leave one out.

- **Tests serve nothing (v2.20).** A route, consumer or table that only a test or a fixture declares
  (`*.test.ts`, `src/test/`, `__fixtures__/`) is left out: a call to the same path is to somebody
  else's. What tests call stays, marked `[test]`.

Not found: Spring routes registered in code (functional routing), servlets registered in code, ASP.NET
conventional routes of actions with no attribute, file-based routes (Next.js, Nuxt), Django REST
framework routers, routes built in a loop or by a macro, a router of your own that adds a prefix
itself, a prefix taken off by a dispatcher written by hand, and generated API clients. A route whose
prefix is seen and not understood is a gap, not a guess, and so is one on a router that nothing in
the repository is seen to mount. A gorilla `PathPrefix` route is recorded for
its path and one segment below. A call that names a host or a property matches a
route only when both sides write the same path. The extraction runs in
`prism workspace push` and `export`, never in `prism index`. A server older than v2.16 refuses
format 3; `push` then sends the same bundle in format 2, without boundaries, and says so.

**gRPC boundaries (format 4, v2.17).** A gRPC method has one name on the wire, the one its `.proto`
declares, and every language's generated code keeps it. So a handler and a call meet on one key
whatever the two languages are:

```json
"defs": [{ "key": "grpc:CartService/AddItem", "kind": "grpc-method", "name": "shop.v1.CartService/AddItem",
           "signature": "public override Task<Empty> AddItem(AddItemRequest request, ServerCallContext context)",
           "file": "src/cartservice/CartService.cs", "line": 34,
           "symbol": "cs:cartservice.services#CartService.AddItem", "via": "grpc-dotnet" }],
"refs": [{ "key": "grpc:CartService/AddItem", "file": "frontend/rpc.go", "line": 68,
           "from": "frontendServer.insertCart", "text": "_, err := pb.NewCartServiceClient(fe.cartSvcConn).AddItem(ctx, &pb.AddItemRequest{",
           "target": "shop.v1.CartService", "via": "grpc-go" }]
```

- The key is the service's simple name and the method. A repository that holds the contract also
  records the full name (`shop.v1.CartService`): in a handler's `name`, in a call's `target`. Two
  services with one simple name in different packages are told apart when both sides know theirs.
- The contract is read from the repository's tracked `.proto` files, or from generated gRPC code
  checked in beside them (`*.pb.go`, `*_pb2_grpc.py`, `*Grpc.java`, `*Grpc.cs`, `*_grpc_pb.js`).
  Generated code is never read for handlers or calls.
- `grpc.health.v1`, reflection and channelz are left out: every server registers them.

| Language | Handlers | Calls |
|---|---|---|
| Go | A method named as an rpc that takes its request message, in a repository that registers the service; or a method of a struct that embeds `UnimplementedXServer` | `NewXClient(conn).Method(...)`, the same on a variable or a struct field of the client type; with no contract in the repository, the compiler's references to a generated client of another module |
| Java, Kotlin | Methods of a class that extends `XGrpc.XImplBase` | Methods called on an `XGrpc` stub (blocking, future or async): by the compiler's references, and by the stub's declared type |
| C# | Methods of a class that extends `X.XBase` | Methods called on an `X.XClient`: a variable, a field, a constructor parameter, a `using` alias, or a method that returns it. `Async` is dropped |
| Python | Methods of a class that extends `XServicer`, or a subclass of one in the same file | Methods called on `XStub(channel)` |
| Node | The entries of `addService(X.service, { ... })`, each with the function it names | Methods called on `new X(address, credentials)`; this one needs the contract in the repository |

A repository with no contract (its generated code is a library) is still read wherever the code
names the service itself: every row above except the Node client. Its handlers are then the
methods that have the shape of an rpc, not the ones a contract lists. Not found: a client built by
reflection or from a dynamic stub, a call through a wrapper of your own (the wrapper's own call is
found), a Go server whose type neither embeds the generated base nor has the contract in its
repository, and gRPC-Web or a REST gateway in front of the service. A server older than v2.17 that
accepts format 3 is sent the bundle without the gRPC entries, and `push` says how many.

**Contracts (format 4, v2.17).** A caller has no checkout of the service it calls. What it needs
of a route is what the route takes and gives, so a served route or rpc also records that: the type
of the body in each direction, and the fields of those types.

```json
"defs": [{ "key": "http:POST /api/orders", "kind": "http-route", "name": "POST /api/orders",
           "file": "src/Ordering.API/Apis/OrdersApi.cs", "line": 15, "via": "aspnet-minimal",
           "request": "CreateOrderRequest",
           "types": [{ "name": "CreateOrderRequest", "fields": ["string UserId", "string City", "List<BasketItem> Items"] },
                     { "name": "BasketItem", "fields": ["int ProductId", "string ProductName", "decimal UnitPrice"] }] }]
```

| Read from | Takes | Gives | Fields |
|---|---|---|---|
| Java handler (Spring, JAX-RS) | The `@RequestBody` parameter; in JAX-RS the one parameter with no annotation | The return type, without `ResponseEntity`, `Mono`, `Flux`, `Optional` and the like | The fields of the class, or the components of the record |
| C# handler (controllers, minimal APIs with a named handler) | The `[FromBody]` parameter; else, on POST, PUT and PATCH, the first parameter with no attribute whose type is declared in the repository and is not named as a service is (`…Context`, `…Service`, `…Repository`, an `I…` interface) | The return type, without `Task`, `ActionResult`, `Results<Ok<T>, …>` | Public properties and fields, or the record's parameters |
| TypeScript handler (NestJS) | The `@Body()` parameter | The declared return type, without `Promise` or `Observable` | The fields of the class or interface |
| `.proto` | The rpc's request message | Its response message | The message's fields, those of a `oneof` included |
| OpenAPI document | The operation's request schema | Its first 2xx response schema | The schema's properties |

- A type is written as the code writes it (`List<Order>`). Fields are listed for the request and
  response types and for the types their fields name, one level down: at most 6 types and 40
  fields each per route. A type declared outside the repository keeps its name and has no fields.
  When two projects of a repository declare a type of one name, the one nearest the handler's
  file is read.
- Field names and types only. No values, no validation rules, no method of the class.
- Not read: a handler written in place (a lambda), Express and Fastify handlers (they declare no
  types), a response built from `Response`, `IResult` or `IActionResult` alone, and inherited
  fields.

**Reach (format 5, v2.18).** A request that enters one service often leaves it for another. So
that the server can follow it without holding any source, an upload also says which of the
repository's routes lead to which of its calls to other services:

```json
"defs": [{ "key": "http:GET /api/orders/{}", "kind": "http-route", "name": "GET /api/orders/:id",
           "file": "src/app.js", "line": 5, "service": "orders",
           "reaches": [{ "key": "http:GET /api/accounts/{}", "target": "accounts", "file": "src/accounts.js", "line": 4 }] }],
"refs": [{ "key": "http:GET /api/accounts/{}", "file": "src/accounts.js", "line": 4, "target": "accounts",
           "reached": ["http:GET /api/orders/{}"] }]
```

- A route leads to a call when its handler reaches the call in the repository's own call graph:
  the handler calls a function that calls a function that makes the call. The graph is the
  index's. It holds the calls a compiler resolved, the calls read from the syntax tree, and a call
  on an interface's method for each method that implements it. So "leads to" means "may reach".
- A handler written in place (`app.get("/cart", function (req, res) { … })`) is the statement
  that registers it: a call written inside it, or in a function called from inside it, is its
  own. The other routes registered in the same function do not get it.
- Not followed: work handed to a scheduler (a queue or a topic is, from v2.19), a function a framework calls
  by reflection, and a route whose handler the extractor could not name.
- At most 64 calls on a route and 32 routes on a call. On the 34 public repositories in "What was
  tested" that serve or call something, reach added 6.5 KB to 4.2 MB of bundles.

**Gateway rules (format 6, v2.19).** A gateway stands between a caller and a service that share no
path: the browser asks for `/api/customer/owners/7`, the service serves `/owners/{ownerId}`, and
only the gateway's table says they are one route. The repository that configures the gateway
uploads that table:

```json
"defs": [{ "key": "httpgw:/api/customer", "kind": "http-forward", "name": "/api/customer/** -> customers-service /**",
           "file": "src/main/resources/application.yml", "line": 35, "via": "spring-cloud-gateway",
           "forward": { "from": "/api/customer", "to": "/", "rest": true, "target": "customers-service" } }]
```

| Read | From |
|---|---|
| Spring Cloud Gateway | `application.yml` and `.properties`, and routes built with `RouteLocatorBuilder`: `Path`, `Method`, `StripPrefix`, `PrefixPath`, `SetPath`, `RewritePath` with a fixed start |
| Zuul | `zuul.routes`, `zuul.prefix`, `stripPrefix` |
| Spring Cloud Config | `server.servlet.context-path` in a configuration repository's `<service>.yml` or `.properties`: the path the service is served under, which its own code does not say |
| YARP | `ReverseProxy` settings, `MapForwarder`, .NET Aspire's `AddRoute` with its path transforms |
| Ocelot | `Routes` and `ReRoutes` |
| Kubernetes | `Ingress` (with the nginx `rewrite-target` and Azure `backend-path-prefix` annotations), Gateway API `HTTPRoute`, Istio `VirtualService` |
| nginx | `location` with `proxy_pass`, `upstream`, `rewrite … break` |

- A rule leads to a service by the name in its target (`lb://customers-service`,
  `http://orders:8080`, a Kubernetes service). That name must be the one the service runs under.
- Not read: a pattern with a wildcard in its middle, a rewrite that reorders the path, a target
  that is a variable or a template, routes from service discovery, Envoy, Kong, API Management,
  and proxies written in JavaScript. Those seen and not understood are counted as gaps.

**HTTP helpers (v2.19).** Many applications send every request through one function of their own
(`request(url, options)`, an `IRequestProvider`). When a function passes its own parameter to a
library call as the URL, or as the end of it, the calls recorded are the ones to that function,
with the path given there. One step in JavaScript, TypeScript and C#; up to three in Go, Python and
Rust.

**Queues, topics and messages (format 6, v2.19).** What takes a message is recorded as a
declaration and what sends one as a reference, under one key: the name of the queue or topic
(`topic:shipping-task`), or, on .NET buses that route by it, the message's type
(`event:OrderPaidIntegrationEvent`).

| Language | Read |
|---|---|
| Java | `@KafkaListener`, `@RabbitListener` (with `@QueueBinding`), `@JmsListener`, `@SqsListener`, `@ServiceBusListener`, `@Incoming` and `@Outgoing`, listener containers; `KafkaTemplate`, `ProducerRecord`, `RabbitTemplate`, `JmsTemplate`, `StreamBridge` |
| C# | `IConsumer<T>` (MassTransit), `IHandleMessages<T>` (NServiceBus), `IIntegrationEventHandler<T>` and events that derive from `IntegrationEvent`; Azure Service Bus, Azure Functions triggers, Confluent Kafka, RabbitMQ.Client |
| JavaScript, TypeScript | kafkajs, amqplib, rabbitmq-amqp-js-client, Azure Service Bus, NestJS patterns |
| Go | kafka-go, sarama, amqp091, go-amqp, Azure Service Bus, nats |
| Python | kafka-python, aiokafka, confluent-kafka, pika, Azure Service Bus |

- A name is read from a literal, a constant, or the module's own Spring configuration
  (`${app.topics.paid}`). A name from the environment is recorded as the variable's
  (`topic:${order_queue_name}`): two services given the same variable are linked by it, and the
  answer says that is what matched.
- A RabbitMQ message is recorded under its exchange and its routing key, and a consumer under its
  queue. They meet when the routing key is the queue's name, or the binding is on the listener.
- An event of .NET is recorded as sent where it is made (`new OrderPaidIntegrationEvent(…)`).
- Not read: bindings declared apart from the listener, a mediator that hands
  events on inside one process, and names computed at run time, which are counted as gaps.

**Tables (format 6, v2.19).** Two repositories can share a database and no code. An upload records
where a table is created (`CREATE TABLE`, Liquibase, Prisma, EF migrations), mapped (JPA, MyBatis-Plus,
Hibernate, Entity Framework, SQLAlchemy, Django, GORM, TypeORM) and read or written (SQL in string
literals, MyBatis mappers), under `table:<name>`.

- A table's name is weak evidence: unrelated systems both have an `orders`. The database is
  recorded where the code says it (`spring.datasource.url`, a schema in the SQL). Two that are known
  to differ are never matched, and an answer says when it is not known.
- `change-impact` on a mapped class, or a field of one, lists the other users of its table, one
  line for each file. Traces show tables only with `--tables`, or when asked about one.
- A schema filled in when a script is run (`${schema}.orders`, `<DB2ID>.orders`) is left out of the name.
- Not read: table names filled in when a script is run, query builders other than knex, stored procedures, a MyBatis
  model class that no annotation maps.

**Addresses kept in settings (format 8, v2.21).** Code seldom names the service it calls. It
reads a setting, and a deployment says what that is:

```js
await fetch(`${process.env.ORDERS_URL}/orders`)      // in shop/web
```
```yaml
- name: ORDERS_URL                                   # in shop/deployment, k8s/web.yaml
  value: http://orders:8080
```

A call keeps the setting's name, and a repository uploads the addresses its own files give
settings. The two meet when a question is asked, so the deployment can be a repository of its own:

```
  example.org/shop/web:app.js:12: …  [HTTP call, fetch, to orders, this service by ORDERS_URL, set at example.org/shop/deployment:k8s/web.yaml:14]
```

| | Read from |
|---|---|
| The setting's name | `process.env`, `import.meta.env`, NestJS's `config.get`; Python's `os.environ`, `os.getenv` and an application's `config["…"]`; Go's `os.Getenv`, viper, `env:"…"` tags; Rust's `env::var`; Spring's `@Value`, `System.getenv`; .NET's `configuration["…"]`, `GetValue` and options classes. A default of `localhost` names no service, so the setting is kept |
| Its value | Kubernetes ConfigMaps and the `env` of workloads (with `envFrom` and `configMapKeyRef` followed), Helm values and templates, Compose files, `.env` files, a Dockerfile's `ENV`, Spring's `application` files and a directory of them for each service, URLs in an application's own `.properties` files, .NET's `appsettings` |

- **Whose value.** One name has a value in each place it is deployed, and `API_URL` means something
  else in every team. A value from another repository counts when it is given to a workload named
  as the caller is, or when the setting is named after the service it leads to (`ORDERS_URL`). When
  two still differ, the repository beside the caller's is meant. When that does not decide, the call
  is matched by its method and path, as before.
- **One value for each environment (v2.23):** `env/PROD.properties`, `env/UAT.properties`, `values-dr.yaml`.
  When they lead to one place, that is where the call goes: one service, directly or by the service
  map; hosts that are all listed under `external`; or one host but for the environment in its name
  (`orders-uat.example.com`). Production's file is the one named. When they lead to different places,
  the trace lists them with the line that sets each.
- **What is uploaded** is the setting's name, the host, the path, the workload, and the file and
  line. Never the line itself, user names, passwords or queries in a URL, a setting named as a
  secret, or anything of a Kubernetes `Secret`. In the path of a URL, a segment that may be a secret,
  as a webhook's is, is recorded as `{}` (v2.23), also in a source line that quotes the URL. Earlier
  versions sent it: push such a repository again, and remove its older uploads with
  `prism-link-server delete --repo <repo> --sha <sha>`. The host names of your services are then on the
  server: treat it as you treat the deployment repository.
- **An address handed to a client** when it is made is followed to where it is made, in
  TypeScript, JavaScript, Java, Python, Go and Rust: `ordersClient(env('ORDERS_URL'))`,
  `new OrdersClient({ baseUrl })`. It counts when every place that makes the client gives the same
  one. An application's own function for its settings is read (`env('ORDERS_URL')`,
  `Settings.get("orders.url")`), and so is a method that puts the URL together
  (`uris.order(id)`), Spring's `RestTemplate`, `WebClient` and `RestClient` beans, and .NET's named
  and typed clients. For a method every request goes through (`Http.post(url, body)`), the calls
  are its callers'.
- **A field of a configuration object** is followed to where it is set: through `loadConfig()`, an
  import, a nested object, `const { ordersUrl } = config`, a getter, or a parameter all callers give
  the same.
- **An older Java application's own class for its settings** is followed too: a getter, the field it
  returns, the `init()` that fills it, and the class's own `resolve("orders.url")`. The method of a
  request that is an argument of the application's own way of sending (`send(host, "POST", path)`) is
  each caller's; when no caller says, it is any method, never GET (v2.23.1).
- **A JavaScript or TypeScript client is known wherever it is kept:** in a field, exported by a
  module of its own, returned by a function, handed to a constructor, or in the class another
  extends. A field or a parameter declared as `AxiosInstance`, `KyInstance`, NestJS's `HttpService`
  or Angular's `HttpClient` is one too. When two places hand over clients of different services, the
  call is kept without an address.
- **A prefix in a setting of its own** (`${ORDERS_URL}${API_PREFIX}/orders`) is left out of the path.
- **Not read:** Terraform, Bicep, values a pipeline sets, a template that computes a host name, and
  RestEase and other generated clients. Such a call is matched by its method and path.
- **A route every service has,** its root or `/health`, is matched only when the call says which
  service it is to, never by its method and path alone.

**A service map (format 8, v2.21).** For what no file says, one repository can hold a map:

```yaml
# prism-services.yaml, at the root of that repository
services:
  orders:
    repository: gitlab.example.com/shop/om-backend     # it registers no name, or another
    hosts: [orders.example.com, orders-old.example.com]
    settings: [LEGACY_ORDER_HOST]
external: [api.partner.com, "*.saas.example"]
queues:                                                # names chosen at run time
  PAYMENT.REQUEST: ["${payment.queue}", PAY_REQ]
tables:
  customer: [cust_master]
```

Start the server with `--service-map gitlab.example.com/platform/services` (`server.serviceMap` in
the Helm chart), and push that repository from CI as any other. Changes go through its merge
requests, and answers name the line that says so. The server takes a map from no other repository,
because a map says where everybody's calls go; `push` tells the owner of one that was not taken.
Everyone who asks needs a token that can read the map's repository.

- What the map says of a setting stands above what deployments say.
- When a setting's address ends in a path that is in no file, give it here:
  `settings: { ORDERS_API_URL: /orders/v1 }`. A call to `${ORDERS_API_URL}/items` is then matched to
  `/orders/v1/items` (v2.23).
- A host under `external` is shown as `outside the organisation`. A host that is neither in the map
  nor uploaded is not called external: it may be a service that has not pushed yet.
- A line that cannot be read is named by `push`, and the rest is used.

**Mainframe (format 6, v2.19).** COBOL, copybooks, JCL, CICS definitions and MQ scripts are read as
text; none of it needs an index.

| Recorded | From |
|---|---|
| `program:<name>` | `PROGRAM-ID`; called by `CALL`, `EXEC CICS LINK` and `XCTL`, a JCL step (`PGM=`, `RUN PROGRAM`, an IMS region's `PARM`), and Java's `ECIRequest` and JCICS `Program` |
| `transaction:<id>` | CICS `DEFINE TRANSACTION`; started by `EXEC CICS START` |
| `table:<name>` | `EXEC SQL` in COBOL, with its schema; `CREATE TABLE` in a job's own SQL |
| `topic:<queue>` | `MQOPEN` and `MQPUT1` in COBOL, the direction from its options; MQ triggers; IBM MQ's classes for Java, JMS and .NET |

- A name in a data item is followed through `VALUE` and `MOVE`, in the program and its copybooks. A
  menu that picks from a table of programs is recorded as calling each. A name that comes from a file
  or the terminal is a gap.
- Not read: PL/I, assembler, IMS segments, VSAM files, Db2 stored procedures, a queue served by the
  CICS or IMS bridge (the program's name is in the message), z/OS Connect definitions.

**C# libraries (format 6, v2.19).** What a repository uses of another's C# library is read from
source, because a private package's assembly may not be there. Each use is recorded by name
(`csuse:Money.Add`), and each file with the namespaces it sees (`csns:Acme.Shared`): C# does not
compile a name that two of them declare, so the pair says which type is meant. `change-impact` on a
type, a constructor, a member or an extension method lists the uses. A call on a value whose type is
not written near it (`var x = Load(); x.Do()`) is not recorded. In tests, the first use in each file is.

**What the server adds (v2.16).** Beside each bundle the server stores a keyed object: the same
content arranged so that everything about one key is one byte range, with a table of where each
range is. That is what lets a query read a few hundred bytes per repository instead of the whole
bundle. It holds nothing the bundle does not, is about one and a half times the bundle's size, and
is deleted with it. A store written by an older server gets its keyed objects the first time a
v2.16 server starts on it.

**Not uploaded:** function bodies, whole files, history, or any path from the uploading machine.
The only source text is the one line per reference, each declaration's signature and, from v2.17,
the field declarations of the data types a served route takes and gives. That is
still source code: treat the store with the same care as the repositories it describes, and give
read tokens only to people who may read those repositories.

Keys by language:

| Language | Key | Pin shown from |
|---|---|---|
| Go | `go:<module path>/<package>#Name` | `go.mod` require |
| Java | `jvm:<java package>#Type.member` | `pom.xml` / Gradle dependency (`maven:group:artifact`) |
| TypeScript / JavaScript | `npm:<package>#Name` | `package.json` dependency |
| Python | `py:<module>#name` | `pyproject.toml` dependency (`pypi:`); sites are labelled `[import-scoped]` |
| Kotlin | `jvm:<package>#Type.member` | As Java; sites are labelled `[import-scoped]` (typed by the build's classpath, not kotlinc) |
| Rust | `rs:<crate>#<path>` | `Cargo.toml` dependency; sites are labelled `[import-scoped]` |
| PHP | `php:<Namespace>#<Class>.<member>` | `composer.json` dependency; sites are labelled `[import-scoped]` |

C# references are uploaded from v2.19, read from source: see "C# libraries" below.

## Credentials and access

v1.4 adds per-token credentials. Each token has a name, the repositories it may **upload**, the
repositories it may **read**, an optional **admin** right, and an optional **expiry**. Repository
patterns are globs on the repository name (`github.com/acme/app`, `github.com/acme/*`, `*`).

A `*` stays inside one path segment, so `gitlab.com/acme/*` does not cover
`gitlab.com/acme/payments/api`. A whole segment `**` matches one or more segments:
`gitlab.com/acme/**` covers every repository under the group, in subgroups too (GitLab), and
`gitlab.com/acme/**/api` every repository named `api` below it. (`**` needs v2.16; older servers
read it as `*`.)

```sh
prism-link-server token create --tokens tokens.json --name ci-app --upload github.com/acme/app --expires 365d
prism-link-server token create --tokens tokens.json --name team-payments --read 'github.com/acme/pay-*' --read 'github.com/acme/ledger'
prism-link-server token create --tokens tokens.json --name ops --admin --read '*'
prism-link-server token list   --tokens tokens.json
prism-link-server token revoke --tokens tokens.json <id>
```

- `token create` prints the secret once, on stdout (`plk_<id>_<random>`). The file stores only
  its SHA-256 hash, with mode 0600. Losing a secret means revoking it and creating another.
- A running server re-reads the file when it changes. A new or revoked token takes effect within
  a second, with no restart. A file that fails to parse mid-edit is ignored, and the last good one
  is kept.
- An expired token is refused like an unknown one. Expiry is stored in whole seconds, rounded up.

What each right allows:

| Right | Allows |
|---|---|
| `upload` | `POST /link/bundle` for a matching repository name. Anything else gets 403 |
| `read` | `consumers`, `define` and `repos` answer only from matching repositories. The answer counts the rest as `unreadable` |
| `admin` | `POST /link/delete` and `POST /link/prune` |

Recommended layout: one upload token per CI pipeline, scoped to its own repository; one read
token per team or access group; one admin token held by the operators. Readers who should see
everything get `--read '*'`.

**Shared token (v1.3 model).** Without `--tokens`, a server with `PRISM_LINK_TOKEN` set accepts that
one secret with every right and warns at start. With `--tokens` and `PRISM_LINK_TOKEN` both set, both
are accepted, which allows a gradual move to per-token credentials. Unset the shared one when the
move is done.

**No credentials.** A server with neither refuses to start unless you pass `--no-auth`. (v1.3
started open with a warning.)

Clients send their token as `Authorization: Bearer`. Prism reads it only from `PRISM_LINK_TOKEN` in
the environment, never from a repository file.

### Access decided by your platform (`--authz-url`, v2.16)

With thousands of people, a token per team stops matching who may see what: the source of truth
is your Git host or your internal platform. `--authz-url` makes the server ask it.

```sh
PRISM_AUTHZ_TOKEN=<the server's own credential to the endpoint> \
prism-link-server --azure https://acct.blob.core.windows.net/prism-links \
    --tokens /etc/prism/tokens.json --authz-url https://platform.acme.internal/prism/access
```

A developer or an agent then sets `PRISM_LINK_TOKEN` to the credential your platform already gave
them (a personal access token, a session token, a signed job token). For each such caller the
server sends one request:

```
POST <authz-url>
Authorization: Bearer <PRISM_AUTHZ_TOKEN>        (only when it is set)
Content-Type: application/json

{"credential": "<what the caller sent as its bearer credential>"}
```

Your endpoint answers `200` with who that is and what they may do:

```json
{"subject": "alice", "name": "Alice A.",
 "read": ["gitlab.com/acme/payments/**", "gitlab.com/acme/shared/money-lib"],
 "upload": [], "admin": false, "ttl": 300}
```

| Field | Meaning |
|---|---|
| `subject` | Required. Who the caller is. It appears in the audit log as `authz:<subject>` and keys the rate limit |
| `name` | Optional display name for the audit log |
| `read`, `upload` | Repository patterns, as for tokens: exact names, `*` within a segment, `**` across segments. A list of several thousand exact names is fine |
| `admin` | May delete and prune |
| `ttl` | Optional, seconds. Shortens how long this answer is used; it cannot lengthen `--authz-ttl` |

Answer `401` or `403` for a credential you do not accept; the caller gets `401`.

- **Failure means no access.** No answer within 5 seconds, any other status, a body that is not
  this JSON, or a missing `subject`: the request is refused with `503` and nothing is read. An
  answer older than its TTL is never reused, so access removed on your platform is gone from the
  link server within `--authz-ttl` (default 60s), and an outage of your endpoint stops reads after
  at most that long. The Prism client then reports the server as `NOT REACHED` with the reason and
  does not claim the answer is complete.
- **One request per caller per TTL.** Concurrent requests with the same credential wait for one
  check. A refused credential is remembered for 10 seconds.
- **Tokens still work.** A `plk_…` token from `--tokens` is checked against the token file and is
  never sent to your endpoint, valid or not. Nor is the shared `PRISM_LINK_TOKEN` when it matches.
  A common layout: token-file tokens for CI uploads, `--authz-url` for people and agents.
- **The credential is sent to your endpoint in the request body.** Use HTTPS, or keep the endpoint
  on the loopback or inside the cluster network; the server warns at start when the URL is plain
  HTTP to another host. The server keeps a SHA-256 of the credential in memory, never the
  credential, and logs neither.
- `--authz-url` cannot be combined with `--no-auth`.

For GitLab, the endpoint can call `GET /api/v4/user` and
`GET /api/v4/projects?membership=true&simple=true` with the caller's token and answer with
`gitlab.com/<path_with_namespace>` for each project, or with `gitlab.com/<group full path>/**` for
each group from `GET /api/v4/groups?min_access_level=20`. Prism does not ship that endpoint: what
"may read" means is your platform's decision.

## Running the server

```sh
prism-link-server <storage> [options]
```

Storage is one of `--dir`, `--s3`, `--azure` or `--gcs`; see [Storage and replicas](#storage-and-replicas).

| Option | Default | Meaning |
|---|---|---|
| `--dir <store>` | | Filesystem storage. One host only |
| `--s3 s3://bucket[/prefix]` | | AWS S3 or any S3-compatible store; several replicas can share it |
| `--azure https://<account>.blob.core.windows.net/<container>[/prefix]` | | Azure Blob Storage; several replicas can share it |
| `--gcs gs://bucket[/prefix]` | | Google Cloud Storage; several replicas can share it |
| `--tokens <file>` | | Per-token credentials. Else `PRISM_LINK_TOKEN`; else `--no-auth` |
| `--authz-url <url>` | | Ask your platform who a caller is and what it may read (see [above](#access-decided-by-your-platform---authz-url-v216)). `PRISM_AUTHZ_TOKEN` is the server's credential to it |
| `--authz-ttl D` | 60s | How long an answer from `--authz-url` is used |
| `--no-auth` | off | Serve without credentials |
| `--addr <host>` | every interface | Listen address, such as `127.0.0.1` behind a proxy |
| `--port N` | 8890 | Listen port |
| `--tls-cert F --tls-key F` | | HTTPS. Re-read when the files change |
| `--client-ca F` | | Require client certificates signed by this CA (mTLS) |
| `--ops-addr host:port` | off | Plain-HTTP `/health` and `/metrics`, for probes and scraping |
| `--audit-log <file\|-\|off>` | `-` (stdout) | One JSON line per request |
| `--rate N` | 50 | Requests per second per token (burst 2N); 0 turns it off |
| `--max-conns N` | 512 | Concurrent connections |
| `--service-map <repo>` | none | The one repository a service map (`prism-services.yaml`) is taken from (v2.21) |
| `--max-bundle-mb N` | 64 | Upload size limit, counted uncompressed. A service is usually under 1 MB; a large library or monorepo reached 24 to 61 MB (see [Sizing](#sizing-and-performance)) |
| `--keep N` | 20 | Commits kept per repository; 0 keeps all |
| `--refresh D` | 10s | How often to read other replicas' changes |
| `--cache-mb N` | 256 | Memory for recently read parts of bundles, so a key asked about again needs no storage read; 0 for no limit. The key index is held on top of it (see [Sizing](#sizing-and-performance)) |
| `--trust-proxy` | off | Take the client address from `X-Forwarded-For` (only behind your proxy) |
| `--single-replica` | off | Run on a shared store that ignores conditional writes (refused otherwise); never with a second replica |

Server events go to stderr as JSON lines. The audit log is separate (see [Audit log](#audit-log)).
SIGINT or SIGTERM shuts down gracefully, letting requests in flight finish (up to 30 s).

## Storage and replicas

### Filesystem (`--dir`)

```
<store>/
  github.com~acme~app/
    refs.json                                     branch -> commit, latest, upload history
    68ba972628e85f3d795ba927a43260357fa9148d.json one bundle per uploaded commit
    68ba9726…9148d.3f1c9a2b7d104e55.keys          the same bundle arranged by key (v2.16)
  github.com~acme~svc/
    ...
  ~log/
    1798150000000-3f9a1c2b7d10                    change markers, kept for an hour (v2.16)
```

- Writes are atomic (a temporary file, fsync, rename), and `refs.json` changes under a lock file.
- One host only. Two processes on one machine are safe; machines sharing a network file system
  are not. Use S3 for replicas.

Which to use:

| Where you run | Storage | Replicas |
|---|---|---|
| One VM or server, anywhere | `--dir` on a local disk | 1 |
| AWS | `--s3` (S3) | any |
| Azure, Azure Stack Hub | `--azure` (Blob Storage) | any |
| Google Cloud | `--gcs` (Cloud Storage) | any |
| A private data centre | `--s3` against its S3-compatible object store (MinIO, Ceph RGW, NetApp StorageGRID, Dell ECS, Pure FlashBlade, Cloudian, VersityGW, SeaweedFS, ...), if it supports conditional writes; otherwise `--dir` | any (`--dir`: 1) |
| Other clouds with an S3 API (Wasabi, Backblaze B2, Cloudflare R2, OCI, IBM COS, DigitalOcean Spaces) | `--s3` with `--s3-endpoint`, if the provider supports conditional writes | any |

Every shared backend must support conditional writes (compare-and-swap on an object's ETag or
generation), because that is how replicas update a repository's branches without losing each
other's uploads. Azure Blob Storage and Google Cloud Storage always do.

**The server checks this at start.** On `--s3`, `--azure` and `--gcs` it writes a probe object
and confirms that a create-only write over it, and a write with a stale ETag, are both refused.
A store that accepts and ignores the conditions is refused:

```
link-server: s3://prism-links/link at …: the store ignores conditional writes (If-Match / If-None-Match: *),
so replicas sharing it would lose each other's branch updates (a write with a stale ETag was accepted)
  Use a store that supports conditional writes, or run exactly one replica with --single-replica.
```

`--single-replica` starts on such a store with a warning. One process serialises its own branch
updates, so it is safe, as long as no second replica ever shares the store. LocalStack 3.8 (the
last community image) is such a store; the test suite found it. For an S3 API, check the
product's documentation for `If-Match` and `If-None-Match: *` on PUT. Or test it: the backend
contract test (`PRISM_TEST_S3=s3://bucket PRISM_TEST_S3_ENDPOINT=https://… go test -run
S3BlobAgainstARealServer ./internal/linkserver/`) checks conditional writes and two replicas with
concurrent uploads against any endpoint. VersityGW and SeaweedFS passed it here; AWS S3 and MinIO
document conditional writes; the others were not tested.

All backends store the same objects under the same keys, so `backup` and `restore` move a store
between any two of them.

### S3 and S3-compatible (`--s3`)

```sh
AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... \
prism-link-server --s3 s3://prism-links/prod --s3-region us-east-1 --tokens tokens.json ...
```

| Option | Meaning |
|---|---|
| `--s3 s3://bucket[/prefix]` | Bucket, and an optional prefix inside it |
| `--s3-endpoint URL` | Default `https://s3.<region>.amazonaws.com`. Set it for MinIO, Ceph, SeaweedFS, VersityGW, or GCS interoperability |
| `--s3-region R` | Default `$AWS_REGION`, then `us-east-1` |
| `--s3-path-style` | Bucket in the path, not the host name (most self-hosted servers) |

- **Credentials** come from the environment. Use either `AWS_ACCESS_KEY_ID` /
  `AWS_SECRET_ACCESS_KEY` (plus `AWS_SESSION_TOKEN`), or web identity (`AWS_ROLE_ARN` and
  `AWS_WEB_IDENTITY_TOKEN_FILE`, as EKS IAM roles for service accounts set them). Instance-profile
  credentials (EC2 IMDS, ECS task roles) are not read; use IRSA or static keys.
- **Permissions needed:** `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject` on `bucket/prefix/*`,
  and `s3:ListBucket` on the bucket.
- **Conditional writes are required.** `refs.json` is updated with `If-Match` /
  `If-None-Match: *`, so the store must support conditional PUTs. AWS S3 does, as do current
  MinIO, VersityGW and SeaweedFS. A store without them would let concurrent uploads overwrite
  each other's branches.
- **Requests are signed with Signature Version 4** in Prism itself, with no AWS SDK dependency.

### Azure Blob Storage (`--azure`)

```sh
prism-link-server --azure https://acmelinks.blob.core.windows.net/prism-links/prod --tokens tokens.json ...
```

| Option | Meaning |
|---|---|
| `--azure <container URL>[/prefix]` | `https://<account>.blob.core.windows.net/<container>[/prefix]`; Azure Stack Hub and sovereign clouds use their own host names |
| `--azure-path-style` | The account is the first path segment (`http://host:10000/<account>/<container>`), as the Azurite emulator and some private endpoints use |

Credentials, from the environment; the first that is set wins:

| Credential | Variables | Typical use |
|---|---|---|
| Account key (Shared Key) | `AZURE_STORAGE_KEY` (and `AZURE_STORAGE_ACCOUNT` if the host name does not give it) | Simple setups, Azurite |
| SAS token | `AZURE_STORAGE_SAS_TOKEN`, scoped to the container with read, write, delete and list | Least-privilege keys without Entra ID |
| AKS workload identity | `AZURE_FEDERATED_TOKEN_FILE`, `AZURE_CLIENT_ID`, `AZURE_TENANT_ID` (injected by the webhook) | Kubernetes on Azure |
| Service principal | `AZURE_CLIENT_SECRET`, `AZURE_CLIENT_ID`, `AZURE_TENANT_ID` | CI, VMs outside Azure |
| Managed identity | `AZURE_USE_MANAGED_IDENTITY=1` (and `AZURE_CLIENT_ID` for a user-assigned identity) | VMs, App Service, Container Apps |

- **Role needed** with Entra ID: *Storage Blob Data Contributor* on the container.
- **Sovereign clouds:** `AZURE_AUTHORITY_HOST` selects the Entra ID authority, such as
  `https://login.microsoftonline.us`.
- **Conditional writes:** `If-Match` and `If-None-Match: *` on `Put Blob`.
- **No SDK:** the requests are signed or carry the bearer token in Prism itself.

### Google Cloud Storage (`--gcs`)

```sh
prism-link-server --gcs gs://acme-prism-links/prod --tokens tokens.json ...
```

| Option | Meaning |
|---|---|
| `--gcs gs://bucket[/prefix]` | The bucket and an optional prefix |
| `--gcs-endpoint URL` | Default `https://storage.googleapis.com`; set it for a private endpoint |

Credentials:

| Credential | How |
|---|---|
| GKE workload identity, GCE, Cloud Run | Nothing to set: the metadata server provides the attached service account's token |
| Service-account key | `GOOGLE_APPLICATION_CREDENTIALS` pointing at the key file |
| Emulator | `STORAGE_EMULATOR_HOST=host:port` (no credentials) |

- **Role needed:** *Storage Object User*, or `storage.objects.{get,create,delete,list}`, on the
  bucket.
- **Conditional writes:** `ifGenerationMatch`. The object generation serves as the ETag.
- **Not supported:** workload identity federation key files (`"type": "external_account"`). Use
  the metadata server or a service-account key.
- **No SDK:** the JSON API is called directly.

### Replicas

Any number of server processes can share one S3 store behind a load balancer:

- An upload goes to one replica, which writes the bundle and moves the repository's refs by
  compare-and-swap. Concurrent uploads through different replicas lose no branch: retried writes
  re-read the refs.
- Each replica keeps in memory only an index of which repositories mention which key. For each
  repository in an answer it reads that key's part of the bundle from the store with a ranged
  read; the store is the only place bundles live. `--cache-mb` keeps recently read parts.
- Every upload, deletion and retention run also writes
  a small change marker under `~log/`. Every `--refresh` a replica lists the markers and re-reads
  only the repositories they name, then reads the bundles that changed. Every 10 minutes, and at
  start, it re-reads every repository's refs (unchanged ones cost a conditional request), which
  covers a marker that was lost. Before v2.16 every refresh re-read every repository: one request
  per repository per refresh.
- Replicas' clocks should agree to within minutes: markers are trimmed by the time in their name.
- Upgrade every replica to v2.16 together. An older replica writes no markers, so newer replicas
  see its uploads only at the 10-minute full refresh.
- **Consistency:** a replica's own uploads are visible at once. Other replicas see them within
  `--refresh` plus the time to load the bundle. A client that uploads and immediately asks a
  different replica may not see its upload for that long.
- The token file must be the same on every replica (a shared Secret in Kubernetes).
- Replicas work the same on S3, Azure Blob Storage and Google Cloud Storage; only `--dir` is
  limited to one.

## TLS and mTLS

```sh
prism-link-server ... --tls-cert server.pem --tls-key server-key.pem            # HTTPS
prism-link-server ... --tls-cert server.pem --tls-key server-key.pem --client-ca clients-ca.pem   # mTLS
```

- TLS 1.2 or later. The certificate and key are re-read when the files change, so a rotation
  needs no restart. A half-written pair keeps the previous one.
- With `--client-ca`, every connection must present a client certificate signed by that CA, on
  top of the bearer token. A client without one fails at the handshake.
- Under mTLS, probes cannot reach `/health` on the public port without a certificate. Serve them
  from `--ops-addr`.

Client settings, all from the environment:

| Variable | Meaning |
|---|---|
| `PRISM_LINK_TOKEN` | Bearer token |
| `PRISM_LINK_CA` | PEM file of extra trusted roots, added to the system's (a private CA) |
| `PRISM_LINK_CLIENT_CERT`, `PRISM_LINK_CLIENT_KEY` | Client certificate and key for mTLS |

Alternatively, terminate TLS at your proxy and run the server with `--addr 127.0.0.1` (or on a
private network) and `--trust-proxy`.

## Audit log

One JSON line per API request, to stdout by default or to `--audit-log <file>`:

```json
{"time":"2026-11-27T18:05:12.48Z","request":"5f0c2d9a1b7e4c11","endpoint":"upload","method":"POST","path":"/link/bundle",
 "status":200,"client":"10.0.4.17","tokenId":"2396d72bfa9e","tokenName":"ci-app","repo":"github.com/acme/app",
 "sha":"68ba972628e85f3d795ba927a43260357fa9148d","bytesIn":2417,"bytesOut":86,"ms":3.21}
```

| Field | Meaning |
|---|---|
| `request` | Request id, also returned as the `X-Request-Id` header (a client's own id is kept if it sends one) |
| `endpoint`, `method`, `path`, `status` | What was asked and the HTTP status |
| `client` | Peer address, or the first `X-Forwarded-For` hop with `--trust-proxy` |
| `tokenId`, `tokenName` | The credential used. Absent on authentication failures. **The secret is never logged** |
| `repo`, `sha` | Uploads and deletions |
| `repos`, `unreadable` | Reads: repositories answered, and those the token could not read |
| `bytesIn`, `bytesOut`, `ms` | Sizes as sent, so compressed when they were (v2.24), and latency |

To rotate a file log, move it and send SIGHUP: the server reopens the path (logrotate
`postrotate kill -HUP <pid>`). In containers, keep the default stdout and let the platform collect
it.

`/health` and `/metrics` are not audited.

## Metrics and health

`/metrics` (Prometheus text format) is served on `--ops-addr` only. It is unauthenticated, so bind
it to a private address.

| Series | Type | Meaning |
|---|---|---|
| `prism_link_requests_total{endpoint,code}` | counter | Requests by endpoint and HTTP status |
| `prism_link_request_seconds{endpoint}` | histogram | Latency (5 ms to 10 s buckets) |
| `prism_link_uploads_total{result}` | counter | Uploads: `ok`, `rejected` (4xx), `error` (5xx) |
| `prism_link_auth_failures_total` | counter | Missing, unknown, revoked or expired tokens |
| `prism_link_rate_limited_total` | counter | Requests refused with 429 |
| `prism_link_access_checks_total{result}` | counter | With `--authz-url`: requests `allowed` or `denied` by your endpoint, `failed` (no usable answer; refused with 503), `cached` (an earlier answer reused) |
| `prism_link_storage_up` | gauge | 1 while the storage answers, 0 after three failed checks ten seconds apart (v2.24) |
| `prism_link_repositories` | gauge | Repositories in the catalog |
| `prism_link_cached_bundles`, `prism_link_cached_bytes` | gauge | Whole bundles held in memory, and the bytes held of bundles and of parts read by range (capped by `--cache-mb`) |
| `prism_link_indexed_repositories`, `prism_link_index_keys` | gauge | Repositories in the key index, and the distinct keys and names it holds |
| `prism_link_heap_inuse_bytes` | gauge | Go heap in use |
| `prism_link_uptime_seconds` | gauge | Seconds since start |

`GET /health` returns `{"service":"prism-link","status":"ok","storage":"ok","formats":[0,1,2]}` on
both the public port (no token needed) and the ops port. `formats` lists the bundle formats the
server accepts. It answers 200 as long as the process runs, so use it for liveness: a storage
outage is not a reason to restart the server.

`GET /health?ready=1` (v2.24) answers 503 while the storage does not answer, for readiness probes
and load balancers. The Helm chart uses it. `status` is then `degraded` and `storage` `failing`.

A question the server cannot read its storage for gets 503, and Prism reports the server as `NOT
REACHED`. Before v2.24 the repositories it could not read were left out of the answer without a
word.

Suggested alerts:
- `prism_link_storage_up == 0`, or `rate(prism_link_uploads_total{result="error"}[15m]) > 0`: storage
  failing.
- A rise in `prism_link_auth_failures_total`: a leaked or expired CI token, or guessing.
- Any `prism_link_access_checks_total{result="failed"}`: your access endpoint is down, slow or
  answering something else. Readers are refused while it lasts.
- `prism_link_heap_inuse_bytes` near the memory limit.

## Limits and timeouts

| Limit | Value |
|---|---|
| Read header | 10 s |
| Read whole request | 5 min (large uploads) |
| Write response | 2 min; 5 min for an upload |
| Uploads in the works | As many as fit in the upload size limit together, counted uncompressed; the others wait up to 90 s, then get 503 with `Retry-After` (v2.24) |
| Idle keep-alive | 2 min |
| Header size | 1 MiB |
| Concurrent connections | `--max-conns` (512); further connections wait to be accepted |
| Rate | `--rate` per token (50/s, burst 100). Requests with a bad token share a bucket per client address, so guessing is limited too. Over the limit: 429 with `Retry-After: 1`. Prism waits and asks again, up to eight times, and a trace asks for up to 200 keys in one request |
| Upload size | `--max-bundle-mb` (64), counted uncompressed; larger gets 413 |
| References per symbol | 100,000 records per bundle; more is refused at upload. A symbol used more than 2,000 times (a test framework's functions, a logger, the annotations of generated code) has one record per file with all its lines (format 7, v2.20), and the server answers with every line. Before v2.20: 20,000 uses |
| Text | Every uploaded line and signature is cleaned at upload and again before printing: control characters (terminal escapes) and bidirectional overrides removed, lines over 300 characters cut to a window around the referenced name |
| Query bodies | 8 MiB (`consumers`), 1 MiB (`define`, admin) |

## Retention, deletion, integrity, backup

**Retention.** After each upload, the server keeps the newest `--keep` commits (20) of that
repository and deletes older ones. Commits a branch points at, and the latest upload, are never
deleted. To run it by hand or across every repository:

```sh
prism-link-server prune --dir <store> [--repo github.com/acme/app] --keep 10
curl -X POST https://links/link/prune -H "Authorization: Bearer $ADMIN" -d '{"keep":10}'
```

**Deletion**, for example after a secret was committed and uploaded:

```sh
prism-link-server delete --dir <store> --repo github.com/acme/app --sha <commit>   # one commit
prism-link-server delete --dir <store> --repo github.com/acme/app                  # the repository
curl -X POST https://links/link/delete -H "Authorization: Bearer $ADMIN" -d '{"repo":"github.com/acme/app","sha":"<commit>"}'
```

Deleting the commit a branch points at removes that branch, so answers fall back to the
repository's other branches or its latest remaining upload.

**Integrity.**

```sh
prism-link-server check --dir <store> [--json]
```

It reads every object. It reports unreadable refs or bundles, bundles stored under the wrong
repository, and branches or `latest` pointing at missing commits. It exits 1 when it finds any.

**Backup and restore** work with any storage, so they also move a store between the filesystem
and S3:

```sh
prism-link-server backup  --s3 s3://prism-links/prod --to /backups/links-2026-11-27
prism-link-server restore --dir /var/lib/prism-links --from /backups/links-2026-11-27
prism-link-server check   --dir /var/lib/prism-links
```

Bundles are copied before refs, so an interrupted copy never has refs pointing at commits it
lacks. On S3 you can rely on bucket versioning and replication instead. A store is cheap to
rebuild, too: every consumer's next CI run uploads again.

## Deploying

The repository ships these ways to run it under `deploy/`:

| Path | What it is |
|---|---|
| `deploy/docker/Dockerfile.link-server` | The server: a static binary on a distroless, non-root image. Published as `ghcr.io/provasign/prism-link-server:<version>` (linux/amd64, linux/arm64) from v2.24 |
| `deploy/docker/Dockerfile` | `prism` itself, for `prism index` and `prism workspace push` in CI. Published as `ghcr.io/provasign/prism:<version>` |
| `deploy/helm/prism-link-server/` | Helm chart: Deployment, Service, token-file and TLS Secrets, storage on a PVC, S3, Azure or GCS, cloud identity through service-account annotations (IRSA, AKS workload identity, GKE workload identity), probes on the ops port, a PodDisruptionBudget, an optional Ingress and ServiceMonitor, and `GOMEMLIMIT` from the memory limit. More than one replica requires S3, Azure or GCS |
| `deploy/compose/` | Docker Compose: an S3 store, two replicas and a TLS proxy, with `run-e2e.sh`, which checks the whole stack |

`values.yaml` documents every setting, and `ci/*-values.yaml` has a worked example per storage
mode. Production installs:

```sh
kubectl create secret generic prism-link-tokens --from-file=tokens.json

# AWS, IRSA
helm install links deploy/helm/prism-link-server --set replicaCount=3 \
  --set storage.mode=s3 --set storage.s3.bucket=prism-links --set storage.s3.prefix=prod \
  --set serviceAccount.annotations."eks\.amazonaws\.com/role-arn"=arn:aws:iam::123456789012:role/prism-links \
  --set auth.tokens.existingSecret=prism-link-tokens

# Azure, AKS workload identity
helm install links deploy/helm/prism-link-server --set replicaCount=3 \
  --set storage.mode=azure --set storage.azure.url=https://acmelinks.blob.core.windows.net/prism-links/prod \
  --set serviceAccount.annotations."azure\.workload\.identity/client-id"=<client-id> \
  --set podLabels."azure\.workload\.identity/use"=true \
  --set auth.tokens.existingSecret=prism-link-tokens

# Google Cloud, GKE workload identity
helm install links deploy/helm/prism-link-server --set replicaCount=3 \
  --set storage.mode=gcs --set storage.gcs.bucket=acme-prism-links --set storage.gcs.prefix=prod \
  --set serviceAccount.annotations."iam\.gke\.io/gcp-service-account"=prism-links@acme.iam.gserviceaccount.com \
  --set auth.tokens.existingSecret=prism-link-tokens

# Private data centre, MinIO or another S3 API, static keys from a Secret
helm install links deploy/helm/prism-link-server --set replicaCount=3 \
  --set storage.mode=s3 --set storage.s3.bucket=prism-links --set storage.s3.endpoint=https://minio.storage:9000 \
  --set storage.s3.pathStyle=true --set storage.s3.existingSecret=prism-link-s3 \
  --set auth.tokens.existingSecret=prism-link-tokens
```

Token changes reach running pods without a restart. The Secret is mounted as a directory, so the
kubelet's update replaces the file and the server re-reads it within a second.

To let your platform decide who reads what, add `--set auth.authz.url=https://…` (and
`auth.authz.existingSecret` for the server's credential to it); `ci/authz-values.yaml` is a worked
example. `auth.authz.*` and `server.cacheMB` need a v2.16 image.

Without Kubernetes, a systemd unit works the same way:

```ini
[Service]
User=prism-link
EnvironmentFile=/etc/prism-link.env          # AWS_* for S3, if used
ExecStart=/usr/local/bin/prism-link-server --dir /var/lib/prism-links --tokens /etc/prism-link/tokens.json \
  --tls-cert /etc/prism-link/tls.pem --tls-key /etc/prism-link/tls-key.pem --ops-addr 127.0.0.1:9890 \
  --audit-log /var/log/prism-link/audit.log
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
```

## Uploading from CI

Run the upload on merges to the default branch. Each consumer needs:

1. **An index built the way the repository builds.** Install dependencies first (`go mod download`,
   `npm ci`, a warm Maven cache), so references are resolved by the compiler. Without them,
   `prism index` exits 3 and its references are name-based. Fix the build step, or pass
   `--allow-heuristic` to accept name-based results.
2. **A committed tree.** Push refuses uncommitted changes to tracked files, because the commit
   would not describe what was uploaded. Untracked files don't block it.
3. **A branch name.** A detached HEAD, which most CI checkouts use, records no branch. Push warns
   `HEAD is detached, so no branch is recorded`, and the upload counts only as the latest one. A
   commit already stored from `main` keeps its branch. Pass `--ref main`.
4. **Its own upload token**, scoped to the repository, as a CI secret.

GitLab CI:

```yaml
prism-links:
  stage: deploy
  image: maven:3.9-eclipse-temurin-21        # whatever builds the repository
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - mvn -B -q -DskipTests compile          # so that the jars are there
    - curl -fsSL https://raw.githubusercontent.com/provasign/prism/v2.23.2/install.sh | VERSION=v2.23.2 bash
    - export PATH="$HOME/bin:$PATH"
    - prism index .
    - prism workspace push --server "$PRISM_LINK_SERVER" --ref "$CI_COMMIT_BRANCH"
  variables:
    PRISM_MAVEN_ARGS: "-s ci/settings.xml"   # only when the build needs them
    PRISM_BUILD_ENV: "REPO_USER, REPO_TOKEN"
  # PRISM_LINK_SERVER and a masked, protected PRISM_LINK_TOKEN are CI/CD variables of the group.
```

GitHub Actions:

```yaml
on:
  push:
    branches: [main]
jobs:
  prism-links:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5        # or setup-node / setup-java: what the build needs
        with: { go-version-file: go.mod }
      - run: go mod download
      - run: curl -fsSL https://raw.githubusercontent.com/provasign/prism/v2.23.2/install.sh | VERSION=v2.23.2 bash
      - run: prism index .
      - run: prism workspace push --server "$PRISM_LINK_SERVER" --ref main
        env:
          PRISM_LINK_TOKEN: ${{ secrets.PRISM_LINK_UPLOAD_TOKEN }}
          PRISM_LINK_SERVER: ${{ vars.PRISM_LINK_SERVER }}
          PRISM_LINK_CA: ${{ runner.temp }}/corp-ca.pem       # only with a private CA
```

A build that needs more than a plain `mvn` is given it in the CI job (v2.20):

```yaml
        env:
          PRISM_MAVEN_ARGS: -Drevision=${{ github.sha }} -s ci/settings.xml
          PRISM_BUILD_ENV: REPO_USER, REPO_TOKEN     # variables ci/settings.xml reads
```

See [Maven builds that need arguments or credentials](SETUP.md#maven-builds-that-need-arguments-or-credentials).

`prism workspace push` options:

| Option | Effect |
|---|---|
| `--server <url>` | Where to upload. Else `workspace_server:` from `prism.yaml` |
| `--ref <branch>` | Record this branch instead of the checked-out one |
| `--repo <name>` | Store under this name instead of the one derived from `origin` (the token must allow it) |
| `--untrusted`, `--trusted` | Do not run, or run, the repository's build tools when the index is brought up to date (v2.20). With neither, it follows `prism trust`/`untrust`, then how the repository was last indexed |

Keep `--repo` consistent: a repository uploaded under two names is listed twice. Exit codes: 0
uploaded; 1 rejected (401, 403, uncommitted changes, unreachable, a format the server does not
accept); 2 no server given.

**When the server is down** (v2.24), push tries five more times over about 30 seconds, and says so
on stderr. That covers a restart. It then exits 1. If an outage of the link server must not turn
your pipeline red, let this job fail (`allow_failure: true` in GitLab, `continue-on-error: true` in
GitHub Actions): the next merge uploads again. A refused token or a certificate that is not trusted
is reported at once.

Uploads are compressed (v2.24), to about a tenth of their size. A server from before v2.24 does not
read that, and gets the upload uncompressed.

## Asking the server

In the repository whose symbols you change (the library), add one line to `prism.yaml`:

```yaml
workspace_server: https://links.example.internal
```

Then set `PRISM_LINK_TOKEN` (a read token) where Prism runs: your shell for the CLI, or the
environment of your agent or MCP server. Add `PRISM_LINK_CA` and the client-certificate variables
when your server needs them.

Then run `prism init` again in that repository (v2.17). With the CLI interface it adds one
sentence to the agent's instructions: what the server answers, and how to ask it about a route or
an rpc. Without it an agent has no way to know that a route served elsewhere can be looked up,
because no local file names it.

| Command | What the server adds |
|---|---|
| `change-impact` | Every readable uploaded site that uses the symbol, under "consumers in other repositories" |
| `change-impact` on a Java method that serves an HTTP route (v2.16), or a C#, JavaScript or TypeScript one (v2.17) | The uploaded calls to that route, under their own heading: see [HTTP callers](#http-callers-of-a-route) |
| `change-impact` on a method that serves a gRPC method, in Go, Java, C#, Python or Node (v2.17) | The uploaded calls to that method, from any of those languages: see [gRPC callers](#grpc-callers-of-a-method) |
| `change-impact` on a method that takes or sends a message, or on a C# message type (v2.19) | Its receivers and senders in other repositories, under their own headings |
| `verify` (after a signature change or removal) | The uploaded sites the change reaches. The verdict says they were **not checked** |
| `test-plan` | A gap line: sites in other repositories whose tests are not traced from here |
| `lookup` | For a name this repository does not define: where the server knows it is declared, with its signature. Bodies need a checkout or a cache clone |
| `map` | `used by` edges from each readable uploaded repository's components into this repository's, at the uploaded commit |
| `graph` | Each uploaded repository that uses this one as a node on the root view, and its sites in the change-impact panel |

`search`, `read` and `query` don't ask the server; they work on source, which the server doesn't
hold. A repository you also link locally is answered from the checkout, not repeated from the
server.

### HTTP callers of a route

A service that calls another over HTTP shares no symbol with it, so no compiler connects the two.
When `change-impact` is asked about a Java or C# method, or a JavaScript or TypeScript function,
that serves a route, Prism reads the route from the method's annotations, from the ASP.NET
attribute or `Map…` call that names it, or from the Express, Fastify or NestJS route that names
it, and asks the server who calls it:

```text
consumers in other repositories:
// HTTP callers of GET /api/accounts/{accountId} (served by AccountController.get), matched by service name or by method and path, not resolved by a compiler:
// the same method and path is also served by gitlab.example.com/pay/legacy (OldAccounts.read): a call below that does not name this service may be to that one
// repo gitlab.example.com/pay/orders@1fbf4785 (main)  from the server, not checked out  uploaded 2026-12-24
  gitlab.example.com/pay/orders:src/main/java/…/AccountsClient.java:5: @GetMapping("/accounts/{id}")  [in AccountsClient.account]  [HTTP call, feign, to accounts, this service]
  gitlab.example.com/pay/orders:src/test/java/…/AccountsIT.java:7: rest.getForObject(URL, String.class, "7");  [in AccountsIT.reads]  [HTTP call, resttemplate, to localhost]  [test]
```

A call is matched in one of two ways, and its tag says which:

| Tag | How it was matched |
|---|---|
| `to accounts, this service` | The call names the service this repository runs (`spring.application.name`), with the same method and path |
| `to statistics-service, this service, under /statistics` | The same, and the called path is the served path below a prefix: a context path or a gateway the serving code does not show |
| `to localhost`, `to ${inventory.url}`, no `to` | By method and path alone. When another uploaded repository serves the same method and path, the answer names it |

- A call through a gateway (v2.19) is listed with the path it asks for and the rule that leads
  here: `as /api/customer/owners/{} through the gateway rule at …/api-gateway:…/application.yml:35`.
  When two rules of one table take a path, the more specific one counts.
- A route made only of path variables (`/{name}`) is matched one segment below a prefix, not
  deeper: it would otherwise end every path.
- These calls are not counted as resolved sites and are not part of `safeToClaimComplete`; the
  `completenessScope` line says so. Not found: a call whose URL is built at run time, a call from
  a language other than Java, C#, JavaScript or TypeScript, and a call through a gateway that
  names the gateway, not the service, and rewrites the path.
- A JavaScript handler written in place (`app.get("/x", (req, res) => …)`) has no name to ask
  about; ask about the function that declares the route. A named handler is found from its own
  file, with the route in another and the mount prefix in a third.
- A mapping declared on an interface the method implements counts. So does a route the
  repository's OpenAPI document gives a handler that has no annotation (a generated API). A change
  to a whole controller class does not list its routes; ask about the method. A change to a data
  type lists the routes that take or give it: see "Callers of a changed data type".
- With no link server configured, nothing is asked and the answer is unchanged. Linked checkouts
  are not searched for HTTP calls; a repository's upload is the record of them.

### gRPC callers of a method

When `change-impact` is asked about a method that handles an rpc, Prism reads the service and
method from the handler's own file and the repository's contract, and asks the server who calls it:

```text
consumers in other repositories:
// gRPC callers of shop.v1.CartService/AddItem (served by CartService.AddItem), matched by the contract's service and method name, not resolved by a compiler:
// repo gitlab.example.com/shop/frontend@097f332b (main)  from the server, not checked out  uploaded 2026-12-24
  gitlab.example.com/shop/frontend:rpc.go:68: _, err := pb.NewCartServiceClient(fe.cartSvcConn).AddItem(ctx, &pb.AddItemRequest{  [in frontendServer.insertCart]  [gRPC call, grpc-go, this contract]
// repo gitlab.example.com/shop/web@96cd407f (main)  from the server, not checked out  uploaded 2026-12-24
  gitlab.example.com/shop/web:web/cart.py:7: return stub.AddItem(request)  [in add]  [gRPC call, grpc-python, by service and method name]
```

| Tag | How it was matched |
|---|---|
| `this contract` | Caller and handler both hold the contract, and it names the same package and service |
| `by service and method name` | One side has no contract in its repository, so only the service's simple name and the method are compared |

- A caller whose contract names another package's service of the same simple name is not listed.
- As with HTTP, these calls are not counted as resolved sites and are not part of
  `safeToClaimComplete`. With no link server configured nothing is asked.
- The question is asked from the handler. From the caller's side, `prism lookup` on the rpc's name
  says who serves it: see the next section.

### What a route takes and gives

In a repository that calls a service it has no checkout of, `lookup` on the route or the rpc
answers from the server:

```text
$ prism lookup "POST /api/orders" --format text
// POST /api/orders is served by gitlab.example.com/shop/orders@eaa41cac (not checked out here) at src/main/java/com/acme/orders/OrderController.java:6, handler OrderController.create [spring-mvc]: `@PostMapping`
  takes OrderRequest, gives Order
  OrderRequest { String customerId; List<OrderLine> lines }
  Order { long id; String status }
  OrderLine { String sku; int quantity }
```

- Write an HTTP route as its method and path. A path variable may have any name or form:
  `GET /api/orders/{id}`, `GET /api/orders/:orderId`. Write an rpc as `Service/Method` or
  `package.Service/Method`.
- A gateway's public path is answered with where it leads (v2.19): the rule, the service, and the
  route there with its contract.
- Every uploaded repository that serves the route is listed. A path alone does not say which
  service is meant.
- `"table orders"`, `"program PAYUPD"`, `"transaction PAY1"`, `"topic orders"` and
  `"message OrderPaid"` are answered with where it is declared and with every place that uses it
  (v2.19). A table and a queue often have no declaration in any repository.
- `No uploaded repository serves …` means no readable upload records the route. A route is
  recorded when its path is written in the code, in one of the frameworks listed above.
- The answer needs a link server. Without one, `lookup` treats the name as it always did.

### Callers of a changed data type

A request or response type is part of a route's contract: change one of its fields and every
caller of the route is affected. `change-impact` on a class, record or interface, or on a field of
a Java class, also lists the HTTP callers of each route that takes or gives it:

```text
// HTTP callers of POST /api/orders (served by OrderController.create, which takes OrderRequest), matched by service name or by method and path, not resolved by a compiler:
// repo gitlab.example.com/shop/web@3aa8f6de (main)  from the server, not checked out  uploaded 2026-12-25
  gitlab.example.com/shop/web:src/orders.js:4: return axios.post('http://orders:8080/api/orders', order);  [in place]  [HTTP call, axios, to orders, this service]
```

- The routes are found in this repository's Java, C# and TypeScript files that name the type and
  declare routes. A type that travels only inside another one (`OrderLine` inside `OrderRequest`)
  is not followed: ask about the outer type.
- gRPC messages are not covered: a `.proto` is not indexed, so there is no message to ask about.
  Ask about the handler.

### Following a request across services (v2.18)

The answers above stop one service away. `prism workspace trace` follows a route or an rpc as far
as the uploads allow, in both directions. It is a question for design work: what does this
request touch, and who is behind this API. No other command runs it, and it needs no checkout:
only `workspace_server` (or `--server`) and a read token.

```text
$ prism workspace trace "GET /checkout/{id}"
// trace GET /checkout/{id}: uploaded repositories only, 3 services away at most; between repositories a call is matched by the service it names or by method and path; inside one, a route leads to a call when its handler reaches it in the call graph (may reach); a message is matched by the name of its queue, topic or type; work handed to a scheduler is not followed; 3 uploaded repositories searched for callers
GET /checkout/:id  served by gitlab.example.com/shop/web@d7303652  src/server.js:5
  calls:
    -> GET /api/orders/:id  called at gitlab.example.com/shop/web:src/server.js:6  [service orders]
       served by gitlab.example.com/shop/orders@eeabdd94  src/app.js:5
       -> GET /api/accounts/{accountId}  called at gitlab.example.com/shop/orders:src/accounts.js:4  [service accounts]
          served by gitlab.example.com/shop/accounts@1100cfa9  AccountController.get  src/main/java/…/AccountController.java:6
  called by: none recorded
```

```text
$ prism workspace trace "GET /api/accounts/{id}" --up
GET /api/accounts/{accountId}  served by gitlab.example.com/shop/accounts@1100cfa9  AccountController.get  src/main/java/…/AccountController.java:6
  called by:
    <- gitlab.example.com/shop/orders:src/accounts.js:4  `return axios.get('http://accounts/api/accounts/' + id);`  [service accounts]
       inside GET /api/orders/:id  served by gitlab.example.com/shop/orders@eeabdd94  src/app.js:5
       <- gitlab.example.com/shop/web:src/server.js:6  `const r = await axios.get('http://orders/api/orders/' + req.params.id);`  [service orders]
          inside GET /checkout/:id  served by gitlab.example.com/shop/web@d7303652  src/server.js:5
```

| Argument | Meaning |
|---|---|
| `"POST /api/orders"`, `"/api/orders"`, `CartService/AddItem`, `"topic orders"`, `"message OrderPaid"` (v2.19) | The route, rpc, queue or message to start from. A path with no method is tried with each method |
| `--down`, `--up` | Only what the route calls, or only who calls it. Both by default |
| `--depth <n>` | How many services away to go: 3 by default, 6 at most |
| `--format json` | The same tree as data |

Each step is one of two links, and neither is resolved by a compiler:

- **Between repositories** a call is matched to a route as [HTTP callers](#http-callers-of-a-route)
  and [gRPC callers](#grpc-callers-of-a-method) are, and the tag says how: `service orders`,
  `service orders, under /api`, `through the gateway rule at …`, `method and path`, `contract`,
  `service and method name`. A call
  that names one service is not matched to another service's route of the same method and path.
- **Inside a repository** a route leads to a call as its upload recorded it: see "Reach" under
  [What a repository uploads](#what-a-repository-uploads).

What the lines say when a trace stops:

| Line | Meaning |
|---|---|
| `no uploaded repository serves it` | The call's method and path, or service and method, match no uploaded route: the service is not uploaded, its framework is not read, or the path is not written in its code |
| `…; it goes to <host> by <setting>, set at <file>` | The same, and the host the call names (v2.23) |
| `…; <setting> leads to different places: <host> (<file>), …` | The setting has several addresses, and they are not one service (v2.23) |
| `outside the organisation: <host>, as <file> says` | The service map lists the host under `external` (v2.21) |
| `no route recorded for <repo> leads to it` | The call is made by a job, a start-up hook, a test or a page, or by a handler the call graph does not connect to it |
| `(shown above)` | The route is already in this trace: a cycle, or two ways to the same place |
| `calls: none recorded`, `called by: none recorded` | Nothing uploaded says otherwise. It is not proof that nothing does |
| `uploaded before this was recorded, so not followed through: <repos>` | Those uploads are older than format 5. Push them again with v2.18 |

A server that refuses or does not answer is not "none" (v2.20). When it cannot say who serves the
route, the command prints the error and exits 1. When it stops answering later, what was found is
printed, the missing parts say `not known: the link server did not answer`, `--json` has
`incomplete`, and the exit code is 1.

A trace reads the uploaded state of every repository, also of the one you are in: push first
when your change is not uploaded.

## Which commit is answered

For each repository, the server answers from the commit of its `main` branch, else `master`, else
the most recent upload. An upload from a feature branch is stored, but doesn't change the answer
until `main` moves to it. The HTTP API accepts a branch per repository (`refs` in the request),
but Prism's own commands always ask for the default.

## Reading an answer

The `workspaceScope` line always says what was covered:

| You see | Meaning |
|---|---|
| `server …: 2 site(s) in 2 of 5 uploaded repositories, each at its uploaded commit` | Asked; 2 of the 5 readable uploaded repositories use the symbol |
| `…; 3 uploaded repositories NOT READABLE with this token, not searched` | The token's read scope excludes 3 repositories. The answer is incomplete |
| `server … NOT REACHED (401 Unauthorized: …)` | Token missing, unknown, revoked or expired |
| `server … NOT REACHED (429 Too Many Requests: …)` | Rate limited; retry |
| `server … NOT REACHED (… connection refused)` / `(… certificate …)` | Server down, wrong address, or a TLS/mTLS setting |
| `link server not asked (this kind of symbol has no cross-repository records)` | The symbol kind is not recorded across repositories |
| `repositories neither linked nor uploaded are not covered` | Always present: the server knows only what was uploaded |

| `HTTP callers of GET /x/{id}: 2 call(s) in 1 of 5 uploaded repositories, matched by method and path; …` | The changed method serves that route; 1 uploaded repository calls it |
| `…; 3 of them uploaded without HTTP calls (an older prism), not searched` | Those uploads predate bundle format 3 |
| `HTTP callers of …: not searched, this link server does not record HTTP routes` | The server is older than v2.16 |
| `gRPC callers of shop.v1.CartService/AddItem: 2 call(s) in 2 of 5 uploaded repositories, matched by the contract's service and method name; …` | The changed method handles that rpc; 2 uploaded repositories call it |
| `…; 3 of them uploaded without gRPC calls (an older prism), not searched` | Those uploads predate bundle format 4 |
| `gRPC callers of …: not searched, this link server does not record gRPC methods` | The server is older than v2.17 |

When the server is not reached, or some repositories are not readable, `safeToClaimComplete` is
`false`, so an agent cannot claim it found everything. With `--format json`, the server's sites
are in `workspaceConsumers` and the coverage line in `workspaceScope`.

Site tags: `[test]` for a test file; `[import-scoped]` for a Python, Rust or PHP site, which is matched
by import and name rather than resolved by a compiler, and for a Kotlin site, typed by the build's
classpath.

## HTTP API

Every endpoint except `/health` needs `Authorization: Bearer <token>`. Errors are
`{"error": "..."}` with the HTTP status. Every response carries `X-Request-Id`. With `--authz-url`,
any endpoint answers `503` with `Retry-After` when the access check got no usable answer. So do
`consumers` and `define` when the storage could not be read. Answers are compressed for a client
that sends `Accept-Encoding: gzip`.

| Method and path | Right | Request | Response |
|---|---|---|---|
| `GET /health` | none | | `{"service","status","storage","formats"}`; with `?ready=1`, 503 while the storage does not answer |
| `POST /link/bundle` | upload | A bundle (up to `--max-bundle-mb`) | `{"stored":"<repo>@<sha>","refs":N,"defs":N}`; 400 bad bundle or newer format, 403 not allowed, 413 too large, 415 an encoding other than gzip, 503 busy or storage failing |
| `POST /link/consumers` | read | `{"keys":[...], "excludePackages":[...], "packages":[...], "refs":{"<repo>":"<branch>"}}` | `{"repos":[{"repo","sha","ref","created","requires","sites":[...]}], "searched":N, "unreadable":N}`; a repository uploaded in format 2 also has `"dependencies","index","coverage"` |
| `POST /link/define` | read | `{"key":"go:…#Name"}` or `{"name":"Name"}` | `{"repos":[{"repo","sha","ref","defs":[...]}], "unreadable":N}` |
| `GET /link/repos` | read | | `{"repos":[{"repo","refs","latest","commits"}]}`, readable ones only |
| `POST /link/delete` | admin | `{"repo":"…"}` or `{"repo":"…","sha":"…"}` | `{"deleted":…}` |
| `POST /link/prune` | admin | `{"keep":N}` or `{"repo":"…","keep":N}` | `{"deleted":{"<repo>":["<sha>",…]}}` |
| `GET /metrics` (ops port) | none | | Prometheus text |

A key is a symbol key (`go:…#Name`, `jvm:…#Type.member`) or, from v2.16, an HTTP boundary key
(`http:GET /api/accounts/{}`, `httpsvc:accounts`) or, from v2.17, a gRPC key
(`grpc:CartService/AddItem`): `consumers` then lists callers of the route, the service or the
method, `define` who serves it, each with its `request`, `response` and `types` when the upload is
format 4, and with `service` and `reaches` when it is format 5 (a call then has `reached`). Each
repository of a `consumers` or `define` answer carries its upload's `format` (v2.18). A `consumers` answer to a boundary key carries
`"boundaries":{"without":N}`: the searched repositories uploaded in a format from before that kind
of boundary was recorded (below 3 for HTTP, below 4 for gRPC), which cannot answer.

Request fields for `consumers`:
- `excludePackages` skips repositories the asker covers locally.
- `packages` are the asker's own packages. They give the `requires` pin even where the key and
  the manifest name the package differently (Java, Python).
- `searched` counts the readable repositories examined, so "no uses" (searched > 0, no repos) and
  "nothing uploaded" (searched 0) can be told apart.

## Sizing and performance

Measured on 2026-12-24 on an Apple M-series laptop (15 cores) with `internal/linkserver/loadtest`,
a folder store on local disk, 32 concurrent clients and 10,000 queries (80% consumers, 20% define):

| Server | Repositories | Bundles stored | Heap | Consumers p50 / p95 / p99 | Queries/s |
|---|---|---|---|---|---|
| v2.15.3 | 5,000 | 1.02 GB | 4.16 GB | 11.5 / 32.8 / 56.8 ms | 2,300 |
| v2.16 | 5,000 | 1.02 GB | 0.56 GB | 10.2 / 19.9 / 26.2 ms | 3,100 |
| v2.16 | 20,000 | 4.07 GB | 1.7 GB | 10.5 / 20.2 / 26.0 ms | 3,000 |

All runs had 0 errors and the default `--cache-mb 256`. Each synthetic repository has 50 to 2,000
references and 300 declarations. A library symbol is used by about 50 repositories, and each run
of 20 repositories shares its declaration names (`-symbols` at 20 per repository,
`-name-share 20`). v2.15.3 holds every bundle in memory, about four times its stored size, so it
was not run at 20,000 repositories on this machine.

**Real repositories,** measured on 2026-12-26 on the same laptop: 70 service repositories of eight
public systems, and three large ones. Sizes are of the JSON; it is sent compressed, at about a
tenth.

| | Upload | Building and sending it |
|---|---|---|
| Service, median (25 files) | 49 KB | 0.13 s |
| Service, mean and largest | 193 KB, 4.9 MB | up to 3.7 s |
| Django | 24 MB | 7 s |
| Guava | 47 MB | 7 s |
| Grafana (21,000 files) | 61 MB | 73 s |

An upload takes about ten times its size in memory while it is stored. The server works on as many
at once as fit in `--max-bundle-mb` together: eight uploads of 61 MB sent at the same moment took it
to 0.8 GB (v2.24; 5.1 GB before). Add that to the memory below.

- **Memory** grows with the number of distinct keys per repository, not with bundle size: about
  85 KB of heap per synthetic repository. Plan the memory limit at twice the heap you measure, and
  set `GOMEMLIMIT` to about 80% of it. The Helm chart does this from the container's memory limit.
- **Storage:** 10 GB for 4.07 GB of bundles, with the keyed objects.
- **Uploads:** 80 repositories a second on this disk. An upload is four writes: the bundle and its
  keyed object together, then the branch table, then a change marker.

**On an object store** every read is a network request, and their number decides the answer time:

| What | Storage requests |
|---|---|
| Start | One listing, then two per repository (branch table, start of the keyed object), 64 at a time |
| A consumers or define query | One per repository in the answer, 32 at a time, plus one more the first time a repository is in an answer |
| An upload | Four writes and one read |

A server has at most 256 reads in flight. The same test with the server's every storage request
delayed by a fixed time (`loadtest -store-dir DIR -store-delay 20ms`), at 20,000 repositories,
where a query's answer spans about 50 repositories:

| Delay per storage request | Clients | Consumers p50 / p99 | Start |
|---|---|---|---|
| none (local disk) | 32 | 10.5 / 26.0 ms | 5 s |
| 20 ms | 4 | 67 / 91 ms | 15 s |
| 20 ms | 32 | 172 / 275 ms | 15 s |

So on an object store an answer takes about one storage round trip for every 32 repositories in
it, and more when many queries run at once. A start reads about 66 KB per repository. These are
modelled delays on a local disk: measure on your own store before you size for it. The contract
tests and the two-replica test pass on S3, Azure Blob and GCS emulators.

- A key asked about again is answered from memory while it is in the `--cache-mb` cache.
- A query naming more than 64 of one repository's keys reads that repository's bundle whole.

## Security model

- **The server does not read code.** It is a separate program with no parser, no index and no
  third-party module; a test fails if one comes back.
- **Per-token rights:** CI tokens upload one repository; read tokens see only their repositories.
  Answers count what was hidden but do not name it.
- **Secrets are stored hashed** (SHA-256, file mode 0600), compared in constant time, never logged.
- **Revocation and expiry** take effect within a second, without a restart.
- **Transport:** HTTPS with TLS 1.2+, optional mTLS. Or a private network behind your proxy.
- **Every request is audited**, including authentication failures.
- **Rate limits apply to bad tokens too,** per client address.
- **No bodies and no machine paths are stored.** Each reference keeps its one source line, and
  each declaration its signature.
- **Of deployment files, only addresses are stored** (v2.21): the host and path of a setting that is
  one, never the line, credentials in a URL, or a Kubernetes `Secret`.
- **A service map counts from one repository,** the one named with `--service-map`.
- **Uploaded text cannot drive a terminal or flood an answer.** The server cleans every line and
  signature at upload, and the client cleans again before printing, in case a server does not:
  control characters and bidirectional overrides are removed, and long lines are cut to 300
  characters around the referenced name. Every site is still listed; nothing is dropped.
- **Malformed or absurd bundles are refused:** control characters in names, oversized fields, or
  more than 100,000 records of references to one symbol.
- **What it cannot stop:** an uploader can still write misleading words into its own repository's
  source lines, as it could in its code. An agent reads them as code from that repository,
  labelled with its name and commit.
- **Dirty trees are refused** on both client and server, so a stored commit always describes
  what it holds.
- **Clients never take credentials from a repository,** only from their environment.
- **Access can follow your platform** (`--authz-url`): the server asks it who a caller is and what
  they may read. No usable answer means no access; an answer is never used past its TTL.
- **Not yet:** single sign-on (OIDC/SAML) built in. Tokens are created by operators with the CLI,
  or callers present a credential your platform checks through `--authz-url`.

## Limits

- Only uploaded repositories are covered, and every answer says so.
- Reflection and dependency injection between services are not found, as with local links. HTTP and
  gRPC calls and messages are found as "What a repository uploads" says, and matched, not
  resolved.
- Only the default branch is answered by Prism's commands.
- No single sign-on yet; operators issue tokens.
- The filesystem store serves one host. Replicas need S3 with conditional writes, Azure Blob
  Storage or Google Cloud Storage.
- S3 credentials: static keys or web identity; not EC2 or ECS instance credentials. GCS:
  metadata server or service-account keys; not `external_account` federation files.

## Upgrading to 2.24

The server is now its own program, `prism-link-server`, with an image of its own,
`ghcr.io/provasign/prism-link-server`. Nothing else changed: the options, the store, the token file,
the HTTP API and the upload format are the same, so switch when it suits you, server or clients
first, and back again if you need to.

- **Scripts and systemd units:** replace `prism link-server` with `prism-link-server`.
- **Containers:** change the image name. The arguments can stay: the new image accepts a leading
  `link-server`.
- **Not switching yet:** `prism link-server` and the `ghcr.io/provasign/prism` image still run the
  server, and say on start-up that it has moved. A later release removes that.

## Upgrading to 2.1 or later

Clients from v2.1.0 upload bundle format 2. A server older than v2.1.0 refuses it with `bundle
format 2 is newer than this server accepts`, so upgrade the server first, then the clients in CI.
A v2.1 server still stores and answers format 0 and 1 bundles, with the declared requirement as
the only version.

Per symbol, `prism deps --symbol 'go:github.com/acme/lib#Normalize'
--server .` lists every uploaded site of that symbol, per repository, with the dependency version
each one uses (`.` means `workspace_server` in `prism.yaml`).

## Upgrading from v1.3

| v1.3 | v1.4 |
|---|---|
| Starts without a token, with a warning | Refuses to start without `--tokens`, `PRISM_LINK_TOKEN` or `--no-auth` |
| One shared token | Per-token file (`--tokens`); the shared token still works alongside |
| `--dir` only | `--dir`, `--s3`, `--azure` or `--gcs`; several replicas on the shared ones |
| Plain HTTP on every interface | `--addr`, TLS and mTLS, `--ops-addr` |
| Keeps every commit | Keeps 20 per repository by default (`--keep 0` keeps all) |
| Bundles carried a local dependency's absolute path | Only `local: true`. The server drops the old fields from v1.3 clients' uploads |
| Detached-HEAD upload erased the commit's branch | The branch is kept, and push warns |
| `"repos": null` when empty | `"repos": []` |

The store format is compatible: a v1.4 server reads a v1.3 directory as it is. Commits stored
before v1.4 have no upload history, so retention counts them as the oldest. v1.3 clients can
upload to a v1.4 server, with a token that allows it. v1.4 clients work with a v1.3 server too,
but get no `unreadable` count and no pins for Java and Python.

## Troubleshooting

| Message | Cause and fix |
|---|---|
| `link-server: no credentials: pass --tokens …` | Create a token file, set `PRISM_LINK_TOKEN`, or pass `--no-auth` |
| `workspace push: 401 Unauthorized: missing, unknown, revoked or expired token` | Wrong, revoked or expired token; check `token list` |
| `workspace push: 403 …: token "ci-app" may not upload "…"` | The repository name doesn't match the token's `--upload`; check `--repo` and the token |
| `workspace push: 400 …: bundle format 2 is newer than this server accepts` | A v2.1+ client against an older server: upgrade the server |
| `workspace push: the link server did not take this repository's prism-services.yaml` | The operator has not named this repository with `--service-map` |
| `workspace push: 413 …` or `the link server's upload limit is lower than this repository needs` | Push with v2.20 or later, which folds heavily used symbols; else raise `--max-bundle-mb` on the server |
| `workspace push: Java was indexed without its library classpath (…)` | The build tool could not resolve the dependencies. The reason is in the brackets; see [Maven builds that need arguments or credentials](SETUP.md#maven-builds-that-need-arguments-or-credentials) |
| `workspace push: the Java library classpath resolved, but some of the code does not compile here (…)` | Usually sources the build generates: build the project, then `prism index --force` |
| `workspace push: the tree has uncommitted changes …` | Commit, or push from a clean CI checkout |
| `workspace push: HEAD is detached, so no branch is recorded …` | Add `--ref main` in CI |
| `server … NOT REACHED (503 Service Unavailable: the access check did not answer; nothing was read)` | The server could not get an answer from its `--authz-url` endpoint. Check that endpoint and `prism_link_access_checks_total{result="failed"}` |
| `… NOT READABLE with this token, not searched` in an answer | Your read token doesn't cover those repositories; ask for a wider one if you need them |
| `server … NOT REACHED (… x509: certificate signed by unknown authority)` | Set `PRISM_LINK_CA` to your CA's PEM |
| `server … NOT REACHED (… tls: certificate required)` | The server requires mTLS: set `PRISM_LINK_CLIENT_CERT` and `PRISM_LINK_CLIENT_KEY` |
| `S3 bucket …: S3 403 …: AccessDenied` at start | Credentials or bucket policy (see the permissions above) |
| `the store ignores conditional writes …` at start | The object store does not honour `If-Match`. Use one that does, or run one replica with `--single-replica` |
| Uploads through one replica missing from another | Within `--refresh`, expected. Longer: check that both use the same `--s3` URL and the logs for `catalog refresh failed` |
| `check` reports `branch main points at missing commit` | A bundle was deleted outside Prism; re-run the consumer's CI or delete the branch's commit with `delete --sha` |
| A consumer appears twice | Uploaded under two `--repo` names; delete one with `delete --repo` |

## What was tested

On 2026-11-27, on macOS:

- **Unit and integration tests** (`go test ./internal/linkserver/ ./internal/cli/`), each checked to
  fail with its feature disabled:
  - token scopes for upload, read and admin, including the `unreadable` count;
  - revocation and expiry without a restart; no secret in the token file or audit log;
  - one audit line per request; 429 with `Retry-After`; metrics and health;
  - format versions (v1.3 bundles accepted, newer refused); upload size limit;
  - retention keeping branches and the newest; delete, check, backup and restore;
  - mTLS refusing a client without a certificate and admitting Prism's client configured through
    `PRISM_LINK_CA` / `PRISM_LINK_CLIENT_*`;
  - Signature V4 against the example in AWS's documentation;
  - the storage contract (conditional get, create-only, compare-and-swap, list, delete) and two
    stores with 20 concurrent uploads losing no branch, on the filesystem, two S3-compatible
    servers (VersityGW, SeaweedFS), Azurite (Azure Blob Storage, with Shared Key signing checked
    by the emulator) and fake-gcs-server (Google Cloud Storage);
  - each cloud credential flow against a local stand-in for its token service: AKS workload
    identity, managed identity, SAS, GCS service-account JWT (signature verified), the GCS
    metadata server, and AWS web identity (STS);
  - the operator subcommands through the real CLI.
- **Languages end to end:** Go, Java (Maven), TypeScript (npm `file:` dependency) and Python
  consumers pushing to a server, and the library's `change-impact` listing their sites with pins
  (`[import-scoped]` for Python).
- **The earlier v1.3.5 checks:** branch selection, local links not repeated, `verify`, `test-plan`
  and `lookup`, the `NOT REACHED` cases, `--addr` limiting to loopback.
- **Load:** the table above, on the filesystem and on two replicas sharing an S3 bucket.
- **Every backend through the container image** (`deploy/compose/run-backends.sh`, 55 checks,
  all passing). Each backend ran as two replicas on one store: VersityGW and SeaweedFS (S3),
  Azurite (Azure Blob Storage) and fake-gcs-server (Google Cloud Storage). The checks covered:
  - uploads with a scoped CI token, 403 for another repository, and `NOT READABLE` for a token
    without read rights;
  - one replica answering the other's upload, and revocation on both replicas within seconds;
  - retention at `--keep 2`, followed by `check`;
  - the audit log (no secrets), metrics, and backup and restore into a directory.

  LocalStack 3.8 ignores conditional writes. The server refused to start on it, and started with
  a warning under `--single-replica`.
- **The compose stack** (`deploy/compose/run-e2e.sh`, 44 checks, all passing): two replicas on S3
  behind a TLS proxy, adding TLS, mTLS, rate limits and the forwarded client address.
- **The Helm chart:** linted and rendered for the filesystem, S3, Azure and GCS, including the
  refusals for invalid settings.
- **Single-repository answers are unchanged from v1.3.5:** all 57 Prism commands recorded in the
  10-task benchmark's transcripts gave identical output from both versions, with identical
  steering files.

Not tested: the real cloud services (AWS S3, Azure Storage, Google Cloud Storage) and their real
token services; each protocol was tested against emulators or other implementations and local
stand-ins. A Kubernetes cluster was not tested either: the chart was linted, rendered and
schema-checked for every storage mode, not installed.
