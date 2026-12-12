# License audit: prism vs syft 1.57.2, trivy 0.77.0, cdxgen 13.2.0

Date: 2026-12-09. Inputs: `out/<corpus>.<tool>.json`, `cmp/<corpus>.json`, truth in `truth/`.
Scripts and data in this folder: `coverage.py`, `sample.py`, `fetch.py`, `judge.py`, `names.py`, `sample.json`, `judged.json`, `ref/` (cached deps.dev and packagist answers).

## 1. Coverage: share of ground-truth packages found that carry any license

Counted over truth packages each tool found. Corpora pooled by ecosystem.

| ecosystem | prism | syft | trivy | cdxgen |
|---|---|---|---|---|
| go | 381/531 **71.8%** | 537/537 **100%** | 0/537 0% | 0/531 0% |
| maven | 304/377 **80.6%** | 292/293 99.7% | 121/121 100% | 396/473 83.7% |
| npm | 6968/14698 **47.4%** | 4410/18675 23.6% | 4409/18655 23.6% | 4409/17472 25.2% |
| cargo | 1319/1776 **74.3%** | 0/1776 0% | 0/1632 0% | 0/1765 0% |
| composer | 662/662 100% | 490/495 99.0% | 664/669 99.3% | 664/669 99.3% |
| pypi | 0/883 0% | 0/819 0% | 0/894 0% | 1/777 0.1% |
| nuget | 1/518 0.2% | 0/376 0% | 0/521 0% | 0/656 0% |
| swift | 0/74 0% | 0/86 0% | 0/86 0% | 0/86 0% |
| conan / vcpkg | 0/11 | 0/7 | 0/7 | 0/7 |

Why prism has gaps (from its `prism:note` properties; all checked against the machine):

- **go** (etcd: 148 of 302 unlicensed): "the module is not in the Go module cache". Confirmed: for example `forcetypeassert@v0.2.0` has only `.info`/`.mod` in the cache, no zip. syft gets these from the network.
- **cargo**: "the crate is not in Cargo's registry cache" (alacritty 136, axum 258, ripgrep 18). No other tool gives any cargo license.
- **npm**: "not recorded in the lockfile, and the package is neither installed nor in a package manager's cache" (pnpm and yarn corpora). Prism still beats the other three tools here: 47% against 24-25%. In react, the others take 104 licenses from `fixtures/ssr2/package-lock.json`, a lockfile prism does not read.
- **maven** (jadx 37/110): **a prism bug.** See P1 below.
- **pypi** (0%): "the package is not installed in the repository's virtual environment". There is no `.venv` here. No tool reads pypi licenses from uv, poetry or requirements lockfiles.
- **nuget**: "the package is not in the NuGet cache" (382 in server, 78 in jellyfin).

## 2. Correctness sample

- **Size:** 154 packages from 29 corpora: npm 43, maven 43, go 32, cargo 26, composer 8, pypi 1, nuget 1.
- **What it includes:**
  - All 25 rows where prism's license differs from at least two other tools that gave a license.
  - A stratified draw over (ecosystem × prism has a license or not × others have one or not), spread round-robin across corpora.
  - 6 extra Go rows where a license file was unrecognized or sat in test data.
- **Reference:**
  - deps.dev v3, or packagist p2 for composer. Packagist p2 files are minified, so versions inherit fields from the entry before them. Expanded properly, getid3 1.9.28 has a license; a naive read finds none.
  - Where deps.dev says `non-standard` (17 maven rows, 4 npm rows), I read the published POM in `~/.m2` or the Gradle cache, or the npm registry's package.json.
  - Corrections to deps.dev:
    - pause-stream@0.0.11 declares `["MIT","Apache2"]`. deps.dev drops Apache2.
    - freetype: deps.dev has no license. The LICENSE file grants FTL or GPL-2.0-or-later.
  - vt10x is excluded: no reference.
- **Judging rules:**
  - Order and outer parentheses are ignored.
  - An OR expression and separate entries for the same licenses are treated as the same. Composer arrays are OR by Composer's definition, so prism's `A OR B OR C` is the faithful form.
  - A deprecated SPDX id (`LGPL-2.1`) counts as correct.
  - `n/a` means the tool did not list the package.
- **Bias:** the sample comes only from rows where the tools disagree. Packages where all four tools agree are not in it. Read the numbers as accuracy on contested packages.

### Per-tool result (cells where the tool listed the package)

