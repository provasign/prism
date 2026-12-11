# Prism Threat Model

## Scope

Prism is a local code-indexing and context-delivery tool. It reads repositories,
stores a Grove graph and delivery metadata, exposes CLI/MCP/optional loopback
HTTP surfaces, and may modify coding-tool configuration during `prism init`.
Optionally it reads other repositories linked to this one (local checkouts or
read-only clones) and asks a link server that the organization hosts; `prism
link-server` is that server. `prism sbom` contacts a public service only when
a flag asks for it: `--fetch-licenses` (deps.dev), `--vulnerabilities` (OSV),
and `--resolve`, which runs the project's package managers against the
registries the project is configured for. `prism graph` offers the last two as
buttons and does neither until one is pressed.

## Assets and boundaries

- Source, paths, symbols, documentation, and accidental credentials are assets.
- Repository content is untrusted input, including syntax, symlinks, and text
  that resembles agent instructions.
- MCP and local HTTP clients are separate processes. Loopback is not an
  authentication boundary against other local processes.
- Native analyzers, GitHub Actions, registries, and downloaded binaries cross
  dependency and supply-chain boundaries.
- Linked repositories and link-server answers are content from other
  repositories: untrusted input, like the local tree.
- A link server holds each uploaded repository's uses of other repositories'
  symbols (one source line per use) and its signatures; no bodies, secrets or
  machine paths.

## Primary threats and controls

| Threat | Current control |
|---|---|
| Path traversal or symlink escape | Canonical roots and path-within-root checks |
| Credential/key indexing | Security-sensitive extensions and bare `.env` are excluded from Grove's index. `prism cbom` reads certificate, key, keystore and TLS configuration files directly to describe them (type, size, subject, algorithms); it never writes a key's value |
| Package names sent off the machine | Only with `prism sbom --fetch-licenses`: each package whose license is not on the machine is looked up at api.deps.dev by ecosystem, name and version. A package built from a directory of the repository, or an npm package from a registry other than the public one, is never sent. Only with `--vulnerabilities`: each listed package version is looked up at api.osv.dev by package URL (ecosystem, name, version), with the same exclusions plus Go modules `GOPRIVATE` covers and packages with no version. A private package under an ordinary name in another ecosystem is sent by name |
| A package manager run on the repository's build files | Only with `prism sbom --resolve`, never for a repository marked untrusted. It runs in a temporary copy holding the build files alone, with install scripts and plugins off (`--ignore-scripts`, `--no-scripts --no-plugins`, `UV_NO_BUILD`), resolves versions without installing, and is removed afterwards; the repository is not written to. `swift package resolve` evaluates `Package.swift` and `dotnet restore` evaluates the project file, as building them does: the trust is the one indexing already asks for. The package manager contacts the registries the project is configured for, with the user's own credentials for them |
| Credentials returned by read or text search | A text search keeps ripgrep semantics but withholds the line text of matches in `.env*`, key, keystore and credential files (`internal/sensitive`); `read` refuses them. `--include-sensitive` (MCP `include_sensitive`) shows them; `sensitive_paths:` in prism.yaml adds patterns and cannot remove the defaults |
| Hostile files in the tree | Indexing and `read` skip FIFOs, sockets and devices (opening a FIFO blocked forever); `read` reports binary files by size and never loads a file over 2 MB whole |
| Cross-conversation under-delivery | Direct CLI handlers do not load persistent conversation caches |
| Stale or partial graph presented as complete | Operations expose completeness; `prism doctor` reports readiness |
| Resource exhaustion | Bounded delivery, file limits, timeouts, and parser fallbacks |
| Local HTTP exposure | `prism serve` binds to `127.0.0.1`, checks Host and Origin, accepts only JSON posts and requires a per-run bearer token (`.grove/serve.token`, 0600); a non-loopback `--listen` requires `--token-file` |
| Graph explorer exposure | `prism graph` binds to loopback, checks Host, and requires a per-run random token (`X-Prism-Token`) on every `/api/*` request; the token travels in the printed address's fragment and the page moves it into sessionStorage |
| Malformed or hostile MCP input | Frames over 16 MB or with a negative length are rejected (-32600), unparseable JSON gets -32700, a panic in one request answers -32603 instead of ending the session; `tools/call` runs concurrently (at most 4) and honours `notifications/cancelled` |
| Binary handoff | When its binary changes on disk the MCP server re-executes the launch path only if that file is owned by the user (or root) and not group- or world-writable |
| Repository code run during indexing | Compiler-backed analysis runs the repository's own build tools (Maven/Gradle, its typescript, rust-analyzer build scripts and proc macros, a pinned go toolchain). The user decides per repository: `prism untrust`, `--untrusted` or `PRISM_UNTRUSTED=1` turn all of it off. The decision lives in `~/.config/prism/trusted.json` and is never read from the repository. The default is trusted, with a one-time notice per repository naming `prism untrust`. The Python pass runs `python -I` so repository files cannot shadow the standard library. |
| A cloned repository adds links | A link written in a committed `prism.yaml` takes effect only after it is confirmed on this machine; an untrusted repository links nothing |
| Build tools of a fetched repository | `prism workspace add <git-url>` indexes the clone untrusted (no build tools) unless `--trusted` is passed; the choice is recorded for the clone |
| Hostile text from a link server | Every uploaded line and signature is cleaned at upload and again before printing: control characters and bidirectional overrides removed, lines cut to 300 characters around the referenced name. Bundles with control characters in names, oversized fields or more than 20,000 references to one symbol are refused |
| Link-server credentials | Clients take tokens from their environment, never from a repository. The server stores token hashes only, scopes each token to the repositories it may upload or read, audits every request, rate-limits failures, and serves TLS or mTLS ([LINK_SERVER.md, security model](docs/LINK_SERVER.md#security-model)) |
| Graph explorer starting other explorers | `POST /api/open-repo` needs the per-run token and the `X-Prism-Graph` header, and opens only a linked repository with a local copy |
| Installer substitution | Checksums are mandatory; releases publish provenance and SBOM artifacts |

## Retention

The Grove index and Prism ledger/session cache are local. They can reveal file
names, symbols, hashes, and delivery history. Remove repository-local state and
user cache entries when disposing of a project or workstation. Do not include
caches in support bundles. Direct CLI reads do not persist conversation delivery
state; persistent MCP sessions may retain delivery hashes for deduplication.

## Residual risks

Static analysis cannot fully model reflection, runtime dependency injection,
generated code, or dynamic dispatch. Native tool failure can degrade evidence.
Consumers must treat degraded results as evidence, not proof, and run
language-native builds and tests before release.
