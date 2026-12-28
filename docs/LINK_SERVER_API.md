[Prism](../README.md) / [Link server](LINK_SERVER.md) / API and upload format

# Link server API and upload format

[HTTP API](#http-api) · [Upload format](#upload-format) · [Keys](#keys) · [Format versions](#format-versions)

You need this page to build a client of your own, or to review what leaves a repository. Prism's own
commands use the same API.

## HTTP API

Every endpoint except `/health` needs `Authorization: Bearer <token>`. An error is `{"error": "..."}`
with the HTTP status. Every response carries `X-Request-Id`. Answers are compressed for a client that
sends `Accept-Encoding: gzip`, and uploads may be compressed with `Content-Encoding: gzip`.

| Method and path | Right | Request | Response |
|---|---|---|---|
| `GET /health` | none | | `{"service","status","storage","formats"}`; with `?ready=1`, 503 while the storage does not answer |
| `POST /link/bundle` | upload | A bundle, up to `--max-bundle-mb` | `{"stored":"<repo>@<sha>","refs":N,"defs":N}` |
| `POST /link/consumers` | read | `{"keys":[…], "excludePackages":[…], "packages":[…], "refs":{"<repo>":"<branch>"}}` | `{"repos":[{"repo","sha","ref","created","requires","sites":[…]}], "searched":N, "unreadable":N}` |
| `POST /link/define` | read | `{"key":"go:…#Name"}` or `{"name":"Name"}` | `{"repos":[{"repo","sha","ref","defs":[…]}], "unreadable":N}` |
| `GET /link/repos` | read | | `{"repos":[{"repo","refs","latest","commits"}]}`, readable ones only |
| `POST /link/delete` | admin | `{"repo":"…"}` or `{"repo":"…","sha":"…"}` | `{"deleted":…}` |
| `POST /link/prune` | admin | `{"keep":N}` or `{"repo":"…","keep":N}` | `{"deleted":{"<repo>":["<sha>",…]}}` |
| `GET /metrics` (ops port) | none | | Prometheus text |

| Status | When |
|---|---|
| 400 | A bad bundle, or one in a newer format than the server accepts |
| 401, 403 | An unknown token; a repository the token may not upload |
| 413, 415 | An upload over the size limit, or an answer over its own; an encoding other than gzip |
| 429 | Over the rate limit, with `Retry-After` |
| 503 | The storage could not be read, the access check gave no usable answer, or uploads or large answers are waiting for room. With `Retry-After` |

Fields of a `consumers` request:

- `excludePackages` skips repositories the asker covers locally.
- `packages` are the asker's own packages. They give the version each consumer requires, also where
  the key and the manifest name the package differently (Java, Python).
- `refs` asks for a branch other than the default one, per repository.
- `folded: true` (v2.26) says that the asker reads `also`: a heavily used symbol is then sent as it is
  stored, one site per file with its other lines in `also`. Without it each line is a site of its own.

In the answer, `searched` counts the readable repositories examined. That tells "nobody uses it"
(`searched` above 0, no repositories) apart from "nothing uploaded" (`searched` 0). `unreadable` counts
the repositories that were not searched: the token may not read them or, counted in `damaged` too (v2.26),
the storage lacks what they uploaded. Each repository carries its upload's `format`. An answer to a
service key also has `"boundaries":{"without":N}`: how many searched uploads are too old to hold that
kind of call.

## Upload format

`prism workspace export -o bundle.json` writes exactly what `prism workspace push` would send, so you
can read it before uploading anything.

```json
{
  "format": 8,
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
| `repo` | `host/org/repo` from the `origin` remote, else the directory name. `--repo` overrides it |
| `sha`, `ref` | The commit, and the branch it was exported from (`--ref` overrides it) |
| `packages`, `requires` | What the build manifests declare and require. `local: true` means the dependency was built from a local directory, so the version is not what it was built against. The directory is not uploaded |
| `refs` | Each use of another repository's symbol: key, file, enclosing symbol, line, column, **the one source line**, and whether it is in a test |
| `defs` | Each symbol the repository declares: signature, file and line |
| `index` | The commit and branch the index was read from, and `stale` when it could not be brought up to date |
| `coverage` | Per language, whether uses of dependencies were recorded: `complete`, `partial`, `import-scoped`, `absent`, `not-recorded` or `unsupported` |
| `dependencies` | Each dependency a build unit resolves, its version, and how that is known: `declared`, `locked`, `observed` or `unknown`. `dep` in a reference is its number in this list |
| `boundaries` | How many routes and calls to other services were found, and the gaps: those seen and not understood |

A symbol used more than 2,000 times in one repository has one record per file, with all its lines.

**Never uploaded:** function bodies, whole files, history, a path of the uploading machine, credentials
in a URL, or a Kubernetes `Secret`. The source text in a bundle is one line per use, each declaration's
signature, and the field declarations of the types a route takes and gives. That is still source code.
Treat the store with the care you give the repositories it describes.

### Calls between services in a bundle

The serving side is an entry of `defs` and the calling side one of `refs`, under the same key. What is
read in which language is in [Calls between services](SERVICES.md#what-is-found).

```json
"defs": [{ "key": "http:GET /api/accounts/{}", "kind": "http-route", "name": "GET /api/accounts/{accountId}",
           "signature": "@GetMapping(BY_ID)", "file": "src/main/java/…/AccountController.java", "line": 8,
           "symbol": "jvm:com.acme.accounts#AccountController.get", "via": "spring-mvc",
           "response": "Account", "types": [{ "name": "Account", "fields": ["long id", "String owner"] }] }],
"refs": [{ "key": "http:GET /api/accounts/{}", "file": "src/main/java/…/AccountsClient.java", "line": 5,
           "from": "AccountsClient.account", "text": "@GetMapping(\"/accounts/{id}\")",
           "target": "accounts", "via": "feign", "reached": ["http:GET /api/orders/{}"] }]
```

| Field | What it holds |
|---|---|
| `symbol`, `via` | The handler, and the framework it was read from |
| `request`, `response`, `types` | The types a route takes and gives, with field names and types: at most 6 types and 40 fields each; `moreTypes` and a type's `more` count the rest (v2.28). No values, no validation rules |
| `target` | What the calling code calls the other side: a client's name, a host, or a `${setting}` |
| `reaches`, `reached` | Which calls a route leads to, and which routes lead to a call: at most 256 each (64 and 32 before v2.28). `moreReaches`, `moreTables` and `moreReached` count the rest; `moreReached` is -1 when it is not known |
| `forward` | A gateway's rule: the public path, the path behind it, the service; since v2.27 also `hosts` when it is only for some, and `some` when a header or a share decides |

## Keys

A use and a declaration match when their keys are equal.

| Kind | Key |
|---|---|
| Go | `go:<module path>/<package>#Name` |
| Java, Kotlin | `jvm:<package>#Type.member` |
| TypeScript, JavaScript | `npm:<package>#Name` |
| Python | `py:<module>#name` |
| Rust | `rs:<crate>#<path>` |
| PHP | `php:<Namespace>#<Class>.<member>` |
| C# | `csuse:<Type.Member>`, with the namespaces each file imports under `csns:<Namespace>` |
| HTTP route | `http:<METHOD> <path>`: lower case, each path variable `{}`, `*` for any method |
| HTTP service | `httpsvc:<service name>` |
| Gateway rule | `httpgw:<public path>` |
| gRPC method | `grpc:<Service>/<Method>` |
| Queue or topic, message type | `topic:<name>`, `event:<Type>` |
| Table | `table:<name>` |
| Mainframe | `program:<name>`, `transaction:<id>` |
| Setting, and a call through one | `setting:<name>`, `httpset:<name>`; to a public host, `httphost:<host>` |

## Format versions

A server accepts every format up to its own, and `/health` lists them. Clients send an older server
what it can read where that is possible, and `push` says what was left out. A repository uploaded in an
old format answers what that format holds, until its next upload.

| Format | Since | Added |
|---|---|---|
| 0, 1 | v1.3, v1.4 | Symbols and their uses |
| 2 | v2.1 | Resolved dependency versions and coverage. A server older than v2.1 refuses it: upgrade the server first |
| 3 | v2.16 | HTTP routes and calls |
| 4 | v2.17 | gRPC, and what a route takes and gives |
| 5 | v2.18 | Which routes lead to which calls, for `prism workspace trace` |
| 6 | v2.19 | Gateways, queues, tables, mainframe, C# libraries |
| 7 | v2.20 | One record per file for heavily used symbols |
| 8 | v2.21 | Addresses kept in settings, and the service map |
