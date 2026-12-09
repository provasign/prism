# SBOM adjudication: Cargo, Composer, Python, Swift, Conan, vcpkg corpora

Paths below are relative to the corpus root `$S/corpus/<name>`; `$S` is `/private/tmp/claude-501/s/313679434905/scratchpad`.
Helper scripts: `$S/adj/dump.py` (lists the differing rows), `cargoreach.py` (Cargo.lock reachability by dependency kind), `edges.py`, `edgesrc.py` and `edgeextra.py` (edge sampling).
The purl type definitions were fetched from package-url/purl-spec main into `$S/purl/`.

Verdicts:
- **tool wrong**: the tool contradicts the lockfile.
- **truth wrong**: truth.py or compare.py contradicts the lockfile.
- **definitional**: scope choices such as dev deps, build deps, fixtures and dot-dirs.

## ripgrep

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| dev-only crates are dropped | trivy | 3 | definitional | crossbeam-channel, glob, regex are not reachable from any member's `[dependencies]` (cargoreach.py: missed 3, all unreachable) |
| missing edges | trivy | 5 | follows from the dropped nodes | none of the missing edges has both ends present in trivy's output |

## rage

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| dev-dependency subgraph dropped | trivy | 98 | definitional | All 98 are reachable only through dev-deps, e.g. `age/Cargo.toml:100-114` `[dev-dependencies] criterion = "0.5"`, `pprof`, `criterion-cycles-per-byte`; `Cargo.lock:696 name = "criterion"`. 0 of 101 misses are reachable from normal deps. |
| build-dependencies of workspace members dropped | trivy | 3 | tool choice; arguably wrong, since build deps are compiled and run | `rage/Cargo.toml:136-139` `[build-dependencies] clap_complete = "4"`, `clap_mangen = "0.3"` (plus roff); `Cargo.lock:2290` lists `"clap_mangen"` under rage |
| build-dependencies of members dropped | cdxgen | 3 | same as above | clap_complete, clap_mangen, roff |
| crates with 2+ versions in the lock get no `dependencies` entry | cdxgen | 26 edges | **tool wrong** | `Cargo.lock:1739-1745` `miniz_oxide 0.8.9 -> adler2`, but cdxgen has an entry only for `miniz_oxide@0.9.1`. In rage, alacritty and axum, every source of a missing edge is a multi-version crate with no outgoing edges (10/10, 15/15, 34/34). |
| trivy edge recall 74% | trivy | 217 | follows from the dropped nodes | 0 missing edges have both ends present |

Why trivy has 73% recall on rage: trivy's Cargo analyzer walks Cargo.lock only from the `[dependencies]` and `[target.*.dependencies]` of each workspace member's Cargo.toml. It skips both `dev-dependencies` and `build-dependencies`. External crates' own build deps are kept, because Cargo.lock lists them as ordinary dependencies.

## alacritty

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| Windows build-dep chain dropped | trivy, cdxgen | 6 | build-dep scope; tool choice | `alacritty/Cargo.toml:88-89` `[target.'cfg(windows)'.build-dependencies] embed-resource = "3.0.2"`, which brings vswhom, vswhom-sys, winreg, rustc_version, semver |
| dev-only crate dropped | trivy | 1 | definitional | `alacritty/Cargo.toml:51-52` `[dev-dependencies] clap_complete`. cdxgen keeps this dev dep but drops build deps, which is inconsistent. |
| multi-version crates without edges | cdxgen | 64 edges | **tool wrong** | e.g. `windows-targets@0.42.2 -> windows_aarch64_gnullvm@0.42.2` |