| tool | cells | correct | non-SPDX but equivalent | partial | wrong | absent | **correct when a license is given** | **wrong when given** |
|---|---|---|---|---|---|---|---|---|
| prism | 148 | 126 | 8 | 0 | **0** | 14 | **94.0%** (126/134) | 0% |
| syft | 143 | 56 (5 with junk hash entries) | 34 | 0 | 1 | 52 | 61.5% (56/91) | 1.1% |
| trivy | 121 | 34 | 4 | 0 | 0 | 83 | 89.5% (34/38) | 0% |
| cdxgen | 145 | 45 | 11 | 0 | 2 | 87 | 77.6% (45/58) | 3.4% |

The 25 rows where prism disagreed with at least two other tools break down as follows:

- 22: prism correct. In each case the other tools gave an equivalent or worse value.
- 3: prism non-SPDX but equivalent.
- 0: prism wrong.

The disagreements in those rows have three causes:

- npm: outer parentheses kept, as in `(MIT OR CC0-1.0)`. 11 rows.
- composer: `A OR B` against separate entries. 8 rows.
- maven: name mapping. 6 rows.

### By ecosystem (correct / non-SPDX / wrong / absent)

| eco | prism | syft | trivy | cdxgen |
|---|---|---|---|---|
| go (32) | 27/0/0/3 | 30/0/1/1 | 0/0/0/32 | 0/0/0/30 |
| maven (43) | 31/4/0/4 | 3/30/0/0 | 10/2/0/0 (31 n/a) | 21/7/2/9 |
| npm (43) | 33/4/0/6 | 15/4/0/24 | 16/2/0/25 | 15/4/0/21 |
| cargo (26) | 26/0/0/0 | 0/0/0/26 | 0/0/0/25 | 0/0/0/26 |
| composer (8) | 8/0/0/0 | 8 | 8 | 8 |
| pypi (1), nuget (1) | 0+1 / absent 1 | – | – | pypi 1 correct |

### Whole-population non-SPDX rate

Share of licensed truth packages with at least one `license.name` entry (rather than an id or expression):

| tool | maven | npm | go |
|---|---|---|---|
| prism | 5.9% (18/304) | 0.2% | 0% |
| syft | **85.6%** (250/292) | 0.3% | 5.6% (30 bare `sha256:` values) |
| trivy | 4.1% | 0.3% | – |
| cdxgen | 4.8% | 0.2% | – |

## 3. Prism: every wrong or non-SPDX case

There are no wrong licenses in the sample. There are no partial ones either.

### P1 (bug, coverage): Gradle-cache jars report "the jar has no POM" when the POM is right there

- `internal/core/sbomlicense.go:571-576` (`jarLicenses`) looks for the POM in two places only:
  - inside the jar (`META-INF/maven/...`);
  - at `strings.TrimSuffix(jar, ".jar") + ".pom"`.
- Gradle's `files-2.1/<g>/<a>/<v>/<sha1>/` stores the `.pom` in a **different sha1 directory** from the `.jar`.
- In jadx, 70 packages carry this note, and **66 of them have a POM in the cache**.
- Examples: `io.reactivex.rxjava3:rxjava:3.1.12` (Apache-2.0), `org.reactivestreams:reactive-streams:1.0.4` (MIT-0), `com.android.tools.smali:smali-util:3.0.10` (BSD-3-Clause), `com.formdev:flatlaf-fonts-jetbrains-mono:2.304` (Apache-2.0 + OFL-1.1). cdxgen gets all four.
- Fix: when the sibling `.pom` is missing, use the same `gradle(root)(g,a,v)` glob that `pomRepositories` already uses for parents.
- Expected gain: jadx maven coverage from 34% to about 94%.

### P2 (non-SPDX): name or URL forms `spdxFromName` does not map (`sbomlicense.go`, `spdxFromName`)

