# Cross-repository boundaries at enterprise scale (plan, 2026-12-24)

Status: M0 to M8 are released (v2.16.0 to v2.19.0); each has its own status section below. The text
above those sections is the plan as it was written. Decisions marked **Open** are Topo's.

## The ask

An enterprise wants one Prism deployment for about 3,000 developers and 20,000 repositories on
GitLab SaaS, with the server side on Azure. Agents run on laptops and in server containers. They
want context from other repositories while coding, and while writing designs and requirements.
Languages: Java, .NET, Node, mainframe (COBOL, JCL), Go, Rust and Python, with the common
frameworks of each.

## Principles

1. **The checkout is the index.** An agent always works in a checked-out, locally indexed
   repository. That path does not change.
2. **The server holds boundaries, not repositories.** It stores what crosses a repository's edge:
   symbols, HTTP routes, gRPC methods, topics, tables, and the contract at each. No bodies, no
   full graph. Memory grows with boundary sites, not repository size.
3. **Nothing changes on a laptop with no `workspace_server`.** Same index, same answers, same
   speed. This is a release gate, not an intention (see [Impact](#impact-on-laptop-coding)).
4. **A link is shown only when the target is known.** A call whose target service cannot be
   resolved is counted in the scope line. It is not shown as a link.

## What exists today

| Piece | State |
|---|---|
| Link server | Symbol keys for Go, Java, TypeScript/JavaScript, Python, Kotlin, Rust, PHP. Tokens, audit, replicas, Azure Blob. Load-tested at 1,000 synthetic repositories |
| Link server memory | Every query loads every readable repository's bundle (`Store.current`, `internal/linkserver/store.go:634`). About 5x stored bundle size in memory |
| Token patterns | `*` does not cross `/`, so `gitlab.com/acme/*` misses GitLab subgroups (`matchAny`, `internal/linkserver/auth.go:31`) |
| HTTP, gRPC, topics, tables | Not keyed anywhere. Grove recognises Spring, JAX-RS, Micronaut and ASP.NET entry-point annotations, but only as dead-code roots (`../grove/internal/graph/deadcode.go`) |
| C# | In-repository graph scored 0.971 / 0.977 against Roslyn. Cross-repository references are not uploaded: the fixture found one site in three |
| COBOL, JCL | Indexed in-repository with a regression-tested graph. Accuracy is not scored. No cross-repository keys |
| Backlog MKT-04 (route and entry-point edges) | Parked on 2026-11-28: 0 of 29 missed sites in the rename benchmark were behind a route. That evidence is about laptop renames, not about design across services |

## Design in brief

- **Boundary keys.** New key kinds beside symbol keys: `http:<service>#<METHOD> <path template>`,
  `grpc:<package.Service>#<Method>`, `topic:<broker>#<name>`, `table:<database>#<table>`. The
  serving side is a declaration; the calling side is a site. The link server matches them exactly
  as it matches symbol keys today.
- **Contracts.** For a route or method: request and response types with their fields, or the
  OpenAPI or protobuf schema. For a topic: the payload type. Fields and signatures only.
- **Reachability summaries.** At push time the full local graph exists. For each served boundary,
  record which outgoing boundary sites it reaches, and which tests reach each site. The server
  chains summaries to answer multi-hop questions without any full index.
- **Shared key index on the server.** One index from key to (repository, commit, sites). Queries
  load only the repositories with hits.
- **Access webhook.** An optional `--authz-url`. The host platform decides which repositories a
  caller may read. Failure means deny.
- **Bundle format 3.** Servers keep accepting formats 0 to 2.

### Where extraction runs (the decision that protects the laptop)

**Recommended:** boundary extraction is a separate pass over the existing index and source. It
runs in `prism workspace push` (CI), and on demand for the one symbol asked about when a
`workspace_server` is configured. It is **not** part of `prism index`.

The alternative, extracting during indexing as the engineer's brief proposes, would add time and
size to every laptop index and force a re-index on upgrade, for users who have no server.

To confirm in phase 0: that the index already holds what the pass needs (resolved callees,
annotation text, constant values) for Java and one other language.

## Impact on laptop coding

| Area | Impact | How it is held |
|---|---|---|
| `prism index` time, memory, size | None. Extraction is not on the index path | Timing and index-determinism checks in the engine regression suite |
| `grove.db` format | No change. No forced re-index | Same |
| Answers with no `workspace_server` | Byte-identical | Free replay of recorded benchmark commands, old version against candidate, as done for v1.4.0 (57 commands) |
| Answers with a server configured | `change-impact` on a route handler, gRPC method or consumer gains the resolved callers in other repositories | Changes what agents see, so it needs the paid A/B benchmark before release |
| Query latency with a server | Boundary keys go in the request `change-impact` already makes. No extra round trip | Measured in the pilot |
| Answer size | Multi-hop chains can be long, so they are not in `change-impact`. They are a separate request used for design | Token count per answer tracked in the A/B |
| Agent tool menu and steering text | No new MCP operation and no steering change. One CLI command for design queries | Steering files compared in the replay |
| Wording | No per-line confidence labels and no "N of M" in coding answers; unresolved calls are a count in the scope line | Existing agent-facing wording rule |
| Engine risk | Phases 1 to 4 add code beside the engine, not inside the resolver. Phase 5 (.NET shared-library references) does touch it | `go test ./...` and `ci_invariants.py` green before any tag |
| Binary | No SDKs, no new listeners | Review |

Net effect for a laptop user: nothing without a server. With a server, more complete impact
answers for code that serves or calls another service.

## Phases

Each phase is released on its own only when its gate passes. Sizes are relative, not estimates.

| # | What | Touches | Laptop impact | Gate |
|---|---|---|---|---|
| 0 | **Measure, build nothing.** Pilot set of 50 to 100 related repositories. Record bundle sizes, CI index time, how services find each other (gateway, registry, config), share of calls through generated clients. Confirm the extraction pass is feasible off the index | Nothing | None | Numbers reviewed; go or no-go per later phase |
| 1 | **Server scale.** Shared key index, access webhook, subgroup token patterns, load test at 20,000 repositories | Prism link server only | None | Answers from the index match a full scan; memory and latency at 20,000 published |
| 2 | **HTTP and gRPC, with contracts.** Java (Spring, JAX-RS, Feign, RestTemplate, WebClient) first, then Node (Express, Nest, fetch, axios) and ASP.NET routes. OpenAPI and protobuf files as authoritative declarations | Push-time pass, bundle format 3, server, `change-impact` | Only with a server | Fixtures per framework; link precision measured on the pilot set; replay identical without a server; A/B |
| 3 | **Reachability summaries and multi-hop.** Separate design query, capped in depth and fan-out | Push-time pass, server, one CLI command | None on coding answers | Three-hop fixture; summary size per repository published |
| 4 | **Messaging, then tables.** Kafka, JMS, IBM MQ, cloud buses. Tables from ORM mappings, migrations and embedded SQL. Go, Rust and Python frameworks. COBOL: MQ calls, CICS programs, DB2 `EXEC SQL` | Same as 2 | Only with a server | Same as 2, per kind |
| 5 | **Only if measured.** .NET shared-library references (needs a resolver Prism lacks). A cache of indexes for fresh containers | Grove engine | Possible | Decided from pilot numbers |

Order notes:
- Phase 1 comes first because it is server-only, small, and needed whatever else is built.
- ASP.NET routes do not need the missing C# resolver: route attributes are in the repository.
  Shared .NET libraries across repositories do, and stay unsupported until phase 5.
- For a mainframe estate, MQ queues and DB2 tables are the links to the Java side. If the pilot
  shows that, phase 4 moves ahead of phase 3.

## Milestones (approved 2026-12-24)

Every milestone must pass: `go test ./...` and `ci_invariants.py` green; laptop answers with no
server byte-identical to v2.15.3 on the recorded commands; binary size reported, total growth
under 5% (v2.15.3 darwin-arm64: 54 MB).

- **M0. Baseline, no feature code.** Replay baseline and binary size on v2.15.3. Confirm route
  extraction can run outside `prism index` for Java and Node. Pilot request to the enterprise.
- **M1. Server scale.** Shared key index; token patterns that cover GitLab subgroups; load test at
  20,000 repositories. Done when index answers match a full scan and memory and latency are
  published.
- **M2. Access webhook.** `--authz-url`, deny on failure. **Release A** (server-only).
- **M3. HTTP links for Java.** Boundary keys, bundle format 3; Spring, JAX-RS, OpenAPI; Feign,
  RestTemplate, WebClient; target resolution; resolved callers in `change-impact`. Done when link
  precision is measured on the pilot set.
- **M4. gRPC, Node, ASP.NET, contracts.** Paid A/B. **Release B.**
- **M5. Multi-hop for design.** Push-time reachability summaries; a separate capped design query.
  **Release C.**
- **M6. Messaging and remaining frameworks.** Kafka, JMS, IBM MQ, cloud buses; Go, Rust, Python.
- **M7. Tables and mainframe.** ORM, migrations, embedded SQL; COBOL through MQ, CICS, DB2 with a
  ground truth. Paid A/B. **Release D.**
- **M8. Decide from pilot numbers.** .NET shared-library references; an index cache.

Staged releases are deliberate here: the pilot needs Release A deployed before later milestones
can be measured. If the pilot shows MQ and DB2 connect the mainframe to Java, M7's mainframe part
moves ahead of M5.

## M0 findings (2026-12-24)

Checked on two small fixtures indexed with v2.15.3. Route extraction can run outside `prism index`:
the index already holds what the pass needs.

| Case | What the index holds today | Still needed |
|---|---|---|
| Spring controller | Each class's and method's annotations as written: `RequestMapping("/api/orders")`, `GetMapping(BY_ID)`, `PostMapping(path = "/bulk", ...)` | Join class and method paths; resolve a constant such as `BY_ID` from the class text |
| Feign client | `FeignClient(name = "accounts", url = "${accounts.url}")` on the interface, `GetMapping("/accounts/{id}")` on each method | Nothing new: the target service is named |
| Express routes | Compiler-resolved references `npm:express#Router.get`, `Router.post`, `Router.use` with file, line and the source line (`router.get("/orders/:id", ...)`) | Read the path literal; join mount prefixes from `use` |
| Global `fetch(...)` | Nothing: it is not a package reference | A source scan of call sites, and target resolution for `${ACCOUNTS_URL}/...` |
| RestTemplate | Compiler-resolved references `jvm:org.springframework.web.client#RestTemplate.getForObject`, `.postForObject`, with file, line and the source line | Read the URL argument: a literal, or a constant such as `ACCOUNTS` from the class text |
| WebClient | `WebClient.create` with its source line (`WebClient.create("http://billing")`), and `WebClient.UriSpec.uri` with its line (`.uri("/invoices/{id}", id)`) | Join the base URL of the client with the path of the call |

The RestTemplate and WebClient rows are from a second fixture built against Spring 7.1 jars, so
the Java compiler pass ran. A Node project without TypeScript installed gets no compiler pass and
records no references: Node extraction (M4) needs a source scan for that case.

Baselines on v2.15.3: binary 54 MB (darwin-arm64, release flags).

Replay harness: `scripts/laptop-replay.sh <baseline> <candidate>` runs the commands in
`scripts/laptop-replay.commands` on the same checkouts with both binaries and compares what they
print, byte for byte. The checkouts are the pinned ones `ci_invariants.py` fetches (Go, Java,
TypeScript, Python). It is the gate for "laptop answers do not change" from M3 on.

Pilot request for the enterprise: [cross-repo-pilot-request.md](cross-repo-pilot-request.md).

## M1 status (2026-12-24, branch `link-server-scale`)

Built: the key index, ranged reads from the store, `--cache-mb`, `**` token patterns, a change log
so replicas re-read only changed repositories, parallel start, and the filesystem store listing
one directory instead of the whole store. Defects found on the way and fixed: a commit uploaded
again with other content was never seen by other replicas; every upload to a filesystem store
walked every repository's directory; the S3, Azure and GCS clients kept only two connections
open, so parallel reads reconnected each time.

How a query is answered now. The server keeps in memory only which repositories mention which
key. Beside each bundle it stores a keyed object: the same content with everything about one key
in one byte range. For each repository in an answer the server reads that range from the store
(folder, S3, Azure Blob or GCS) with a ranged read. Bundles live only in the store; the server
needs no disk of its own. Another branch of a repository, and queries naming up to 64 of a
repository's keys, are read the same way. A lost or damaged keyed object falls back to the bundle
and is rewritten at the next start.

Load test on one laptop (15 cores, folder store on local disk, 32 clients, 10,000 queries, the
same workload in every row: a symbol is used by about 50 repositories):

| Run | Repositories | Stored | Heap | Consumers p50 / p99 | Queries/s |
|---|---|---|---|---|---|
| v2.15.3 | 5,000 | 1.02 GB | 4.16 GB | 11.5 / 56.8 ms | 2,300 |
| Branch | 5,000 | 1.02 GB | 0.56 GB | 10.2 / 26.2 ms | 3,100 |
| Branch | 20,000 | 4.07 GB | 1.7 GB | 10.5 / 26.0 ms | 3,000 |

v2.15.3 was not run at 20,000: it holds every bundle in memory, about 17 GB there, on a 24 GB
machine. The 20,000 row is a restarted server: indexed 5 s after start, RSS 1.8 GB. Upload: 80
repositories/s (50 on v2.15.3 at 5,000). Store size: 10 GB for 4.07 GB of bundles.

Modelled object store: the same server with every storage request delayed by 20 ms
(`loadtest -store-dir DIR -store-delay 20ms`), 20,000 repositories:

| Clients | Consumers p50 / p99 | Storage requests per query | Start |
|---|---|---|---|
| 4 | 67 / 91 ms | 54 | 15 s |
| 32 | 172 / 275 ms | 54 | 15 s |

An answer costs one storage request per repository in it, 32 at a time, so about one round trip
per 32 repositories. A start costs two requests per repository, 64 at a time, and reads 1.3 GB.

Checks: `go test ./...` green with `GOWORK=off`; link server tests green with the race detector,
including answers compared with a full scan after every kind of change; the storage contract with
ranged reads passes on versitygw and SeaweedFS (S3), Azurite and fake-gcs-server;
`deploy/compose/run-backends.sh` passes on all backends; `ci_invariants.py` holds on a fresh
corpus (the decoy check needs an injector and was skipped); `scripts/laptop-replay.sh` against
v2.15.3: 37 answers on five checkouts (Go, Java, TypeScript, Python) byte-identical; binary +99 KB
(0.18%) with release flags.

Found by the replay, not caused by this work: the "did you mean" list of a failed `change-impact`
differed from run to run in v2.15.3 (Grove picked suggestions in map order). Fixed in Grove on
branch `fix/did-you-mean-order`; it reaches Prism with the next Grove release.

**Not measured:** a real object store. The delay model has no bandwidth limit, no throttling and
no slow outliers. Measure on Azure Blob in the pilot before quoting a figure for it.

## M2 status (2026-12-24, branch `link-server-scale`)

Built: `--authz-url`. The server sends a caller's credential to the platform's endpoint; the
endpoint answers with a subject and repository patterns for read and upload. Answers are used for
`--authz-ttl` (default 60 s), one check per credential at a time. Tokens from `--tokens` are
checked locally first and never sent. The contract is in `docs/LINK_SERVER.md`, "Access decided by
your platform".

Deny on failure, as planned: no answer in 5 s, another status, a body that is not the JSON, or no
subject gives 503 and reads nothing. An expired answer is never reused. The Prism client then
prints the server as `NOT REACHED` with the reason and does not claim completeness.

Checks: unit tests for allow, deny, each kind of failure, TTL and its shortening, precedence of
tokens, 40 concurrent callers asking once, and no credential in the audit log; each TTL test fails
when expired answers are reused. One run with the built binary, a small endpoint and the real
client. A list of 3,000 exact names plus patterns filters 20,000 repositories in under 0.5 s in
the test (it is a map lookup per repository). Helm chart: `auth.authz.*`.

Gates after M2: `go test ./...` green; `run-backends.sh` 51 of 51; replay against v2.15.3 37 of 37
identical; binary +116 KB (0.20%) over main. `ci_invariants.py` was run on the M1 build; M2
changes only `internal/linkserver` and the `link-server` command.

Not built: an endpoint for GitLab. What "may read" means is the platform's decision; the guide
names the GitLab API calls an endpoint would make.

## M3 status (2026-12-24, branch `link-server-scale`): first slice

Built: `internal/boundary`, bundle format 3, upload and server answers by boundary key.

- Extracted for Java: Spring MVC/WebFlux and JAX-RS routes; Feign, Spring HTTP interface,
  RestTemplate, WebClient and RestClient calls. Class prefixes are joined and constants of the same
  file resolved. Each call carries what names the other side in the code (`target`).
- A served route is a declaration under `http:GET /path/{}`; a call is a reference to it. So the
  existing `consumers` and `define` endpoints, the key index and ranged reads serve them with no
  new server code.
- Runs in `workspace push` and `export` only. An export of guava (77,000 declarations) takes 5.46 s
  with and without it. A server before format 3 gets the bundle in format 2.
- Checked on unit fixtures per framework, on two small services indexed for real (one serves, one
  calls; the server answers both directions), and on a fixture built against Spring 7.1 jars.
  Replay against v2.15.3: 37 of 37 identical. Binary +165 KB (0.29%) over main.

Second slice, the laptop side:
- `change-impact` on a Java method that serves a route asks the server who calls it and lists the
  calls under their own heading, labelled as matched by method and path. They are not counted as
  resolved sites and stay out of the completeness claim.
- The answer names any other uploaded repository that serves the same method and path, says how
  many uploads carry no HTTP calls, and says "not searched" for a server older than format 3.
- Nothing changes without a link server, or for a method that serves no route. Replay against
  v2.15.3: 37 of 37 identical. Engine invariants held. Binary +182 KB (0.32%) over main.

Third slice, service names. Checked first on two public Spring projects, each split into one
repository per service where needed:

| Project | Routes in the code / extracted | Client calls in the code / extracted | Calls linked to the right handler |
|---|---|---|---|
| spring-petclinic-microservices (17339b5) | 15 annotations, 16 keys / 16 | 6 / 6 | 6 of 6 by method and path |
| piggymetrics (6bb2cf9) | 11 / 11 | 4 (1 to an outside API) / 4 | 0 of 3 by method and path |

The misses in the second were all one cause: each service runs under a context path
(`/statistics`, `/accounts`, `/uaa`) set in a config module, so the caller writes
`/statistics/{name}` and the handler `/{name}`. One functional route (`RouterFunctions.route`) in
the first is not found, as documented.

So each module's `spring.application.name` is now recorded (`httpsvc:<name>`), a call that names a
service is recorded under that name too, and a route is written under the context path when the
module's own files set it. A call that names the service matches its route at the end of the
called path. After that: 3 of 3 linked in piggymetrics, and across its 11 handlers no call is
attached to a handler it does not reach. This is two small public projects, not a precision figure
for enterprise code; the pilot set is still needed for that.

Gates at this point: full suite green, replay against v2.15.3 37 of 37 identical, engine
invariants held, binary +215 KB (0.38%) over main.

Fourth slice, OpenAPI. An API-first service has no mapping annotation in its source: the
annotated interface is generated at build time. Its tracked OpenAPI or Swagger documents are now
read (YAML and JSON), and an operation is recorded as served when exactly one method of a
controller, or of a class implementing a generated `Api` or `ApiDelegate` interface, has the
operation's name. A document whose operations have no handler is taken as an API the repository
calls and reported as one gap. Checked on unit fixtures and end to end through a link server;
neither public project has such a document, so this is not checked on real code. The same
gates hold: suite green, replay 37 of 37, invariants held, binary +248 KB (0.44%) over main.

Not built yet, in M3:
- **Generated clients.** A call made through a client generated from an OpenAPI document is not
  recorded: the generated class is not in the source.
- **Gateway routes.** A call that names a gateway and a path the gateway rewrites
  (`/api/customer/owners` to `customers-service` `/owners`) is not linked. Spring Cloud Gateway
  route configuration says how; it is not read yet.
- **The other direction.** A client method does not yet show who serves the route it calls.
- **Linked checkouts** are not searched for HTTP calls; only uploads are.
- **Targets that are not names.** A host or a `${property}` is recorded, not resolved; such a
  call matches by method and path only.
- **Precision and recall.** Nothing is measured on real services. That needs the pilot set.

## M4 status (2026-12-24, released as v2.17.0 on 2026-12-25): gRPC

Bundle format 4 adds gRPC methods, under `grpc:<Service>/<Method>`. The extractor is
`internal/boundary/grpc.go`. It reads the contract (`.proto`, or generated code that is checked
in), then handlers and client calls in Go, Java, C#, Python and Node. `change-impact` on a handler
in any of those languages lists the uploaded callers, in any of them. A repository with no
contract is still read where its code names the service (a stub, a base class, an embedded
`Unimplemented…Server`, a compiler reference to a generated Go client).

Format handling is now per kind: a server that accepts format 3 is sent HTTP boundaries without
the gRPC ones, and a `consumers` answer counts as "without" only the uploads older than the format
the asked key needs.

Checked on two public projects, each uploaded as one repository and compared with its source:

| Project | rpcs with a handler found | Client calls found | Wrong |
|---|---|---|---|
| microservices-demo (097f332): Go, C#, Java, Node, Python | 15 of 15 (in 9 services) | all 19 Go call sites; each of the three calling services calls exactly the services its source does | none seen |
| eShop (f75cb1d): C# | 3 of 3 | 6 of 6 (two clients, three forms: alias, constructor parameter, a method that returns the client) | none: 20 calls to same-named wrapper methods are not recorded |

These are single repositories, so they check extraction, not linking across repositories.
Linking is checked end to end through a link server on fixtures: a Go handler, with callers in
Java (contract in the repository), Python and Go (no contract), and a Python caller of another
package's service of the same name, which is not listed.

Not built yet, for gRPC:
- **The other direction.** A client call does not show who serves it.
- **Go servers with no contract and no embedded base.** Older grpc-go code whose generated
  package is a library.
- **Node clients with no contract in the repository**, dynamic stubs, reflection clients,
  gRPC-Web and REST gateways.
- **A changed `.proto`.** Asking about an rpc in the contract itself, not its handler.

Second slice, ASP.NET (`internal/boundary/dotnet.go`). Served routes are read from controllers
(attribute routes, and `/Controller/Action` where there is none) and from minimal APIs with their
route groups. Calls are read from `HttpClient` and Refit, with the path taken from a literal, an
interpolated string, or a variable or field of the same file. C# has no annotations in the index,
so this reads the source text.

Two decisions that reach past .NET:
- **Keys are lower case.** ASP.NET matches routes without regard to case (`/api/Orders/` called,
  `api/orders` served, in the project below). A caller cannot know what serves the other side, so
  every HTTP key is folded. v2.16.0 uploads with a capital letter in a path match again once
  re-uploaded.
- **A .NET service is named after its project**, `Catalog.API` as `catalog-api`. That is a
  convention, not something the code states. It held for all four services of the project below.

Checked on eShop (f75cb1d), one repository:

| | In the source | Found |
|---|---|---|
| Minimal API routes | 30 | 30 |
| Controller actions with a verb attribute | 14 | 14 |
| Application `HttpClient` calls with a written path | 15 | 15, each to the right handler, each naming the right service |
| Calls whose URL is a parameter or built by a helper | 9 | 0, reported as gaps |
| Test calls | 23 | 23; 20 reach a handler, 3 are to a test server or a literal id |

Also fixed here: a site is marked `[test]` for `tests/…` at the repository root, for
`…Tests/` directories and for `…Tests.cs` and `…Test.java` files. It was not before.

Not built yet, for .NET: actions with no attribute on a conventionally routed controller, a route
prefix from `UsePathBase` or a reverse proxy, typed clients generated by NSwag or Kiota, and
`IHttpClientFactory` named clients whose base address is set in configuration.

Third slice, Node (`internal/boundary/node.go`). Served routes are read for Express, Fastify, Koa
router, Hono and NestJS, with the prefix a router is mounted at in another file. Calls are read
for `fetch`, axios, got, ky, superagent, request, needle and Angular's `HttpClient`. The URL is
followed through variables, configuration modules and options objects, because that is how real
Node code writes it: in the first project below not one call has its URL as a literal. A package
that serves routes is named after its `package.json`.

`change-impact` on a named handler finds its route in another file by searching for the line that
names it beside a route verb; the callers graph does not have it, because a handler passed by
reference is not called.

Checked on two public projects, each one repository:

| Project | Routes in the source | Found | Client calls in the source | Found |
|---|---|---|---|---|
| Sock Shop front-end (52dee65): Express, `request` | 27 | 27 | 27 | 22, each with its service (`carts`, `catalogue`, `orders`, `user`) read from a config module; 5 reported as gaps (a URL taken from a response, or the incoming request's own path) |
| AKS store demo (1d61b20): Fastify, Vue, `fetch` | 4 | 4, one under an autoload directory prefix | 22 | 18; 4 reported as gaps (a URL passed in as a parameter) |

In the second, the browser code calls `/api/products` and `/api/orders`, which a proxy rewrites
to `/` on two services. Those calls are recorded and do not link: reading proxy and gateway rules
is the gateway item already listed.

Not built yet, for Node: file-based routes (Next.js, Nuxt), routes built in a loop or from a
table, GraphQL and tRPC, clients generated from an OpenAPI document, and a handler written in
place, which has no name to ask about.

Fourth slice, contracts (`internal/boundary/contract.go`). A served route or rpc records what it
takes and gives: the type of the body in each direction, and the fields of those types and of the
types their fields name, one level down. It is read from the handler's signature and the classes
it names (Java, C#, NestJS), from the messages of a `.proto`, or from the schemas of an OpenAPI
document. Field names and types only.

Two questions use it:

- **From the caller's side**, `prism lookup "POST /api/orders"` (or `CartService/AddItem`) answers
  from the server: who serves it, where, and the contract field by field. This is the
  client-to-server direction M3 left open. A caller has no checkout of the service, so the server
  is the only place this can come from.
- **From the service's side**, `change-impact` on a data type lists the HTTP callers of every
  route that takes or gives it. Before, only the handler method led to them.

Checked on four public projects, each one repository:

| Project | Served routes and rpcs | With a contract | With fields |
|---|---|---|---|
| eShop (f75cb1d): ASP.NET, gRPC | 47 | 26 | 25 |
| microservices-demo (097f332): gRPC, five languages | 16 rpcs | 16 | 16 |
| PiggyMetrics: Spring | 11 | 10 | 9 |
| Spring PetClinic microservices | 16 | 16 | 13 |

The 21 eShop routes with no contract: 10 are identity-page actions that return a view and take
no data type, 9 are handlers written in place, 2 return a bare result. The one PiggyMetrics
route returns `Object`. Read by hand: the eShop `CreateOrderRequest` (10 fields), `BasketItem`
(7 fields) and `CatalogItem` (14 properties) match the source. eShop declares `CreateOrderRequest`
and `CatalogItem` twice each, in two projects; the one beside the handler is the one recorded.
Contracts add 3.2% to the eShop bundle and 0.6% to the microservices-demo one.

A first version got `CatalogItem` wrong on 13 routes. It took a class with methods for a service,
skipped the entity, and recorded the fields of the other project's record of that name. It also
followed a field called `Buyer` to the class `Buyer`. Both were found by reading the answers on
eShop, not by the unit tests, and both now have a test.

Not built yet, for contracts: a handler written in place, inherited fields, a type that travels
only inside another one when asking from the service's side, gRPC messages from the service's side
(a `.proto` is not indexed), query and path parameters, and a diff of two versions of a contract.

### A/B (2026-12-25)

Topo approved a $40 cap; $6.99 was spent. Eight questions on five public systems, each split into
one repository per service (49 repositories on one link server). The reference arm is Claude Code
with every repository of the system checked out side by side. The Prism arm has the one repository
the question is asked from and the link server. Sonnet 5.5, two runs, caching off.

| | Native, all checked out | Prism, one checkout |
|---|---:|---:|
| Six questions in built scope: complete answers | 12 of 12 | 12 of 12 |
| Their task cost | $0.405 | $0.181 (0.45x) |
| Two questions outside it: complete answers | 4 of 4 | 0 of 4 |
| Wrong sites in any answer | 0 | 0 |

- The two questions outside built scope were written down before the run. One caller goes
  through an application's own HTTP wrapper with a base URL from settings. Two go through a
  gateway's route table: the agent asked for the gateway's path and nothing was recorded for it.
  Gateway routes are the next link to build.
- Prism's answers never claimed to be complete, also where they were. The text gives an agent no
  ground to: callers are "matched, not resolved by a compiler".
- Before this run an agent could not have known that `lookup` answers for a route. `prism init`
  now adds one sentence when a link server is configured. In 5 of the 12 serving-side cells the
  agent also ran that lookup on its own route.
- An upload from a Java project whose dependencies do not resolve carries no `RestTemplate` or
  `WebClient` call. The split PetClinic gateway uploaded none until its parent POM was in the local
  Maven repository. `workspace push` now says so on such an upload; it still uploads the rest.
- Limits: eight questions and two runs are indicative. Four of the five systems were used while
  this was built, so the figure is about what an agent does with the answers and what that costs.
  It is not link precision on unseen code. Results: research `harness/results/xrepo-m4-2026-12-25`
  (local).

## M5 status (2026-12-25, v2.18.0): multi-hop for design

Released as v2.18.0. It needs Grove v0.73.0 (`Reader.CallersInto`).

**What it does.** `prism workspace trace <route or rpc>` follows a request across services, down
(what it calls) and up (who calls it), from what the server holds. It needs no checkout.

**Decisions.**

- **The server stays as it is.** A push records, per repository, which routes lead to which
  outgoing calls (bundle format 5). The walk across repositories runs in the client over the two
  existing queries, `consumers` and `define`. There is no new endpoint and no graph on the server.
- **Reach is computed at push, not at index.** `boundary.Reach` runs after the extractors in
  `BuildAttributed`. `prism index` and every laptop command are unchanged: the replay is
  byte-identical to v2.15.3.
- **Format 5 adds three fields.** `Site.Reached` (the routes that lead to a call, at most 32),
  `Def.Reaches` (the calls a route leads to, at most 64) and `Def.Service` (the name the
  repository runs under, so that the client can tell a call to another service apart). A format 4
  server gets the bundle without them, and push says so.
- **"May reach", from the index's call graph.** The walk goes backwards from each outgoing call
  over every `calls` edge, whatever its source: compiler-resolved, syntax-tree, dispatch. Java
  records a call through an interface on the interface's method only, so Grove's `CallersInto`
  also returns the calls written on what a method overrides or implements.
- **A handler written in place is its registering statement.** In Express and minimal APIs many
  handlers sit in one function. A call inside one belongs to that route only.
- **Trace is a separate query.** `change-impact`, `verify` and `prism init` steering do not use
  it. An agent that edits code needs the first hop, and it already has it. Depth is 3 by default,
  6 at most, 400 routes per trace.
- **A call that names a service is not matched to another service by path.** Found on Sock Shop:
  the front end's call to `orders` matched the front end's own `POST /orders`.

**Checked on the 49-repository bed** (Sock Shop, Online Boutique, PetClinic, PiggyMetrics, eShop),
by hand, against source:

| Measure | Result |
|---|---|
| Repositories that serve or call something | 34 |
| Served routes and rpcs / outgoing calls | 136 / 87 |
| Routes that lead to a call / calls reached from a route | 23 / 36 |
| Wrong route-to-call links seen | 0 |
| Reach data in the bundles | 6,529 bytes of 4,241,852 (0.15%) |
| A trace against a local server | 0.01 to 0.06 s |

The 51 calls no route reaches were read one by one: test files, sample client scripts, a
scheduled job, start-up loaders, Blazor pages and methods a model calls as tools. None of them is
inside a served route's handler.

Traces checked: `CheckoutService/PlaceOrder` (nine rpcs in services written in Go, C#, JavaScript
and Python, matched by contract), `POST /orders`, `GET /api/gateway/owners/{ownerId}` (two
services by name), `POST /users` up through the `/uaa` prefix, `PaymentService/Charge` up two
hops.

**Gate: a three-hop fixture.** `TestWorkspaceTraceThreeServices`: web (Express, handler in place)
calls orders (Express, the call two functions away, in another file), which calls accounts
(Spring). Down and up both give the three services; a job's call belongs to no route; `--depth 1`
stops one service away.

**Not done, and why.**

- Schedulers are not followed. Queues and event buses are, from M6.
- A call made through a gateway route is matched only when the path survives the gateway: the
  gateway's own route table is not read. The M4 A/B named this as the next link worth building.
- `router.route('/x').get(handler)` chains and routes registered in a loop are not handlers
  written in place.
- Not measured with an agent. It is a design query, and the bed's chains are short: the longest is
  three services.

## M6 status (2026-12-25): gateways, Go, Python, Rust, messages

Released in v2.19.0. Bundle format 6. The server gains no endpoint and no new query.

**Order.** Gateway tables first, because the M4 A/B named them; then HTTP for Go, Python and Rust;
then queues.

**What was added.**

- **Gateway rules** (`boundary.Gateways`): Spring Cloud Gateway, Zuul, YARP, Ocelot, Kubernetes
  Ingress, Gateway API, Istio, nginx. A rule is stored under its public prefix and under the service
  it leads to, so the two existing queries answer it from either side.
- **HTTP helpers.** Both questions the A/B put outside scope needed this too: PetClinic's pages and
  eShop's mobile app call through a function of their own. A function that passes its parameter on
  as a URL is followed to its callers: one step in JavaScript and C#, three in Go, Python and Rust.
- **Go, Python, Rust** (`boundary.Scripts`): routes with their prefixes across files, and calls.
- **Messages** (`boundary.Messages`): queue and topic names, and message types on .NET buses.

**Decisions.**

- **A prefix that is not understood is a gap, never a shorter path.** Early versions read `/search`
  where the route was `/api/v1/repos/search`. A wrong path links to the wrong service.
- **A service name taken from a directory is a guess.** It can link a call and never excludes one.
- **A queue name from the environment is matched by the variable's name**, and the answer says so.
- **Messages use the served/called model.** Trace, reach and `change-impact` needed little change.

**The two A/B questions.** `change-impact` now lists 3 of 3 sites for PetClinic's `findOwner` and 2 of
2 for eShop's `CreateOrderRequest`, none wrong. It was 0 of 4 answers complete. Not rerun with an
agent.

**Routes against published API specs.** Recall is the share of the spec's operations that were read
with the right method and full path.

| Project | Framework | First run, unseen | Now |
|---|---|---:|---:|
| Focalboard | gorilla/mux | 62 of 72 | 62 of 72 |
| Shiori | net/http | 29 of 29 | 29 of 29 |
| Langflow | FastAPI | 215 of 250 | 243 of 250 |
| Polar | FastAPI | 161 of 178 | 178 of 178 |
| Qdrant | actix-web | 71 of 71 | 71 of 71 |
| **These five** | | **538 of 600 (90%)** | 583 of 600 (97%) |
| Gitea | chi, own router | used in development | 588 of 592 |
| Vikunja | echo | 148 of 172 | 148 of 172 |
| Apache Answer | gin | 7 of 205 | 200 of 205 |
| Gotify | gin | 37 of 43 | 43 of 43 |

Use the first-run column for a project nobody has looked at. Answer's first run lost every prefix to
a base path set at run time, and shows what an unseen style can still do. A spec leaves routes out,
so it cannot give precision; the routes read beyond Gitea's spec were checked, and all nine exist.

**Regression.** On the 49-repository bed no route, call or symbol of v2.18.0 was lost, 75 were
added, and bundles grew 1.5%. An upload of a large Python repository takes longer (Langflow 9 to
15 s), because there is now something to compute reach for.

**Not done.** Django REST framework routers; Beego, fasthttp and other routers not named above; a
prefix added or taken off by hand-written code (Kratos, Portainer: their routes are read without
it); proxies written in JavaScript; Envoy, Kong and API Management; IBM MQ's own classes; mediators
inside a process; routes registered in a loop. Message links were checked on three systems, not
against an answer key.

## M7 status (2026-12-25): tables and the mainframe

Released in v2.19.0. In bundle format 6.

**Decisions.**

- **A table name is weak evidence.** Unrelated systems share names, so the database is recorded
  where the code says it, two that are known to differ never match, `change-impact` lists tables only
  for a class that is mapped to one, and traces only when asked.
- **COBOL is read as text at push.** Grove does not index it. Names are followed through `VALUE`,
  `MOVE` and copybooks. A program is one unit: everything in it is reached from it.
- **IBM MQ is read on both sides**: `MQOPEN` in COBOL, IBM's classes in Java and .NET.

**Against keys made without Prism**, on public systems:

| Key | Result |
|---|---|
| CardDemo's README: transaction to program | 24 of 24 |
| CardDemo's README: batch job to program | 7 of 7 |
| Program-to-table pairs in CardDemo, GenApp and Bank of Z, by a separate reading of `EXEC SQL` | 66 of 66, nothing extra |

These systems were used while writing the reader. They are samples made to teach, and tidier than
production code. Queue names in COBOL often come from a trigger message or a file, and are then gaps:
the three request queues of CardDemo are.

**Not done.** PL/I, assembler, IMS databases, VSAM, stored procedures, the program behind a CICS or
IMS bridge queue, z/OS Connect. A MyBatis model without an annotation is not tied to its table.

**With an agent (2026-12-25).** Twelve questions on gateways, queues, tables, COBOL and a .NET
library, two runs, Sonnet 5.5. Prism had one checkout and a link server with 70 repositories, the
other arm every checkout. Both answered 24 of 24 completely with no wrong site, Prism at 0.52 times
the task cost, 0.84 times with start-up. The two questions M4 missed (0 of 4) are answered. Asked
directly before the run, Prism had failed four of the eight new questions: `lookup` did not say who
uses a table or a program, `change-impact` did not ask about COBOL, and a base path in a
configuration repository and jQuery were not read. Those were fixed first, so for these four the
result shows the fix and not how Prism does on new code.

## M8 status (2026-12-25): C# libraries and a shared index

The plan was to decide these from pilot numbers. Topo asked for them before a release, so they were
measured on public code. The pilot's numbers can still change what comes next.

**C# libraries.** An upload records each use of a type the repository does not declare, by name, and
the namespaces each file sees. C# does not compile a simple name that two visible namespaces
declare, so the two together say which type is meant. No NuGet package has to be there.

| Applications against libraries | Uses in an independent key | Found | Wrong |
|---|---:|---:|---:|
| eShop's services: its platform library, MediatR, FluentValidation (development) | 148 | 148 | 0 |
| eShopOnWeb, CleanArchitecture: six libraries, first run | 118 | 89 | 0 |
| the same, after two fixes | 118 | 118 | 0 |
| Bitwarden server, nopCommerce: AutoMapper, FluentValidation, first run | 480 | 478 | 0 |

The key counts uses of types. Members were checked by hand on a few. A call on a value whose type is
not written near it is not recorded. Bundles of .NET repositories grow: Bitwarden's server from 22 to
39 MB, nopCommerce from 8 to 19 MB.

**A shared index.** `prism index --save` and `--load`, and `PRISM_INDEX_CACHE`. The link server does not
hold it: an index has every signature of a repository, and the server's promise is boundaries. The
address comes from the environment, never from the repository, which could otherwise collect tokens.
An index loaded into a later commit was compared with one built from nothing on Prism (Go),
jackson-core (Java) and TypeORM (TypeScript): 189,444 edges and 47,401 symbols, no difference. Time
for a first index: Gitea 24 s to 0.8 s. For small repositories, or a far older index, it saves little:
jackson-core took 11.0 s loaded and 10.4 s from nothing.

## Not in scope

- Hosting source code or full indexes on the server, and server-side full-graph queries.
- Text search across all repositories.
- AI-written summaries of repositories.
- Tickets, requirements and design documents. The enterprise's platform supplies those; Prism
  supplies what the code does and who is affected.

## Risks

- **Target resolution.** A call to `${ACCOUNTS_URL}/accounts/{id}` links only when Prism knows
  what `ACCOUNTS_URL` is. Expect many unresolved calls at first. A declared base-URL map per
  organisation is the dependable fallback. *Built for v2.21: addresses are read from deployment
  files, also in another repository, and `prism-services.yaml` is the map.*
- **Multi-hop precision.** In-repository reachability over-approximates through dependency
  injection and dynamic dispatch. A three-hop chain is a lead, not a proof, and such answers must
  not claim completeness.
- **Breadth.** Seven language families times their frameworks is a long tail. Each extractor is
  small, but each needs fixtures and a measured precision.
- **COBOL accuracy** is not scored today. Boundary links from it need a ground truth first.
- **20,000 CI jobs.** Every repository needs a build that resolves dependencies before
  `prism index`. That roll-out is the enterprise's work and is likely the slowest part.

## Not verified

- Real Azure Blob Storage and a real AKS install (tested against emulators and rendered charts).
- Whether design agents given boundary and summary data pick the right repositories. The pilot
  must measure this before phase 3.
- Whether a design or requirements task benefits at all. Every Prism benchmark so far is a coding
  task.

## Open decisions

1. ~~Who builds it.~~ **Decided 2026-12-24 (Topo): we build it**, all phases. The engineers'
   briefs are input, not contributions.
2. **Extraction off the index path**, as recommended above.
3. **Un-park MKT-04** for this use. The parking evidence was about laptop renames.
4. **A/B spend** for phases 2 and 4, which change agent-visible answers.