## axum

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| dev-only crates dropped (root lock and `examples/Cargo.lock`) | trivy | 24 | definitional | quickcheck, trybuild, tempfile, toml…; examples: nom, eventsource-stream, assert-json-diff, minimal-lexical |
| `serde_html_form@0.2.8` dropped | trivy | 1 | **tool wrong** | It is a normal optional dependency: `axum-extra/Cargo.toml:131` `serde_html_form = { version = "0.2.0", optional = true }`. The lock has two versions (`Cargo.lock:1492` 0.2.8, `:1505` 0.4.0); axum-extra lists `"serde_html_form 0.2.8"` at Cargo.lock:202. trivy keeps only 0.4.0 and 0.4.1, so when two members use different versions of the same direct crate, one version is lost. |
| multi-version crates without edges | cdxgen | 104 edges | **tool wrong** | e.g. `serde_html_form@0.2.8 -> indexmap`, `tungstenite@0.29.0 -> http` |

## composer

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| test-fixture lockfiles skipped | prism | 7 | **truth wrong** (prism right) | `tests/Composer/Test/Fixtures/functional/installed-versions2/composer.lock` has fake packages such as `symfony/process@12345.1.2`, `symfony/console@99999.1.2`, `plugin/a`, and `evil/pkg@1.0.0` |
| `packages-dev` ignored | syft | 6 | definitional (dev) | phpstan/*, symfony/phpunit-bridge are all in `packages-dev` |
| prism edge recall 90.3% | prism | 3 | fixture edges, truth wrong | n/a |

## bookstack, monica, koel (Composer parts)

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `packages-dev` section ignored | syft | 36 / 86 / 46 | definitional (dev) | The misses equal the `packages-dev` sets exactly: 36/36, 86/86, 46/46, with 0 from `packages`. syft's composer-lock cataloger reads only `packages`. |
| edges to replaced names (`illuminate/*` → laravel/framework) | prism extra | 41 monica, 22 koel, 4 bookstack | **truth wrong** (prism right) | `monica/composer.lock:2312-2345` laravel/framework `"replace": {"illuminate/support": "self.version", …}`. laravel-lang/native-currency-names requires `illuminate/collections`, which laravel/framework provides. truth.py's composer edge builder ignores `replace`. |
| npm peer-dependency edges | prism extra | 36 bookstack | definitional | All 36 extras are `peerDependencies` in package-lock, e.g. `@babel/plugin-syntax-* -> @babel/core`. npm 7+ installs peers, so the edge is real; truth omits peer edges. |
| npm edge linked to the wrong nested copy | syft | 185 bookstack / 164 koel extras | **tool wrong** | `package-lock.json`: `node_modules/js-yaml 3.15.3` needs `argparse ^1.0.7` (hoisted `node_modules/argparse 1.0.10`), but syft links it to `node_modules/markdown-it/node_modules/argparse 3.0.4` |
| `JSONStream` lowercased to `jsonstream` | trivy, cdxgen | 1 (koel) | **tool wrong** | `pnpm-lock.yaml:2190 JSONStream@1.3.5`. The purl-spec npm definition says `name_definition.case_sensitive: true` and grandfathers mixed-case legacy names. prism and syft (`pkg:npm/JSONStream@1.3.5`) are right. |

## pydantic

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| PEP 751 `pylock.toml` files under `.github/` | trivy extra | 38 | **truth gap** (real lockfiles truth.py cannot parse); prism skips dot-dirs by policy | `.github/pyodide/pylock.314.toml` (35 pkgs), `.github/actions/people/pylock.toml` (19 pkgs, e.g. pygithub 2.9.0, certifi 2026.2.25). trivy tags all 38 as `PkgType=pylock`. |

## fastapi, textual, httpx, swiftlint, sourcekitten

No package differences, except:
- **httpx, cdxgen**: 6 extras (`anyio@4.16.0`, `certifi@2026.11.20`…) come from a venv cdxgen built (`cdxgen-venv-*`) by resolving `pyproject.toml` at scan time. **Tool wrong**: the versions are not reproducible and no lockfile pins them.
- **textual, syft**: edge precision 59.8%. Cause is the syft extras-as-deps bug (see poetry).

## flask

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `flask@3.2.0.dev0` (the project itself, from uv.lock) counted as extra; its 8–25 edges count as extra too | syft, trivy, cdxgen | 1 package + edges | **compare.py artifact** | `selfn` is not excluded because `flask` is also a truth name (`examples/celery/requirements.txt flask==2.3.2`). prism correctly omits the project. |
| `examples/celery/requirements.txt` not read | cdxgen | 21 | definitional, or cdxgen limitation (it prefers uv.lock) | n/a |

## poetry

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `tests/fixtures/*/poetry.lock` skipped | prism | 18 | **truth wrong** / fixture (prism right) | `tests/fixtures/outdated_lock/poetry.lock` etc. are test inputs |
| installed-metadata fixtures (`tests/repositories/fixtures/installed/.../*.dist-info`) | syft extra | 20 | **tool wrong** for a source SBOM; these are test data | n/a |
| `missing@1.2.3` from `tests/fixtures/deleted_directory_dependency/poetry.lock` | trivy, syft | 1 | path source plus fixture; truth correctly excludes it | n/a |
| `[package.extras]` emitted as dependency edges | syft | 75 (poetry), 105 (textual) | **tool wrong** | `poetry.lock:1218-1219` jeepney `[package.extras] test = [... "pytest" ...]`, which becomes syft edge `jeepney -> pytest`. Extras are not activated. |

## pipenv

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `develop` section of Pipfile.lock ignored | syft | 82 | definitional (dev) | `Pipfile.lock` has default 8 and develop 83; `examples/Pipfile.lock` has 5+5. syft found exactly 13, which is 8+5 default. |
| develop section ignored, but trivy also reads `pylock.toml` (which has the dev group) | trivy | 7 extra / 7 miss | Extra versions come from a stale pylock: **truth gap** for pylock, and a true file-content disagreement | `pylock.toml:701-702` `gunicorn 26.2.0` vs `Pipfile.lock` develop `gunicorn ==27.0.1`; `semver 3.1.0` vs `3.1.3` |
| reads `pylock.toml` instead of `examples/Pipfile.lock`; wheel METADATA under `tests/test_artifacts/` | cdxgen | 43 extra, 8 miss | Fixture wheels: **tool wrong**. Picking pylock over Pipfile.lock: tool choice. | e.g. `examples/pylock.toml` certifi 2022.9.24 vs `examples/Pipfile.lock` default certifi ==2026.10.19 |
| prism ignores `pylock.toml` | prism | 0 scored (truth lacks pylock) | **prism gap** | grove has no PEP 751 parser; `prism search pylock` matches only a variable name in `grove/internal/manifest/unlocked.go:99` |

## tca (Swift)

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `.github/package.xcworkspace/xcshareddata/swiftpm/Package.resolved` skipped (dot-dir) | prism | 12 | definitional by prism policy, but debatable: this is a real Xcode workspace lock, not CI config | e.g. swift-collections 1.2.0, swift-syntax-free set |
| versions newer than any Package.resolved | cdxgen | 12 | **tool wrong** | cdxgen re-resolved into `.build/checkouts` (`cdx:swift:localCheckoutPath`). `Package.resolved:149-154` pins swift-syntax 603.0.2; cdxgen reports 604.0.0. swift-sharing is 2.8.1 in the lock vs 2.10.1 from cdxgen. OpenCombine 0.14.0 is in no lock. |
| cdxgen edges (61) | cdxgen | n/a | unverifiable | Package.resolved has no graph; truth has 0 edges |

## xtr (Conan + requirements.txt)

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `build_requires` cmake | syft, trivy, cdxgen miss | 1 | definitional; prism reports it with `scope: excluded`, which is good | `conan.lock` `"build_requires": ["cmake/3.30.1#6d83…"]` |
| `pip@23.3.2`, `setuptools@84.2.1` | cdxgen extra | 2 | **tool wrong** | `requirements.txt:99-101` lists them only as comments under "unsafe in a requirements file" with no version; cdxgen invents the versions from its venv |
| cdxgen edges, 44 against 0 in truth | cdxgen | 44 | **truth gap** | pip-compile `# via` comments encode the graph. 42/44 cdxgen edges match `# via` (e.g. `requirements.txt:58-59` `pyyaml==6.0.3  # via conan`); the other 2 go to the invented pip/setuptools. prism emits no requirements.txt edges: **prism gap**. |

## resdata

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| `build_requires` cmake@4.4.4 | syft, trivy, cdxgen | 1 | definitional | n/a |
| uv.lock edges point to the wrong version of a multi-version package | trivy, cdxgen | 8 miss / 5 extra | **tool wrong** | `uv.lock:1708` resfo-utilities 1.1.1 `{ name = "numpy", version = "2.4.6" }`, but trivy and cdxgen link it to numpy 2.5.4 (`uv.lock:1072`). They ignore the `version=` in the dependency entry. |

## cppgraphqlgen and fixed-containers (vcpkg)

| root cause | tool | count | verdict | evidence |
|---|---|---|---|---|
| pegtl / gtest left unversioned | prism | 1 + 1 | **prism incomplete; truth right** | The manifest plus baseline determines the version. `cppgraphqlgen/vcpkg.json` has `"dependencies": ["pegtl"]` and `"builtin-baseline": "7aeffc91…"`, with no override and no `version>=`. vcpkg then resolves exactly the baseline version: pegtl 3.2.7 (`truth/vcpkg-cache/7aeffc…/versions__baseline.json`). fixed-containers: gtest has no override, baseline a345bbdc… gives 1.15.2. prism's note ("the version is the one vcpkg's registry had at baseline …") is accurate but leaves the version empty. |
| prism purl `pkg:generic/<n>@<v>?repository_url=https://github.com/microsoft/vcpkg` | prism | all vcpkg | **prism wrong vs spec** | purl-spec now registers a `vcpkg` type (`purl-types-index.json`; `vcpkg-definition.json`: default repository github.com/microsoft/vcpkg, no namespace). The generic definition says: "When possible another … purl type should be used". Spec examples also percent-encode `/` in qualifier values (`repository_url=https:%2F%2F…`); prism emits it raw. Correct forms: `pkg:vcpkg/pegtl@3.2.7` and `pkg:vcpkg/magic-enum@0.9.7`; when unversioned, `pkg:vcpkg/gtest?repository_revision=a345bbdc68cdfda65603e24413b21afb28f110fb` (spec qualifier "the full 40-character commit hash of the vcpkg registry baseline"). |
| self package `pkg:vcpkg/current-cppgraphqlgen@current`, `fixed-containers@0.0.0` | syft extra | 1 + 1 | compare artifact (the project itself; truth `self` lacks vcpkg names) | n/a |
| no vcpkg deps found | syft, trivy, cdxgen | all | tool limitation | n/a |
| benchmark, magic-enum from `overrides` | prism | n/a | prism right (exact pin) | `fixed-containers/vcpkg.json` overrides 1.9.5 / 0.9.7 |

## Conan purl (prism)

- prism emits `pkg:conan/fmt@12.1.0`, which is valid per `conan-definition.json`.
- conan.lock carries the recipe revision, e.g. `fmt/12.1.0#50abab23274d56bb8f42c94b3b9a40c7`. The spec's optional `rrev` qualifier ("If omitted, the purl refers to the latest recipe revision") would pin it.
- Suggested form: `pkg:conan/fmt@12.1.0?rrev=50abab23274d56bb8f42c94b3b9a40c7`. This is an improvement, not a violation.

## Truth and compare bugs

1. **truth.py composer**: edges ignore `replace`, so laravel/framework edges are missing (41 monica, 22 koel, 4 bookstack).
2. **truth.py**: includes test-fixture lockfiles (composer `tests/Composer/Test/Fixtures`, poetry `tests/fixtures`). Fake versions such as `symfony/process@12345.1.2` count as truth.
3. **truth.py**: no PEP 751 `pylock.toml` parser (pydantic `.github/*/pylock*.toml`, pipenv `pylock.toml`).
4. **truth.py requirements**: ignores pip-compile `# via` edges, so xtr shows 0 edges.
5. **compare.py**: the self package is not excluded when its name also appears as a truth name, e.g. `pypi:flask@3.2.0.dev0`.
6. **compare.py**: npm keys are case-sensitive but trivy and cdxgen lowercase them. Truth's spelling is right; trivy and cdxgen are the ones that are wrong.