| package | POM name / URL | prism output | should be |
|---|---|---|---|
| javassist 3.27.0-GA (jjwt) | `MPL 1.1` / mozilla.org/MPL/MPL-1.1.html | `MPL 1.1` | MPL-1.1 (the URL table has only `mozilla.org/mpl/2.0`) |
| javassist 3.27.0-GA | `LGPL 2.1` / gnu.org/licenses/lgpl-2.1.html | `LGPL 2.1` | LGPL-2.1-only (or -or-later). GPL-family URLs are deliberately unmapped; "LGPL 2.1" names a version, so `LGPL-2.1-only` is defensible, as cdxgen does |
| jakarta.annotation-api 3.0.0, jakarta.transaction-api 2.0.1 (petclinic) | `GPL2 w/ CPE` / gnu.org/software/classpath/license.html | `EPL-2.0`, `GPL2 w/ CPE` | `EPL-2.0 OR GPL-2.0-only WITH Classpath-exception-2.0` (syft's output) |
| twelvemonkeys common-lang/io/image, imageio-core/-metadata/-webp 3.15.3 (jadx; parent POM) | `The BSD License` / github.com/haraldk/TwelveMonkeys#license | `The BSD License` | BSD-3-Clause. Ambiguous by name, so leaving it is defensible; no tool did better |
| antlr, antlr-runtime 3.5.2, ST4 4.0.8, stringtemplate 3.2.1 (jadx; population, not sampled) | `BSD licence` | `BSD licence` | BSD-3-Clause per the ANTLR POM URL (unverified); same ambiguity |
| mysql-connector-j 26.10.0 (petclinic; population) | `The GNU General Public License, v2 with Universal FOSS Exception, v1.0` | verbatim | `GPL-2.0-only WITH Universal-FOSS-exception-1.0` |
| org.drjekyll fontchooser 3.1.0 (jadx; population) | `GNU Lesser General Public License Version 3` | verbatim | LGPL-3.0-only |
| org.webjars.npm font-awesome 4.7.0 (petclinic; population) | `Openfont-1.1` | verbatim | OFL-1.1 |

### P3 (non-SPDX, verbatim package.json; every tool except trivy does the same)

- `jsonify@0.0.1`: `Public Domain`. No SPDX id exists; trivy writes `Public-Domain`.
- `duplexer2@0.0.2`: `BSD`. The repo LICENSE is BSD-3-Clause; trivy guesses BSD-3-Clause.
- `slick@1.12.2`: `MIT (http://mootools.net/license.txt)`. Trivy strips it to MIT.
- `@anthropic-ai/claude-code*`: `SEE LICENSE IN LICENSE.md` / `README.md`. This is npm's sanctioned proprietary form. A `LicenseRef-` would be cleaner.

### P4 (cosmetic, not wrong)

- npm expressions keep the package.json outer parentheses, as in `(MIT OR CC0-1.0)`. They are valid SPDX but unlike every other tool's output, and they are the main source of prism's "disagreements" in `cmp/*.json` (11 rows).
- composer `dompdf` gives `LGPL-2.1`, the deprecated id, verbatim from packagist. The other tools give `LGPL-2.1-only`.

### Absent cases in the sample (14), with cause

| cause | count | packages |
|---|---|---|
| npm: package not installed or cached; the license sits only in a fixture `package-lock.json` prism does not read | 6 | react: regjsparser, typedarray, object-visit, setimmediate, isobject; nest: pause-stream |
| P1 Gradle POM bug | 4 | rxjava, reactive-streams, smali-util, flatlaf-fonts-jetbrains-mono |
| Go module not in the module cache (confirmed) | 2 | forcetypeassert@0.2.0, iota-mixing@1.0.0 |
| no `.venv` | 1 | pluggy |
| LICENSE not recognized by licensecheck; no other tool has it either | 1 | golang/freetype (FTL OR GPL-2.0-or-later) |

## 4. Other tools: errors seen

**syft**

- **Maven: 86% of licensed packages get raw POM names, not SPDX ids.** Examples: `Apache License, Version 2.0`, `ALv2`, `Eclipse Public License v2.0`, `EDL 1.0`, `BSD License 3`. In the sample, 30 of 33 licensed maven cells are like this.
- **Go:** writes the `sha256:` hash of an unrecognized license file as a license value. This happens 37 times in the license rows, for example go-tuf, kin-openapi and freetype.
- **Go:** counts test-data licenses. gonum@0.17.0 gets an extra `MIT` from `graph/formats/*/testdata/LICENSE`; the real license is BSD-3-Clause only.
- No cargo licenses. No npm licenses unless the lockfile records them.

**trivy**

- No go or cargo licenses at all.
- `GPL-2.0-only WITH classpath-exception`: an invalid exception id.
- `Public-Domain` and `SEE-LICENSE-IN-LICENSE.md`: mangled non-ids.
- Normalizes npm free text (`BSD` to BSD-3-Clause, `MIT (url)` to MIT). These guesses were right here.

**cdxgen**

- **Wrong on jakarta.annotation-api and jakarta.transaction-api:** `GPL-2.0-or-later OR Classpath-exception-2.0`. This drops EPL-2.0, turns "only" into "or-later", and treats the exception as a license.
- Non-SPDX names: `EDL 1.0`, `Eclipse Distribution License v. 1.0`, `BSD License 3`, `Public Domain, per Creative Commons CC0`, `SIL OPEN FONT LICENSE Version 1.1`, and a literal `$Id$`.
- Misses maven licenses that sit in parent POMs. ops4j, pax-exam, jcl-over-slf4j, byte-buddy and guava are absent.
- No go or cargo licenses.
