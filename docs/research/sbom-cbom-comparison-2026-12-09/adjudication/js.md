# JavaScript lockfile adjudication (npm / pnpm / yarn)

Scope: npm keys and npm edges only (Go part of ghcli, Composer parts of koel/bookstack, Cargo in react excluded).
Helper scripts: `adj/jsw/` (edges.py, rows.py, patched.py). "Truth" = `h/truth.py`; "scoring" = `h/compare.py`.

## Cross-cutting findings (apply to several corpora)

| root cause | tool(s) | verdict | evidence |
|---|---|---|---|
| Peer-dependency edges (`peerDependencies`, incl. optional peers when installed) | prism, trivy, cdxgen | definitional, tools defensible. Truth ignores `peerDependencies`; npm 7+ installs required peers and `require()` resolves to them. 100% of prism's npm edge FPs on axios (114), nest (113), bookstack (36), ts-jose (4), ghcli (21) are peer edges. | axios `node_modules/@babel/preset-env` → `"peerDependencies": {"@babel/core": "^7.0.0-0"}`; `node_modules/vite` → `peerDependencies {yaml: ^2.4.2}`, `peerDependenciesMeta {yaml: {optional: true}}` |
| Syft links each dependency to every version of that name in the lock, not the one node resolution picks | syft | **syft wrong** (this is the whole edgeP gap: 163/174 axios, 1324/1407 nest, 205/205 ts-jose, 176/176 core, 1018/1019 prettier, 2069/2111 jest, 17369/17738 react FPs are "same parent, other version") | see the 5 samples below |
| Syft and cdxgen drop `optionalDependencies` edges (platform binaries) | syft (npm and pnpm), cdxgen (pnpm) | **tool wrong** | core `pnpm-lock.yaml:4287` `'@vitest/coverage-v8@4.1.12(...)'` → `optionalDependencies: '@vitest/browser': 4.1.12(...)`; axios FN `rollup@4.68.8 → @rollup/rollup-linux-ppc64-gnu` |
| Trivy names yarn/pnpm **aliases** by the alias instead of the real package | trivy | **trivy wrong** | prettier `yarn.lock:1668 "@jest/react-is-18@npm:react-is@^18.3.1"` → trivy `@jest/react-is-18@18.3.1`; `website/yarn.lock:12339 "react-loadable@npm:@docusaurus/react-loadable@6.0.0"` → trivy `react-loadable@6.0.0`; jest `yarn.lock:21675 "string-width-cjs@npm:string-width@^4.2.0, string-width@npm:^4.1.0…"` → trivy `string-width-cjs@4.2.3` |
| Trivy drops pnpm alias edges | trivy | **trivy wrong** | vite `pnpm-lock.yaml:13307` `send@1.2.1: debug: obug@1.0.2(ms@2.1.3)` (FN send→obug); `'@isaacs/cliui@8.0.2'`: `string-width-cjs: string-width@4.2.3` |
| npm name case: `JSONStream` emitted as `jsonstream` | trivy, cdxgen | definitional (purl spec lowercases npm names); scoring should case-fold | react `fixtures/packaging/browserify/dev/yarn.lock:5 JSONStream@^1.0.3:`; koel `JSONStream@1.3.5` |
| Workspace packages emitted with their package.json version (`@nestjs/common@12.6.3`, `jest-worker@30.5.1`, `react@19.3.0`, …) | syft, trivy, cdxgen | definitional (first-party). Scoring leaks them because `compare.py` only drops a self name when it is **not** also a truth name | nest `package-lock.json` `"node_modules/@nestjs/common": {"link": true, "resolved": "packages/common"}`; truth has `@nestjs/common@12.6.2` only from `tools/benchmarks/package-lock.json` |
| Truth edges/direct to local nodes (`file:`, `0.0.0-use.local`) can never match: `load_tool` drops local tool nodes | all | **scoring wrong** | vite: 23 edges + 11 direct with `file:playground/...` endpoints (all of prism's vite edge/direct FN); jest: 36 edges + 5 direct |

### Syft wrong-edge samples (version violates the declared range)
1. axios `node_modules/gulp-cli/node_modules/cliui` 7.0.4 deps `strip-ansi ^6.0.0`; syft → `strip-ansi@3.0.1` (truth/hoisted 6.0.1).
2. axios `node_modules/cliui/node_modules/string-width` 7.2.0 deps `emoji-regex ^10.3.0`; syft → `emoji-regex@8.0.0`.
3. axios `node_modules/@peculiar/asn1-pkcs8` 2.11.1 deps `tslib ^2.8.1`; syft → `tslib@1.14.1`.
4. core `pnpm-lock.yaml:4143` `'@typescript-eslint/type-utils@8.74.0(...)'` → `'@typescript-eslint/types': 8.74.0`; syft → `types@8.72.1`.
5. core `pnpm-lock.yaml:4160` `'@typescript-eslint/typescript-estree@8.74.0(...)'` → `debug: 4.4.3(...)`; syft → `debug@2.6.9`.

### Truth bugs found (h/truth.py)
- **yarn v1 `optionalDependencies` after `dependencies` are never parsed**: the section regex `\n  (?:dependencies|optionalDependencies):\n((?:    .*\n?)*)` consumes the newline, so the following section can't match. react `yarn.lock:6516-6529` `chokidar@^3.6.0` … `optionalDependencies: fsevents "~2.3.2"` → truth has no chokidar→fsevents edge. Fixed regex adds 208 react edges; prism react edgeP 98.6 → **100.0** (all 119 prism FPs were these).
- **yarn berry workspace detection only checks the first descriptor**: `ws = "@workspace:" in descs[0]`. jest `yarn.lock:15240 "jest-util@npm:^30.0.0, jest-util@workspace:*, jest-util@workspace:packages/jest-util"` is treated as package `jest-util@0.0.0-use.local`, so its deps become local edges instead of direct. With the fix, prism jest direct FP 11 → 1, edge recall 99.3 → 100.
- **yarn berry `resolutions` not applied**: a descriptor rewritten by `resolutions` has no lock entry, so the edge is dropped. prettier `package.json:195 "resolutions": {"trim": "1.0.1"}`; `yarn.lock:8312` remark-parse `trim: "npm:0.0.1"`, only `"trim@npm:1.0.1"` exists (line 9046). jest `package.json:213 "@types/node": "18.x"` (only `"@types/node@npm:18.x"` at 7496; `@types/sax` asks `npm:*`). Prism is right on all 33 jest + 1 prettier FPs (cdxgen agrees).
- `bun.lock` / `deno.lock` not parsed (axios `tests/smoke/bun/bun.lock`, `tests/smoke/deno/deno.lock`).

## Per corpus

### axios (npm)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| bun.lock packages (`@types/bun@1.3.11`, `bun-types@1.3.11`, `@types/node@25.5.2`, `undici-types@7.18.2`) | syft, trivy, cdxgen have; prism + truth lack | 4 | tools right; truth gap; **prism gap** (no bun.lock reader) | `tests/smoke/bun/bun.lock` `"@types/bun": ["@types/bun@1.3.11", …]` |
| deno.lock JSR packages | syft (`npm:@std/assert`), cdxgen (`npm:@jsr/std__assert`) | 2 each | syft wrong ecosystem (JSR, not npm); cdxgen's npm-compat name defensible; truth/prism don't read deno.lock | `tests/smoke/deno/deno.lock:8 "@std/assert@1.0.19"` |
| project itself `axios@1.22.0`, docs project `axios@1.0.0` | syft | 2 | definitional (self/first-party) | `package-lock.json` `packages[""]` name axios 1.22.0; `docs/package-lock.json` `packages[""]` axios 1.0.0 |
| peer edges | prism/trivy/cdxgen | 114 | definitional | above |
| syft wrong-version edges / dropped optional edges | syft | 163 / 134 | syft wrong | above |

Prism note: its incompleteness note says `tests/smoke/bun/package.json (no package-lock.json, pnpm-lock.yaml or yarn.lock covers it)`; a `bun.lock` does cover it.

### nest (npm workspaces)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| workspace packages `@nestjs/{common,core,platform-*}@12.6.3` | syft, trivy, cdxgen | 5 | definitional (scoring leak) | `"node_modules/@nestjs/common": {link: true, resolved: "packages/common"}`; `packages/common/package.json` version 12.6.3 |
| root project `@nestjs/core@12.0.0` | syft | 1 | definitional | `packages[""]` name `@nestjs/core` version 12.0.0 |
| peer edges | prism 113, trivy/cdxgen 113 (+74 from workspace nodes) | | definitional | `node_modules/typeorm` peer `redis`; `node_modules/mysql2` peer `@types/node` |
| syft wrong-version edges | syft | 1324 | syft wrong | |
| syft direct 12% | syft | | syft emits no root→dep edges for npm | |

### ts-jose (npm)
Only edges differ. prism/trivy/cdxgen: 4 peer edges (`typedoc-plugin-markdown → typedoc`, `prettier-plugin-jsdoc → prettier`) — definitional. syft: 205 wrong-version edges, 39 dropped optional edges — syft wrong.

### core (vuejs/core, pnpm)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| pnpm's own `packageManagerDependencies` document (`pnpm@12.25.1`, `@pnpm/exe.*`) | syft | 17 | **syft wrong** (the package manager, not project deps) | `pnpm-lock.yaml:1-11` first YAML doc `importers: .: packageManagerDependencies: pnpm: 12.25.1`; second doc starts line 177 |
| optionalDependencies edges dropped | syft, cdxgen | 159 each | tool wrong | line 4287 above |
| root importer `.` deps never linked (direct 36.8%) | cdxgen | 43 direct | **cdxgen wrong** | `importers: .: devDependencies: '@rollup/plugin-commonjs': version 29.0.3(rollup@4.69.2)` (line 225); cdxgen root `dependsOn` lists only the 17 workspace packages, nothing depends on plugin-commonjs |
| syft wrong-version edges | syft | 176 | syft wrong | samples 4-5 |

### vite (pnpm)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| pnpm packageManagerDependencies (`pnpm@12.26.0`, `@pnpm/exe.*`) | syft | 17 | syft wrong | same as core |
| edges/direct to `file:playground/...` packages | prism, trivy (all) | 23 edges, 11 direct | scoring wrong (local nodes) | e.g. truth direct `@vitejs/test-aliased-module@file:playground/alias/dir/module` |
| pnpm alias edges dropped | trivy | 20 | trivy wrong | `send@1.2.1: debug: obug@1.0.2` |
| cdxgen produced no SBOM | cdxgen | — | cdxgen failure | `out/vite.cdxgen.json` missing |

### koel (pnpm part)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| `JSONStream@1.3.5` lowercased | trivy, cdxgen | 1 miss + 1 extra | definitional (purl case) | |
| optional edges dropped | syft (npm), cdxgen 232 | | tool wrong | `vitest@5.0.5 → @vitest/browser-preview` (optional peer resolved), `@tailwindcss/oxide → oxide-linux-x64-gnu` |
| pnpm alias edges dropped (`vite: npm:@voidzero-dev/vite-plus-core@…`) | trivy | 18 | trivy wrong | `pnpm-lock.yaml:8084` |
Prism: no npm differences (its 22 edge FPs are Composer, out of scope).

### prettier (yarn berry)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| alias names (`@jest/react-is-18`, `react-loadable`, `react-helmet-async`, `*-cjs`) → misses `react-is@18.3.1/19.3.1`, `wrap-ansi@7.0.0`, `@docusaurus/react-loadable`, `@slorber/react-helmet-async` | trivy | 7 extra / 5 miss | trivy wrong | `yarn.lock:1668`, `:9590 "wrap-ansi-cjs@npm:wrap-ansi@^7.0.0, wrap-ansi@npm:^7.0.0"`, `website/yarn.lock:12295, 12339` |
| project itself `prettier@3.11.0-dev` | trivy | 1 | definitional | `package.json:3 "version": "3.11.0-dev"` |
| trivy direct 23.5% | trivy | 140 | scoring artifact: trivy hangs root deps on `prettier@3.11.0-dev`, which scoring keeps because `prettier` is also a truth name | |
| root workspace deps attached to the npm `prettier@3.10.2` component | cdxgen | 153 edges | **cdxgen wrong** (conflates `prettier@workspace:.` with `prettier@npm:3.10.2`) | `yarn.lock:7940 "prettier@npm:3.10.2"` vs `:7949 "prettier@workspace:."`; cdxgen edge `prettier@3.10.2 → cjk-regex@3.5.0` |
| `remark-parse@8.0.3 → trim@1.0.1` | prism | 1 | **prism right**, truth misses resolutions | `package.json:195-196`, `yarn.lock:8312`, `:9046` |
| syft wrong-version edges | syft | 1018 | syft wrong | |

### jest (yarn berry)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| packages named `*` (`*@26.6.2`, `*@29.7.0`, `*@30.5.x`), causing misses of `@jest/types@26.6.2/29.6.3`, `jest-util@26.6.2/29.7.0`, `jest-worker@27.5.1/29.7.0`, `pretty-format@27.5.1/29.7.0`, `jest-validate@29.7.0` | trivy | 7 extra / 8 miss | **trivy wrong**; trivy's own PkgID property holds the real name (`jest-worker@29.7.0`, `@jest/diff-sequences@30.5.0`). It follows `workspace:*` specs | `packages/jest-haste-map/package.json:31 "jest-worker": "workspace:*"` |
| alias names (`string-width-cjs`, `react-loadable`, …) | trivy | 5 extra / 2 miss | trivy wrong | `yarn.lock:21675` |
| workspace packages with their package.json versions (`jest-worker@30.5.1`, `jest-validate@30.5.1`, `pretty-format@30.5.1`, `@jest/create-cache-key-function@30.5.1`) | trivy, cdxgen | 3-4 | definitional | `packages/jest-worker` is a workspace (`0.0.0-use.local` in lock) |
| test-fixture package.json without a lock (`node_path_dir@1.0.0`, `jest-resolve-test@1.0.0`) | trivy, cdxgen | 2 | definitional (fixture, no lock) | `packages/jest-runtime/src/__tests__/NODE_PATH_dir/package.json` |
| resolutions `@types/node: 18.x`, `ansi-escapes/type-fest: ^2.0.0` | prism (33 edges), cdxgen | 33 | **prism right**, truth wrong | `package.json:213-214`; `yarn.lock:7496 "@types/node@npm:18.x"`, `:7657 "@types/node": "npm:*"` |
| workspace deps: prism direct, truth local edges | prism | 11 direct FP / 36 edge FN | **truth wrong** (first-descriptor workspace check) | `yarn.lock:15240` |
| syft wrong-version edges | syft | 2069 | syft wrong | |

### react (yarn v1)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| fixture lockfiles skipped | prism | 3911 pkgs, ~13.3k edges | definitional (intended). Every missed key comes only from `fixtures/**` (39 lockfiles, e.g. `fixtures/concurrent/time-slicing/yarn.lock` 770) or `packages/react-devtools-cdt-mcp/fixtures/app/yarn.lock`. On the root `yarn.lock` prism has 0 missing packages and 0 missing edges | |
| yarn v1 `optionalDependencies` edges | prism 119 FP | | **prism right**, truth bug | `yarn.lock:6516-6529` |
| alias names `react-is-18`, `react-is-19`, `*-cjs`; misses `react-is@19.2.8` | trivy | 6 / 1 | trivy wrong | `yarn.lock:12571 "react-is-19@npm:react-is@^19.2.5"` |
| `JSONStream` lowercased | trivy, cdxgen | 1 | definitional | |
| link entry `eslint-plugin-react-hooks@0.0.0` | syft, cdxgen | 1 | tool wrong (link to a local build is not a registry package) | `fixtures/eslint-v6/yarn.lock:208 "eslint-plugin-react-hooks@link:../../build/oss-stable/eslint-plugin-react-hooks"` version "0.0.0" |
| workspace packages at package.json versions (`react@19.3.0`, `scheduler@0.28.0`, …) | trivy, cdxgen | 9-10 | definitional | `package.json "workspaces": ["packages/*"]` |
| root `dependsOn` lists nearly every component; root named after a fixture (`react-ssr@0.1.0`) | cdxgen | direct FP 6792 | cdxgen wrong | cdxgen metadata.component `pkg:npm/react-ssr@0.1.0`, root dependsOn 7377 of 7574 |
| syft wrong-version edges | syft | 17369 | syft wrong | |

**Prism false incompleteness (react):** prism marks the SBOM incomplete: `packages/react-dom/package.json (no package-lock.json, pnpm-lock.yaml or yarn.lock covers it)` and `packages/react-dom/package.json (1 dependencies not in yarn.lock (scheduler@^0.28.0))`. But `scheduler` is the sibling workspace `packages/scheduler` (version 0.28.0). Yarn v1 never writes workspace siblings to `yarn.lock` (only `scheduler@^0.13.0`, `@^0.20.2` exist, lines 13150/13158). The root `yarn.lock` with `"workspaces": ["packages/*"]` does cover react-dom. Same for `react-devtools-core@8.0.0`, `use-sync-external-store@^1.5.0`, `react-client/react-reconciler/react-server@*`.

### bookstack (npm part)
Package sets agree. Edges: prism/trivy/cdxgen 36 FPs, all peer edges (`@babel/plugin-syntax-* → @babel/core`, `@keyv/bigmap → keyv`); definitional. syft: 185 wrong-version edges and 326 dropped optional edges (syft wrong). syft's 36 misses are Composer (out of scope).

### ghcli (npm part)
| root cause | tool(s) | count | verdict | evidence |
|---|---|---|---|---|
| lockfile in a dot-directory skipped | prism | 66 npm (+77 edges, 1 direct `tuistory@0.11.0`) | definitional (intended dot-dir skip). But prism's compositions say `complete` while skipping it | `.github/skills/cli-exercise/scripts/package-lock.json` (75 pkgs) |
| peer edges | prism 21, trivy/cdxgen 31 | | definitional | `@opentelemetry/core → @opentelemetry/api` (peer) |

## Bugs per tool (one line each, repro key)

**prism**
- No `bun.lock` reader, and the note wrongly says nothing covers the package. Repro: axios `tests/smoke/bun/bun.lock` → `npm:@types/bun@1.3.11` missing; note `tests/smoke/bun/package.json (no package-lock.json, pnpm-lock.yaml or yarn.lock covers it)`.
- False incompleteness for yarn v1 workspaces that depend on sibling workspaces. Repro: react `packages/react-dom/package.json` flagged "no … yarn.lock covers it" and "scheduler@^0.28.0 not in yarn.lock" (scheduler = `packages/scheduler`).
- (Minor, by design) A skipped dot-directory lockfile still yields `compositions: complete`. Repro: ghcli `.github/skills/cli-exercise/scripts/package-lock.json`, `npm:@clack/core@1.5.1`.

**syft**
- Edges go to every version of the dependency name. Repro: axios `gulp-cli/node_modules/cliui@7.0.4 → strip-ansi@3.0.1` (range ^6.0.0).
- Drops optionalDependencies edges (npm, pnpm, yarn). Repro: core `@vitest/coverage-v8@4.1.12 → @vitest/browser@4.1.12`.
- Lists pnpm's packageManagerDependencies document as project packages. Repro: core `npm:pnpm@12.25.1`.
- Maps deno.lock JSR packages to npm purls. Repro: axios `npm:@std/assert@1.0.19`.
- Emits yarn `link:` entries as packages. Repro: react `npm:eslint-plugin-react-hooks@0.0.0`.
- No root→direct edges for npm/pnpm (direct recall 2-12%). Repro: nest.

**trivy**
- Uses the alias name instead of the real package (yarn and pnpm). Repro: prettier `npm:@jest/react-is-18@18.3.1` (real `react-is@18.3.1`).
- Names packages `*` from `workspace:*` specs. Repro: jest `npm:*@29.7.0` (PkgID `jest-worker@29.7.0`).
- Drops pnpm alias edges. Repro: vite `send@1.2.1 → obug@1.0.2`.
- (Purl-normal) lowercases `JSONStream`. Repro: koel `npm:jsonstream@1.3.5`.

**cdxgen**
- pnpm: the root importer's own deps are not linked from the root. Repro: core `@rollup/plugin-commonjs@29.0.3` has no parent.
- Drops pnpm optionalDependencies edges. Repro: core `rollup@4.69.2 → @rollup/rollup-win32-x64-gnu@4.69.2`.
- Conflates a workspace root with a same-named registry package. Repro: prettier edge `prettier@3.10.2 → cjk-regex@3.5.0`.
- yarn: root dependsOn holds nearly every component, and the root is named after a fixture. Repro: react root `react-ssr@0.1.0` with 7377 dependsOn.
- No SBOM for vite.
- Emits yarn `link:` entries. Repro: react `eslint-plugin-react-hooks@0.0.0`.

**truth (h/truth.py) / scoring (h/compare.py)**
- yarn v1: optionalDependencies after dependencies are not parsed. Repro: react `chokidar@3.6.0 → fsevents@2.3.2`.
- yarn berry: workspace detected from the first descriptor only. Repro: jest `jest-util@0.0.0-use.local`.
- yarn berry: `resolutions` overrides not applied. Repro: jest `@types/sax@1.2.7 → @types/node@18.19.130`; prettier `remark-parse@8.0.3 → trim@1.0.1`.
- npm: peerDependencies ignored. Repro: axios `@babel/preset-env@7.29.14 → @babel/core@7.29.13`.
- bun.lock and deno.lock not read. Repro: axios `npm:@types/bun@1.3.11`.
- Scoring keeps truth edges and direct deps to local nodes that tools can never match. Repro: vite `file:playground/*`.
- Scoring lets workspace and self packages through when their name is also a truth name. Repro: nest `@nestjs/common@12.6.3`, prettier `prettier@3.11.0-dev`.
- Scoring does not case-fold npm names. Repro: `JSONStream`.
