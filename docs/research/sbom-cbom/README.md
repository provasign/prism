# prism sbom and prism cbom: how they compare (Prism v2.5.0, 2026-12-12)

This is the current report. It replaces the dated write-ups of 2026-12-09 to 2026-12-12, whose figures came from
pre-releases and earlier versions. Every figure here is from released Prism v2.5.0 (Grove v0.71.0) unless a line
says otherwise.

## Result

**Packages.** 43 public repositories, 16,701 packages that the projects' own lockfiles pin (fixture and test-data
lockfiles left out). Every tool ran with its defaults:

| tool | recall | precision | found | extras |
|---|---|---|---|---|
| Prism 2.5.0 | 97.9% | 99.5% | 16,352 | 77 |
| cdxgen 13.2.0 | **98.1%** | 98.9% | 16,381 | 176 |
| OSV-Scanner 2.7.1 | 95.7% | 98.4% | 15,987 | 257 |
| Trivy 0.77.0 | 95.1% | **99.6%** | 15,887 | 63 |
| Syft 1.57.2 | 94.6% | 91.0% | 15,796 | 1,571 |
| GitHub dependency graph | 88.5% | 92.1% | 14,780 | 1,268 |
| Microsoft sbom-tool 4.1.13 | 59.5% | 98.6% | 9,938 | 138 |

Prism is second on recall (0.2 points behind cdxgen) and second on precision (0.1 points behind Trivy). It is the
only tool in the top two on both. cdxgen's lead is one repository: on jellyfin it runs `dotnet restore` itself
and reads the result (100 packages). Prism finds 71 packages that cdxgen misses, spread over 11 repositories.

**With the package manager allowed.** `prism sbom --resolve` asks each package manager, in a temporary copy of
the build files, which versions it would install where no lockfile says:

| | recall | precision |
|---|---|---|
| Prism `--resolve` | **99.8%** (16,662) | 96.3% |
| Prism `--resolve`, packages labelled `resolved` left out | 99.8% | **99.7%** |
| cdxgen (runs `dotnet restore` by default) | 98.1% (16,381) | 98.9% |

The 39 Prism still misses are RxJava (35, its build needs a JDK 26 toolchain this machine lacked), vcpkg (2),
jellyfin (1) and eShop (1). On 2026-12-11, with JDK 26 present, `--resolve --fixtures` listed 16,698 of 16,701
(100.0%), and RxJava 35 of 35. 585 of the 635 extras are packages Prism labels `resolved`: versions a package
manager would choose today, which no lockfile reference can hold.