## Bug list per tool

### prism
- vcpkg purls use `pkg:generic/...?repository_url=` (raw `/`). Spec type is `pkg:vcpkg`. Repro: `fixed-containers` → `pkg:generic/benchmark@1.9.5?repository_url=https://github.com/microsoft/vcpkg`.
- vcpkg baseline-only deps are left unversioned; should resolve the baseline or emit `?repository_revision=<baseline>`. Repro: `cppgraphqlgen` `vcpkg:pegtl` (truth 3.2.7); `fixed-containers` `vcpkg:gtest` (1.15.2).
- No PEP 751 `pylock.toml` support. Repro: `pipenv/pylock.toml` `gunicorn@26.2.0`; `pydantic/.github/pyodide/pylock.314.toml`.
- No edges from pip-compile `# via` comments. Repro: `xtr requirements.txt` `conan -> pyyaml@6.0.3`.
- Dot-dir skip drops a real SwiftPM lock (policy question). Repro: `tca .github/package.xcworkspace/.../Package.resolved` `swift-collections@1.2.0`.
- Minor: conan purls omit `rrev`. Repro: `xtr` `pkg:conan/fmt@12.1.0` (lock rrev 50abab23…).

### trivy
- Drops build-dependencies of workspace members. Repro: `rage` `cargo:clap_mangen@0.3.4`.
- Loses the second version of a direct dependency used by two members. Repro: `axum` `cargo:serde_html_form@0.2.8`.
- Lowercases npm names. Repro: `koel` `npm:JSONStream@1.3.5` → `jsonstream`.
- uv.lock multi-version edge targets wrong. Repro: `resdata` `resfo-utilities@1.1.1 -> numpy@2.4.6` reported as `2.5.4`.

