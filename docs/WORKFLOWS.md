[Prism](../README.md) / Workflows

# Review a change with Prism

[Commands](#command-reference) · [CI](#architecture-and-ci) · [Linked repositories](#working-across-repositories) · [Link server](#link-server-change-impact-across-your-whole-organization) · [Exit codes](#exit-codes)

In the [Prism source tree](https://github.com/provasign/prism), try a signature change to the argument parser shared by two commands. Start with the existing function and inspect the returned sites before editing.

```sh
prism lookup parseBOMArgs --format text
prism change-impact parseBOMArgs --format text
prism query --terms parseBOMArgs,cmdSBOM,cmdCBOM --format text
```

After editing, use `prism test-plan` to identify relevant tests. Run them and check the diff with `prism verify --base main` if the build leaves callers unchecked.

## Workflow for coding agents

The steps below name MCP operations (`prism(op=...)`); the CLI commands have
the same names (`prism lookup`, `prism search`, `prism change-impact`, ...).

1. Use `lookup` for a known symbol or `search` for an unknown location; batch related names in one call.
2. Use `change_impact` when callers, overrides, contracts, or other affected sites need checking; a clearly local body-only edit need not call it. Preserve the returned set when used.
3. Use `query` for related source context around explicit anchors, or `read` for a known file or range; inspect omission markers.
4. Use exhaustive text search for wide concept removals and other completeness questions.
5. Run relevant tests. `verify` is optional in every language. Consider it for Python, unchecked JavaScript, or PHP contract changes; for TypeScript or checked JavaScript, only when affected files lack a complete typecheck. Skip it after a complete build/typecheck of affected Go, Java, Rust, C/C++, or C# targets.

`prism search --scope text` is a real repository text search. The graph adds value after location: callers, implementations, type relationships, tests, architectural edges, and completeness checks.

## Command reference

| Need | Operation |
|---|---|
| Locate a symbol or exact text | `prism search` |
| Gather edit-ready source around known anchors | `prism query` |
| Read one file or symbol | `prism read` / `prism lookup` |
| Change a method signature | `prism change-impact` |
| Plan a rename | `prism rename-plan` |
| Evolve an interface | `prism missing-implementations` |
| Check an agent-authored diff | `prism verify` |
| Enforce component boundaries | `prism arch` |
| See which dependency versions the code uses, and where | `prism deps` |
| Find the code that calls a method from a vulnerable dependency | `prism deps --symbol`, then `prism callers` |
| Write a software or cryptography bill of materials | `prism sbom` / `prism cbom` |

Structural results report indexed coverage and known stale, partial, or heuristic evidence. A closed indexed result does not prove that every runtime caller or required edit is known.

### More commands

For optional registry and advisory lookups, review the [network and privacy settings](SBOM.md#optional-lookups) first.

```sh
prism references Config.Model --kind write   # resolved sites, tagged decl/call/read/write/type-use
prism callers Handler.toolVerify --depth 3   # transitive callers as a tree
prism path cmdCI Handler.toolVerify          # shortest resolved call path
prism lookup internal/config/config.go:16    # a path:line names the symbol declared there
prism test-plan --format targets             # runner targets: Go -run patterns, pytest ids, Class#method
prism change-impact --diff --base main       # what the working-tree diff reaches
prism export --format scip -o index.scip     # the graph as a SCIP index (Sourcegraph, Glean, ...)
prism sbom -o sbom.cdx.json                  # CycloneDX 1.6 software bill of materials
prism sbom --vulnerabilities --format text   # the same, with known vulnerabilities from OSV
prism sbom --resolve                         # ask the package manager where no lockfile pins versions
prism sbom --fixtures                        # also read the lockfiles below test-fixture directories
prism sbom --crypto --format text            # mark the packages the code's cryptography goes through
prism sbom --crypto --no-tests               # exclude test and example sites from crypto analysis
prism cbom -o cbom.cdx.json                  # CycloneDX 1.6 cryptography bill of materials
prism deps                                   # each build unit's dependencies, versions and use sites
prism deps github.com/spf13/cobra --sites    # the symbols used from one dependency, every site
prism deps --capabilities crypto             # standard-library crypto calls, weak algorithms flagged
prism deps --unused                          # direct Go and npm dependencies with no source use
prism deps --symbol 'go:example.com/lib#Client.Do' --server .   # every uploaded site, with the version each uses
```

Most commands print text by default. Pass `--format json` for machine-readable output.
`sbom` and `cbom` write CycloneDX JSON by default (`--format text` for a summary).

## Architecture and CI

Add boundary rules to `prism.yaml`:

```yaml
version: 2
harnesses: "claude,codex"
arch_deny: internal/cli -> internal/mcp    # one rule per line; repeat the key
arch_deny: internal/config -> internal/*
```

`prism config .` lists every key with its value and where it came from; `prism config --check .`
exits 1 on an unknown key or an invalid value.

Then run:

```sh
prism map .
prism arch .
prism verify . --base main
```

- `prism map` draws the component-level map: directories, the dependency edges between them
  with weights and evidence, and cycles.
- `prism arch` reports the concrete `file:line` evidence for each forbidden component edge.
- `prism verify` checks the current diff for missed impact sites, new component dependencies,
  and introduced architecture violations.

### API changes between releases

```sh
prism api-diff --base v1.2.0
```

- **Lists** the exported-API changes since that revision: removed, signature changed, no longer
  exported, renamed, an interface that gained a member, added.
- **Gives a verdict** (`breaking`, `additions-only` or `compatible`) with semver advice, and exits 1
  when the change is breaking.
- **Names the in-repository callers** of each breaking change.
- **A changed package identity is breaking too:** the Go module path, npm package name, Maven
  coordinates, or crate or Python project name, since every importer must change.
- **Not counted as API:** tests, Go `internal/` packages and Go `main` packages. Files git does not
  track are left out unless you pass `--include-untracked`.
- **Code and manifests only:** CLI flags, configuration keys and wire protocols are not API to it.

### Pull-request gate

```sh
prism ci . --base origin/main --format github
```

- Fails on a missed site or a new architecture violation, and annotates the lines.
- The composite action in [`.github/actions/prism-ci`](../.github/actions/prism-ci/action.yml) runs it
  in GitHub Actions and can post one sticky comment. Configure it with `ci_fail_on:` and
  `ci_comment:` in `prism.yaml`.

## Working across repositories

Link the other repositories a change can reach, and the same commands answer for them:

```sh
cd library
prism workspace add ../app             # a local checkout; or a git URL[@ref], fetched read-only
prism change-impact Client.Send        # call sites in app first, then this repository
prism lookup app.Handler --repo app    # answer from one linked repository
prism workspace discover               # related checkouts found in go.mod, package.json, pom.xml, ...
```

- **Each repository keeps its own index.** Links are followed when a question is asked.
- **Covered commands:** `lookup`, `read`, `search`, `change-impact`, `verify` and `test-plan`.
  Every answer says which repositories it covered and how: compiler-resolved, or name-matched only.
- **Seeing the links:** `prism map` and the `prism graph` explorer show the edges that cross into
  linked and uploaded repositories, and the explorer's change impact lists their sites.
- **Trust:** a link written in a cloned `prism.yaml` takes effect only after you confirm it on your
  machine, and an untrusted repository links nothing.
- **Repositories you don't have checked out** are covered by the
  [link server](#link-server-change-impact-across-your-whole-organization), which their CI uploads to.

Guides: [docs/MULTI_REPO.md](MULTI_REPO.md) for linking, and
[docs/LINK_SERVER.md](LINK_SERVER.md) for running a link server.

## Link server: change impact across your whole organization

A change to a shared library reaches services you don't have checked out. The link server closes that gap:

1. **Each consumer's CI uploads a link bundle** on merge: where the repository uses other repositories' symbols (compiler-resolved, one line each) and its own signatures. No function bodies, no machine paths.
2. **The server keeps them**, on one host or as replicas on shared storage.
3. **Developers and coding agents ask it** from the library: `change-impact`, `verify`, `test-plan` and `lookup` list every readable consumer site next to the local callers. Each site is pinned to the consumer's commit, and the answer says what it could not cover.

![Prism link server architecture: consumer repositories' CI uploads link bundles with per-repository tokens; the self-hosted link server runs as replicas behind HTTPS on AWS S3, Azure Blob Storage, Google Cloud Storage, a private data centre's S3-compatible store or a local disk; developers and agents ask it from the library and get every readable consumer site with coverage](images/link-server-architecture.svg)

| Feature | Details |
|---|---|
| **Access control** | Per-token rights: CI tokens upload one repository, read tokens see only their teams' repositories, admin tokens manage the store. Expiry and instant revocation |
| **Storage** | AWS S3 · Azure Blob Storage · Google Cloud Storage · S3-compatible stores in your data centre (MinIO, Ceph, …) · a local disk |
| **Scale** | Any number of replicas on shared storage; p99 under 25 ms at 1,000 repositories and about a million references |
| **Security** | TLS and mTLS, an audit log of every request, rate limits, no secrets or source bodies stored |
| **Operations** | Container image and Helm chart, Prometheus metrics, retention, integrity check, backup and restore |
| **Languages** | Go, Java, TypeScript / JavaScript (compiler-resolved); Kotlin (typed by the classpath); Python, Rust, PHP (import-scoped). C# references are not uploaded |

```sh
prism link-server token create --tokens tokens.json --name ci-payments --upload github.com/acme/payments-api
prism link-server --s3 s3://acme-prism-links/prod --tokens tokens.json --tls-cert tls.pem --tls-key tls-key.pem
prism workspace push --server https://links.acme.internal --ref main      # in each consumer's CI
echo 'workspace_server: https://links.acme.internal' >> prism.yaml       # in the library; then change-impact as usual
```

Guide: [docs/LINK_SERVER.md](LINK_SERVER.md), which covers deployment on AWS, Azure, Google Cloud and in private data centres, credentials, CI setup, the HTTP API, sizing and what was tested.

## Exit codes

Exit codes are the same for every command (`prism help exit-codes`):

| Code | Meaning |
|---|---|
| 0 | Answered |
| 1 | Finding |
| 2 | Usage error |
| 3 | Degraded |
| 4 | Not found |
| 5 | Ambiguous |
| 70 | Internal failure |
