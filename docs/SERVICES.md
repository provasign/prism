[Prism](../README.md) / Calls between services

# Follow a request across services

[Ask](#ask) · [What is found](#what-is-found) · [How a call is matched](#how-a-call-is-matched) · [Addresses kept in settings](#addresses-kept-in-settings) · [Service map](#service-map) · [Limits](#limits)

One service serves a route and another calls it. They share no symbol, so no compiler connects them.
Prism reads both sides from the code when each repository's CI uploads to a
[link server](LINK_SERVER.md), and matches them when you ask.

It does this for HTTP routes, gRPC methods, queues and topics, shared tables, C# libraries and
mainframe programs. All of it needs a link server. Without one these questions are not asked and
every other answer stays the same.

## Ask

| You want to know | Command |
|---|---|
| Who calls the route or rpc this method serves | `prism change-impact AccountController.get` |
| Who is affected when a request or response type changes | `prism change-impact OrderRequest` |
| Who receives or sends this message | `prism change-impact` on the method or the message type |
| Who serves a route, and what it takes and gives | `prism lookup "POST /api/orders"` |
| Who serves an rpc | `prism lookup CartService/AddItem` |
| Who uses a table, queue, program or transaction | `prism lookup "table orders"`, `"topic orders"`, `"message OrderPaid"`, `"program PAYUPD"`, `"transaction PAY1"` |
| Everything a request touches, service by service | `prism workspace trace "GET /checkout/{id}"` |

Set `workspace_server:` in `prism.yaml` and a read token first
([Asking the server](LINK_SERVER.md#asking-the-server)). Run `prism init` again afterwards, so that
your agent's instructions say how to ask about routes.

### Who calls this route

```text
$ prism change-impact AccountController.get --format text
consumers in other repositories:
// HTTP callers of GET /api/accounts/{accountId} (served by AccountController.get), matched by service name or by method and path, not resolved by a compiler:
// repo gitlab.example.com/pay/orders@1fbf4785 (main)  from the server, not checked out  uploaded 2026-12-24
  gitlab.example.com/pay/orders:src/main/java/…/AccountsClient.java:5: @GetMapping("/accounts/{id}")  [in AccountsClient.account]  [HTTP call, feign, to accounts, this service]
```

- Ask about the method, not the controller class: a class does not list its routes.
- A JavaScript handler written in place (`app.get("/x", (req, res) => …)`) has no name. Ask about the
  function that declares the route.
- A type lists the routes that take or give it. A type used only inside another one is not followed:
  ask about the outer type. For a gRPC message, ask about the handler.
- These calls are matched, not compiler-resolved, so `safeToClaimComplete` does not cover them. The
  scope line says so.

### What a route takes and gives

```text
$ prism lookup "POST /api/orders" --format text
// POST /api/orders is served by gitlab.example.com/shop/orders@eaa41cac (not checked out here) at src/main/java/com/acme/orders/OrderController.java:6, handler OrderController.create [spring-mvc]: `@PostMapping`
  takes OrderRequest, gives Order
  OrderRequest { String customerId; List<OrderLine> lines }
  Order { long id; String status }
  OrderLine { String sku; int quantity }
```

A path variable may have any name or form: `{id}`, `:orderId`. A gateway's public path is answered
with the rule, the service and the route it leads to. Every repository that serves the route is
listed, because a path alone does not say which service is meant.

### Follow a request

```text
$ prism workspace trace "GET /checkout/{id}" --down
GET /checkout/:id  served by gitlab.example.com/shop/web@d7303652  src/server.js:5
  calls:
    -> GET /api/orders/:id  called at gitlab.example.com/shop/web:src/server.js:6  [service orders]
       served by gitlab.example.com/shop/orders@eeabdd94  src/app.js:5
       -> GET /api/accounts/{accountId}  called at gitlab.example.com/shop/orders:src/accounts.js:4  [service accounts]
          served by gitlab.example.com/shop/accounts@1100cfa9  AccountController.get  src/main/java/…/AccountController.java:6
```

| Option | Meaning |
|---|---|
| `--down`, `--up` | Only what the route calls, or only who calls it. Both by default |
| `--depth <n>` | How many services away: 3 by default, 6 at most |
| `--tables` | Also the tables each route uses |
| `--format json` | The same tree as data |

It needs no checkout, only `workspace_server` (or `--server`) and a read token. It reads what was
uploaded, also for the repository you are in, so push first if your change is not uploaded.

Inside one repository a route leads to a call when its handler reaches that call in the call graph.
That means *may* reach. Work handed to a scheduler is not followed.

When a trace stops, the line says why:

| Line | Meaning |
|---|---|
| `no uploaded repository serves it` | The service is not uploaded, its framework is not read, or its path is not written in its code. The host and the setting it came from follow when they are known |
| `<setting> leads to different places: …` | The setting has several addresses, and they are not one service |
| `outside the organisation: <host>, as <file> says` | The [service map](#service-map) lists the host as external |
| `no route recorded for <repo> leads to it` | A job, a start-up hook, a test or a page makes the call, or the call graph does not connect a handler to it |
| `(shown above)` | The route is already in this trace |
| `and <n> more calls, not recorded: …` | An upload keeps the first 256 calls of a route, and the first 256 routes that lead to a call. Before v2.28 it kept 64 and 32 and did not say so: upload the repository again |
| `calls: none recorded`, `called by: none recorded` | Nothing uploaded says otherwise. That is not proof |
| `uploaded before this was recorded, so not followed through: <repos>` | Upload those repositories again with a current Prism |
| `not known: the link server did not answer` | The answer is incomplete, and the exit code is 1 |

## What is found

Routes and calls are read from source when `prism workspace push` runs, never by `prism index`. What
was seen and not understood is uploaded as a gap, with its file, line and reason, and so is a file too
long to read. Routes, consumers
and tables that only tests declare are left out. Calls made by tests are kept and marked `[test]`.
A route or a call in a comment, a docstring or a string is none.
A link in the repository to a file outside it, or to a file git does not track, is not followed. That is
a gap too.

### HTTP

| Language | Served routes | Calls |
|---|---|---|
| Java | Spring MVC and WebFlux annotations, JAX-RS, servlets (`web.xml`, `@WebServlet`), Struts 1 and 2, and annotations inherited from an interface in a library | Feign, Spring HTTP interfaces, `RestTemplate`, `WebClient`, `RestClient`, `HttpURLConnection`, `java.net.http`, Apache HttpClient, OkHttp, the JAX-RS client |
| C# | ASP.NET controllers with route attributes, minimal APIs (`MapGet`, `MapGroup`, …) | `HttpClient`, Refit |
| JavaScript, TypeScript | Express, Fastify, Koa router, Hono, NestJS | `fetch`, axios, got, ky, superagent, request, needle, Angular's and NestJS's clients, jQuery |
| Go | `net/http`, gorilla/mux, chi, gin, echo, fiber, httprouter | `net/http`, resty |
| Python | Flask, FastAPI, Django `urls.py` | `requests`, `httpx`, `aiohttp` |
| Rust | actix-web, axum, Rocket | `reqwest` |
| Any | OpenAPI and Swagger documents, for handlers generated from them | |
| Java | RAML documents, for classes that implement the interfaces generated from them (raml-for-jax-rs, as in FOLIO's RAML Module Builder). Methods from a resource type count too; when its file is not in the checkout, only public handlers show them, and a gap says so | |

- **Prefixes are followed:** class-level paths, mounted routers, groups, `setGlobalPrefix`, a Spring
  context path. A prefix that is seen and not understood makes the route a gap, not a guess.
- **Your own HTTP helper is followed.** When every request goes through one function of yours, the
  calls recorded are the ones made to it.
- **Java needs its dependencies.** `RestTemplate` and `WebClient` calls, and routes inherited from a
  library, are read by the Java compiler. When the build cannot resolve them, `push` says so and
  uploads the rest.

**Gateways.** A gateway's rules are read from Spring Cloud Gateway, Zuul, YARP, Ocelot, Kubernetes
Ingress, Gateway API, Istio and nginx, so a call to `/api/customer/owners/7` is matched to
`/owners/{ownerId}` in the service behind it, and the answer names the rule. Not read: Envoy, Kong,
API Management, proxies written in JavaScript, and routes from service discovery.

**Hosts.** When a table has rules for the host a call names (`host`, `hostnames`, `server_name`,
`Host=`), or for the same host in another environment (`orders-uat.example.com`), only those count.
When it has none, or the call's host is not known, the rules for other hosts count too: the host in a
table is often replaced when it is deployed. The answer names the rule's host, so you can compare. A
canary, a share of the requests or a condition on a header leads to each of the services. This needs a
link server of v2.27, and the gateway's repository uploaded again.

### gRPC

A handler and a call meet on the service and method that the `.proto` declares, whatever the two
languages are. Handlers and calls are read in Go, Java, Kotlin, C#, Python and Node. A repository
that holds only generated code is still read, except the Node client, which needs the contract.

Not found: clients built by reflection, a Go server that neither embeds the generated base nor has
the contract in its repository, gRPC-Web, and a REST gateway in front of the service.

### Queues, topics and messages

| Language | Read |
|---|---|
| Java | Kafka, RabbitMQ, JMS, SQS and Azure Service Bus listeners, MicroProfile `@Incoming` and `@Outgoing`; `KafkaTemplate`, `RabbitTemplate`, `JmsTemplate`, `StreamBridge` |
| C# | MassTransit, NServiceBus, integration events, Azure Service Bus and Functions triggers, Confluent Kafka, RabbitMQ.Client |
| JavaScript, TypeScript | kafkajs, amqplib, rabbitmq-amqp-js-client, Azure Service Bus, NestJS patterns |
| Go | kafka-go, sarama, amqp091, go-amqp, Azure Service Bus, nats |
| Python | kafka-python, aiokafka, confluent-kafka, pika, Azure Service Bus |

A name comes from a literal, a constant or the module's Spring configuration. A name from the
environment is recorded as the variable's name, and the answer says that is what matched. Names
computed at run time are gaps.

### Tables

Two repositories can share a database and no code. Prism reads where a table is created
(`CREATE TABLE`, Liquibase, Prisma, EF migrations), mapped (JPA, MyBatis, Hibernate, Entity Framework,
SQLAlchemy, Django, GORM, TypeORM) and used (SQL in string literals, MyBatis mappers).

A table's name is weak evidence, because unrelated systems both have an `orders`. Two databases that
are known to differ are never matched, and an answer says when the database is not known.

### C# libraries

A private package's assembly may not be there, so uses of another repository's C# types are read from
source, by name and by the namespaces the file imports. A call on a value whose type is not written
near it (`var x = Load(); x.Do()`) is not recorded.

### Mainframe

COBOL, copybooks, JCL, CICS definitions and MQ scripts are read as text, with no index. Programs are
matched through `CALL`, `EXEC CICS LINK` and `XCTL`, JCL steps and Java's `ECIRequest`; transactions
through CICS definitions and `START`; tables through `EXEC SQL`; queues through MQ calls. A name that
comes from a file or the terminal is a gap. Not read: PL/I, assembler, IMS segments, VSAM, Db2 stored
procedures.

## How a call is matched

The tag on each line says how strong the match is:

| Tag | Matched by |
|---|---|
| `to accounts, this service` | The service's name, the method and the path |
| `…, this service, under /statistics` | The same, below a prefix the serving code does not show |
| `through the gateway rule at …` | A gateway's rule, named with its file and line, and `for <host>` when it is for one |
| `to localhost`, `to ${inventory.url}`, no `to` | The method and path alone. The answer names any other repository that serves the same ones |
| `this contract` (gRPC) | Both sides hold the contract, and it names the same package and service |
| `by service and method name` (gRPC) | One side has no contract in its repository |

- **Service names** come from `spring.application.name`, the `.csproj` name, `package.json`, or for
  Go, Python and Rust the module's directory.
- A call that names another service, or a host whose gateway rules lead to one, is not listed as a
  caller when that service serves the same method and path.
  The scope line counts those. `change-impact` lists such a call all the same when the repository you
  are in is not uploaded, or its service has no name: it may then be a call to this one.
- `/` and `/health`, which every service has, are matched only when the call names the service.

## Addresses kept in settings

Code seldom names the service it calls. It reads a setting, and a deployment says what that is:

```js
await fetch(`${process.env.ORDERS_URL}/orders`)      // in shop/web
```
```yaml
- name: ORDERS_URL                                   # in shop/deployment, k8s/web.yaml
  value: http://orders:8080
```

A repository uploads the addresses that its own files give settings. The two meet when you ask, so
the deployment files can live in a repository of their own:

```text
  example.org/shop/web:app.js:12: …  [HTTP call, fetch, to orders, this service by ORDERS_URL, set at example.org/shop/deployment:k8s/web.yaml:14]
```

| | Read from |
|---|---|
| The setting's name | `process.env`, `import.meta.env`, `os.environ`, `os.Getenv`, viper, `env::var`, Spring's `@Value`, `System.getenv`, .NET's `configuration["…"]` and options classes, and an application's own settings class |
| Its value | Kubernetes ConfigMaps and workloads, Helm values and templates, Compose files, `.env` files, a Dockerfile's `ENV`, Spring's `application` files, `.properties` files, .NET's `appsettings` |

- **Whose value counts.** `API_URL` means something else in every team. A value from another
  repository counts when it is given to a workload named as the caller is, or when the setting is
  named after the service it leads to. When that does not decide, the call is matched by its method
  and path.
- **One value for each environment** (`env/PROD.properties`, `values-dr.yaml`): when they all lead to
  one service, the call goes there. When they do not, a trace lists each with the line that sets it.
  An address named as a stub (`orders-stub`, `wiremock`) does not count beside a real one that is as
  near to production.
- **What is uploaded:** the setting's name, the host, the path, the workload, and the file and line.
  Never the line itself, credentials or queries in a URL, a setting named as a secret, or anything of
  a Kubernetes `Secret`. A path segment that may be a secret, as in a webhook's URL, is recorded as
  `{}`. The names of your internal hosts are then on the server: treat it as you treat the deployment
  repository.
- **Older versions uploaded more.** Before v2.23, webhook URLs in full. Before v2.24.2, the query of an address
  after a `${...}` with a default, a secret one `.env` setting took from another, passwords in gateway addresses,
  and keys written in crypto calls. Push such a repository again, and remove its
  older uploads with `prism-link-server delete --repo <repo> --sha <sha>`.
- **Not read:** Terraform, Bicep, values a pipeline sets, and templates that compute a host name.

## Service map

For what no file says, one repository can hold a map:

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

Start the server with `--service-map <that repository>` (`server.serviceMap` in the Helm chart), and
push that repository from CI like any other. The server takes a map from no other repository, because
a map says where everybody's calls go. Changes go through its merge requests, and answers name the
line that says so. Everyone who asks needs a token that can read the map's repository.

- What the map says of a setting stands above what deployments say.
- When a setting's address ends in a path that is in no file, give it here:
  `settings: { ORDERS_API_URL: /orders/v1 }`.
- A host that is neither in the map nor uploaded is not called external. It may be a service that has
  not pushed yet.
- `push` names each line it cannot read, and uses the rest.

## Limits

Not found, beyond what each section above says:

- URLs built at run time, and calls through generated API clients
- routes registered in code rather than declared (Spring functional routing, servlets added by code)
- file-based routes (Next.js, Nuxt), Django REST framework routers, routes made in a loop or by a macro
- ASP.NET conventional routes of actions with no attribute
- reflection and dependency injection between services

Only uploaded repositories are covered, and every answer says how many it searched. `none recorded` is
never proof that nothing calls.