### syft
- Composer `packages-dev` ignored (dev scope). Repro: `monica` `composer:phpunit/phpunit@*`.
- Pipfile.lock `develop` ignored. Repro: `pipenv` `pypi:gunicorn@27.0.1`.
- poetry `[package.extras]` become edges. Repro: `poetry` `jeepney@0.9.0 -> pytest`.
- npm edges resolved by name, not by node_modules nesting. Repro: `bookstack` `js-yaml@3.15.3 -> argparse@3.0.4` (should be 1.0.10).
- Reports test `dist-info` fixtures. Repro: `poetry` `pypi:bender@2.0.5`.

### cdxgen
- Multi-version Cargo crates get no dependencies entry. Repro: `rage` `miniz_oxide@0.8.9 -> adler2@2.0.1`.
- Drops Cargo build-dependencies but keeps dev deps. Repro: `alacritty` `cargo:embed-resource@3.0.6`.
- Swift versions re-resolved over the network instead of read from Package.resolved. Repro: `tca` `swift-syntax@604.0.0` (lock pins 603.0.2).
- Invents versions for unpinned pip/setuptools. Repro: `xtr` `pypi:pip@23.3.2`.
- Venv-resolved packages without a lockfile. Repro: `httpx` `pypi:anyio@4.16.0`.
- Lowercases npm names. Repro: `koel` `npm:jsonstream@1.3.5`.
- uv.lock edge version mix-up. Repro: `resdata` (same as trivy).
- Reads wheel METADATA under `tests/test_artifacts`. Repro: `pipenv` `pypi:django@3.2.10`.
