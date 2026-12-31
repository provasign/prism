[Prism](../README.md) / Link server

# Link server

> **Upgrade order for digest-based storage.** Back up the store, stop every
> old replica and maintenance job, then start the upgraded servers together.
> Old and new servers cannot safely share a live store. Upgrade every server
> **before updating CI clients**. A new client's named push fails against an old server.

[Quick start](#quick-start-on-one-machine) · [Access](#credentials-and-access) · [Storage](#storage-and-replicas) · [Deploying](#deploying) · [CI](#uploading-from-ci) · [Asking](#asking-the-server) · [Sizing](#sizing-and-performance) · [Security](#security-model) · [Troubleshooting](#troubleshooting)

Your coding agent is about to change a shared function or a route. Who else uses it? A link server
answers that for repositories nobody has checked out.

Each repository's CI uploads a small record of where it uses other repositories' code. When you or
your agent runs `prism change-impact`, `verify`, `test-plan` or `lookup`, Prism asks the server and
lists those places next to the local ones, each at its commit.

| Guide | For |
|---|---|
| This page | Running the server, uploading from CI, and asking it |
| [Calls between services](SERVICES.md) | HTTP, gRPC, queues, tables: what is found, and following a request |
| [API and upload format](LINK_SERVER_API.md) | Building a client, or reviewing what leaves a repository |
| [Working across repositories](MULTI_REPO.md) | Linking checkouts on your machine, with no server |

## How it works

![Consumer repositories' CI uploads to a shared link server. Developers and agents ask it from the library.](images/link-server-architecture.svg)

- **Nothing is merged.** Each repository keeps its own index, on its own machine. The server stores
  what each one uploaded, and Prism asks it when you ask Prism.
- **Symbols are matched by key**, such as `go:github.com/acme/lib#Normalize`. A use is recorded under the
  key of the symbol it resolves to, so this is not a text search.
- **Calls between services are matched** by route, rpc, queue or table name. See
  [Calls between services](SERVICES.md).
- **Every answer says what it did not cover:** repositories your token may not read, and a server that
  could not be reached.

The server is a program of its own, `prism-link-server`. It holds no parser, no index and no source
files, and uses only Go's standard library. Laptops and CI run `prism`, which reads the code.

> **On v2.23 or older,** the server is part of `prism`: write `prism link-server` where this page says
> `prism-link-server`, and use the `ghcr.io/provasign/prism` image. Those versions have no
> `/health?ready=1`, `prism_link_storage_up` or compressed uploads, and `push` does not try again when the
> server is down. See [Upgrading](#upgrading).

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

An upload has what the files git tracks say, and nothing from a directory next to the repository. When a
build file names such a directory without the package in it (Gradle's `includeBuild("../lib")`, pip's
`-e ../lib`), the upload counts these places and does not name the packages.

## Who runs it

You do, inside your organization, like an internal package registry. Provasign does not host one.

| Who | What they do |
|---|---|
| Platform or developer-tools team | Runs the server, owns the tokens, the storage and its backups, reads the audit log |
| Each repository | One CI step on merges to `main`, with a token that may upload only that repository |
| Developers and their agents | Add `workspace_server:` to `prism.yaml` and use a read token |

## What is uploaded

- each use of another repository's code: the file, the position and **that one source line**
- each declaration's signature
- of a file that the repository [keeps back](#keeping-files-back), or that is sensitive by its name: the same
  places and names, without the line, the signature and the fields of its types
- what the build files declare and require, with versions
- routes, calls, messages and tables shared between services, with the field names of the types a route
  takes and gives
- the addresses that deployment files give settings: host and path only

No function bodies, whole files, history or paths of the uploading machine. In the lines and signatures,
Prism blanks user names, passwords and query values in URLs, strings given to something named as a
password, token or key, and every string in a call to a cryptography library. A secret written any other
way in such a line is uploaded with it. They are still source code: give read tokens only to people who
may read those repositories. Run
`prism workspace export -o bundle.json` to see exactly what a repository would send.
[Every field](LINK_SERVER_API.md#upload-format)

## Credentials and access

Each token has a name, the repositories it may **upload**, the
repositories it may **read**, an optional **admin** right, and an optional **expiry**. Repository
patterns are globs on the repository name (`github.com/acme/app`, `github.com/acme/*`, `*`).

A `*` stays inside one path segment, so `gitlab.com/acme/*` does not cover
`gitlab.com/acme/payments/api`. A whole segment `**` matches one or more segments:
`gitlab.com/acme/**` covers every repository under the group, in subgroups too (GitLab), and
`gitlab.com/acme/**/api` every repository named `api` below it.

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

**One shared token.** Without `--tokens`, a server with `PRISM_LINK_TOKEN` set accepts that
one secret with every right and warns at start. With `--tokens` and `PRISM_LINK_TOKEN` both set, both
are accepted, so you can move to per-token credentials step by step.

**No credentials.** A server with neither refuses to start unless you pass `--no-auth`.

Clients send their token as `Authorization: Bearer`. Prism reads it only from `PRISM_LINK_TOKEN` in
the environment, never from a repository file.

### Access decided by your platform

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
| `--authz-url <url>` | | Ask your platform who a caller is and what it may read (see [above](#access-decided-by-your-platform)). `PRISM_AUTHZ_TOKEN` is the server's credential to it |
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
| `--service-map <repo>` | none | The one repository a service map (`prism-services.yaml`) is taken from. See [Service map](SERVICES.md#service-map) |
| `--max-bundle-mb N` | 64 | Upload size limit, counted uncompressed. A service is usually under 1 MB; a large library or monorepo reached 24 to 61 MB (see [Sizing](#sizing-and-performance)) |
| `--keep N` | 20 | Commits kept per repository; 0 keeps all |
| `--refresh D` | 10s | How often to read other replicas' changes |
| `--cache-mb N` | 256 | Memory for recently read parts of bundles, so a key asked about again needs no storage read; 0 for no limit. The key index is held on top of it (see [Sizing](#sizing-and-performance)) |
| `--trust-proxy` | off | Take the client address from `X-Forwarded-For` (only behind your proxy): the last one in it, which your proxy added. What is before it is the caller's own word |
| `--proxy-hops N` | 1 | With `--trust-proxy`: how many of your proxies a request passes. With a CDN in front of a load balancer it is 2 |
| `--single-replica` | off | Run on a shared store that ignores conditional writes (refused otherwise); never with a second replica |

Server events go to stderr as JSON lines. The audit log is separate (see [Audit log](#audit-log)).
SIGINT or SIGTERM shuts down gracefully, letting requests in flight finish (up to 30 s).

## Storage and replicas

### Filesystem (`--dir`)

```
<store>/
  github.com~acme~app/
    refs.json                                     branch -> commit, latest, upload history
    <commit>=<sha256>.json                       immutable bundle
    <commit>.<sha256>.keys                       the same bundle arranged by key
  github.com~acme~svc/
    ...
  ~log/
    1798150000000-3f9a1c2b7d10                    change markers, kept for an hour
```

The digest is the full SHA-256 of the stored JSON. A writer reserves its commit in
`refs.json`, creates the objects, then changes the selected digest in one conditional
update. Identical retries reuse the bundle and rebuild its replaceable `.keys` index.
If the search index is missing or unreadable, the query falls back to the
bundle. The server repairs the stored index in the background.
A different bundle under the same digest is an error. If publication fails, readers keep
seeing the previous upload. A lost reply can also mean publication succeeded.

**Upgrading from v2.28.1 or earlier** requires stopping all old replicas and maintenance
jobs before starting any new ones. Take a backup first. Existing `<commit>.json` files
remain readable without migration. Mixing versions is unsafe. An old reader may return
the previous file or report a missing bundle, and an old writer can discard upload
reservations or change refs back to the old layout. To roll back, restore the pre-upgrade
backup to a separate empty store.

**Older uploads and missing search files.** No bulk re-upload is needed for
readable legacy bundles, including uploads from before v2.16. At startup the
server checks the default branch of each repository. Other branches are checked
when queried. Missing or damaged indexes detected during queries are queued for
the next refresh. With periodic refresh disabled, only the startup pass runs.
Enable refresh to repair indexes discovered later, or repeat the upload.
Repair reads the original bundle, verifies any recorded
digest and writes a new `.keys` file. For legacy bundles without a digest it also
records a short digest in refs without moving the bundle or changing branches.

Queries can be slower and use more memory during recovery, especially if many
indexes are missing. Each server runs at most four repairs at a time. Repairs
need write access to the store. A cancelled query or temporary storage error
does not trigger a repair. If a repair fails, the server logs the first failure
and waits 30 seconds before retrying on a refresh. The wait doubles after each
failure up to one hour. Each replica tracks retries in memory for that bundle.
Queries continue using the bundle when readable. A damaged bundle itself needs
a fresh upload or a restore. A concurrent delete can report that the repository
is busy while the index is being written. Retry the delete after repair finishes.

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
updates, so it is safe, as long as no second replica ever shares the store. LocalStack 3.8 is such a store. For another S3
product, check its documentation for `If-Match` and `If-None-Match: *` on PUT. Or test it: the backend
contract test (`PRISM_TEST_S3=s3://bucket PRISM_TEST_S3_ENDPOINT=https://… go test -run
S3BlobAgainstARealServer ./internal/linkserver/`) checks conditional writes and two replicas with
concurrent uploads against any endpoint. VersityGW and SeaweedFS passed it here. AWS S3 and MinIO
document conditional writes, but neither they nor the others were tested.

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
  covers a marker that was lost.
- Replicas' clocks should agree to within minutes: markers are trimmed by the time in their name.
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
| `client` | Peer address, or with `--trust-proxy` the address your proxy added to `X-Forwarded-For` (see `--proxy-hops`) |
| `tokenId`, `tokenName` | The credential used. Absent on authentication failures. **The secret is never logged** |
| `repo`, `sha` | Uploads and deletions |
| `repos`, `unreadable` | Reads: repositories answered, and those the token could not read |
| `bytesIn`, `bytesOut`, `ms` | Sizes as sent, so compressed when they were, and latency |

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
| `prism_link_uploads_total{result}` | counter | Bundle writes only, with results `ok`, `rejected` (4xx), `error` (5xx). The preceding check has its own `branch_check` label in request metrics and audit records. |
| `prism_link_auth_failures_total` | counter | Missing, unknown, revoked or expired tokens |
| `prism_link_rate_limited_total` | counter | Requests refused with 429 |
| `prism_link_access_checks_total{result}` | counter | With `--authz-url`: requests `allowed` or `denied` by your endpoint, `failed` (no usable answer; refused with 503), `cached` (an earlier answer reused) |
| `prism_link_storage_up` | gauge | 1 while the storage answers, 0 after three failed checks ten seconds apart |
| `prism_link_repositories` | gauge | Repositories in the catalog |
| `prism_link_cached_bundles`, `prism_link_cached_bytes` | gauge | Whole bundles held in memory, and the bytes held of bundles and of parts read by range (capped by `--cache-mb`) |
| `prism_link_indexed_repositories`, `prism_link_index_keys` | gauge | Repositories in the key index, and the distinct keys and names it holds |
| `prism_link_heap_inuse_bytes` | gauge | Go heap in use |
| `prism_link_uptime_seconds` | gauge | Seconds since start |

`GET /health` returns `{"service":"prism-link","status":"ok","storage":"ok","formats":[0,1,2,3,4,5,6,7,8]}` on
both the public port (no token needed) and the ops port. `formats` lists the bundle formats the
server accepts. It answers 200 as long as the process runs, so use it for liveness: a storage
outage is not a reason to restart the server.

`GET /health?ready=1` answers 503 while the storage does not answer, for readiness probes
and load balancers. The Helm chart uses it. `status` is then `degraded` and `storage` `failing`.

A question the server cannot read its storage for gets 503, and Prism reports the server as `NOT
REACHED`. An answer never leaves such repositories out in silence.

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
| Uploads in the works | As many as fit in the upload size limit together, counted uncompressed; the others wait up to 90 s, then get 503 with `Retry-After` |
| Idle keep-alive | 2 min |
| Header size | 1 MiB |
| Concurrent connections | `--max-conns` (512); further connections wait to be accepted |
| Rate | `--rate` per token (50/s, burst 100). Requests with a bad token share a bucket per client address, so guessing is limited too: once it is empty, a token from that address is refused without being checked, unless it was accepted within the last hour. Over the limit: 429 with `Retry-After: 1`. Prism waits and asks again, up to eight times, and a trace asks for up to 200 keys in one request |
| Upload size | `--max-bundle-mb` (64), counted uncompressed; larger gets 413. So does one with more than a record for each 128 bytes of that limit (real uploads have one for 200 and more) |
| Uploads being received | 4 times the upload size limit together, as sent, and half of that for one token; the others wait as above. Those under 1 MB as sent do not count. One that sends nothing for 30 s is ended |
| References per symbol | 100,000 records per bundle; more is refused at upload. A symbol used more than 2,000 times (a test framework's functions, a logger, the annotations of generated code) has one record per file with all its lines, at most 1,000,000 for one symbol and 5,000,000 in all, and an answer has every line |
| Answers | 32 MB of stored places; a question that needs more gets 413. Larger ones take turns, up to 32 MB together; one that waits longer than 30 s gets 503. For Prism before v2.26, which is sent a site for each line, the 32 MB count what is written out |
| Text | Every uploaded line and signature is cleaned at upload and again before printing: control characters (terminal escapes) and bidirectional overrides removed, lines over 300 characters cut to a window around the referenced name |
| Query bodies | 8 MiB and 20,000 keys (`consumers`; those over 512 KB one at a time), 1 MiB (`define`, admin) |

## Retention, deletion, integrity, backup

**Retention.** After each upload, the server keeps the newest `--keep` commits (20) of that
repository and deletes older ones. Commits a branch points at, and the latest upload, are never
deleted. Retention, deletions and uploads may run at the same time, on different replicas or from the
command line: a removal goes by the repository's refs as they are stored, and an upload that meets a
removal of the same commit waits 3 s and is then told to come back, which Prism does. What a removal
could not delete, the next retention or `prune` deletes. To run retention by hand or across every repository:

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

Omit `--sha` to delete the whole repository or omit `--repo` on prune to prune every
repository. Both commands reject positional arguments, repeated flags, unrelated options
and blank selectors with exit 2 before opening storage. The HTTP calls require one JSON
object with unique, exact field names. Delete requires `repo` and accepts `sha`. Prune
requires a positive integer `keep` and accepts `repo`. Omit an optional selector to
widen the scope. An empty, blank or null selector is an error (HTTP 400).

Replacing a commit automatically removes superseded bundles and key files, even
with `--keep 0`. Cleanup waits for overlapping uploads of that commit. A reader or
backup that loses an old file rechecks refs and retries with the published version.
A writer that loses a branch race schedules its unused files for removal.
Uploads renew their reservation during writes. Retention or manual prune can
collect abandoned uploads after their five-minute reservation expires.

If a push reports `stored, but retention failed`, the new bundle is already
published. The next retention pass retries unfinished cleanup. With retention
disabled, run a manual prune with the desired history limit to retry cleanup.

Deleting the commit a branch points at removes that branch, so answers fall back to the
repository's other branches or its latest remaining upload.

**Integrity.**

```sh
prism-link-server check --dir <store> [--json]
```

It checks published bundles against the selected digests, including retained history.
It reports unreadable refs or bundles, bundles stored under the wrong
repository, branches or `latest` pointing at missing commits, and deletions that did not
finish. It exits 1 when it finds any. An answer says how many repositories it could not cover because
their upload is missing or unreadable, and the server's log names the object, once.

**Backup and restore** work with any storage, so they also move a store between the filesystem
and S3:

```sh
prism-link-server backup  --s3 s3://prism-links/prod --to /backups/links-2026-11-27
prism-link-server restore --dir /var/lib/prism-links --from /backups/links-2026-11-27
prism-link-server check   --dir /var/lib/prism-links
```

S3 requests that receive an explicit HTTP 503 `SlowDown` response retry up to
three times with increasing, randomized delays. Persistent throttling still
fails the operation. A lost write reply is not treated as a throttle response.

A backup can be taken while the server runs: each repository is copied as it was at one moment.
Bundles are copied before refs, so an interrupted copy never has refs pointing at commits it
lacks. If a source bundle is missing, its digest is wrong, or the backup
has different content under the same name, the backup skips that repository and preserves its
previous backup. If the repository's refs cannot be read, a good earlier backup of it is kept as it
is; without one, the files are copied as they are, for `check` to report. In each case the remaining
repositories are copied, the affected paths are reported at the end and the exit code is 1. Keep the
last backup that passed `check` until a newer one has passed too. Restore into an empty destination with the
server stopped. On S3 you can rely on bucket versioning and replication instead. A store is cheap to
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
example.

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
   `--allow-heuristic` to accept name-based results. It also exits 3 when a compiler pass ran out of time or
   failed on the changed files; what the index holds for them is then from before the change, and
   `--allow-heuristic` does not accept that. Do not publish such an index. Run `prism index` again:
   it does only the work that is left, with more time.
2. **A committed tree.** Push refuses uncommitted changes to tracked files, because the commit
   would not describe what was uploaded. Untracked files don't block it, and
   nothing of them is uploaded: no declaration in them, and no package or dependency that only an
   untracked `package.json` or other build file names. The upload lists what it left out.
3. **A branch name.** A detached HEAD, which most CI checkouts use, records no branch. Push warns
   `HEAD is detached, so no branch is recorded`, and the upload counts only as the latest one. A
   commit already stored from `main` keeps its branch. Pass `--ref main`.
4. **Its own upload token**, scoped to the repository, as a CI secret.

### How a named branch moves

`workspace push` reads the branch from server storage using the upload token. It
uses the same `POST /link/bundle` endpoint for this check and the full upload.
The server compares the observed head and repository generation again in the
conditional refs write. The other replicas' refresh interval does not affect this check.

- A new branch can be created and the current commit can be uploaded again.
  A local Git history that proves a fast-forward is sufficient unless the local
  origin tracking branch disagrees.
- For shallow or divergent history, a possible rewind, or conflicting tracking
  information, Prism asks `git ls-remote` for the exact branch at `origin`.
  The advertised tip authorizes a force-push, including a deliberate reset to
  an ancestor. Use the authoritative origin. A lagging mirror can look like a
  deliberate reset. The server has no copy of the Git history.
- A superseded job prints a skip message and exits 0 without changing the latest
  upload. If history is inconclusive and origin advertises a different commit,
  the job also skips, even when it cannot establish which commit came first.
  An unreadable or missing origin branch when verification is needed still
  fails the job with exit 1. An untrusted checkout does not query origin.
- After a conflict, Prism checks the current branch and tries again up to three
  times. A disappearing branch, failed retry, missing acknowledgement or exhausted
  retry budget fails the job. A later, independent push can create a deleted
  branch again. Deleting a branch at origin does not delete it on the link server.

**Compatibility.** Upgrade every server before enabling named pushes from new clients.
Both messages omit a usable top-level SHA, so an old server cannot silently publish
them. New clients fail the job if a replica cannot honor the condition. Old clients
still use arrival order for a branch until its first conditional upload. After that
they may resend that commit, but changing the branch requires an upgraded client
(HTTP 409). A detached upload without `--ref` retains the earlier protocol and can
change the latest upload. It does not move a named branch.

Set the CI variable `PRISM_VERSION` to the release tag deployed on the server.
Use a release with conditional uploads on both sides for branch ordering.

GitLab CI:

```yaml
prism-links:
  stage: deploy
  image: maven:3.9-eclipse-temurin-21        # whatever builds the repository
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
  script:
    - mvn -B -q -DskipTests compile          # so that the jars are there
    - curl -fsSL "https://raw.githubusercontent.com/provasign/prism/${PRISM_VERSION}/install.sh" | VERSION="$PRISM_VERSION" bash
    - export PATH="$HOME/bin:$PATH"
    - prism index .
    - prism workspace push --server "$PRISM_LINK_SERVER" --ref "$CI_COMMIT_BRANCH"
  variables:
    PRISM_MAVEN_ARGS: "-s ci/settings.xml"   # only when the build needs them
    PRISM_BUILD_ENV: "REPO_USER, REPO_TOKEN"
  # PRISM_LINK_SERVER and a masked, protected PRISM_LINK_TOKEN are CI/CD variables of the group.
```

GitHub Actions:

Fetch 50 commits so CI can usually prove a fast-forward from the last upload even
when a later merge has already landed. With only one commit, a busy branch can
keep overtaking jobs before they push, leaving the link server out of date.

```yaml
on:
  push:
    branches: [main]
jobs:
  prism-links:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 50
      - uses: actions/setup-go@v5        # or setup-node / setup-java: what the build needs
        with: { go-version-file: go.mod }
      - run: go mod download
      - run: curl -fsSL "https://raw.githubusercontent.com/provasign/prism/${PRISM_VERSION}/install.sh" | VERSION="$PRISM_VERSION" bash
        env:
          PRISM_VERSION: ${{ vars.PRISM_VERSION }}
      - run: prism index .
      - run: prism workspace push --server "$PRISM_LINK_SERVER" --ref main
        env:
          PRISM_LINK_TOKEN: ${{ secrets.PRISM_LINK_UPLOAD_TOKEN }}
          PRISM_LINK_SERVER: ${{ vars.PRISM_LINK_SERVER }}
          PRISM_LINK_CA: ${{ runner.temp }}/corp-ca.pem       # only with a private CA
```

A build that needs more than a plain `mvn` is given it in the CI job:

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
| `--untrusted`, `--trusted` | Do not run, or run, the repository's build tools when the index is brought up to date. With neither, it follows `prism trust`/`untrust`, then how the repository was last indexed |
| `--missing-only` | Send only the records of the files the server lacks. See below |

Keep `--repo` consistent. A repository uploaded under two names is listed twice.
Exit 0 means uploaded or explicitly skipped as superseded. Exit 1 means the push
failed, including an unresolved branch decision. Exit 2 indicates a usage error.

**When the server is down,** push tries five more times over about 30 seconds, and says so
on stderr. That covers a restart. It then exits 1. If an outage of the link server must not turn
your pipeline red, let this job fail (`allow_failure: true` in GitLab, `continue-on-error: true` in
GitHub Actions): the next merge uploads again. A refused token or a certificate that is not trusted
is reported at once.

Uploads are compressed to about a tenth of their size.

### Sending only what the server lacks

`prism workspace push --missing-only` sends the records of the files whose records differ from
what the server holds, and nothing for the rest. The server puts the commit together from what was
sent and from the commit it already holds, and stores what a whole upload stores. It is off unless
you pass the flag.

```sh
prism workspace push --missing-only --server "$PRISM_LINK_SERVER" --ref main
# pushed github.com/acme/app@4c1d9e07 (main) to https://links: 16658 reference(s), 1203 declaration(s);
#   sent 9 of 1034 file(s) with records, the server had the rest
```

How it goes:

1. Push asks the server which commit it holds for the branch.
2. **The same files.** When that commit has the git tree of the checked-out commit and was read by
   the same Prism, nothing is read and nothing is sent: the server stores the commit under the
   records it has. The same commit pushed again is always read again.
3. Otherwise the checkout is read as for any push, and each file's records get a fingerprint. Push
   sends the fingerprints, the server names the files whose fingerprints differ from its own, and
   push sends the records of those.

A fingerprint is of a file's records, not of its text. A change in one file can alter the records
of another: a route gets its prefix where the router is mounted, a call gets its address from a
settings file. Those files are sent too, though git shows no change in them.

**Commit order.** The same rules as for a push without the flag: the branch moves only to a newer
commit, and a commit that was overtaken is skipped with exit 0. That holds for a commit whose files
the server has already, too.

What else to know:

- **A dropped upload needs no repair.** Push compares with what the server holds now, not with the
  commit before this one.
- **The first push of a repository sends everything**, and so does the first push after the
  commit the server held was deleted, or was uploaded again without the flag.
- **A server before v2.30** does not take parts. Push says so and sends the whole bundle.
- **Storage.** The server keeps one more small object beside each such commit, the fingerprints
  (`<commit>.<digest>.parts`). Retention, `delete`, `check`, `backup` and `restore` treat it as
  part of the commit.
- **Rights.** The two requests (`POST /link/parts/query`, `POST /link/parts`) take the right to
  upload the repository, as `POST /link/bundle` does.
- **Audit and metrics.** The requests are logged with the endpoints `parts-query` and `parts`.
  A stored upload counts in `prism_link_uploads_total` as a whole one does.
- **Size.** The commit the server puts together may be as large as a whole upload may be
  (`--max-bundle-mb`).

### Keeping files back

`sensitive_paths` in `prism.yaml` names files that stay on the machine:

```yaml
sensitive_paths: internal/notes.md, *.secret.yaml, private/, "**/drafts/*.md"
```

The links say that such a file declares or uses something, and where:
the name, the kind, the file and the line, the route, the address that a setting names, the package of a
build file and what it requires. Links between repositories are made of these. The links have no line of
such a file, no signature, and not the fields of a type, also where a route of another file takes the type.

A list in brackets or on the following lines (`- private/`) is read too. A name in quotes is one name,
with its blanks and commas: `"my notes.md"`, `'a,b.txt'`. Without quotes, a name with a blank counts as
one name and as several, and Prism says so.

A name means what it means in a `.gitignore`:

| Written | Files that stay back |
|---|---|
| `notes.md`, `*.pem` | of this name, in any folder |
| `private`, `private/` | all in folders of this name, wherever they are |
| `/private`, `docs/private` | all in this one folder, from the folder of the `prism.yaml` |
| `docs/*.md`, `**/drafts/*.md` | `*` and `?` stop at a slash; `**` is any number of folders |
| `"draft[12].md"`, `"draft[!1].md"` | one character of these, or none of these |

It differs in this: the case of letters does not matter, `"*.{pem,key}"` is either ending, and there are no
exceptions with `!`. Where a name can be read in two ways, both count. Brackets also stand for themselves:
`"data[1].json"` keeps back `data1.json` and the file that is called `data[1].json`, and
`"src/[id]/"` the folder `src/[id]`. A `\` parts folders and also escapes. What is named stays back whatever
Prism does by itself, `.env.example` too.

The `prism.yaml` of every folder counts for what is in it, and so does one in a folder above the
repository. It counts as it is on the disk, committed or not, and from whichever folder the command
runs. When the settings change and the commit does not, the next push sends the commit again and
replaces what the server has of it. Earlier commits keep what was sent of them until
[retention](#retention-deletion-integrity-backup) removes them or they are deleted.

When Prism cannot tell for sure which files are meant, no text of the folder leaves the machine. Commands
on the machine itself (`search`, `lookup`, `read`) then hold back the files that are named for sure, and show the others. Prism
names the line: a value in a form it does not read (`!tag`, `&anchor`, `|`), a quote, a bracket
or a brace that is not closed (`?` stands for one that is in a name), `..` or `~/` in a name, a line that may be meant as this setting and is written another way, or
settings that cannot be read. The `sensitive_paths` of a `prism.yml` count, though Prism reads nothing
else of a file with that name.

**Files that are sensitive by their name** are `.env`, `*.pem`, `*.key`, `credentials.*`, `secrets.*`
and the others whose contents `read` withholds. The links have of them what they have of a file that is
named above. `.env.example`, `.env.sample` and `.env.template` are read as any file.

### Reading a file of another repository

The links say where something is. What a function does is in its lines. This command reads them, at the
commit that the link server answered from:

```
prism workspace read github.com/acme/orders@<commit> src/api/orders.go 40-95
```

**The link server has no part in this.** It holds no source, is not asked, and does not hear of it.
The lines come from one of two places, in this order:

1. **A checkout on this machine** that has the commit: this repository, one linked to it, or another
   that Prism has indexed here and that has a package manifest (`go.mod`, `pom.xml`, ...). It is read from Git's objects. What is checked out or changed there
   does not count.
2. **GitHub**, or a GitHub Enterprise server, with the developer's own access. This is off until the
   machine allows the host:

   ```sh
   export PRISM_SOURCE_HOSTS=github.com                    # or: github.com, git.example.org
   export PRISM_SOURCE_HOSTS=work=github.com               # where remotes use an SSH alias, git@work:...
   ```

   The access is that of `gh auth login`, or `GH_TOKEN` (`GH_ENTERPRISE_TOKEN` for a server of your
   own). It is sent to the hosts in this list and to no other: neither `prism.yaml` nor an answer of
   the link server can add one, and redirects are not followed. Someone who may not read a repository
   on GitHub does not get its lines here. Other Git hosts are not supported yet.

What it gives:

- **The commit, or nothing.** The whole commit is needed. If it is gone, the command says so, and does
  not take the branch instead. The content is checked against the hash that Git has for it.
- **One file, up to 400 lines or 40,000 bytes**, and where to go on. The host sends whole files, so one
  of more than 4 MB is not read. Binary files, symbolic links and submodules are not shown.
- **What the repository keeps to itself stays there.** Sensitive files are refused (`.env`, keys, and the
  `sensitive_paths` of your own `prism.yaml`). So is what the other repository names in its
  [`sensitive_paths`](#keeping-files-back) at that commit. Its settings count in each folder from the root to the file, and are read before the file is fetched.
- **What a checkout keeps to itself today counts for every commit.** Every checkout of the repository that
  Prism knows on this machine is asked for the settings it has on the disk, committed or not. That is so
  when it does not have the commit and the lines would come from GitHub: a file that it keeps back is
  refused before GitHub is asked for anything. One checkout is enough, and the message names it. A checkout
  is found by any of its remotes, whatever the user, the port or the letters. A remote with an SSH alias
  that `PRISM_SOURCE_HOSTS` does not explain counts when owner and name are the same. A checkout that Prism
  has never indexed and that is not linked is not known.
- **Secrets are taken out** of the lines: a recognised token becomes `[REDACTED]`, and a line that may
  hold a secret is replaced by a note. It does not find a password in a plain
  sentence without a label ("the password is orchard until May"). A value below
  its label (`Password:` and the value two lines further down) is found also when you ask for the value's line alone.

What is printed goes to whoever ran the command. When that is a coding agent, the lines go to its model,
as with a file it opens itself.

It does not work in a repository you have not trusted (`prism untrust`, `PRISM_UNTRUSTED=1`).

## Asking the server

In the repository whose code you change, add one line to `prism.yaml`:

```yaml
workspace_server: https://links.example.internal
```

Set `PRISM_LINK_TOKEN` (a read token) where Prism runs: your shell for the CLI, or the environment of
your agent or MCP server. Add `PRISM_LINK_CA` and the client-certificate variables if your server needs
them. Then run `prism init` again, so that your agent's instructions say what the server answers.

| Command | What the server adds |
|---|---|
| `change-impact` | Every readable uploaded place that uses the symbol. For a method that serves a route or an rpc, or handles a message, [its callers in other services](SERVICES.md) |
| `verify` | The uploaded places a signature change or a removal reaches. They are reported as **not checked** |
| `test-plan` | A gap line: places in other repositories whose tests are not traced from here |
| `lookup` | For a name this repository does not define: where it is declared, with its signature. For a route or an rpc: who serves it, and what it takes and gives |
| `deps --symbol <key> --server .` | Every uploaded use of one symbol, with the version of the dependency each repository builds against |
| `map`, `graph` | Which uploaded repositories use this one, and where |
| `workspace trace` | [A request followed across services](SERVICES.md#follow-a-request) |

`search`, `read` and `query` work on source, which the server does not hold, so they do not ask it. A
repository you also link locally is answered from your checkout, and is not repeated.

### Which commit is answered

The commit of each repository's `main` branch, else `master`, else its latest upload. An upload from
another branch is stored and does not change the answer.

### Reading an answer

The `workspaceScope` line always says what was covered:

| You see | Meaning |
|---|---|
| `server …: 2 site(s) in 2 of 5 uploaded repositories, each at its uploaded commit` | 2 of the 5 repositories you may read use the symbol |
| `…; 3 uploaded repositories NOT READABLE with this token, not searched` | The answer is incomplete: your token does not cover 3 repositories |
| `server … NOT REACHED (…)` | The answer is incomplete. The reason is in the brackets; see [Troubleshooting](#troubleshooting) |
| `link server not asked (this kind of symbol has no cross-repository records)` | This kind of symbol is not recorded across repositories |
| `…; 3 of them uploaded without HTTP calls (an older prism), not searched` | Those uploads are too old to say. Push them again |
| `repositories neither linked nor uploaded are not covered` | Always there: the server knows only what was uploaded |

When the server is not reached, or some repositories are not readable, `safeToClaimComplete` is `false`,
so an agent cannot claim it found everything. With `--format json` the server's places are in
`workspaceConsumers`.

`[test]` marks a test file. `[import-scoped]` marks a use matched by import and name rather than by a
compiler: [how strong each answer is](MULTI_REPO.md#how-strong-each-answer-is).

## Sizing and performance

Measured in December 2026 on an Apple M-series laptop with 15 cores. The server is
`internal/linkserver/loadtest` with a folder store, 32 clients and 10,000 queries, 0 errors:

| Repositories | Stored | Heap | Consumers p50 / p95 / p99 | Queries/s |
|---|---|---|---|---|
| 5,000 | 1.02 GB | 0.56 GB | 10.2 / 19.9 / 26.2 ms | 3,100 |
| 20,000 | 4.07 GB | 1.7 GB | 10.5 / 20.2 / 26.0 ms | 3,000 |

Each synthetic repository has 50 to 2,000 references and 300 declarations. About 50 repositories use
each library symbol.

What real repositories upload, from 70 services of eight public systems and three large projects. Sizes
are before compression, which takes them to about a tenth:

| | Upload | Building and sending it |
|---|---|---|
| Service, median (25 files) | 49 KB | 0.13 s |
| Service, mean and largest | 193 KB, 4.9 MB | up to 3.7 s |
| Django | 24 MB | 7 s |
| Guava | 47 MB | 7 s |
| Grafana (21,000 files) | 61 MB | 73 s |

- **Memory:** about 85 KB of heap per synthetic repository, and up to about ten times an upload's size
  while it is stored. The server works on as many uploads at once as fit in `--max-bundle-mb` together:
  eight of 61 MB sent at the same moment took it to 0.8 GB. Plan the limit at twice the heap you
  measure, and set `GOMEMLIMIT` to about 80% of it. The Helm chart does that from the container's limit.
- **Storage:** about 2.5 times the size of the bundles, for each commit kept (`--keep`).
- **Uploads:** 80 a second on this disk.

**On an object store** the number of requests decides the answer time:

| What | Storage requests |
|---|---|
| Start | One listing, then two per healthy repository, 64 at a time. A repair adds bundle and index reads, two conditional refs updates and a write of the index if needed. |
| A query | One per repository in the answer, 32 at a time, and one more the first time |
| An upload | Five writes and three reads for a new commit on a named branch in an existing repository, before retention. The client's branch check adds one refs read for a repository at its usual path. A first upload, a retry, cleanup of superseded files and retention can add requests. |

With a fixed delay added to every storage request, at 20,000 repositories and about 50 repositories in
an answer:

| Delay per request | Clients | Consumers p50 / p99 | Start |
|---|---|---|---|
| none (local disk) | 32 | 10.5 / 26.0 ms | 5 s |
| 20 ms | 4 | 67 / 91 ms | 15 s |
| 20 ms | 32 | 172 / 275 ms | 15 s |

These delays are modelled. Measure on your own store before you size for it. A key asked about again is
answered from memory while it is in the `--cache-mb` cache.

## Security model

- **The server does not read code.** It has no parser, no index and no third-party module; a test fails
  if one comes back.
- **Per-token rights:** CI tokens upload one repository; read tokens see only their repositories.
  Answers count what was hidden but do not name it.
- **Secrets are stored hashed** (SHA-256, file mode 0600), compared in constant time, never logged.
- **Revocation and expiry** take effect within a second, without a restart.
- **Transport:** HTTPS with TLS 1.2+, optional mTLS. Or a private network behind your proxy.
- **Every request is audited**, including authentication failures.
- **Rate limits apply to bad tokens too,** per client address, before a token is looked at. A token that
  worked within the last hour is still checked, so one bad client does not lock out others behind the
  same address.
- **A repository cannot write to another's data.** Whose name is stored where is checked before an
  upload writes anything, and of two names stored in the same form (`a/b` and `a:b`) the second has a
  place of its own.
- **Memory is bounded.** What an upload would take in memory is counted before it is read into it, and
  large answers wait for each other (see [Limits and timeouts](#limits-and-timeouts)).
- **No bodies and no machine paths are stored.** Each reference keeps its one source line, and
  each declaration its signature.
- **Of deployment files, only addresses are stored:** the host and path of a setting that is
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

- Only uploaded repositories are covered, and only their default branch. Every answer says so.
- Reflection and dependency injection between services are not found. Calls between services are matched,
  not compiler-resolved.
- No single sign-on built in: operators issue tokens, or `--authz-url` asks your platform.
- The filesystem store serves one host.
- S3 credentials are static keys or web identity, not EC2 or ECS instance credentials. GCS credentials are
  the metadata server or a service-account key, not `external_account` federation files.
- **Not tested on real cloud services or a real Kubernetes cluster.** Each storage protocol runs in the
  tests against emulators and S3-compatible servers, with two replicas on one store
  ([`deploy/compose`](../deploy/compose/README.md)). The Helm chart is linted, rendered and
  schema-checked for every storage mode.

## Upgrading

A server reads every older upload and store, so upgrade the server first, then `prism` in CI. Upgrade all
replicas of one store together, and run no `prune` or `delete` until all are: a replica older than v2.26
does not wait for a removal. [What each upload format added](LINK_SERVER_API.md#format-versions)

**To v2.26.** Upgrade the server for this one; clients can follow.

- **Behind more than one proxy** (a CDN in front of a load balancer), add `--proxy-hops 2`. With
  `--trust-proxy` the client address is now the one your proxy added to `X-Forwarded-For`, not the first
  one in it, so without the option all clients share the outer proxy's address, and its rate limit for bad
  tokens.
- **Storage that was mounted or replaced under a running server** is reported as away unless it holds
  repositories the server knows: `/health?ready=1` answers 503 and the log says why. Restart the server if
  you replaced it on purpose.
- **Very large uploads and answers** have limits they did not have: see [Limits and timeouts](#limits-and-timeouts).

**To v2.24.** The server is now `prism-link-server`, with its own image,
`ghcr.io/provasign/prism-link-server`. The options, the store, the token file and the API are the same,
and old and new clients and servers work together.

- **Scripts and systemd units:** replace `prism link-server` with `prism-link-server`.
- **Containers:** change the image name. The new image accepts a leading `link-server` argument.
- **Not switching yet:** `prism link-server` and the `ghcr.io/provasign/prism` image still run the server,
  and say on start-up that it has moved. A later release removes that.

**From v1.3.** The server refuses to start without `--tokens`, `PRISM_LINK_TOKEN` or `--no-auth`, and keeps
20 commits per repository unless you pass `--keep 0`.

## Troubleshooting

| Message | Cause and fix |
|---|---|
| `link-server: no credentials: pass --tokens …` | Create a token file, set `PRISM_LINK_TOKEN`, or pass `--no-auth` |
| `workspace push: 401 Unauthorized: missing, unknown, revoked or expired token` | Wrong, revoked or expired token; check `token list` |
| `workspace push: 403 …: token "ci-app" may not upload "…"` | The repository name doesn't match the token's `--upload`; check `--repo` and the token |
| `workspace push: 400 …: bundle format … is newer than this server accepts` | The client is newer than the server: upgrade the server |
| `workspace push: the link server did not take this repository's prism-services.yaml` | The operator has not named this repository with `--service-map` |
| `workspace push: 413 …` or `the link server's upload limit is lower than this repository needs` | Push with a current Prism, which folds heavily used symbols; else raise `--max-bundle-mb` on the server |
| `workspace push: Java was indexed without its library classpath (…)` | The build tool could not resolve the dependencies. The reason is in the brackets; see [Maven builds that need arguments or credentials](SETUP.md#maven-builds-that-need-arguments-or-credentials) |
| `workspace push: the Java library classpath resolved, but some of the code does not compile here (…)` | Usually sources the build generates: build the project, then `prism index --force` |
| `workspace push: the tree has uncommitted changes …` | Commit, or push from a clean CI checkout |
| `workspace push: HEAD is detached, so no branch is recorded …` | Add `--ref main` in CI |
| `server … NOT REACHED (503 Service Unavailable: the access check did not answer; nothing was read)` | The server could not get an answer from its `--authz-url` endpoint. Check that endpoint and `prism_link_access_checks_total{result="failed"}` |
| `… NOT SEARCHED: the server has lost their upload, push them again` in an answer | The storage lacks a bundle its refs name, or it is unreadable. The server's log names it, and `check` lists all. Run those repositories' CI again |
| `413 … the answer is too large` | Update Prism, which is sent heavily used symbols by file; else ask about fewer symbols |
| `… NOT READABLE with this token, not searched` in an answer | Your read token doesn't cover those repositories; ask for a wider one if you need them |
| `server … NOT REACHED (… x509: certificate signed by unknown authority)` | Set `PRISM_LINK_CA` to your CA's PEM |
| `server … NOT REACHED (… tls: certificate required)` | The server requires mTLS: set `PRISM_LINK_CLIENT_CERT` and `PRISM_LINK_CLIENT_KEY` |
| `S3 bucket …: S3 403 …: AccessDenied` at start | Credentials or bucket policy (see the permissions above) |
| `the store ignores conditional writes …` at start | The object store does not honour `If-Match`. Use one that does, or run one replica with `--single-replica` |
| Uploads through one replica missing from another | Within `--refresh`, expected. Longer: check that both use the same `--s3` URL and the logs for `catalog refresh failed` |
| `check` reports `branch main points at missing commit` | A bundle was deleted outside Prism; re-run the consumer's CI or delete the branch's commit with `delete --sha` |
| A consumer appears twice | Uploaded under two `--repo` names; delete one with `delete --repo` |
