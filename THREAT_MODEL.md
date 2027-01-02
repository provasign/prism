# Prism Threat Model

## Scope

Prism is a local code-indexing and context-delivery tool. It reads repositories,
stores a Grove graph and delivery metadata, exposes CLI/MCP/optional loopback
HTTP surfaces, and may modify coding-tool configuration during `prism init`.
Optionally it reads other repositories linked to this one (local checkouts or
read-only clones) and asks a link server that the organization hosts:
`prism-link-server`, a separate program with no parser, no index and no
third-party module. `prism sbom` contacts a public service only when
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
  code (one source line per use), its signatures, the fields of the types its
  routes take and give, and the addresses its deployment files give settings
  (host and path only); no bodies, secrets or machine paths. Of a file that
  the repository names in `sensitive_paths`, or that is sensitive by its name,
  it holds the places and the names, and no line, signature or field
  ([LINK_SERVER.md, keeping files back](docs/LINK_SERVER.md#keeping-files-back)).

## Primary threats and controls

| Threat | Current control |
|---|---|
| Path traversal or symlink escape | Canonical roots and path-within-root checks |
| Credential/key indexing | Security-sensitive extensions and bare `.env` are excluded from Grove's index. `prism cbom` reads certificate, key, keystore and TLS configuration files directly to describe them (type, size, subject, algorithms); it never writes a key's value. Of a crypto call it shows only the argument that names the algorithm. User names, passwords and credential parameters in a dependency's URL are dropped when the build file is read |
| Package names sent off the machine | `--fetch-licenses` sends missing license coordinates to deps.dev. `--vulnerabilities` and the explorer's opt-in lookup send package URLs to OSV. Both skip local and versionless packages, Go modules covered by GOPRIVATE, GONOPROXY or GONOSUMDB, and npm coordinates unless all installations have a public registry origin. This includes temporary lockfiles. Other private names can still be sent. Disable external lookup for confidential repositories. |
| Build tools executing project code | Indexed BOM commands refresh the index. Indexing may invoke project build tools. Mark unfamiliar repositories untrusted before scanning. `--resolve` also asks package managers about unpinned builds and can contact configured registries with local credentials. It uses temporary build files and disables install scripts where supported. SwiftPM and dotnet can evaluate project code. Gradle beside a Maven POM runs in place. Untrusted mode disables those extra resolution steps. |
| Credentials returned by read or text search | A text search keeps ripgrep semantics but withholds the line text of matches in `.env*`, key, keystore and credential files (`internal/sensitive`); `read` refuses them. The rule is applied in the search itself, so every command that prints matched lines follows it. `--include-sensitive` (MCP `include_sensitive`) shows them; `sensitive_paths:` in prism.yaml adds patterns and cannot remove the defaults |
| Hostile files in the tree | Indexing and `read` skip FIFOs, sockets and devices (opening a FIFO blocked forever); `read` reports binary files by size and never loads a file over 2 MB whole |
| Cross-conversation under-delivery | Direct CLI handlers do not load persistent conversation caches |
| Stale or partial graph presented as complete | Operations expose completeness; `prism doctor` reports readiness |
| Resource exhaustion | Bounded delivery, file limits, timeouts, and parser fallbacks |
| Local HTTP exposure | `prism serve` binds to `127.0.0.1`, checks Host and Origin, accepts only JSON posts and requires a per-run bearer token (`.grove/serve.token`, 0600); a non-loopback `--listen` requires `--token-file` |
| Graph explorer exposure | `prism graph` binds to loopback, checks Host, and requires a per-run random token (`X-Prism-Token`) on every `/api/*` request; the token travels in the printed address's fragment and the page moves it into sessionStorage |
| Malformed or hostile MCP input | Frames over 16 MB or with a negative length are rejected (-32600), unparseable JSON gets -32700, a panic in one request answers -32603 instead of ending the session; `tools/call` runs concurrently (at most 4) and honours `notifications/cancelled` |
| Binary handoff | When its binary changes on disk the MCP server re-executes the launch path only if that file is owned by the user (or root) and not group- or world-writable |
| Repository code run during indexing | Compiler-backed analysis runs the repository's own build tools (Maven/Gradle, its typescript, rust-analyzer build scripts and proc macros, a pinned go toolchain). The user decides per repository: `prism untrust`, `--untrusted` or `PRISM_UNTRUSTED=1` turn all of it off. The decision lives in `~/.config/prism/trusted.json` and is never read from the repository. The default is trusted, with a one-time notice per repository naming `prism untrust`. It covers every directory below the one named, and the repository's other git work trees; a nearer decision wins. A trust file that cannot be read trusts nothing. The Python pass runs `python -I` and never puts the repository on `sys.path`. Untrusted, cargo starts outside the repository, so its `rust-toolchain.toml` and `.cargo/config.toml` choose nothing. Git runs with `core.fsmonitor` off |
| Repository code run by `prism-ci` | With `-analyzers` the compiler passes run the repository's own build tools, as Prism does on a laptop: the job is for merged code of repositories the operator trusts. `-untrusted`, or `GROVE_UNTRUSTED=1` on the runner, is for outside code: no build tool of the repository runs, and compilers see a private copy of the screened files. Neither is read from the repository. The job that runs the build should hold no write access to the receiver. What compilers report about withheld files is dropped before it is stored, and the receiver validates every upload and runs no build |
| A build reading the user's secrets | Maven and Gradle runs get a scrubbed environment: what the tools need to run, JVM options, and the variables the user's own `~/.m2/settings.xml` names. A settings file inside the repository gets none unless the user lists them in `PRISM_BUILD_ENV`, which is read from the environment only. rust-analyzer, which runs build scripts and proc macros, gets the same: `CARGO_*` and `RUSTUP_*` without tokens, the usual compiler variables, and what `PRISM_BUILD_ENV` lists. Other compilers and analyzers get none of them |
| A cloned repository adds links | A link written in a committed `prism.yaml` takes effect only after it is confirmed on this machine; an untrusted repository links nothing |
| Build tools of a fetched repository | `prism workspace add <git-url>` indexes the clone untrusted (no build tools) unless `--trusted` is passed; the choice is recorded for the clone |
| Hostile text from a link server | Every uploaded line and signature is cleaned at upload and again before printing: control characters and bidirectional overrides removed, lines cut to 300 characters around the referenced name. Credentials in URLs, strings given to something named as a secret, and strings in calls to a cryptography library are blanked. Bundles with control characters in names, oversized fields or more than 100,000 records of references to one symbol are refused |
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