**Held out.** 13 repositories used in no earlier work (v2.4.0, 2026-12-11): Prism 3,482 of 3,482 locked
packages, 8 extras (2 real Carthage pins, 6 made-up pins in webpack's test cases). Syft 3,415, Trivy 3,450,
cdxgen 3,482. Every document valid under the CycloneDX CLI 0.33.1 and the 1.6 schema. Trivy reading Prism's
SBOM finds the vulnerabilities Trivy finds scanning the repository.

**Licenses.** Offline, Prism names a license for 53.7% of packages, from metadata already on the machine (the
other tools: 22–25%). With `--fetch-licenses` (deps.dev) it is 98.2%. Of 91 licensed packages drawn at random,
87 were exact SPDX ids, 4 the right license under a non-SPDX name, none wrong. On 154 packages where tools
disagreed, Prism was never wrong (Syft right 61.5%, Trivy 89.5%, cdxgen 77.6%).

**Cryptography (CBOM).** Precision: code sites were judged against the source by reviewers not told which tool
made the claim. "Fully correct" names the right algorithm with its parameters; "correct or under-specified" also
counts a right algorithm missing a parameter (for example, AES without its mode).

| sample | sites | precision, fully correct | precision, correct or under-specified |
|---|---|---|---|
| held out, 2026-12-09 | 100 | 82% | 93.0% (95% CI 86–97%) |
| after further fixes, 2026-12-09 | 100 | 66% | 91.0% (84–95%) |
| v2.3.0 re-check, 2026-12-10 | 180 | 70% | 92.8% (88–96%) |
| held-out repositories, v2.4.0, 2026-12-11 | 119 | 93% | 100% |
| 12 new held-out repositories, v2.6.0, 2026-12-13 | 150 | 84.7% (78–90%) | 96.0% (92–98%) |

CBOMkit was 72% fully correct (73.4% correct or under-specified) on its 109 located findings on 2026-12-11, and
28.3% (65.0%) on 60 findings on 2026-12-13. cdxgen ties no finding to a line of code.

Recall: reviewers read the source of 18 repositories used in no earlier work and listed every cryptographic site.
A site is found when the tool reports one in the same file within one line. "Standard-API sites" are calls into a
standard crypto API (Go `crypto/*`, Java JCA, Python `hashlib`/`hmac`/`cryptography`, Node `crypto`, WebCrypto).
Families count only when the tool ties the family to a line of code.

| set | standard-API sites | Prism v2.7.0, all recorded sites | Prism v2.7.0, CBOM assets only | CBOMkit | cdxgen `--include-crypto` |
|---|---|---|---|---|---|
| 6 repositories, 2026-12-11 | 290 | 82.4% (239) | 68.6% (199) | 1.0% (3) | 0% |
| 12 repositories, 2026-12-13 | 469 | 86.8% (407) | 65.9% (309) | 7.2% (34) | 0% |
| both | 759 | **85.1%** (646) | **66.9%** (508) | 4.9% (37) | 0% |

Prism v2.6.0 on the 12-repository set was 69.5% all recorded sites and 48.0% assets only. The set showed three
gaps, fixed in v2.7.0, and was then rerun unchanged: Node crypto and WebCrypto reached through values the
type checker cannot follow (node-jose 1 → 67 of 78, simplewebauthn 0 → 7 of 7); Python methods on a crypto object
held in a local name (jwcrypto 9 → 17 of 17); and operations on a value whose algorithm is known, now listed as
uses of that asset. On 71 earlier repositories the fixes added 124 sites and removed or relabelled none; every
added site was read against its source.

12-repository set, every listed site (1,893): Prism v2.7.0 40.5% (assets only 30.9%), CBOMkit 4.2%, cdxgen 0%.
Algorithm families: Prism 71.1% (96/135), CBOMkit 20.0%, cdxgen 0%. Data and scorers:
[heldout-2026-12-11](data/heldout-2026-12-11/cbom_recall.py), [heldout-2026-12-13](data/heldout-2026-12-13/cbom_recall.py),
with the reference lists, each tool's extracted sites, and the blind precision sample with its verdicts and key.

What Prism still misses:

- sshj, 42 of 141: calls on sshj's own `Signature`, `Cipher` and `MAC` interfaces. The scorer counts them as
  standard API because the names match; they are the library's wrappers, and Prism lists the JCA calls inside them.
- Assets only: a constant-time compare (`hmac.Equal`, `compare_digest`) names no algorithm and is not an asset
  (gokrb5's 24 misses); an operation on a key or cipher held in a struct field or passed as a parameter is
  recorded but not tied to its asset.
- Algorithms named by a string a library reads (JWS `"RS256"`, a table of signature methods). No tool reads those.

CBOMkit reads Java, Python and C# only, so Go and JavaScript repositories count as misses; its 34 on the
12-repository set are in armadillo and sshj (Java). On java-jwt, jsoup and pyjwt (2026-12-11) it found 3 of 69.
cdxgen lists key and certificate files by name and no line of code. Limits: one run per tool; the 12-repository
reference was built by two reviewers per repository with an adjudicator for disagreements, the 6-repository one by
one reviewer.

## By ecosystem (recall, project lockfiles)

| ecosystem | packages | Prism | Prism `--resolve` | cdxgen | OSV | Trivy | Syft | GitHub | sbom-tool |
|---|---|---|---|---|---|---|---|---|---|
| npm | 12,046 | 100% | 100% | 100% | 100% | 100% | 100% | 94% | 65% |
| Cargo | 1,419 | 100% | 100% | 99% | 100% | 90% | 100% | 100% | 97% |
| PyPI | 816 | 100% | 100% | 95% | 100% | 100% | 86% | 95% | 8% |
| NuGet | 685 | 56% | 99.7% | 71% | 38% | 56% | 37% | 13% | 0% |
| Composer | 662 | 100% | 100% | 100% | 100% | 100% | 74% | 90% | 0% |
| Go | 533 | 100% | 100% | 99% | 100% | 100% | 100% | 96% | 55% |
| Maven/Gradle | 472 | 90% | 93% | 88% | 51% | 26% | 62% | 6% | 66% |
| Swift | 55 | 100% | 100% | 100% | 0% | 100% | 100% | 47% | 0% |
| Conan | 9 | 100% | 100% | 78% | 100% | 78% | 78% | 0% | 0% |
| vcpkg | 4 | 50% | 50% | 0% | 0% | 0% | 0% | 0% | 0% |

Maven/Gradle with `--resolve` is 100% with JDK 26 present (RxJava). NuGet without `--resolve` is low because
jellyfin and eShop commit no `packages.lock.json`; Prism lists the declared packages and says the rest are
missing.

## What the other tools miss

- **cdxgen** runs package managers by default (`dotnet restore`, and npm for a project without a lockfile),
  which is where its lead comes from. It wrote no SBOM for vite or poetry.
- **OSV-Scanner** writes no SBOM for Gradle without a lockfile, C# with central package versions, or vcpkg (5
  repositories: "No package sources found"). Maven resolution through deps.dev fails on SNAPSHOT parents. Swift
  is not read. 108 extras are NuGet versions written as ranges (`[1.8.6]`); 104 are transitive packages it
  resolved for `requirements.txt` files that pin only direct dependencies.
- **Trivy** finds 26% of Maven/Gradle packages and 90% of Cargo packages.
- **Syft**'s 91.0% precision comes from Maven transitive resolution, which we turned on; without the seven Java
  repositories it is 99.8%.
- **GitHub's dependency graph** describes the default branch today, not the commit scored: 26 of 45
  repositories had moved. On the 18 that had not, it scores 84.7% / 98.4% (Prism 93.2% / 99.6%; that subset is
  small and Java/C#-heavy). Without a dependency-submission action, Maven and Gradle are at 6%. It writes
  `package.json` ranges as versions (`^5.0.0`).
- **Microsoft sbom-tool** has no Composer detector, fails to parse current `pnpm-lock.yaml` files, found 8% of
  Python packages (its Poetry and uv detectors are beta), and reads no Swift, Conan or vcpkg. It writes
  `bcde.mvndeps` beside each `pom.xml`, so it was run on a copy.
- **Socket.dev** was not run. Its SBOM is built on Socket's servers from uploaded lockfiles and needs an
  account; its local `socket cdxgen` command runs cdxgen.

## Fixture lockfiles

Prism leaves `fixtures` and `__fixtures__` directories out by default: their lockfiles list what a test installs,
not what the project ships. It names them in the SBOM (`prism:sbom:not-read`). Counting them, recall is 81.2%
(other tools 69–98%); the difference is react's 3,911 fixture packages. `--fixtures` reads them (99.5% on
2026-12-11, with JDK 26).

## Without a lockfile

On 41 small projects, one per ecosystem and state (lockfile, installed tree only, build file only), compared with
each package manager's own answer (v2.4.0): Prism lists every package in 27 and calls none complete with packages missing.
In 13 of the others it lists what the build file names and says the rest is not known. With `--resolve` it lists
every package in 35. A lockfile that is stale, cut short or unparsable, and a package manager Prism does not read
(`Gemfile.lock`, `MODULE.bazel`, `pubspec.yaml` and others), make the SBOM incomplete and are named.

## Speed

A repository without Java or Kotlin gets its SBOM from the build files, with no index. webpack (111,000 files,
2,071 packages), first run on a fresh clone: Prism 6 s, Syft 12 s, Trivy 56 s, cdxgen 14 min 12 s.

## Known gaps (v2.5.0)

- The SBOM has no serial number, timestamp, hashes or supplier.
- Optional dependencies of a project without a lockfile are not listed.
- A version range changed in `Cargo.toml`, `composer.json` or `pyproject.toml`, with the package still in the
  lockfile, is not detected. Bun's lockfile and npm workspace members are not checked against the lock.
- vcpkg versions fixed only by a registry baseline are left empty unless a vcpkg checkout is found. The
  installed-tree reader has not been tried on a real vcpkg tree.
- CBOM: OpenSSL cipher-string keywords (`HIGH`, `DEFAULT`) are not expanded into suites (since v2.6.0,
  named suites are listed with their algorithms); cryptography inside third-party
  libraries (circl, `jws`) is not followed; PEM encode and decode are not recorded. Rust and PHP usage sites are
  read through imports (4 of 16 wrong in the re-check); C# and Swift have no usage sites.
- The Java and C# figures need the toolchain the project builds with. Without it Prism says the list is not
  whole, and why.

## How it was measured

- **Repositories and truth.** 45 public repositories ([harness/corpora.txt](harness/corpora.txt)), cloned
  2026-11-26 to 2026-12-09. Truth per repository from each ecosystem's own lockfile or resolver
  ([harness/truth.py](harness/truth.py)), never mutating the checkout. Totals cover the 43 where Prism, Syft,
  Trivy and cdxgen all wrote an SBOM; a later tool's missing output counts as nothing found.
- **Scoring.** Packages compared by ecosystem, name and version ([harness/compare.py](harness/compare.py)).
  PyPI versions compare by PEP 440. Fixture-only packages are left out of both sides for the project figures.
- **Adjudication.** On 2026-12-09 every difference between tools was traced to a lockfile line, a resolver's
  output or a source line and judged ([adjudication/](adjudication/)). Prism's 77 extras: 57 are exact pins in
  nest's sample `package.json` files; 20 are packages the truth missed, 4 of them vcpkg feature packages.
- **Tools.** Syft, Trivy and cdxgen ran 2026-12-09 ([harness/gen.sh](harness/gen.sh)); OSV-Scanner, sbom-tool
  and GitHub's API 2026-12-12 ([harness/other-tools/](harness/other-tools/)), with sbom-tool's and GitHub's
  SPDX converted for scoring. OSV-Scanner and sbom-tool ran on copies. Prism `--resolve` ran with .NET SDKs 8,
  10 and 11 installed; no corpus file changed (git status before and after).
- **Held out.** [data/heldout-2026-12-11](data/heldout-2026-12-11): repositories, commits, totals, the CBOM
  sample with verdicts, the 558-site crypto inventory and the misses.
- **CBOM samples.** [data/resample](data/resample) and [adjudication/cbom-resample.md](adjudication/cbom-resample.md).
- **Data.** [data/tools-2026-12-12](data/tools-2026-12-12) (seven-tool totals, per repository, `--resolve`,
  GitHub drift), [data/followup-2026-12-11](data/followup-2026-12-11) (by-language figures with the opt-in
  flags).

The scripts name their working directories at the top (`S` for the 2026-12-09 corpora, `N` for the
2026-12-12 run); set them before rerunning.

Limits: one machine, one run per tool, repositories chosen by us. CBOM reviewers are AI agents; samples of their
verdicts were checked by hand and held.
