# Prism

**See which callers and tests a code change can affect.** Prism builds a local code graph for you and your coding agent. Explore it in the browser, ask questions from the CLI or connect your agent over MCP.

[Install](#install) · [Try the graph](#quick-start) · [Set up an agent](docs/SETUP.md) · [SBOM and CBOM](#bills-of-materials) · [Benchmarks](#benchmark)

[![Prism shows the shared argument parser, both commands that call it and three tests. The Edit sites panel lists the lines to review.](docs/images/prism-change-impact.png)](docs/images/prism-change-impact.png)

*What happens if we change `parseBOMArgs`? In Prism’s own code, two commands and three tests call it. The outer ring shows what’s one hop further away. Select any screenshot to enlarge it.*

See [the CI indexing worker](docs/PRISM-CI.md) for partitioned snapshots and incremental publication.

## Install

**Homebrew** on macOS or Linux

```sh
brew install provasign/tap/prism
```

<details>
<summary>Standalone installers for macOS, Linux and Windows</summary>

**macOS or Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/provasign/prism/v2.30.5/install.sh | VERSION=v2.30.5 bash
```

**Windows PowerShell**

```powershell
$env:VERSION="v2.30.5"; irm https://raw.githubusercontent.com/provasign/prism/v2.30.5/install.ps1 | iex
```

See [installer checks and options](docs/SETUP.md#standalone-installer) for checksum verification, provenance and install paths.

</details>

Prism ships as a single binary with [Grove](https://github.com/provasign/grove) built in. [Release notes](https://github.com/provasign/prism/releases) · [Upgrade from 1.x](docs/SETUP.md#upgrading-from-1x)

## Quick start

Run this command from the root of a trusted repository.

```sh
prism graph
```

The browser opens locally while Prism builds the index. Press **/** to search for a function, select **Change impact** and turn on **Tests**. Open **Edit sites** for file names and line numbers. Check **Summary** for gaps in coverage.

> **Working with unfamiliar code?** Run `prism untrust .` first. Indexing can run build tools from the checkout. [Security and privacy](#security-and-privacy)

### Try the same change in the terminal

Run these commands in the Prism repository, or replace `parseBOMArgs` with a symbol from your own project.

```sh
prism lookup parseBOMArgs --format text
prism change-impact parseBOMArgs --format text
prism query --terms parseBOMArgs --format text
```

After editing, run the relevant tests. Use `prism verify --base main` to check the diff for missed sites. [More workflows and CI examples](docs/WORKFLOWS.md)

### Connect a coding agent

```sh
prism init --dry-run .
prism init .
```

Run these commands in an interactive terminal. Choose the agents and interface (CLI or MCP), review the preview, then apply the settings and reload your agent.

In a script, specify the agent explicitly. [Setup without prompts](docs/SETUP.md#setup-without-prompts) · [Troubleshooting](docs/SETUP.md#help-and-diagnosis)

## Bills of materials

**Which services depend on this package?** In **Libraries**, select a package to see its software bill of materials (SBOM) entry alongside its use sites. In this example, five services share `jose` 6.2.19.

[![Five TypeScript services point to the same jose dependency. Its panel lists the version, license and cryptographic operations.](docs/images/prism-libraries.png)](docs/images/prism-libraries.png)

**Which functions use RSA?** Switch to **Crypto** and select the signature algorithm. The cryptography bill of materials (CBOM) connects it to three token verification functions in those services.

[![RSA signature verification appears in the API gateway, billing and reports.](docs/images/prism-crypto.png)](docs/images/prism-crypto.png)

Export the two inventories as CycloneDX 1.6 JSON or combine package and crypto evidence in a text report.

```sh
prism sbom -o sbom.cdx.json
prism cbom -o cbom.cdx.json
prism sbom --crypto --format text
```

Check coverage before interpreting a missing result. The reports describe the checkout. Runtime settings and the contents of a deployed image can differ.

[Trace a dependency](docs/SBOM.md) · [Inspect crypto providers in Cloud Foundry UAA](docs/CBOM.md#providers) · [Review measurements](docs/research/sbom-cbom/verification.md)

## Working across repositories

**Who else uses this function, or calls this route?** Link the checkouts on your machine, and the same commands list their call sites.

```sh
prism workspace add ../app
prism change-impact Client.Send --format text
```

For repositories nobody has checked out, run a **link server** inside your organization. Each repository’s CI uploads where it uses other repositories’ code. Every developer and coding agent can then see who is affected, including services that call each other over HTTP, gRPC or a queue.

```sh
prism lookup "POST /api/orders"                # who serves it, what it takes and gives
prism workspace trace "GET /checkout/{id}"     # follow the request from service to service
```

Answers name the commit of each repository and say what they could not cover.

[Link local repositories](docs/MULTI_REPO.md) · [Run a link server](docs/LINK_SERVER.md) · [Calls between services](docs/SERVICES.md)

## Benchmark

In one run with Claude Code and Sonnet 5.5, **Prism v1.9.1** solved 32 of 32 change tasks against 31 with native tools. On 41 bug fixes it solved 25 against 26. These runs predate Prism 2.x.

[Task costs, methodology and limits](docs/benchmarks/prism-v1.9.1-2026-11-29.md) · [SBOM and CBOM studies](docs/research/sbom-cbom/README.md)

## Security and privacy

The index stays local. The browser and HTTP server use loopback and a per-run token. Optional package resolution and public lookups can send package names and versions to external services. [Trust settings](docs/SETUP.md#security-and-privacy) · [Network options](docs/SBOM.md#optional-lookups) · [Report a security issue](SECURITY.md)

## Documentation

| I want to… | Guide |
|---|---|
| See callers, tests and dependency paths | [Graph explorer](docs/GRAPH.md) |
| Check language support or a missing toolchain | [Languages](docs/SETUP.md#language-support) · [Diagnostics](docs/SETUP.md#help-and-diagnosis) |
| Review a pull request or enforce architecture rules | [Workflows and CI](docs/WORKFLOWS.md#architecture-and-ci) |
| See who uses my code in other repositories | [Linked repositories](docs/MULTI_REPO.md) · [Link server](docs/LINK_SERVER.md) · [Calls between services](docs/SERVICES.md) |
| Integrate Prism into a tool | [HTTP API](docs/HTTP_API.md) · [Go library](docs/GO_KIT.md) |

## Contributing

Include a regression test with an independent expected result for accuracy changes. Link performance claims to reproducible evidence in [provasign/research](https://github.com/provasign/research).

[Contributing](CONTRIBUTING.md) · [Governance](GOVERNANCE.md) · [Support](SUPPORT.md) · [Threat model](THREAT_MODEL.md)

## License

Apache License 2.0. See [LICENSE](LICENSE).
