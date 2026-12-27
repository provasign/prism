[Prism](../README.md) / Software bill of materials

# Trace a dependency to its callers

[Version evidence](#version-evidence) · [Network access](#optional-lookups) · [Licenses](#licenses) · [Dependency tree](#dependency-tree) · [Advisories](#follow-an-advisory) · [Measurements](#measurements)

A software bill of materials (SBOM) lists packages by build unit. Use it to find which version a project requests, why it is there and where the code uses it. An inventory of a checkout cannot tell you which code shipped.

> For unfamiliar repositories, run `prism untrust .` before indexing. Leave network lookups off for confidential projects.

```sh
prism sbom --format text
prism sbom -o sbom.cdx.json
prism sbom --crypto --format text
prism graph
```

Open **Libraries** and select a package. In this sample project, five services depend on `jose`. The panel shows the locked version, its license and the algorithms the services use.

[![Five services share jose 6.2.19 in the Libraries view.](images/prism-libraries.png)](images/prism-libraries.png)

Follow a function under **Used by code**, or switch to [Crypto](CBOM.md) to group the same evidence by algorithm.

## Version evidence

| Evidence | What Prism found |
|---|---|
| `locked` | A lockfile or equivalent pins the package. |
| `observed` | An installed copy is available locally. |
| `declared` | The manifest specifies an exact version. |
| `unknown` | The available files leave the version open. |
| `resolved` | An opt-in package manager run selected a version at scan time. |

Check `prism:sbom:incomplete` for gaps. Package coverage and dependency edges have separate indicators.

### Build files and installed packages

Prism walks the repository recursively, skipping dependencies, build outputs and fixture trees. Each component has a package URL, a version and the evidence behind it.

| Ecosystem | Inputs |
|---|---|
| Go | `go.mod` and module metadata. Prism ignores a `go.work` above the repository. |
| JavaScript | npm, pnpm and Yarn lockfiles |
| JVM | The classpath passed to javac |
| Rust, PHP, .NET and Python | Cargo, Composer, NuGet and Python lockfiles |
| Swift and Objective-C | `Package.resolved` (including Xcode projects), `Cartfile.resolved`, `Podfile.lock` |
| C and C++ | `conan.lock`, `vcpkg.json` and its feature dependencies, CMake fetches |

CMake fetches include `FetchContent_Declare`, `ExternalProject_Add` and `CPMAddPackage`.

### When Prism indexes the project

A first `prism sbom` run can read build files directly when there are no JVM inputs.
Indexed reports, including `prism cbom` and `prism sbom --crypto`, refresh the index first.
This can invoke the checkout’s build tools. Set `PRISM_UNTRUSTED=1` for unfamiliar projects.

Exports include the Git revision and working tree status when available. Indexed runs add the index revision, time and resolver.
For JVM dependencies, Prism marks development scope when every recorded path from a build unit requires a development edge.

Tracing a package with `prism deps <package> --sites`, **Vulnerability**, callers or change impact needs a code index. These operations build a missing index and show progress. The SBOM command reports on stderr when it skipped indexing or included vulnerabilities.

### How Prism chooses a version

1. **Check the lockfile.** Prism reads packages and any dependency edges the file records. Sources include `npm-shrinkwrap.json`, pip-compile or `uv pip compile` output, `packages.config`, `gradle.lockfile` and `vendor/modules.txt`.
2. **Look for installed copies.** Sources include `node_modules` (hidden lockfiles or package manifests), `vendor/composer/installed.json`, `.venv`, SwiftPM’s `.build`, `Pods/Manifest.lock`, `obj/project.assets.json` and adjacent `vcpkg_installed` directories.
3. **Read the manifest.** With only a build file, Prism lists the packages it names. This includes `package.json`, `Cargo.toml`, `composer.json`, `pyproject.toml`, `requirements.txt`, `Package.swift`, `Podfile` and Maven or Gradle builds without a classpath.

Only locked evidence can qualify as complete. For other inputs, `prism:sbom:incomplete` gives the file and reason.

For a Go module targeting a version below 1.17 or a module that needs tidying, indexing asks the Go tool for the build list and reports failures.
Maven and Gradle builds outside the root build get their own classpath checks. Both reports flag a missing JDK.

### Lockfile checks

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
  (`pubspec.yaml`), Elixir, Erlang, Bazel modules, Haskell, Conda, Deno, Nix, Zig, R, Perl, .NET
  tools. The file is named and its packages are not listed;
- a Python build file names packages that are not listed: a second requirements file
  (`requirements-dev.txt`), `requirements.txt` beside a lockfile that does not hold them, `setup.py` or
  `setup.cfg`. `setup.py` is not run, so what it works out as it runs is said to be unknown;
- an entry of `requirements.txt` is a URL or a directory that does not say which package it is;
- Python, JavaScript, TypeScript or Rust code imports packages and the repository has no build file for
  them. The packages are named. Test files do not count.

`requirements.txt` is read with the files it includes (`-r base.txt`). A package installed from a URL
(`corp @ git+https://…`) is listed without a version.

Not checked: a range changed in `Cargo.toml`, `composer.json` or `pyproject.toml` while the
package stays in the lockfile; Bun's lockfile; a member of an npm workspace against the root
lockfile; container images and CI workflow files, which are not read at all.

CMake has no lockfile. A project a CMake file fetches is listed as `pkg:github/owner/repo` (or
`pkg:generic` with the address as a qualifier) at the tag or commit the file names: `locked` for
a full commit hash, `declared` for a tag, `unknown` for a branch or a variable the file does not
set. What a fetched project fetches in turn is not listed, and the SBOM says so.

## Files and exclusions

Directories named `fixtures` or `__fixtures__` are left out and named in the output: a
fixture's lockfile lists what a test installs, not what the project ships. `--fixtures` reads
them too.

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

## Optional lookups

| Flag | What can leave the machine |
|---|---|
| `--resolve` | Package requests to the configured registries |
| `--vulnerabilities` | Package coordinates sent to OSV |
| `--fetch-licenses` | Package coordinates sent to deps.dev for missing licenses |

### Resolve packages

`--resolve` asks each package manager, for a build file with no lockfile and nothing
installed, which versions it would install now: `npm install --package-lock-only`
(`pnpm install --lockfile-only` in a pnpm workspace), `cargo generate-lockfile`,
`composer update --no-install`, `uv lock` or `uv pip compile`, `dotnet restore --use-lock-file`,
`swift package resolve`, `go list -m all`. It runs in a temporary copy of the build files with
install scripts and plugins off (SwiftPM and `dotnet` evaluate the project's own manifest, as a
build does). The repository is not written to and nothing is installed. The
package manager contacts the registries the project is configured for: their settings (`.npmrc`, `uv.toml`,
`.cargo/config.toml`, `nuget.config`) are copied too. When only another tool reads the setting (a registry in
`.yarnrc.yml`, a Poetry source), the unit is not asked about, and the output says so. The packages are marked
`resolved` with the date, and the SBOM stays incomplete: a later install can choose other
versions. A package manager that is missing or fails is named. Nothing runs for a repository
marked untrusted.

A C# project is restored with the `Directory.Build.props`,
`Directory.Packages.props` and other `.props` and `.targets` files of the directories above it.
Where a `pom.xml` and a Gradle build sit side by side, the index asks Maven; `--resolve` asks
the Gradle build too, in place as the index asks one (Gradle's project cache stays outside the
repository), and adds the packages only Gradle resolves.

### Check known vulnerabilities

`--vulnerabilities` looks up each listed package version at [OSV](https://osv.dev) and adds
the known vulnerabilities as CycloneDX `vulnerabilities`: id, aliases (the CVE), severity, CVSS
vector and the components affected. Prism suggests a fix only for a matching package and
affected version interval it can evaluate. Verify fixes against the advisory.

Both public lookups
skip local packages (built from a directory or a file, as the lockfile states) and versionless ones, npm packages without a confirmed public registry URL
for every installation, and Go modules covered by `GOPRIVATE`, `GONOPROXY` or `GONOSUMDB`.
`prism:vulnerabilities:lookup` records
when OSV was asked and about how many packages, and `prism:vulnerabilities:not-asked` what was
left out. Without the flag the SBOM has no `vulnerabilities` entry, which means not looked up.
A private package under an ordinary name in another ecosystem is asked about by name: leave the
flag off where package names are confidential.

In `prism graph` resolution and vulnerability checks are buttons under "With your permission" in the Libraries view.
The explorer refreshes the index at startup. The buttons control additional resolution and OSV queries.

## Licenses

Licenses come from each package's own metadata on this machine: `package-lock.json` and
`composer.lock` where they record them, else the installed or cached copy (`node_modules`, the
npm, pnpm and yarn caches, the Go module cache, Cargo's registry, the NuGet cache, a `.venv`, a
jar's POM and its parent POMs in the local Maven repository or Gradle cache, SwiftPM's `.build`
checkouts, the `Pods` directory). A cached copy is used only when its name and version are the
dependency's. A license file is identified with
[licensecheck](https://github.com/google/licensecheck). Each license is an SPDX id, an SPDX
expression, or the name the package gives. When none can be read, a `prism:note` says why (not
cached, a parent POM missing, a file not recognized).

Only with `--fetch-licenses`, a package whose license is not on this
machine is looked up at [deps.dev](https://deps.dev) by name and version (npm, Go, Maven, PyPI,
Cargo, NuGet), and marked as coming from there. The public lookup exclusions above apply.
Other confidential coordinates can still be sent. Keep both lookup flags off for sensitive projects.

## Dependency tree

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

## Follow an advisory

Prism has no vulnerability database. Given a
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

Calls inside a third-party library can be invisible. For example, a call to `resp.Body.Close()` can dispatch to an implementation in a dependency. The recorded site may stop at the public API.

## Measurements

In the [historical comparison](research/sbom-cbom/README.md)
of 43 projects, Prism v2.5.0 matched 16,352 of 16,701 scored lockfile or resolver coordinates.
It reported 77 extras, for 97.9% recall and 99.5% precision under those filters. With `--resolve`,
recall rose to 99.8% and precision fell to 96.3%. npm supplied 72.1% of the reference. Those
figures measure package agreement. They say little about dependency edges, license accuracy
or the code that uses a particular version.

For the scoring rules, fixture exclusions and limitations, see the [verification report](research/sbom-cbom/verification.md).
