# prism sbom against Syft, Trivy and cdxgen, by language (2026-12-09, after the SBOM fixes)

Prism candidate: local build with SBOM work-list items 1–17 fixed (uncommitted, on top of prism
`ed11e92`, grove `a85cea64`). Syft 1.57.2, Trivy 0.77.0 and cdxgen 13.2.0 outputs are the ones from
the morning run in [README.md](README.md), with the same corpora at the same commits. Totals cover
the 43 repositories where all four tools wrote an SBOM; cdxgen wrote none for vite or poetry.

## Result

On the projects' own lockfiles, prism has the best precision and recall within 0.2 points of the best:

| tool | recall | precision | found / truth | wrong |
|---|---|---|---|---|
| prism | 97.9% | **99.9%** | 16,352 / 16,701 | 16 |
| cdxgen | **98.1%** | 98.9% | 16,381 / 16,701 | 176 |
| trivy | 95.1% | 99.6% | 15,887 / 16,701 | 63 |
| syft | 94.6% | 91.0% | 15,796 / 16,701 | 1,571 |

In the morning, prism's numbers were 97.2% recall and 99.9% precision. All 16 of prism's "wrong"
packages are ground-truth gaps or an empty version stated with its reason (see "Prism's misses and
extras").

Counting fixture and example lockfiles too, prism's recall is 81.2%; the others reach 95.7–98.3%.
The gap is react's 3,911 packages in `fixtures/*/yarn.lock`, which prism skips on purpose and now
names in the SBOM (`prism:sbom:not-read`).

## Packages by language (project lockfiles; recall / precision %)

| language | repos | prism | syft | trivy | cdxgen |
|---|---|---|---|---|---|
| Go | 5 | **100 / 100** | **100 / 100** | **100 / 100** | 99.2 / 100 |
| Java/Kotlin | 7 | **90.3 / 100** | 62.1 / 16.0 | 25.6 / 99.2 | 87.9 / 85.7 |
| JavaScript/TypeScript | 14 | **100 / 100** | 100 / 99.8 | 99.9 / 99.6 | 100 / 99.8 |
| Python | 8 | **100 / 100** | 85.7 / 99.9 | 99.8 / 99.0 | 95.1 / 93.7 |
| Rust | 7 | **100 / 100** | **100 / 100** | 90.1 / 100 | 99.2 / 100 |
| PHP | 4 | **100 / 100** | 73.7 / 100 | **100 / 100** | **100 / 100** |
| C# | 3 | 56.1 / 96.5 | 37.4 / 100 | 56.5 / 98.0 | **70.7 / 96.2** |
| Swift | 3 | **100 / 100** | **100 / 100** | **100 / 100** | 100 / 82.1 |
| C/C++ (Conan, vcpkg) | 4 | **84.6 / 84.6** | 53.8 / 77.8 | 53.8 / 100 | 53.8 / 100 |

Repositories per language (a repository with several ecosystems counts under each):

- **Go:** age, etcd, ghcli, gin, spiffe.
- **Java/Kotlin:** commons-compress, guava, jackson-databind, jadx, jjwt, petclinic, rxjava.
- **JavaScript/TypeScript:** axios, bookstack, core, eshop, ghcli, jest, koel, monica, nest, prettier,
  pydantic, react, server, ts-jose.
- **Python:** fastapi, flask, httpx, pipenv, pydantic, resdata, textual, xtr.
- **Rust:** alacritty, axum, pydantic, rage, react, ripgrep, server.
- **PHP:** bookstack, composer, koel, monica.
- **C#:** eshop, jellyfin, server.
- **Swift:** sourcekitten, swiftlint, tca.
- **C/C++:** cppgraphqlgen, fixed-containers, resdata, xtr.

## Dependency edges by language (recall / precision %)

| language | prism | syft | trivy | cdxgen |
|---|---|---|---|---|
| Go | **100 / 100** | none | none | 3.9 / 100 |
| Java/Kotlin | **95.7 / 100** | 81.2 / 12.6 | 46.9 / 100 | 55.4 / 73.9 |
| JavaScript/TypeScript | **98.7** / 98.1 | 96.6 / 58.3 | **98.7** / 96.6 | 98.3 / 96.7 |
| Python | **100 / 100** | 100 / 89.6 | 99.1 / 97.0 | 98.3 / 96.5 |
| Rust | **100 / 100** | **100 / 100** | 90.1 / 100 | 95.5 / 100 |
| PHP | **100** / 99.7 | none | 94.6 / **100** | 94.6 / **100** |
| C# | 32.0 / 100 | 32.0 / 100 | 32.0 / 100 | **42.0** / 93.9 |

Swift and C/C++ have no edges in the truth: Package.resolved, conan.lock and vcpkg.json record none.

Direct dependencies (a unit's `dependsOn`), Go: prism 100% recall, 98.0% precision; Trivy 100 / 28.1;
cdxgen 67.3 / 100; Syft none. Prism used to hang every `go.mod` requirement off its module,
`// indirect` ones included, as `go mod graph` and Trivy do (28.1% precision). It now leaves an
indirect requirement out of the module's `dependsOn` when another package depends on it. The 3
left in gh-cli are indirect requirements nothing else reaches, because their parent's `go.mod`
is not in the module cache; prism keeps those so the package stays in the graph.

## Licenses (share of correctly found packages with a license)

| language | prism | syft | trivy | cdxgen |
|---|---|---|---|---|
| Go | 71.9 | **100** | 0 | 0 |
| Java/Kotlin | 98.6 | 99.7 | **100** | 82.2 |
| JavaScript/TypeScript | **53.1** | 30.9 | 31.0 | 30.9 |
| Rust | **84.1** | 0 | 0 | 0 |
| PHP | 100 | 100 | 100 | 100 |
| Python, C#, Swift, C/C++ | 0 | 0 | 0 | 0 |

This measures coverage, not correctness. The morning's adjudication checked 154 contested licenses:
prism was never wrong, Syft was right 61.5% of the time, Trivy 89.5% and cdxgen 77.6%. Coverage
depends on what is on this machine. Prism is offline, so it reads Go and Cargo module caches,
`node_modules` and installed Python packages. Syft fetches Go licenses from the network. No corpus
has a Python virtual environment installed, so Python is 0 for every tool.

## Prism's misses and extras (project lockfiles)

The 349 misses:

- **C# (301):** jellyfin and eShop have no `packages.lock.json`. Prism lists declared versions and
  says transitive packages are missing. Only cdxgen runs `dotnet restore`; Trivy matches prism.
  Once a project has been restored, prism reads the result (see "C# with a restore output").
- **Java (46):**
  - RxJava (35): it needs a JDK 26 toolchain this machine lacks, and all four tools get 0.
  - spring-petclinic (11): the packages are in the Gradle build that sits beside `pom.xml`. Prism
    now says the Gradle build is not read, and every tool misses the same 11.
- **C/C++ (2):** pegtl and gtest versions come from vcpkg's `builtin-baseline`. With no vcpkg
  checkout on this machine, prism gives an empty version with the reason and
  `?repository_revision=<baseline>`; the truth fetched the version from GitHub.

The 16 extras:

- 14 are C# packages declared in projects the truth's `dotnet restore` did not cover: eShop's
  MAUI apps and bitwarden's Aspire AppHost.
- The other 2 are the vcpkg packages above, which have empty versions.

## C# with a restore output

Prism now reads `obj/project.assets.json` (or `artifacts/obj/<project>/` with `UseArtifactsOutput`)
for a project with no `packages.lock.json`. Any `dotnet restore` or build writes this file. It holds
every resolved package and their edges. Prism uses it only when it was written for that project
and is not older than the `.csproj`. Prism does not run `dotnet restore` itself: that would write
`obj/` into the repository and need the network.

The corpora above have never been built, so their scores do not change. On copies of jellyfin and
eShop with the truth harness's restore outputs put back in place:

| repo | recall | precision | edges recall / precision |
|---|---|---|---|
| jellyfin | 36.1% → 100% | 100% → 100% | none → 100 / 100 |
| eShop | 23.3% → 100% | 91.0% → 97.8% | 0.4 / 100 → 100 / 100 |

eShop's 7 extras are the declared packages of its 3 MAUI projects, which the truth's restore could
not build. They are the same 7 as before.

## Change from the morning run (prism only)

| repo | recall | other |
|---|---|---|
| guava | 35.6% → 100% | edges 19.4% → 97.2% |
| jjwt | 88% → 100% | |
| ghcli | 84.3% → 100% | |
| tca | 83.8% → 100% | |
| jadx | | licensed 35.1% → 94.7% |
| ts-jose | | licensed 56.9% → 92.1% |
| react | | 6 false "unlocked" notes → 0; fixtures named as not read |

## Ground-truth changes in this run

`harness/truth_extra.py` adds what `truth.py` did not read. The originals are kept as
`truth/<repo>.orig.json`.

- **`bun.lock`:** every listed package and its edges. This adds monica's 256 npm packages, which
  all four tools list, and axios `tests/smoke/bun`.
- **`pylock*.toml`:** packages and edges, except beside a Pipfile.lock, poetry.lock or uv.lock.
  This adds pydantic `.github/` (40 packages).
- **pip-compile `# via` comments:** these give edges, adding 26 for flask and 42 for xtr. In such
  a file, only `via -r`/`-c` pins are direct; `truth.py` had counted every pin as direct.
- **Composer `replace`:** a require of a name no package locks, but another package replaces, is
  an edge to the replacing package (larastan → laravel/framework for `illuminate/*`). This adds 4
  edges for bookstack, 21 for koel and 38 for monica. Prism already had them, so its earlier
  94% PHP edge precision was a truth gap.

Scripts: `harness/truth_extra.py` and `harness/langtotals.py`. Data: `data/rerun/` (`langtotals.json`,
per-repo tables before and after).
