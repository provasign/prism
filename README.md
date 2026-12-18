# Prism

**Semantic change intelligence for coding agents.** Prism turns indexed repository structure into task-shaped answers: potential change-impact sites, source context, and a review of an agent-authored diff.

Prism embeds the [Grove](https://github.com/provasign/grove) code graph. It runs locally as one binary, exposes CLI and MCP interfaces, and requires no hosted service or API token. For organizations, the optional **link server**, which you host, extends every answer across all your repositories.

## Link server: change impact across your whole organization

A change to a shared library reaches services you don't have checked out. The link server closes that gap:

1. **Each consumer's CI uploads a link bundle** on merge: where the repository uses other repositories' symbols (compiler-resolved, one line each) and its own signatures. No function bodies, no machine paths.
2. **The server keeps them**, on one host or as replicas on shared storage.
3. **Developers and coding agents ask it** from the library: `change-impact`, `verify`, `test-plan` and `lookup` list every readable consumer site next to the local callers. Each site is pinned to the consumer's commit, and the answer says what it could not cover.

![Prism link server architecture: consumer repositories' CI uploads link bundles with per-repository tokens; the self-hosted link server runs as replicas behind HTTPS on AWS S3, Azure Blob Storage, Google Cloud Storage, a private data centre's S3-compatible store or a local disk; developers and agents ask it from the library and get every readable consumer site with coverage](docs/images/link-server-architecture.svg)

| | |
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

Guide: [docs/LINK_SERVER.md](docs/LINK_SERVER.md), which covers deployment on AWS, Azure, Google Cloud and in private data centres, credentials, CI setup, the HTTP API, sizing and what was tested.

## Why Prism

Text search is excellent for locating a name. It cannot reliably distinguish references from unrelated text, follow an override family, or enumerate types that implicitly satisfy an external interface. Prism combines full-text search with a typed project graph, then exposes the result through operations that match the question an agent is trying to answer.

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

## Benchmark

Reference benchmark: [docs/benchmarks/prism-v1.9.1-2026-11-29.md](docs/benchmarks/prism-v1.9.1-2026-11-29.md)
(2026-11-29), measured on v1.9.1. 2.x was not re-benchmarked: 2.0 changed two answers (see [Upgrading to 2.0](#upgrading-to-20)), and 2.1 and 2.2 added commands and moved to Grove v0.67.0. Claude Code with Sonnet 5.5, native tools vs Prism through the CLI
interface (`prism init --interface cli`). Same tasks, checkouts and tests in both
arms. Task cost is everything after the first request of a session, repriced at
Sonnet 5.5's 5-minute-cache prices.

**Change work.** 32 seeded tasks in Python, Java, TypeScript and Go: method
renames where the name is shared with unrelated methods, property renames, and
signature changes.

| | Native | Prism | Prism / native |
|---|---:|---:|---:|
| Solved | 31 / 32 | 32 / 32 | |
| Task cost per task | $0.0924 | $0.0768 | 0.83× |
| Tool calls per task | 9.5 | 6.8 | 0.72× |
| Startup per session | $0.0649 | $0.0667 | 1.03× |

**Bug fixes.** 41 GitHub issues filed after the model's training cutoff, in Go,
Java, TypeScript and Python projects.

| | Native | Prism | Prism / native |
|---|---:|---:|---:|
| Solved | 26 / 41 | 25 / 41 | |
| Task cost per task | $0.0772 | $0.0747 | 0.97× |
| Tool calls per task | 8.3 | 7.7 | 0.92× |
| Startup per session | $0.0651 | $0.0668 | 1.03× |

Bug fixes are at parity: the one solve difference was ruled a task-level miss
after reading both transcripts.

**Over a session.** Startup is paid once per session, task cost once per task.
Projected saving of Prism vs native for a session of N tasks of one kind:

| Tasks in session | Change work | Bug fixes |
|---:|---:|---:|
| 1 | 9% | 1% |
| 10 | 16% | 3% |
| 40 | 16% | 3% |

The projection does not model context growth within a session or count
Prism's one-time indexing. Limits: one model, one agent, one run per cell.
The fact sheet has per-language slices, the comparison with October's v0.87.39
run, engine accuracy per language, and links to raw records in
[provasign/research](https://github.com/provasign/research).

## Install

```sh
# Homebrew (macOS or Linux)
brew install provasign/tap/prism

# macOS or Linux installer, pinned to a release
curl -fsSL https://raw.githubusercontent.com/provasign/prism/v2.12.0/install.sh | VERSION=v2.12.0 bash

# Windows PowerShell
$env:VERSION="v2.12.0"; irm https://raw.githubusercontent.com/provasign/prism/v2.12.0/install.ps1 | iex
```

The current release is v2.12.0. It embeds Grove v0.71.0 (Astkit v0.16.11).
Upgrading from 1.x: see [Upgrading to 2.0](#upgrading-to-20).

**About the standalone installer**

- It verifies the SHA-256 checksum, and the release's signature or build attestation when
  `cosign` or a logged-in `gh` is installed. `PRISM_REQUIRE_PROVENANCE=1` makes that check required.
- It writes to `~/bin`. Set `INSTALL_DIR` to choose another directory.
- It does not edit your shell rc file unless you pass `--modify-path` (`… | bash -s -- --modify-path`).
- `--dry-run` lists what it would write.
- It verifies the installed version and removes Prism registrations left by the old global
  configuration model.

**Upgrading and switching methods**

- Use either Homebrew or the standalone installer, not both. If both are present with different
  versions, `prism init` and the MCP server report their paths.
- Running Prism MCP servers keep working through an upgrade: each switches to the new binary on
  its next request. `--stop-servers` stops them instead.
- After changing installation methods, run `prism cleanup-global`, then `prism init` in each project.

**From source:** `make build` builds the binary and `make test` runs the full test suite.

## Quick start

From the root of a repository:

1. **Set up your coding agents.**

   ```sh
   prism init .
   ```

   Init asks which agents to configure and how they should reach Prism (CLI or MCP; see below).
2. **Build the index.**

   ```sh
   prism index .
   ```

   This is optional: the first query builds the index if it is missing. A run reports where it
   is on stderr: the step (of 6: listing files, parsing, storing, compiler passes, building
   edges, writing edges), the files or symbols done, and the time spent. On a terminal that is
   one line redrawn in place; in a pipe or an agent's shell it is a line per step once a run
   passes ten seconds, so a short run prints nothing. `PRISM_NO_PROGRESS=1` turns it off.
3. **Restart or reload your coding agent.** In Claude Code with MCP, approve the `.mcp.json`
   servers if asked, then check with `claude mcp list`.
4. **Commit the files init wrote.**

Then try it yourself:

```sh
prism search QueryData --scope text --exhaustive --files-only   # find an anchor
prism change-impact 'QueryDataHandler.QueryData'                # every site a change reaches
prism query --terms ValidateRequest --include graph             # source around anchors, callers, tests
prism verify --base main                                        # review the current diff
```

### What `prism init` does

- Detects installed and previously configured agents, recommends those, and asks which to configure.
- Asks how agents reach Prism, and writes `prism.yaml` and the agents' instruction files.
- `prism init --dry-run .` prints a diff of every file it would write, and writes nothing.
- `prism uninstall .` later removes exactly what init added (recorded in
  `.grove/install-manifest.json`) and leaves every other byte of those files alone.

### CLI or MCP

| | CLI (default) | MCP |
|---|---|---|
| How agents call Prism | Run the `prism` command in their shell | One compact `prism` tool, served by a project-local MCP server |
| Suits | Occasional calls. The configuration the reference benchmark measured | Repeated discovery, especially in a large repository: the resident server stays warm |
| Needs | `prism` on the agent's PATH | The agent's MCP support |

- CLI init removes Prism's own MCP registration from the selected agents' project configs.
- The interactive prompt shows a hint based on source size. It does not change the default or claim a cost saving.
- A project whose `prism.yaml` records no interface was set up when MCP was the default. Init keeps it on MCP unless you pass `--interface cli`.

With MCP, the `prism` tool has seven operations:

| Operation | What it does |
|---|---|
| `search` | Locates symbols and source text |
| `query` | Returns budgeted source around named anchors, callers, and tests |
| `read` | Reads a known file or range, and deduplicates unchanged repeat reads |
| `lookup` | Returns known symbol bodies, marking any omitted content |
| `change_impact` | Returns indexed declarations, implementation families, and caller candidates |
| `verify` | Reviews a diff against indexed potential impact sites |
| `missing_implementations` | Lists the types that do not yet implement an interface member, including one you are about to add |

### Setup without prompts

| Command | Effect |
|---|---|
| `prism init --harness claude,codex .` | Configure these agents |
| `prism init --harness claude,codex --interface cli .` | Also set the interface (`cli` or `mcp`) |
| `prism init --yes .` | Reuse the agents and interface recorded in `prism.yaml` |
| `prism init --refresh .` | Rewrite only the agents already configured, never adding new ones; reuses the recorded interface |

- Agent ids: `claude`, `codex`, `cursor`, `windsurf`, `vscode`, `gemini`, `opencode`, `copilot` (GitHub Copilot CLI), `kiro`.
- A first-time non-interactive init never assumes all agents, and defaults to CLI.
- **Windsurf** gets `AGENTS.md` steering only: its MCP configuration is user-global, which Prism does not modify.
- **Codex** loads the generated `.codex/config.toml` once the repository is trusted. Accept Codex's project-trust prompt, then restart or reload the session.

### What gets indexed

- What git would track: anything your `.gitignore` excludes is skipped.
- To keep other paths out (recorded data, fixtures, generated files), list them in a `.groveignore`
  in the same syntax. Nested `.groveignore` files apply to their directory.
- Search skips those paths too, so exclude only what agents never need to find.

### More commands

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
prism cbom -o cbom.cdx.json                  # CycloneDX 1.6 cryptography bill of materials
prism deps                                   # each build unit's dependencies, versions and use sites
prism deps github.com/spf13/cobra --sites    # the symbols used from one dependency, every site
prism deps --capabilities crypto             # standard-library crypto calls, weak algorithms flagged
prism deps --unused                          # direct Go and npm dependencies with no source use
prism deps --symbol 'go:example.com/lib#Client.Do' --server .   # every uploaded site, with the version each uses
```

Every command prints text by default. Pass `--format json` for machine-readable output.
`sbom` and `cbom` write CycloneDX JSON by default (`--format text` for a summary).

### Bills of materials

`prism sbom` lists the packages each build unit resolves, from its own build files: Go modules
(`go.mod`; a `go.work` above the repository is not applied), npm, pnpm and yarn locks, the
classpath the Java pass gave javac, Cargo, Composer, NuGet and Python locks, and for Swift,
Objective-C and C/C++ `Package.resolved` (also inside an Xcode project), `Cartfile.resolved`,
`Podfile.lock`, `conan.lock`, `vcpkg.json` (its features' dependencies too) and the projects a CMake file
fetches (`FetchContent_Declare`, `ExternalProject_Add`, `CPMAddPackage`). Every directory is read, however deep, except
dependency, build output and test-fixture trees. Each component has a package URL, its version,
and how the version is known (`locked`, `declared`, `observed`, `resolved`, `unknown`).

`prism sbom` needs no index for a repository without Java or Kotlin: the packages come from the
build files, so a first run takes seconds and builds nothing. With Java or Kotlin code, or a
Maven or Gradle build, the classpath comes from the index, and the index is built first when
the repository has none. For a Gradle build that is every source set's classpath: main and
test, and others such as `jmh` or `integrationTest` as development dependencies. `prism cbom`
reads the code and always uses the index.

The package list needs no index. Which of your code uses a package does: `prism deps <package>
--sites`, the Vulnerability view of `prism graph`, callers and change impact all read the code
index. They build it on first use and show their progress. After an SBOM made without an index,
and after one that lists vulnerabilities, `prism sbom` says so on stderr.

Directories named `fixtures` or `__fixtures__` are left out and named in the output: a
fixture's lockfile lists what a test installs, not what the project ships. `--fixtures` reads
them too.

Where a build unit has no lockfile, Prism reads what else is on disk, and says which it read:

| What is there | What is listed | Evidence |
|---|---|---|
| A lockfile (`npm-shrinkwrap.json` and pip-compile or `uv pip compile` output included), `packages.config`, `gradle.lockfile`, `vendor/modules.txt` | every package, with edges where the file has them | `locked` |
| An installed tree: `node_modules` (npm's hidden lockfile, pnpm's, or each package's own `package.json`), `vendor/composer/installed.json`, a `.venv`, SwiftPM's `.build`, `Pods/Manifest.lock`, `obj/project.assets.json`, `vcpkg_installed` beside `vcpkg.json` | every installed package, with edges | `observed` |
| Only the build file (`package.json`, `Cargo.toml`, `composer.json`, `pyproject.toml`, `requirements.txt`, `Package.swift`, `Podfile`, a `pom.xml` or `build.gradle` with no classpath) | the packages it names, with the versions it asks for | `declared` when it asks for one exact version, else `unknown` |

Only `locked` is called complete. For anything else the SBOM is marked incomplete and
`prism:sbom:incomplete` gives the build file and the reason: its packages were read as installed
on this machine, or only the packages it names are listed and what they bring in is not. A Go
module written for Go below 1.17, or one that is not tidy, has its build list asked of the `go`
command when it is indexed; if that fails the SBOM says so. A `pom.xml` or Gradle build below the
root that the root build does not include is asked for its own classpath. With no JDK installed,
the SBOM and CBOM say that, and what to install.

A lockfile is held to its build file and to itself. The SBOM is marked incomplete, with the file
and the reason, when:

- a build file names a package its lockfile does not hold (`package-lock.json`, `pnpm-lock.yaml`,
  `yarn.lock`, `Cargo.lock`, `composer.lock`, `uv.lock`, `poetry.lock`): the lockfile was not
  regenerated after the build file changed, or does not cover that project. The package is listed
  as the build file asks for it;
- `package.json` asks for a range other than the one `package-lock.json`, `pnpm-lock.yaml` or
  `yarn.lock` recorded;
- a lockfile cannot be read, or names packages it does not hold, as one cut short does; or a
  `go.mod` does not parse;
- the repository uses a package manager Prism does not read: Ruby (`Gemfile.lock`), Dart
  (`pubspec.yaml`), Elixir, Erlang, Bazel modules, Haskell, Deno, Nix, Zig, R, Perl, .NET tools.
  The file is named and its packages are not listed.

Not checked: a range changed in `Cargo.toml`, `composer.json` or `pyproject.toml` while the
package stays in the lockfile; Bun's lockfile; a member of an npm workspace against the root
lockfile; container images and CI workflow files, which are not read at all.

CMake has no lockfile. A project a CMake file fetches is listed as `pkg:github/owner/repo` (or
`pkg:generic` with the address as a qualifier) at the tag or commit the file names: `locked` for
a full commit hash, `declared` for a tag, `unknown` for a branch or a variable the file does not
set. What a fetched project fetches in turn is not listed, and the SBOM says so.

Two options do more, and only when you pass them:

- `--resolve` asks each package manager, for a build file with no lockfile and nothing
  installed, which versions it would install now: `npm install --package-lock-only`
  (`pnpm install --lockfile-only` in a pnpm workspace), `cargo generate-lockfile`,
  `composer update --no-install`, `uv lock` or `uv pip compile`, `dotnet restore --use-lock-file`,
  `swift package resolve`, `go list -m all`. It runs in a temporary copy of the build files with
  install scripts and plugins off (SwiftPM and `dotnet` evaluate the project's own manifest, as a
  build does). The repository is not written to and nothing is installed. The
  package manager contacts the registries the project is configured for. The packages are marked
  `resolved` with the date, and the SBOM stays incomplete: a later install can choose other
  versions. A package manager that is missing or fails is named. Nothing runs for a repository
  marked untrusted. A C# project is restored with the `Directory.Build.props`,
  `Directory.Packages.props` and other `.props` and `.targets` files of the directories above it.
  Where a `pom.xml` and a Gradle build sit side by side, the index asks Maven; `--resolve` asks
  the Gradle build too, in place as the index asks one (Gradle's project cache stays outside the
  repository), and adds the packages only Gradle resolves.
- `--vulnerabilities` looks up each listed package version at [OSV](https://osv.dev) and adds
  the known vulnerabilities as CycloneDX `vulnerabilities`: id, aliases (the CVE), severity, CVSS
  vector, the versions that fix it, and the components affected. It sends each package's
  ecosystem, name and version (npm, Go, Maven, PyPI, Cargo, NuGet, Composer, Swift). Never sent:
  a package built from a directory, an npm package from a registry other than the public one, a
  Go module `GOPRIVATE` covers, a package with no version. `prism:vulnerabilities:lookup` records
  when OSV was asked and about how many packages, and `prism:vulnerabilities:not-asked` what was
  left out. Without the flag the SBOM has no `vulnerabilities` entry, which means not looked up.
  A private package under an ordinary name in another ecosystem is asked about by name: leave the
  flag off where package names are confidential.

In `prism graph` the same two are buttons under "With your permission" in the Libraries view.
Nothing runs and nothing is sent until one is pressed.

A language present in the repository but not resolved makes a report incomplete. Two kinds of
file do not count toward that, and neither report lists what they reference:

- Files under a `testdata` directory of a Go module. The `go` command ignores those directories.
- Paths `bom_exclude` in `prism.yaml` names, for example `bom_exclude: __fixtures__, tools/gen`.
  As in `.gitignore`, a name with no slash matches anywhere and one with a slash matches from the
  repository root. Unlike `.groveignore`, these paths stay indexed and searchable.

Both reports say how many files they left out, and why (`prism:sbom:not-counted`,
`prism:cbom:not-counted`). Packages still come from every build file the SBOM reads.

A skipped directory that holds build files (a test-fixture tree, a dot-directory) is named in
`prism:sbom:not-read`. So is a `pylock.toml` beside a `poetry.lock`, `uv.lock` or `Pipfile.lock`,
which is the file read, when it pins a package that file does not.

Licenses come from each package's own metadata on this machine: `package-lock.json` and
`composer.lock` where they record them, else the installed or cached copy (`node_modules`, the
npm, pnpm and yarn caches, the Go module cache, Cargo's registry, the NuGet cache, a `.venv`, a
jar's POM and its parent POMs in the local Maven repository or Gradle cache, SwiftPM's `.build`
checkouts, the `Pods` directory). A cached copy is used only when its name and version are the
dependency's. A license file is identified with
[licensecheck](https://github.com/google/licensecheck). Each license is an SPDX id, an SPDX
expression, or the name the package gives. When none can be read, a `prism:note` says why (not
cached, a parent POM missing, a file not recognized). Nothing runs a package manager, and nothing
uses the network unless you pass `--fetch-licenses`: then a package whose license is not on this
machine is looked up at [deps.dev](https://deps.dev) by name and version (npm, Go, Maven, PyPI,
Cargo, NuGet), and marked as coming from there. A package built from a directory of the
repository, or an npm package the lockfile takes from a registry other than the public one, is
never looked up.

The SBOM also records which package depends on which, as CycloneDX `dependencies`: each build
unit's direct packages and each package's own. The edges come from the lockfiles (npm, pnpm,
yarn, Cargo, Composer, NuGet, uv, poetry), each Go module's `go.mod` in the module cache, and for
Java the versions Maven selected joined with the POMs' declarations (scopes, `optional`,
exclusions, `dependencyManagement` and imported BOMs) or the resolution Gradle reported to the
index's init script. A `dependencies` composition says whether the graph is complete; when it is
not, `prism:dependencies:incomplete` names the files whose edges are not known (a
`requirements.txt`, a project with no lock; `Package.resolved`, `Cartfile.resolved`, a Conan 2
lockfile and `vcpkg.json` list packages without saying which needs which). The same graph
answers:

```sh
prism deps --why golang.org/x/sys   # the shortest chain from each build unit that brings it in
prism deps --tree                   # each build unit's tree
prism deps --tree jackson-databind  # the part below one package
```

**From an advisory to the code that reaches it.** Prism has no vulnerability database. Given a
package and symbol from an advisory, it answers whether the build has the package, why, and
which code calls the symbol. Whether the build has the package comes from the build files; which
code calls it comes from the code index, built on first use when the repository has none:

```sh
prism deps --why github.com/google/licensecheck            # in the build? through which chain?
prism deps github.com/google/licensecheck --sites          # which of its symbols the code uses, every site, per version
prism deps --symbol 'go:github.com/google/licensecheck#Scan'   # the sites of one symbol, with the enclosing function
prism callers classifyLicense --depth 5                    # what reaches that function, as a tree
prism path cmdSBOM classifyLicense                         # one resolved call path from an entry point
prism deps --symbol 'go:github.com/google/licensecheck#Scan' --server .   # the same, across every repository uploaded to the link server
```

Sites are compiler-resolved for Go, Java and TypeScript. Python, Rust and PHP sites are matched
through imports and say so; a method called on an object a library returned is not attributed
there. A symbol reached only by reflection or across a service boundary is not found.

`callers` and `path` follow the ways code is reached without a direct call, and label them: a call
through an interface or base method lands on its implementations (`[via Identity.Unwrap]`,
overloads narrowed by parameter types), a function passed, stored or assigned is reached by the
function that takes it (`[as a value]`), and a package-level variable whose initializer holds code,
such as a cobra command, by the functions that read it (`[reads it]`). An advisory that names a
replaced Go module (`replace a => b`) is found under either name.

Checked against govulncheck and a VTA call graph on 12 Go repositories with real advisories: 64 of
102 direct findings are a Prism site exactly; 5 more are named by their interface type, and the
other 33 reach the vulnerable code by dynamic dispatch inside the dependency (`err.Error()`,
`resp.Body.Close()`). Callers agree with VTA where VTA sees the path; where Prism lists more, they
come through library interfaces such as `http.Handler`, which Prism includes. Prism does not read
dependencies' own code, so a vulnerable function reached only inside a library, from a public
function the code calls, shows as the call to that public function.

Checked edge for edge against each ecosystem's own tree: `npm ls`, `cargo metadata`, `composer
show --tree`, `go mod graph`, `uv tree`, `gradle dependencies` and `mvn dependency:tree`, with no
differences.

Checked against independent tools on 22 repositories: package lists match Syft's for Go, npm,
pnpm, yarn, Cargo, Composer, NuGet and Python locks; licenses match Maven's effective POM or
Syft's parent-POM resolver for every Maven package, `cargo metadata` for every crate Cargo reads,
and Syft for Go modules, npm, Composer and Python packages, where both have one.

How Prism v2.5.0 compares with cdxgen, OSV-Scanner, Trivy, Syft, GitHub's dependency graph,
Microsoft sbom-tool and CBOMkit, on 43 repositories and 13 held-out ones, with and without
`--resolve`, and what it still misses, is in [docs/research/sbom-cbom](docs/research/sbom-cbom/README.md).
With defaults, Prism finds 97.9% of the packages the projects' lockfiles pin at 99.5% precision
(cdxgen 98.1% and 98.9%); with `--resolve`, 99.8%.

The CBOM is compared there with CodeQL's crypto inventory, CBOMkit, qelens, cdxgen and Bearer with Cycode's
pqc-rules. On 12 repositories picked by a fixed rule after v2.9.0's code was frozen, Prism v2.9.0 lists as an
asset or an operation on one 61.8% of the standard crypto API calls reviewers listed (Bearer 5.5%) and 32.5% of
the quantum-vulnerable sites (Bearer 19.6%), with 82% of a random sample of its claims judged fully correct
(Bearer 80%). Counting also the lines it reads and labels as naming no algorithm, 65.0% and 37.5%.

A fourth set of 12, picked by the same rule and reviewed before any tool was run on it (2026-12-17), measures
the code after v2.12.0 (the library and name reading described above), frozen first: 81.6% of the standard
crypto API calls (Bearer 7.7%) and 65.7% of the quantum-vulnerable sites (Prism v2.12.0 57.2%, Bearer 25.8%).
Of 100 of its claims drawn at random, 70 were judged fully correct, 21 right but less specific than the code,
and 9 wrong. Bearer finds far fewer sites and is more exact: 73 of its 74 findings were fully correct. Recall on
quantum-vulnerable sites differs widely from set to set, so read these as measurements of these repositories.
The causes of the wrong claims that lay in the code (map keys, compared constants, a class named as a type, SSH
key parsing listed as the SSH protocol) were fixed after the measurement; the fixed code has not been measured
on an untouched set.

`prism cbom` lists the cryptographic assets the repository's own Go, Java,
JavaScript/TypeScript and Python code names: algorithms (with primitive, mode, padding, curve and
key size where the code fixes them), protocols, certificates and key material, each with every
site as an evidence occurrence. A call whose algorithm is a constant argument
(`Cipher.getInstance("AES/GCM/NoPadding")`, `createHash("sha256")`) is named by it. An argument
that is not a constant is followed: through a local value, a parameter to the callers' arguments,
a helper that returns the object, and the choices of a conditional; a key size is read from the
key's length where the code fixes it. A call whose algorithm is still chosen at run time is listed
as an unresolved asset of its primitive. Sites in test code are marked.

It also reads the repository's files: PEM and DER certificates and keys (also inside YAML or
JSON), OpenSSH keys, Java keystores (the entries of JKS and JCEKS stores; PKCS#12 and BKS stores
are listed, not opened), and the protocol versions, cipher lists and algorithms that OpenSSL,
`java.security`, nginx, Apache and sshd configuration files set. A certificate is listed with its
subject, issuer, validity and algorithms; a key with its type and size. A key's value is never
written.

A TLS cipher suite is listed with its algorithms: `TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256` is a
protocol asset whose CycloneDX `cipherSuites` entry names its code point and points to ECDH, RSA,
AES-128-GCM and SHA-256, each an algorithm asset at the same line. Suites are read where they are
named: Go's `crypto/tls` constants, suite names in Java, Kotlin, Python, JavaScript, C#, Rust and
other source (`setEnabledCipherSuites`, `TlsCipherSuite`, rustls), OpenSSL cipher strings
(`set_ciphers`, Node's `ciphers` option, nginx `ssl_ciphers`, Apache `SSLCipherSuite`, OpenSSL
`CipherString` and `Ciphersuites`), and cipher settings in properties and YAML files (Spring Boot's
`server.ssl.ciphers`). A cipher-string keyword such as `HIGH` or `DEFAULT` selects suites that
depend on the OpenSSL version: it is listed as not expanded (`prism:cbom:cipher-rule-not-expanded`),
with any algorithm it names (`ECDHE+AESGCM` is ECDH and AES-GCM). A weak asset carries
`prism:cbom:weak` with the reason: a suite with no encryption, export keys, anonymous key exchange,
RC4, DES, Triple DES or MD5, or one IANA marks discouraged (static RSA key exchange, which has no
forward secrecy).

**Post-quantum.** Each asymmetric algorithm, and each key or certificate file, carries
`prism:cbom:quantum`: `quantum-vulnerable` for RSA, DSA, DH, ECDH, ECDSA and EdDSA, as NIST IR 8547
classes them; `post-quantum` for ML-KEM (FIPS 203), ML-DSA (FIPS 204), SLH-DSA (FIPS 205) and LMS or
XMSS (SP 800-208); `hybrid` for a key exchange that pairs ML-KEM with a classical one
(X25519MLKEM768). The label names the role: key establishment, encryption, signature, or key when
the site does not show which. The algorithm's `nistQuantumSecurityLevel` is 0 for a
quantum-vulnerable algorithm and the FIPS category for a post-quantum parameter set (ML-KEM-768 is
3); it is left out where NIST defines none. Symmetric ciphers and hashes get no label. `prism cbom
--format text` ends with the sites of quantum-vulnerable algorithms by role, how many are in tests,
and the post-quantum ones; the explorer's **Crypto** view has the same section. With `--callers`, and
always in the explorer, a site inside a function the call graph finds no caller for in the repository
is marked (`no caller found in the repository`, or `exported; nothing in the repository calls it` for
a library's API), with what the graph does not see: reflection, dependency injection, framework
entry points and generated code. Other sites are left unmarked, not called reachable. These are facts about
the algorithms, not a verdict on the system: nothing is called quantum-safe, and whether a use
matters depends on what it protects and for how long. Not read for these labels: cryptography inside
dependencies, and key exchanges a TLS library or runtime chooses by default (Go 1.24 offers
X25519MLKEM768 without the code naming it).

**What the cryptography goes through.** Each asset site is tied to the runtime or package that does
its cryptography, at the version the build states: Go's `crypto` packages to the `go` line of the
nearest `go.mod`; the JDK's to the Java release the nearest `pom.xml` or Gradle build targets;
Node's `crypto` and WebCrypto to `.nvmrc`, `.node-version` or `engines.node`; Python's `hashlib`,
`hmac` and `ssl` to the OpenSSL the interpreter links (no file states it); and a library's API
(Bouncy Castle, golang.org/x/crypto, a JWT library, pyca `cryptography`, JSch, libsodium, a scoped
npm package such as `@noble/curves`) to its version in the SBOM, read offline. A method called on a
value of an asset (`cipher.doFinal`, `h.update`) is named with the provider of what made the value,
and is not counted among the provider's sites. For each, a table says from which version it offers post-quantum algorithms:

| provider | from | offers |
|---|---|---|
| Go | 1.24 | ML-KEM (`crypto/mlkem`); X25519MLKEM768 on by default in `crypto/tls` |
| Go | 1.26 | SecP256r1MLKEM768 and SecP384r1MLKEM1024 on by default |
| Go | 1.27 | ML-DSA (`crypto/mldsa`) |
| JDK | 24 | ML-KEM (JEP 496), ML-DSA (JEP 497) |
| JDK | 27 | X25519MLKEM768 in TLS 1.3, preferred by default (JEP 527) |
| Node.js | 24.7.0 | ML-KEM and ML-DSA in `node:crypto` and WebCrypto, with OpenSSL 3.5 or later |
| OpenSSL | 3.5.0 | ML-KEM, ML-DSA, SLH-DSA; X25519MLKEM768 a default TLS key share |
| Bouncy Castle (Java) | 1.79 | ML-KEM, ML-DSA, SLH-DSA in the BC provider |
| pyca `cryptography` | 48.0.0 | ML-KEM and ML-DSA, in wheels built with OpenSSL 3.5 or later |
| golang.org/x/crypto | 0.38.0 | `mlkem768x25519-sha256` key exchange in `x/crypto/ssh`, on by default, with Go 1.24 or later |
| Cloudflare circl | 1.4.0 | ML-KEM (`kem/mlkem`) |
| Cloudflare circl | 1.5.0 | ML-DSA (`sign/mldsa`) and the X25519MLKEM768 hybrid KEM |
| Cloudflare circl | 1.6.2 | SLH-DSA (`sign/slhdsa`) |
| lestrrat-go/jwx v4 | 4.0.0 | ML-DSA and ML-KEM, through the companion modules `jwx-go/mldsa` and `jwx-go/mlkem` |
| go-jose v4 | 4.1.8 | ML-DSA-44, -65 and -87 signatures, with Go 1.27 or later |
| JSch (`com.github.mwiede:jsch`) | 0.2.16 | `sntrup761x25519-sha512@openssh.com` key exchange |
| JSch (`com.github.mwiede:jsch`) | 0.2.22 | ML-KEM hybrid key exchanges, with Bouncy Castle; from 0.2.25 on the JDK's own ML-KEM |
| `jose` (npm) | 6.1.0 | ML-DSA-44, -65 and -87 signatures, where the runtime offers ML-DSA |
| jwcrypto | 1.5.9 | ML-DSA signatures (RFC 9964) |
| paramiko | 5.1.0 | `mlkem768x25519-sha256` key exchange, where `cryptography` offers ML-KEM |
| PyCryptodome | 4.1.0 | ML-DSA; ML-KEM from 4.2.0, SLH-DSA from 4.6.0 |

Each provider is listed with its sites, how many are quantum-vulnerable, and for each line of the
table whether the stated version offers it. A Java compile target and an `engines` range state the
oldest version the build allows, and are written so ("JDK 21 or later"): the runtime the code runs on
may be newer. A package the table has no line for is named as such, not called unready. `prism cbom
--format text` ends with the list, the explorer's **Post-quantum** section shows it, and the
CycloneDX CBOM writes each provider as a component (a `platform` for a runtime, a `library` with its
package URL for a package) whose dependency entry `provides` the assets its sites name. A version
that offers ML-KEM does not mean the code uses it; what changes is what an upgrade makes available.

The SBOM shows the same link from its side. `prism sbom --crypto` marks each package the code's
cryptography goes through with its crypto sites, how many are quantum-vulnerable, the assets named
through it and the post-quantum lines (`prism:crypto:*` properties in CycloneDX, a `crypto` field in
JSON), and says how many sites go through a runtime instead, which is not an SBOM package. It reads
the index, offline. In the explorer, the **Libraries** summary has a **Cryptography** section listing
those packages, and a library's panel shows what goes through it.

Go, Java and TypeScript sites come from each language's compiler, so the name at a site is the
declaration the compiler resolved. JavaScript and TypeScript call sites need the TypeScript
compiler: the project's own `typescript` dependency, or a TypeScript 5 installed globally
(`npm install -g typescript@5`) or named by `GROVE_TYPESCRIPT`. Without one, Node `crypto` and
WebCrypto calls are read by name, with their constant arguments; the CBOM is marked incomplete and
says what to install, and `prism index --force` then reads them with the compiler. A call on a value
the compiler cannot type (a helper module's getter, a Deno project) is read by name too. A method
called on a Python crypto object held in a local name (`h.finalize()`) is an operation on its
algorithm, as is a JDK key's or key spec's getter (`RSAKey.getModulus()`, `ECPublicKey.getW()`),
which reads a part of a key made elsewhere, and every operation on a value whose algorithm is known is listed as a use of that asset. Python sites are read through the names a file imports
(`hashlib`, `hmac`, `ssl`, `secrets`, `cryptography`, PyCryptodome, PyNaCl, pyOpenSSL, bcrypt,
argon2, `ecdsa`, `rsa`, paramiko, passlib, itsdangerous, pyotp, and the crypto modules of Werkzeug and
Django), which is less exact; a document with Python sites says so and is marked
incomplete. An index an older engine wrote may lack sites and is rebuilt first.

JWT and JOSE libraries are read too: golang-jwt, go-jose and lestrrat-go/jwx in Go; auth0 java-jwt,
jjwt and Nimbus in Java; PyJWT, python-jose and jwcrypto in Python; and `jsonwebtoken`, `jose` and
`fast-jwt` in JavaScript. Other JavaScript libraries are read by name from their imports:
`jsencrypt`, `node-rsa`, `elliptic`, `tweetnacl`, `node-forge`, libsodium (`libsodium-wrappers`,
`libsodium-wrappers-sumo`, `sodium-native`), `crypto-js`, `bcrypt`, `bcryptjs`, `argon2`, and
`@noble/curves`, `@noble/hashes`, `@noble/ed25519` and `@noble/secp256k1`. In Java, JSch's key types
and key generation and jasypt's `setAlgorithm` are read.

Widely used helper libraries are read where a call names its algorithm. Password hashing: Spring
Security's encoders (`BCryptPasswordEncoder`, `Argon2PasswordEncoder`, `Encryptors.stronger`), jBCrypt,
passlib (`passlib.hash.bcrypt`, `CryptContext(schemes=["bcrypt"])`), Werkzeug's
`generate_password_hash(method=...)`, Django's `make_password(hasher=...)` and hasher classes, and
`argon2-browser`. Digests: Commons Codec (`DigestUtils.sha256Hex`, `HmacUtils`) and Guava's `Hashing`
(its cryptographic functions; `crc32` and `murmur3` are not listed). Signed tokens: itsdangerous and
Django's `signing` and `salted_hmac`. One-time passwords: pquerna/otp, pyotp, otplib and speakeasy, as
the HMAC they compute. Post-quantum algorithms taken from Cloudflare's circl are listed by package
(`kem/mlkem/mlkem768` is ML-KEM-768, `sign/mldsa/mldsa65` ML-DSA-65, `kem/hybrid.X25519MLKEM768` the
hybrid). Where the algorithm is a library default that a setting or a stored value decides (Werkzeug
and Django password hashing without a named method, a one-time password whose options sit in a
variable), the site is listed with the algorithm unspecified, not guessed. An
algorithm a token is signed or verified with (`"RS256"`, `SignatureAlgorithm.ES256`,
`Algorithm.RSA256(...)`, a library's default such as `jsonwebtoken`'s HS256) is listed as the
signature or MAC it names, the post-quantum JOSE names `ML-DSA-44`, `-65` and `-87` included; a
verifier's `algorithms` option is read too, also from an options object a `const` above holds, and
in Python where the list has one entry (`algorithms=["RS256"]`, jwcrypto's `algs=["ES256"]`). A
Python module a repository file re-exports (a `LazyModule` or
`TYPE_CHECKING` import) is followed to the calls made through it. A cipher-suite name in a mapping
table (`"ECDHE-RSA-AES128-SHA": "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA"`) or in a test's expected
value names no suite the code uses and is not listed.

Three kinds of names are read from text, outside the compiler's references. A command line that
generates a key or names an algorithm: `openssl` (`genrsa`, `genpkey`, `ecparam`, `dhparam`,
`req -newkey`, `dgst`, `enc`), `keytool` (`-keyalg`, `-keysize`, `-sigalg`) and `ssh-keygen` (`-t`,
`-b`), in shell scripts, Makefiles, Dockerfiles, YAML and Gradle files, and in the argument lists
source code passes to a process (`"-keyalg", "RSA", "-keysize", "2048"`). An SSH algorithm name in a
source string or an `sshd_config` list (`"ssh-ed25519"`, `curve25519-sha256,ecdh-sha2-nistp256`). A
JOSE algorithm name in a source string (`"RS256"`, `"ECDH-ES+A256KW"`). A name is read only where
the whole string is the name or a list of such names. Not read: a table's key (`"RS256": ...`,
`put("RS256", ...)`; the value is read where it is the JDK's name, `put("RS384", "SHA384withRSA")`), a name
method's answer (`case RS256: return "RS256"`), a
member of a TypeScript union type, a docstring or block comment, any string in a test file, and a
name the call on that line or just above it already gave. A line over 2,000 characters is a bundle's
or minifier's output and is not read, for cipher strings either. `"ssh-rsa"` alone is the RSA key type; it
is RSA with SHA-1 only on a line that lists signature algorithms (`rsa-sha2-256`). A component's `cryptoFunctions` are every
site's; each occurrence's `additionalContext` says the function its own site performs
(`function: keygen`).

Not in a CBOM: cryptography done inside a third-party library the code calls (BouncyCastle, npm
packages such as `jws`, Go modules such as certmagic or circl) is not followed into the library; a
cipher-string keyword (`HIGH`) is not expanded into suites; an algorithm
named only by a string a library other than those above interprets is not listed; PEM encoding and
decoding calls are not recorded; Kotlin is not covered.

Both mark the document incomplete, in its `compositions` and a `prism:*:incomplete` property, when
a language present is outside what they cover, a version is not pinned, or a build file declares
dependencies no lockfile pins (a `Cargo.toml` without `Cargo.lock`, a C# project without
`packages.lock.json`, a Python project with only `requirements.txt`, ...).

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

### Help and diagnosis

```sh
prism --help     # the complete, authoritative command and flag list
prism doctor .   # index, engine and language status, plus machine checks
```

`prism doctor` checks the machine too, and each warning ends with its fix:

- a missing or too-old toolchain for the repository's build files
- more than one `prism` on PATH
- an agent's MCP config whose `prism` cannot run

### Read-guard hook (Claude Code)

```sh
prism init --read-guard .      # install
prism init --no-read-guard .   # uninstall
```

The hook denies a native `Read` of a line range Prism already delivered earlier in the same
session, and points the agent back at what it already has instead of paying for it twice.

- Off by default. Claude Code only, because hooks are a Claude Code mechanism.
- The benchmark above did not use it.
- Both flags are standalone: neither runs the rest of `init` or asks which agents to configure.

**When a delivered range stops counting.** As soon as its file may have changed:

- an `Edit`, `Write`, `MultiEdit` or `NotebookEdit` of the file drops that file's ranges
- a Bash command that can rewrite files drops all ranges: `git checkout`/`stash`/`reset`/`apply`
  and similar, `patch`, `sed -i`, `mv`/`cp`, formatters, codegen, redirects into files
- a file whose mtime or size differs from delivery time is never blocked
- ranges belong to the Claude Code session that received them

**What `--read-guard` writes**

- `.claude/hooks/prism_read_tracker.py` and `.claude/hooks/prism_read_guard.py`
- in `.claude/settings.json`: two `PostToolUse` entries (on `mcp__prism__prism`, and on
  `Edit|Write|MultiEdit|NotebookEdit|Bash`) and one `PreToolUse` entry (on `Read`)
- session state in `.claude/prism-read-guard/`, which ignores itself in git

It only adds entries. A hook you already have on `Read` or elsewhere is never modified or
replaced; Prism's runs alongside it. Re-running `--read-guard` upgrades an older install in place.

**What `--no-read-guard` removes:** exactly what `--read-guard` added. That is the two scripts,
only the `settings.json` entries whose command is Prism's own (other hooks on the same matcher
stay), and the state, including the `.prism-read-tracker.json` file older releases kept at the
project root.

## Workflow for coding agents

The steps below name MCP operations (`prism(op=...)`); the CLI commands have
the same names (`prism lookup`, `prism search`, `prism change-impact`, ...).

1. Use `lookup` for a known symbol or `search` for an unknown location; batch related names in one call.
2. Use `change_impact` when callers, overrides, contracts, or other affected sites need checking; a clearly local body-only edit need not call it. Preserve the returned set when used.
3. Use `query` for related source context around explicit anchors, or `read` for a known file or range; inspect omission markers.
4. Use exhaustive text search for wide concept removals and other completeness questions.
5. Run relevant tests. `verify` is optional in every language. Consider it for Python, unchecked JavaScript, or PHP contract changes; for TypeScript or checked JavaScript, only when affected files lack a complete typecheck. Skip it after a complete build/typecheck of affected Go, Java, Rust, C/C++, or C# targets.

`prism search --scope text` is a real repository text search. The graph adds value after location: callers, implementations, type relationships, tests, architectural edges, and completeness checks.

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
- The composite action in [`.github/actions/prism-ci`](.github/actions/prism-ci/action.yml) runs it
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

Guides: [docs/MULTI_REPO.md](docs/MULTI_REPO.md) for linking, and
[docs/LINK_SERVER.md](docs/LINK_SERVER.md) for running a link server.

## Graph explorer

```sh
prism graph            # opens http://127.0.0.1:8787/ in the browser
prism graph --no-open --port 9000 path/to/repo
```

`prism graph` serves an interactive view of the indexed graph on localhost until you press Ctrl+C.
It opens on the **Code** view: the repository's packages and the dependencies between them.
The page opens at once. While the index is built or brought up to date it shows the step, a
progress bar and the time spent, and the graph when the index is ready; **Re-index** shows the
step it is on.

| To | Do |
|---|---|
| Drill down: directory → files → symbols → callers, callees and members | Double-click a node |
| See the call and type-use sites behind a dependency | Click a link |
| Find a symbol, file or directory anywhere in the index | `⌘K` or `/` |
| Show a symbol's change impact | `i`, or Shift+Enter in search |
| Include test files | Turn on **Tests**, or pass `--tests` |
| Re-index changed files | **Re-index** |
| See third-party libraries: which unit and library depends on which, and why one is in the build | **Libraries** |
| See a library's SBOM entry (license, version evidence, purl) and the code that uses it | **Libraries**, then a library; its **Code** tab opens each site in the graph or its change impact |
| See the cryptography: assets by type, weak ones marked, and where the code uses each | **Crypto**, then an asset; each code site opens in the graph (its callers and callees) or its change impact |
| Check whether the code calls a function an advisory names | **Vulnerability**, then the library and the function |
| Download the SBOM or CBOM (the CycloneDX files `prism sbom` and `prism cbom` write) | **SBOM** or **CBOM**, top right |

**Change impact** lays the symbol's `prism change-impact` answer onto the graph:

- the declaration at the centre
- the overrides and implementations that change with it
- every edit site, with its call line
- optionally, the callers one or two hops further out (reached, not edit sites)

It shows whether the answer is complete for the repository, and can copy the site list. A change
with more than 60 edit-site declarations is drawn one node per file.

**Vulnerability** takes a library and, optionally, a function or method of it, as an advisory
names them (`golang.org/x/crypto` and `bcrypt.GenerateFromPassword`; `ObjectMapper.readValue`;
`Regex::new`). A type or a package matches every member of it. It draws:

- the library at the centre, with the version in the build
- the functions named
- the functions in this repository that call them, each with its call line
- optionally, the callers one or two hops further out

The panel says which of four cases holds: the repository calls it, only tests call it, the
library is in the build with no call recorded, or the library is not in the build. Each linked
checkout gets the same answer in one row, and opens on the same check. A link server is asked
by exact symbol key, so it is asked when a repository here references the function or when you
enter the key (`go:golang.org/x/crypto/bcrypt#GenerateFromPassword`).

What it does not see:

- a call another library makes into the vulnerable function
- a call through reflection, or under a name the library re-exports
- whether the version in the build is one the advisory lists: it shows the version; you compare
- calls in a language whose sites are not compiler-resolved (it names the language)

The command-line form is `prism deps <library> --sites` and `prism deps --symbol <key> [--server .]`.

The page is self-contained: it loads nothing from the network, and the server answers loopback
requests only.

## Language support

Prism indexes Go, TypeScript/TSX, JavaScript/JSX, Python, Java, Rust, C/C++, C#, PHP, Swift,
Kotlin, Objective-C, COBOL, and JCL, through the embedded Grove engine.

- Semantic depth varies by language, and by the native toolchain available in the repository.
- COBOL and JCL are structural and heuristic only, with no published accuracy oracle yet.
- References into other repositories and dependencies: compiler-resolved for Go, Java and
  TypeScript; typed by the build's classpath for Kotlin; import-scoped for Python, Rust and PHP;
  not supported for C# (change-impact falls back to a labelled name search). See
  [docs/MULTI_REPO.md](docs/MULTI_REPO.md#what-is-recorded-per-language).
- `prism doctor` reports each language's indexing and resolution tier and its limitations
  (Grove's own capability manifest) under its `languages` key, alongside index and engine status.

## Interfaces

- **CLI:** local interactive use and CI
- **MCP over stdio:** Claude Code, Cursor, VS Code, Codex, Gemini, OpenCode, GitHub Copilot CLI, Kiro, and other MCP clients
- **Browser:** `prism graph` — interactive graph explorer on localhost
- **HTTP:** `prism serve --port 8888`; see [docs/HTTP_API.md](docs/HTTP_API.md)
- **Go library:** see [docs/GO_KIT.md](docs/GO_KIT.md)

Grove is embedded in the Prism binary. Prism users do not need to install or run a separate graph service.

## Security and privacy

Prism analyzes the local working tree and stores its index locally. The default MCP transport is stdio. The optional HTTP server and `prism graph` bind to loopback and require a per-run token.

Indexing Java (Maven/Gradle), TypeScript and Rust runs the repository's own build tools. Prism prints a one-time notice when it does; for a repository you do not trust, run `prism untrust .` (or set `PRISM_UNTRUSTED=1`): its build tools never run, analysis for those languages is name-based, and it links no other repository. `prism trust .` records the opposite and silences the notice. Text search and `read` withhold the contents of `.env`, key and credential files unless you pass `--include-sensitive`; `sensitive_paths:` in `prism.yaml` adds patterns. See [SECURITY.md](SECURITY.md) and [THREAT_MODEL.md](THREAT_MODEL.md) for reporting and trust-boundary details.

## Upgrading to 2.0

2.0 gives the same answers as 1.9.1 with two fixes: change-impact no longer rewrites `prism_*` names inside the source lines it quotes, and a renamed or dropped Go parameter name is no longer a signature change for `verify`, `test-plan` and `api-diff`. It removes compatibility paths and changes how a few commands read their arguments. Everything that changed for scripts and setups since 1.0, newest first:

**In 2.1**

- **`prism workspace push` uploads bundle format 2**, which carries each build unit's resolved dependency versions and per-language coverage. A link server older than 2.1.0 refuses it ("bundle format 2 is newer than this server accepts"), so upgrade the server before consumers' CI. A 2.1 server still reads formats 0 and 1.
- **C# references into other repositories are not supported.** change-impact falls back to a labelled name search for them, and `workspace push` does not upload them.

**In 2.0**

- **The Go module is `github.com/provasign/prism/v2`.** Change `pkg/kit` imports to `github.com/provasign/prism/v2/pkg/kit`, and `go install github.com/provasign/prism/v2/cmd/prism@latest`. Homebrew and the installers are unaffected.
- **`search`, `lookup` and `read` take the directory only from `--dir`.** Every positional argument is a term, a name or a file: `prism search alpha internal` searches for two terms even though `internal` is a directory. An argument that can only be a directory exits 2 and names `--dir`: for `lookup`, anything written as a path (`.`, `../app`, an absolute path); for `search`, such a path when the directory exists (so `/health` is still a term); for `read`, any directory. Other commands keep their `[dir]` argument.
- **The MCP server has one tool, `prism` (op + args).** `prism mcp --legacy` and the six separate `prism_*` MCP tools are gone; `--legacy` now exits 2 as an unknown flag. `--compact` is accepted and ignored. The `prism_*` names stay routes of the HTTP API and names for `pkg/kit`.
- **`prism_savings` is removed** from the HTTP API and `pkg/kit`'s `Invoke`. `Kit.Savings()` still reads the ledger.
- **`PRISM_SEARCH_SHAPE` is removed.** Search answers are grep-shaped, the default since October 2026; `--context N` and `--include-bodies` bring the windows and bodies back.
- **`mcp_surface` in `prism.yaml` is retired.** Old files load; `prism init` removes the key.
- **`prism init` no longer migrates 0.x setups:** Prism sections in `.cursorrules` and `.windsurfrules`, a Prism entry in `.windsurf/mcp.json`, and read-guard files from v0.84 and v0.87.4. To upgrade from 0.x, run `prism init` with 1.9.1 first, or remove them by hand.

**In 1.3**

- **Text is the default output of every command.** A script that parsed JSON from a command whose default was JSON must pass `--format json`.
- **Exit codes are one table** (`prism help exit-codes`): 4 for a name that does not exist, 5 for an ambiguous name, 70 for a failure.
- **The first index prints a trust notice** when the repository's build tools will run; `prism trust .` silences it.
- **A query in a directory that is no project** (no `.git`, `prism.yaml`, `.grove` or build manifest) exits 2; `prism index <dir>` still builds there.
- **Committed MCP configs name plain `prism`.** `prism doctor` flags one that names an absolute path; `prism init --refresh` rewrites it.
- **`prism.yaml` typos are reported** with the nearest known key.
- **Secret files are withheld** from search and read; `--include-sensitive` shows them.

**In 1.2**

- **New setups default to the CLI interface.** Existing setups keep MCP unless you pass `--interface cli`.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md), [GOVERNANCE.md](GOVERNANCE.md), and [SUPPORT.md](SUPPORT.md). Accuracy changes should include an oracle-backed regression case; public performance claims should link to reproducible evidence in [provasign/research](https://github.com/provasign/research).

## License

Apache License 2.0. See [LICENSE](LICENSE).
