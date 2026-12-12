# External references, dependency versions and capability sites (design and plan, 2026-12-07)

**Status (2026-12-10):** steps 0 to 6 shipped in Prism v2.1.0 (2026-12-09), with `prism sbom`
and `prism cbom`; the explorer's Libraries, SBOM, CBOM and Crypto views shipped in v2.1.0 and
v2.2.0. Step 7 (agent-visible pin line) is not started and waits for the A/B gate. Two answers
did change outside step 7: C# cross-repository references became name-matched only, and Kotlin
sites are labelled import-scoped. Network calls and package-manager runs are opt-in only:
`prism sbom --fetch-licenses` (deps.dev), and since v2.4.0 `--vulnerabilities` (OSV) and
`--resolve` (the package manager, in a temporary copy). Statements below that Prism runs no
package manager and makes no network call describe the default. Measured results are in
[docs/research/sbom-cbom](../research/sbom-cbom/README.md). The rest of this document is the working record as written; dated
statements such as "committed locally" describe that day. See
[Status and limits found](#status-and-limits-found-2026-12-07).

Revised 2026-12-07 after a Codex review: Java joins the first milestone, versions carry how they
were established, bundle format 2 is frozen only after a round-trip test, and two defects in
shipped code are listed separately.

Prism already records where a repository calls third-party code. It does not know which version of
that code the repository builds against, it records this for four languages only, and the data can
be reached only through linked repositories. This plan closes those three gaps. It also adds a small
record of security-relevant standard-library calls.

The plan stops at the data layer and the commands that read it. Vulnerability matching, upgrade
impact, a crypto inventory and source-to-sink paths all build on it. Each of those is a separate
decision and is listed at the end, not planned here.

## Decisions

1. **Versions are joined at query time, not stored on call sites.** A dependency bump changes a
   lockfile and no source file. A version stored per site would go stale.
2. **External references stay in their current storage.** A separate indexed table is built only if
   a measurement shows lookups are slow. (This revises the earlier suggestion to build the table
   first. The current rows already ride the incremental and determinism paths; a new table would
   have to re-earn that.)
3. **Standard-library calls are recorded for an allowlist of packages only**, as a separate record
   type. They never enter link bundles unless the user opts in.
4. **New commands are CLI only.** No MCP tool is added, and no existing answer changes, except one
   line in change-impact that goes through the A/B gate.
5. **Prism runs no resolver and makes no network call.** Versions come from lockfiles and from what
   the compiler passes already resolved.
6. **An accuracy measurement for external references comes first.** None exists today.
7. **Every version carries its evidence:** `declared` (manifest), `locked` (lockfile, per
   configuration where the lock has one), `observed` (the analyzer saw that copy or jar), or
   `unknown`. Indexed evidence and the current lockfile are kept apart and shown apart when they
   differ.
8. **A wrong version stated with confidence is worse than none.** Where the build context cannot be
   recovered, the answer says `unknown`, and coverage says why.
9. **The existing data is called "reference sites", not "call sites".** Go and Java records include
   functions passed as values, type uses and constants. Use kind is kept where the recorder knows it.
10. **A key names an overload family.** `jvm:example.lib#Codec.parse` covers every `parse`. Exact
    overloads would need a signature discriminator on both the recording and declaring sides; not
    planned.

## Defects in shipped code (fix independently)

| Defect | Where | Effect | Status (2026-12-07, committed locally: grove `c909653a`, prism `c11f479`) |
|---|---|---|---|
| Every `javax.*`, `com.sun.*`, `sun.*`, `jdk.*`, `org.w3c.dom`, `org.xml.sax` package was treated as JDK | grove `javaPlatformPackage`, `internal/native/javac.go` | References to third-party `javax.inject`, `javax.servlet`, `javax.persistence`, `com.sun.jersey` were never recorded, so linked consumers of those were missed | **Fixed.** The resolver reports `extPlatform` when the declaring type is in a named module (the JDK image); classpath jars and linked sources are in the unnamed module. Only `java.*` is still dropped by name. Test `TestExternalRefsJavaPlatformByModule` (fails on the old code). `ResolverVersion` v55: indexes rebuild once |
| `requirePin` (local) and `pinFor` (link server) returned the first matching requirement | prism `internal/core/workspaceimpact.go`, `internal/linkserver/store.go` | A Go key under two required modules (`example.com/a`, `example.com/a/b`) showed the shorter module's version | **Fixed:** longest module path wins. Tests `TestRequirePinLongestModulePath`, `TestPinForLongestModulePath` (the first fails on the old code). The build unit of the site is still not taken into account (step 1) |

## What exists today

Checked in the code on 2026-12-07, before this plan was built. What was added is under
[Status and limits found](#status-and-limits-found-2026-12-07).

| Piece | Where | Notes |
|---|---|---|
| External references | grove `core.EdgeExternalRef` (`internal/core/types.go:128`) | One marker row per calling symbol; `lines` holds `key@line:col,...` |
| Recorders | `internal/native/go.go:1451`, `javac.go:1012`, `js_ts.go:913`, `internal/graph/pyexternalrefs.go` | Go, Java, JS/TS from the compiler; Python from the import table at confidence 0.6 |
| Key format | `go:<import path>#Type.Method`, `jvm:<package>#Type.member`, `npm:<package>#name`, `py:<module>#name` | No version in the key |
| Standard library | Dropped by each recorder | Go: no dot in the first path element. Java: `javaPlatformPackage`. TS: `@types/node`. Python: `pyStdlib` |
| Lookup by key | grove `Store.ExternalRefRecords` (`internal/store/store.go:263`) | `instr(lines, key)` over every external-ref row |
| Declared dependencies | grove `internal/manifest` (`Scan`, `Require`) | Version "as written"; no lockfile is read; cached in memory, not stored |
| Consumer lookup | prism `internal/core/workspaceimpact.go` (`rootConsumers`) | Already skips a repo whose manifest does not name the package, and falls back when the compiler pass has not completed (`IndexState.NativeComplete`) |
| Declared pin in answers | `requirePin` (`workspaceimpact.go:905`) | Prints `requires <pkg> <version as written>`, and "built against the local checkout" for go.work, replace and `file:` |
| Link bundle | prism `internal/linkserver/bundle.go` | Format 1: `packages`, `requires`, `refs`, `defs`, with SHA, ref and dirty flag |
| Readiness | prism `internal/grove/readiness.go`, `prism doctor`, `prism status` | Per-language problem and fix for each compiler pass |
| Trust | prism `internal/trust` | An untrusted repository's build tools do not run. For Java this means no classpath, so external types are unresolved (`javac.go:145`) |
| Unlinked references | `prism map` | Already counts "N references to K packages in repositories that are not linked" |

Size on Prism's own index: 648 external-reference sites in 109 rows, 40 KB, next to 8,140 call
edges.

Not present: lockfile parsing, transitive dependencies, a version for any reference, recorders for
C#, Rust, PHP, Kotlin, Swift, C, C++ and Objective-C, any standard-library record, any way to ask
"who calls this third-party symbol" without linking the library, and any accuracy measurement of
external references (`grove/eval` has none).

## Goals

- Answer, for one repository: which third-party packages it uses, at which resolved version, and
  where it calls each one.
- Answer, for one third-party symbol or package: every call site, with the version each site builds
  against.
- Say plainly, per language, whether that answer is complete on this machine.
- Carry the same facts in link bundles so the question can be asked across uploaded repositories.

## Non-goals

- No vulnerability database, advisory matching or CBOM output in this plan.
- No data-flow analysis.
- No recording of the whole standard library.
- No change to default `lookup`, `query`, `search` or `read` output.

## Design

### 1. Resolved versions

**Data model** (grove `internal/manifest`, next to `Package` and `Require`):

```go
// Resolved is one dependency at the version a build unit actually uses.
type Resolved struct {
    Scope     string `json:"scope"`     // repo-relative directory of the build unit; "" is the root
    Ecosystem string `json:"ecosystem"` // go | npm | cargo | pypi | maven | composer
    Name      string `json:"name"`
    Version   string `json:"version"`
    Source    string `json:"source"`           // repo-relative file it was read from
    Direct    bool   `json:"direct,omitempty"` // named by the build unit's own manifest
    Path      string `json:"path,omitempty"`   // npm: node_modules path of this copy
    Local     bool   `json:"local,omitempty"`  // built from a local directory; Version is not what was built
}
```

`Result` gains `Resolved []Resolved`. `ScanManifests` keeps its in-memory cache. Nothing is written
to the index, with one exception for Java below.

**The build unit, not the repository, owns a version.** A monorepo holds several modules or
`package.json` files with different pins. A call site belongs to the nearest enclosing build unit
of its file.

**Source per ecosystem:**

| Ecosystem | Read from | Notes |
|---|---|---|
| Go | `go.mod` of the module, plus `go.work` | Grove's manifest scan skips `// indirect` requirements today; `Resolved` must keep them. Since Go 1.17 `go.mod` lists every module that provides a package, indirect ones included. `replace` gives `Local` or the replacing version. In a workspace the selected version is the highest across member modules |
| npm | `package-lock.json` v2/v3, `pnpm-lock.yaml`, `yarn.lock` (v1 and Berry), `bun.lock` | The lockfile lists every installed copy with its path. Two versions of one package can coexist; node resolution from the calling file's directory picks the copy. `bun.lockb` is binary and not read |
| Cargo | `Cargo.lock` | Two incompatible versions of a crate can coexist; the calling crate's dependency entry picks one |
| Python | `poetry.lock`, `uv.lock`, `Pipfile.lock`, `pdm.lock`, pinned `requirements.txt` | See the module-to-distribution gap below |
| Maven, Gradle | The classpath the Java pass resolves, per build context (see "Java" below); `gradle.lockfile` per configuration when present | No lockfile by default. Coordinates come from build-tool artifact metadata, or from the jar's place in the standard Maven or Gradle cache layout. A jar from anywhere else has unknown coordinates. Stored in the index at index time. Jar paths are machine-local and stay out of bundles |
| Composer | `composer.lock` | |

**From key to package.** A reference key names a code-level package. A version belongs to a
distribution. The mapping differs by ecosystem:

| Key | Mapping to the versioned package |
|---|---|
| `go:<import path>#…` | Longest module-path prefix among the build unit's modules (as `requirePin` does since step 0) |
| `npm:<package>#…` | The package name itself; the copy is picked by node resolution |
| `jvm:<java package>#…` | The jar on the stored classpath whose directory holds that package. Read from the jar's file list at query time |
| `py:<module>#…` | Module name is not the distribution name (`yaml` is PyYAML). Use installed metadata (`top_level.txt`, `RECORD`) when an environment is found; else exact-name match. A module that maps to nothing is reported as "distribution not identified" |
| Cargo (new recorder) | Crate name, with Cargo.toml renames applied |

**How a call is attributed to a library.** Two steps. The compiler names the package that
declares the called function: Go's type checker (`fn.Pkg().Path()`), the javac resolver (declaring
package and class; needs the classpath), the TypeScript checker (the declaration's file, under
`node_modules/<pkg>/` or the nearest `package.json`, re-exports followed). Python has no checker:
the file's imports name the module, so a method called on an object a library returned is not
attributed (inferred from `pyexternalrefs.go`, not tested). The table above then maps that package
to a distribution and version.

Known misattributions, to be covered by tests in steps 1 and 3:
- Shaded or relocated jars: the call is attributed to the shading jar, so an advisory for the
  shaded library does not match. Detect relocation prefixes in the jar and report both.
- Split packages: two jars declare one Java package. Map by class, not by package.
- Vendored copies (Go `vendor/`, checked-in JS): indexed as own code, no external reference.
  Report the vendored directory as a dependency with the version from `vendor/modules.txt`.
- Calls through an interface the repository declares and a library implements never name the
  library.
- Dependencies not installed: TS and Java produce no key. Readiness reports "absent".

**Java.** Today one classpath serves every Java file. Maven is asked for the test-scope
classpath with module outputs appended; the Gradle task merges compile and runtime, main and test,
across projects, and swallows a configuration's resolution failure. A production file can therefore
appear to use a test-only jar. Required changes:
- Identify the project, source set and compile configuration for each file, and give javac that
  context's ordered classpath.
- Keep resolution failures per configuration, even when sibling configurations succeeded, and show
  them in coverage.
- Record the declaring origin while javac holds the element. `Elements.getFileObjectOf` (JDK 18+)
  returns the class file javac selected; a Codex experiment with a duplicate class in two jars
  showed it follows classpath order (not reproduced here). It can return null. On JDK 17, look the
  class up along the ordered classpath and mark the result `inferred`.
- Join the origin to artifact metadata collected for the same context: Gradle exposes file,
  component and variant per resolved artifact; for Maven, the scoped artifact list from the
  effective build.
- A declaration supplied by linked-repository source is `local`, not a jar.
- Shaded jars: report the containing artifact; an embedded upstream version needs separate metadata.
- JPMS builds: Grove analyzes in classpath mode with module descriptors hidden. State this limit.
- Classpath cache: add `gradle.lockfile` and other lock inputs to its key.
- When the contexts cannot be recovered, fall back to declared or locked versions, labelled so.

**npm and Go details.**
- The TS recorder keeps the package name and drops the declaring file's path. Keep the path, so the
  copy (and its `package.json` version) is known when two copies are installed, including a
  wrapper that re-exports from its private copy.
- Yarn Plug'n'Play has no `node_modules` tree. Read `.pnp.cjs` package locations, or report
  `unknown`.
- Grove's Go pass can retry with `GOWORK=off`. Record which workspace mode the successful pass used,
  since it changes which module versions are selected.

**Indexed against current.** Store the dependency instances seen in each index snapshot. A query
shows the indexed selection; if the current lockfile differs, it says so on one line.

**Lockfile against what the compiler saw.** The index is resolved against whatever is installed.
If the lockfile changed and dependencies were not reinstalled, the two differ. Where it is cheap to
detect (npm: `node_modules/<pkg>/package.json`; Java: the stored classpath against
`gradle.lockfile`), readiness reports the mismatch.

**Bundle.** The server has none of the producer's jars, environments or TypeScript install, so
format 2 must be self-contained: index snapshot identity (the commit the index was built from, not
only the checkout's HEAD at export), per-build-unit coverage, portable dependency instances with
their evidence, and the site-to-instance mapping. A stale or dirty snapshot is shown as such. The
format is frozen only after the round-trip fixture in the first milestone passes. The server keeps
accepting formats 0 and 1, which answer with the declared requirement only, as today.

### 2. Queries: `prism deps`

One new command. CLI only.

```
prism deps [dir]                       inventory
prism deps <package>                   symbols used from one package, with site counts
prism deps <package> --sites           every call site
prism deps --symbol '<key>'            call sites of one third-party symbol
prism deps --unused                    declared, never imported and never referenced
  --repo <id>   --format text|json   --tests / --no-tests
```

Inventory, illustrative shape:

```
// dependencies of <repo>  (2 build units)
// external call sites: go complete; typescript complete; python import-scoped
.            go   github.com/example/lib      v1.4.2   direct     41 sites  12 symbols
.            go   golang.org/x/sync           v0.8.0   indirect    0 sites
web/         npm  left-pad                    1.3.0    direct      3 sites   1 symbol
web/         npm  left-pad                    1.1.0    transitive  0 sites   (second copy, under web/node_modules/foo)
```

One symbol, illustrative shape:

```
// go:github.com/example/lib#Client.Do   3 sites in 2 repositories
// repo .       builds against v1.4.2 (go.mod)
internal/api/client.go:88    resp, err := c.Do(req)
// repo billing  ../billing   builds against v1.2.0 (go.mod), index at 4f2a9c1
internal/sync/push.go:40     if _, err := cl.Do(r); err != nil {
```

Rules:
- Sites come from `ExternalRefs`. Versions come from `Resolved` for the site's build unit.
- With a link server configured, uploaded repositories are included, each at its uploaded commit
  and with its uploaded resolved version. A repository that cannot be read is named.
- Zero has two meanings, shown apart: a build unit that was analysed and has no reference sites,
  and one that could not be analysed.
- `--unused` means "no observed source use" in the selected scope (production, test or both). It
  requires both no reference and no import edge. It still lists side-effect imports,
  build-only tools and plugins as used only when an import exists; the output says a dependency
  used only by build scripts cannot be seen.
- Size is limited where the data enters: `--sites` on a package requires the package to be named;
  the inventory prints counts, not sites.
- Default `lookup`, `callers` and `references` are unchanged. External keys are reachable through
  this command only.

### 3. Readiness

One state per language, for external call sites:

| State | Meaning | Source |
|---|---|---|
| complete | The compiler pass completed for the language | `IndexState.NativeComplete` |
| partial | The pass ran with type errors, or resolved some modules only | Pass diagnostics (Go "type-checked partially", "Maven classpath resolved for some modules only") |
| import-scoped | Sites come from the import table, not a compiler (Python) | Recorder |
| absent | The pass did not run: untrusted, toolchain missing, dependencies not installed | `Readiness` problem and fix, reused as is |
| not recorded | The language has no recorder | Static list |

Shown in three places:
- `prism status` and `prism doctor`: the full table.
- The header of `prism deps` output: one line, as in the example above.
- Consumer answers in change-impact: unchanged. They already say "the X compiler pass has not
  completed there".

Version readiness is a second line when it applies: no lockfile found for a build unit, or the
lockfile and the installed copy differ.

### 4. More languages

Ordered by how well the existing pass supports a correct key.

| Language | What the pass gives today | Plan | Expected quality |
|---|---|---|---|
| Kotlin | No analyzer; `KeyFor` has no Kotlin case | `jvm:` keys from imports, as Python does | Import-scoped. Built instead: a classpath-typed source pass (section 7) |
| Rust | rust-analyzer SCIP pass, run only where item-level macros need it; SCIP symbols name crate and version | Where SCIP ran: compiler keys. Elsewhere: `use` paths with Cargo.toml renames | Mixed; stated per repository |
| PHP | In-process resolver with PSR-4 maps from Composer | Namespace to package through `vendor/composer/installed.json` | Import-scoped |
| C# | In-process resolver over project files; not Roslyn | Namespace to NuGet package needs `obj/project.assets.json`; a namespace is not a package name | Import-scoped, weakest mapping. Not supported in Prism (section 7) |
| Swift | No pass | Deferred | |
| C, C++, Objective-C | clang-family pass; no package ecosystem | No keys. Capability sites only (section 5), matched by function name | |

Each new recorder also needs the declaring side: `KeyFor` must derive the same key in the library's
own repository, or cross-repository matching fails silently. Recorder and `KeyFor` case ship
together, with a round-trip test.

### 5. Capability sites

A second marker record, `capability-ref`, in the same row shape as `external-ref`. It holds calls
into an allowlist of standard-library packages.

**Why a separate type.** `AllExternalRefs` feeds link bundles and cross-repository matching. Both
assume standard-library keys never appear. A separate type keeps them out without touching those
readers.

**Recording allowlist** (grove, coarse, by package or type prefix):

| Category | Go | Java | Node | Python |
|---|---|---|---|---|
| Crypto, TLS, random | `crypto/*`, `math/rand` | `java.security`, `javax.crypto`, `javax.net.ssl` | `crypto`, `tls` | `hashlib`, `hmac`, `ssl`, `secrets`, `random` |
| Process execution | `os/exec`, `syscall` | `java.lang#Runtime`, `java.lang#ProcessBuilder` | `child_process` | `subprocess`, `os#system` |
| Network | `net`, `net/http` | `java.net`, `java.net.http` | `http`, `https`, `net` | `socket`, `urllib`, `http.client` |
| Deserialization, eval, reflection | `encoding/gob`, `reflect`, `plugin` | `java.io#ObjectInputStream`, `java.lang.reflect` | `vm` | `pickle`, `marshal`, `builtins#eval`, `builtins#exec` |
| SQL | `database/sql` | `java.sql` | | `sqlite3` |

Filesystem calls are left out of the first version. They are too common.

Measured on Prism's own Go source (text count of package-level calls, a lower bound: method calls
on these packages' types are not counted):

| Category | Sites |
|---|---|
| Crypto, TLS, random | 28 |
| Process execution | 52 |
| Network | 37 |
| Deserialization, reflection | 0 |
| SQL | 1 |
| Total | 118, against 648 external-reference sites today (about 18% more marker entries) |

**Classification accuracy is its own gate**, not only index growth: package-level recording is
coarse (`syscall.Close` is in a process-execution package but executes nothing), so the catalog
classifies by symbol and is tested on fixtures.

**Classification** lives in Prism, as a catalog from key to category and attributes (algorithm,
which argument carries a key size). Changing the catalog needs no re-index. Extending the recording
allowlist bumps `ResolverVersion` and rebuilds.

**Reading arguments.** astkit's `CallSite.Args` keeps an argument only when it is a bare identifier
(`astkit/symbol.go:40`). Literals such as `"MD5"` or `2048` are not kept. A consumer that needs
them parses the one file at the recorded line and column. The index is not widened.

**Reach.** `prism deps --capabilities [category]` lists sites. Local only. A bundle carries them
only when `workspace push --capabilities` is given.

### 6. Storage

**Measured 2026-12-07** on grafana (corpus `ci-corpus-2026-12-01/grafana-122750`, 400 MB index;
Go and TypeScript), through grove's `Reader`, OS cache warm, medians of 5:

| Query | Before | After the step 0 change |
|---|---|---|
| Every reference site (296,027 sites in 25,787 rows, 20.6 MB of text) | 145–161 ms | same |
| Group into 842 packages and 14,595 keys | 11 ms | same |
| One key, 1 site or 16,626 sites | 58–80 ms | same |
| 70 keys in one call (one package's symbols) | 1,064 ms | **105 ms** |

The store filters by key with one `instr` per key over every row, so each extra key added about
15 ms. `Reader.ExternalRefs` now reads every record once and filters in memory when asked for
more than three keys (grove `pkg/grove/reader.go`, `externalRefScanKeys`), with a test that both
paths return the same sites in the same order.

**Decision:** keep marker rows. A single key at about 60 ms on the largest corpus index is small
against a CLI call's cost, and every multi-key query is now bounded by one full read. A dedicated
table `(key, caller, file, line, col)` with an index on `key` is reconsidered only if a repository
several times grafana's size appears, or if a per-key lookup becomes part of a loop. It would need
its own per-file delete, its own place in the determinism check, and a schema bump.

The allowlisted capability sites (section 5) add about a fifth to the marker entries on Prism. On
grafana that would be in the order of 4 MB of text and 30 ms on a full read; to be measured in
step 6.

Marker rows already have:
- carry-over for unchanged files in the incremental path (`internal/graph/incremental.go`);
- a place in the edge fingerprint that the determinism check reads;
- a partial index (`idx_e3_extref`).

Add the matching partial index for `capability-ref`.

### 7. Accuracy measurement

There is no oracle for external references today. Proposed oracle, reusing one that is already
scored:

1. Take a consumer and a library that the corpus already holds.
2. Index them together as one tree. Calls from consumer to library are then internal call edges,
   which the existing per-language oracles already score.
3. Index them apart. Compare the consumer's external references, matched through `KeyFor` on the
   library, with the edges from step 2.

This measures recorder and key together, which is what a cross-repository answer depends on.
It stays as a regression test, but it is not enough on its own: both runs can share an attribution
error, and internal call edges do not count external type uses, so the marker kinds must be scored
apart. Fixtures with independently written expectations (sites, use kinds, selected artifact,
version) are the primary measure.

Reported per language, separately:
- reference-site precision and recall;
- version attribution accuracy;
- the share of sites with unknown origin.

Added to `eval/baseline.json` so CI holds them.

**Measured 2026-12-08** (`grove-eval extref`, hand-written fixtures; grove `a50f6f25`). Precision
and version accuracy are 1.0000 for every language. Recall is 1.0000 for Go, Java, TypeScript,
Python, Rust and PHP; 0.9545 for Kotlin (22 sites; a lambda over `sumOf` is not typed) and 0.3333
for C# (two non-platform `using`s with packages not restored).

Kotlin was rebuilt after the first measurement (0.3333): a source pass typed by the build's
classpath (descriptors and generic signatures), scored against kotlinc's bytecode by
`grove-eval extref-kotlin`. On easy-db-lab (442 files, 69k lines, held out while writing the
pass): precision 0.9452, recall 0.9001. picocli's Kotlin examples: 0.95 and 1.0. Bytecode cannot
see type mentions, inlined constants or calls inside inline functions, so precision is understated.

C# is announced as not supported. Its references are still recorded by grove, but Prism drops
`cs:` sites from `prism deps`, bundles and link-server attribution, gives C# symbols no keys, and
change-impact falls back to a name search with the reason "C# references across repositories are
not supported". Supporting it needs packages restored, assemblies' signatures read, and Roslyn as
the measuring oracle; none is available here. Unknown
share is 0 except Python (0.25: one import whose distribution cannot be identified, left unknown as
expected). Writing the fixtures found three recorder gaps, now fixed: vendored Go modules, TypeScript
values read through imports, and Java fields from other artifacts. The consumer-and-library oracle
(steps 1 to 3 above) is not built; the fixtures are the primary measure.

## Agent-visible changes

| Change | Visible to agents | Gate |
|---|---|---|
| `prism deps`, `status`, `doctor` additions | No. Not in steering, CLI only | Tests |
| Bundle format 2 | No | Server accepts 1 and 2; tests |
| `capability-ref` records | No | Determinism, `ci_invariants` |
| `prism sbom`, `prism cbom` (CycloneDX 1.6) | No. CLI only, not in steering | Tests, oracles, schema validation |
| change-impact pin line gains the resolved version: `requires lib v1.2.0, builds against v1.4.2 (go.mod)` | **Yes** | Fail-fast A/B; paid run needs approval |

The pin line is the last step and can be dropped without affecting the rest.

## Plan

Release order for every step that touches more than one repository: astkit, then grove, then prism.
Gates: `go test ./...` in each, grove's baselines, and `ci_invariants.py` against a fresh corpus
root. No tag with either red.

| Step | Work | Repositories | Done when |
|---|---|---|---|
| 0 | Fix the two shipped defects (`javax.*` filter, `requirePin`). Measure package inventory, high-fanout site listing, and cold and warm symbol lookup on the largest corpus index. Write the fixtures below and the per-language measurement (section 7) | grove, prism | Defects fixed with tests; numbers recorded; storage decision confirmed. **Done 2026-12-07:** both defects, the measurement and the storage decision (section 6). Open: fixtures and section 7 |
| 1 | **First milestone, local only.** Go (`go.mod`, `go.work`, workspace mode recorded), npm with `package-lock.json` (declaring copy kept), Java with a trusted single-module Maven compile classpath and declaring origin recorded. Evidence labels. `prism deps` inventory, package and symbol views, `--unused`, coverage per build unit; readiness in `status` and `doctor`. Multi-module Maven and Gradle main/test ship with explicit partial coverage | grove, prism | The first four milestone fixtures pass. A confident wrong version fails the gate |
| 2 | Bundle format 2, self-contained; server stores and returns it; `prism deps --symbol` across uploaded repositories | prism | The round-trip fixture passes; formats 0 and 1 still upload and answer with declared versions. Format 2 is frozen here |
| 3 | Java per-context classpaths: per project, source set and configuration, for multi-module Maven and Gradle | grove | Maven and Gradle fixtures pass without partial labels |
| 4 | More lockfiles: pnpm, yarn (including PnP), Cargo, Composer, Python locks | grove | Each parser tested on real lockfiles from the corpus |
| 5 | Recorders and `KeyFor` cases: Kotlin, Rust, PHP, then C# | grove | Each passes section 7 at a stated score, or ships labelled import-scoped |
| 6 | `capability-ref` recording for Go, Java, JS/TS, Python; catalog and `prism deps --capabilities` | grove, prism | Separate decision. Classification fixtures pass (for example `syscall.Close` gives no process-execution finding); `grove.db` grows under 2% on prism, django and grafana; determinism unchanged |
| 7 | Resolved version on the change-impact pin line, grouped by the versions evidenced for the affected sites (local and server pin paths both) | prism | A/B gate passes |

Steps 1 and 3 change what the Java pass records, and steps 5 and 6 add records: each bumps
`ResolverVersion`, so existing indexes rebuild on open.

**Milestone fixtures** (from the Codex review):

| Fixture | Required result |
|---|---|
| Maven modules A and B call the same library method against v1 and v2 | Each site reports its module's version, or says it has none. Swapping module order changes nothing |
| Gradle test-only library, plus a second project with a failed configuration | Test sites keep their dependency. Production sites gain nothing from the test classpath. The failed configuration appears in coverage |
| A class in two jars, overloaded methods, a type-only use, a declaration from linked source | Reversing the classpath changes the observed jar. Overload grouping and counts match the documented query. The linked source shows local origin |
| npm re-export with two installed copies, Go workspace fallback, a lock-only edit | Each site keeps the indexed selection. A differing current lock or workspace is shown |
| Mixed-version upload queried with the producer's jars and checkout unavailable | Local and remote answers give the same sites, versions, evidence and coverage for the exported snapshot. Older bundles report what they have |

## Status and limits found (2026-12-07)

All commits are local. Gates on the last commit of each repository: grove `go test ./...` with the
TypeScript tests required, prism `go test ./...`, and `ci_invariants.py` (all invariants held;
change-impact recall and precision unchanged; determinism OK).

| Step | State | Commits |
|---|---|---|
| 0 | Done. Both defects fixed; lookup measured; the five milestone fixtures pass; section 7 measured per language and held in CI | grove `c909653a`, `b44425e5`, `ff958d93`, `910aed72`; prism `c11f479`, `c07c2e7`, `d012426` |
| 1 | Built. Go (go.mod, go.work as the Go pass used it), npm copies, Java classpath origin; evidence labels; `prism deps` views; coverage in `doctor` | grove `aefbf5ac`, `7bf5562a`, `9a6471ba`; prism `518d6b0`, `8e21dce` |
| 2 | Built. Bundle format 2 with index identity, coverage, dependencies and per-site attribution; `prism deps --symbol --server` | prism `7654b0c` |
| 3 | Built for Maven reactors (main and test per module) and Gradle source sets, checked on a real Gradle 9.8 build; javac compiles each context against its own classpath | grove `ccf6986a`, `24fa77e2`, `4a9cac9f`; prism `351fc1d` |
| 4 | Built: pnpm, yarn (classic, berry), Cargo, Composer, poetry, uv, Pipfile.lock, requirements pins, `.venv` | grove `9a67e6f7` |
| 5 | Built, labelled import-scoped: Rust, Kotlin, PHP, C#, with `KeyFor` cases and NuGet. Kotlin then rebuilt as a classpath-typed source pass; C# announced as not supported | grove `eedcdc25`, `0070ebe4`, `a50f6f25`; prism `4b92df8` |
| 6 | Built. `capability-ref` for Go, Java, Python, and Node modules through `@types/node`; catalog and `prism deps --capabilities [category]` | grove `710e2ffe`; prism `0577c0e` |
| 7 | Not started. Needs the A/B gate and approval for a paid run | |

Checks on real repositories: jackson-databind (Maven, 11 dependencies); guava (per-module
attribution, the failed guava-gwt context reported, `android/` reported as in no listed module); a
Rust crate (serde_json, tiny_http, flate2 locked; 169 own sites); Prism's own source for
capability sites.

**Capability sites on Prism's own source.** `grove.db` grew 0.5% (13,672,448 to 13,746,176 bytes):
262 capability rows, 674 sites, next to 102 external-reference rows. After the catalog: crypto 38,
tls 4, random 34 (math/rand flagged weak), exec 158, network 63, reflection none (31 before
narrowing, all `reflect.DeepEqual` and similar in tests), sql 13. 360 recorded calls are not
capabilities by the catalog. The 2% gate was measured
on prism only, not on django or grafana.

The catalog was narrowed after the first run, which counted handling as use: `http.Header.Get`,
`httptest`, `exec.LookPath`, `reflect.DeepEqual` and `net.Listener.Close` are recorded but not
classified. Network now means opening or accepting a connection; exec means naming or running a
program; reflection means calling or reaching code by name.

**Limits found while building.**

| Limit | Effect |
|---|---|
| A Maven build outside the root reactor (guava `android/`) is not gathered | Its files are reported as in no listed module; no version |
| PHP import aliases are not kept by the parser | Calls through an alias are not recorded (needs an astkit import-format change). Kotlin's pass reads its own imports and follows aliases |
| C# is not supported | Fixture recall 0.33 without restored packages; Prism reports no C# sites and name-matches C# symbols across repositories |
| Kotlin sites come from a source pass, not kotlinc | Held-out recall 0.90, precision 0.95. Not followed: lambdas over standard-library generic calls other than common collection operations, library DSLs' receiver lambdas. `RefEvidence` still labels them import-scoped |
| Per-context javac costs time on large reactors | guava: Java pass 27 s to 31 s, whole index 52 s to 56 s; call candidates unchanged (297,287) |
| Capability records for TypeScript/JavaScript need `@types/node` installed | Without it no Node module call is recorded; coverage says so |
| Capability records name the called API only | Calls through interfaces, wrappers or reflection are not seen; the output is not a full inventory |
| Algorithm from a literal argument is read from the source line | A constant or variable argument gives no algorithm |
| `KeyFor` now answers for Rust, Kotlin, PHP and C# | change-impact can list cross-repository consumers in Rust, Kotlin and PHP (Prism ignores C#'s keys). That is agent-visible and must be named in the release notes |
| A grove release must precede the prism one | Prism's pinned build with `GOWORK=off` needs the new grove API |

**Review of 2026-12-07 (held release and bundle format 2).** Every finding now has an
acceptance test, and each test fails on the code the review read:

| Finding | Fix | Test |
|---|---|---|
| Java recorded v1's declaration for a v2 module (inherited `parse`) | javac runs once per build context with that context's classpath; a test context reads its module's main sources first | grove `TestMavenPerContextCompilation`, both reactor orders |
| Maven test-scope dependencies reached production files | Main and test classpaths per module from `dependency:list` scopes; source roots from the pom | same test, production file naming a test-only library |
| A TypeScript re-export reported the app's own npm copy | `external-copy` records the declaring copy; attribution and bundles use it | grove `TestNPMReexportAndLockOnlyEdit`; prism `TestReexportedSiteLocalAndExported` (local and through the server) |
| A go.work `replace` was lost | Applied after version selection; a directory is local | grove `TestGoWorkReplaceIsSelected`, compared with `go list -m` |
| Bundle format 2 leaked an absolute path in a note | Notes are built without paths; every string field is scrubbed at export | prism `TestBundleCarriesNoLocalPath` on the serialized bundle |
| Rust, PHP, C# and Kotlin sites labelled `resolved` | `grove.RefEvidence` decides the label, locally and from the server; a Kotlin-only consumer answers from its records | prism `TestWorkspaceChangeImpactKotlinOnlyConsumer`, `TestWorkspaceChangeImpactRustImportScoped` |
| `prism deps` indexed first (could run Maven, go online) | Reads the existing index only; with none, says to run `prism index` (exit 2) | prism `TestDepsReadsTheIndexOffline`, with a `mvn` on PATH that leaves a marker |

Commits: grove `4a9cac9f`, `797990d6`; prism `ad736ff`. The label change is agent-visible: it
needs the A/B gate before release, as step 7 does. commons-lang still scores P 1.0000, R 1.0000
against its committed truth.

## Bills of materials (2026-12-08)

`prism sbom` and `prism cbom` write CycloneDX 1.6 JSON. Neither runs a package manager or the
network, and neither changes what an index records for queries.

**SBOM.** Components come from `grove.RepositoryDependencies` (the build files as they are now,
nothing outside the repository) and, for Java, the recorded classpath with each jar's
coordinates; a build-output directory is left out. One component per package and version, with
the build units, install paths and source files that give it. Package URLs follow the purl spec
(`pkg:golang`, `pkg:npm/%40scope/name`, `pkg:maven/group/artifact`, cargo, composer, nuget, pypi).
Every directory is read, however deep (the index's walk keeps its depth and count bounds);
dependency, build output and test-fixture trees are skipped. A build file declaring dependencies
no lockfile pins (`grove.UnlockedManifests`) makes the document incomplete, named in
`prism:sbom:incomplete`.

Licenses come from the package's own metadata on this machine (`sbomlicense.go`), never the
network: `package-lock.json` and `composer.lock` where they record them (Composer's list is a
choice, written as OR); else the installed copy's `package.json` (install path, hoisted, pnpm's
store); the Go module cache's license files, at any depth (a subdirectory's license covers a
vendored or forked part and is named in a note; one under `testdata` is named, not counted);
Cargo's registry `Cargo.toml` (`license`, older `/` read as OR, or `license-file`); the NuGet
cache's `.nuspec` (expression, file, or a license URL); a `.venv`'s dist-info (License-Expression,
an SPDX License field, license files, then the field or classifiers as names); and a jar's POM,
following `<parent>` through the local Maven repository and Gradle cache (a child's licenses
replace its parent's, as Maven's model does; ISO-8859-1 POMs read). License files are identified
with licensecheck at 75% coverage. Names and URLs map to SPDX ids only when unambiguous: a GPL-family
link does not say "only" or "or later" and stays a name. When nothing is read, or a license file
is not recognized, a `prism:note` says so. Several licenses with no stated relation are listed
as separate entries.

Tested against independent oracles, with no difference allowed: Go modules against
`go list -deps -test` (every module the build uses must be listed at its version) and
`go list -m all` (nothing listed beyond it), per module of the repository; npm against
`npm ls --all --package-lock-only` (aliases resolved to the real package); Maven against each jar's
own `pom.properties` (a shaded jar's own entry). Prism, grove, age, pion/srtp, pion/dtls,
go-spiffe, paseto, jose, uuid, commons-codec, commons-net and commons-compress: 0 missing, 0 extra.

Then against Syft 1.57.2 and the official CycloneDX CLI 0.33.1, on those and nine more
(ripgrep, rage, composer, koel, bitwarden/server, poetry, pydantic, vue core, prettier):

- Packages: Syft lists no package Prism misses. Its extras are GitHub Actions, test fixtures,
  project-to-project references and workspace roots; Prism's are Composer dev packages (Syft
  leaves them out) and local workspace links. The comparison found the yarn and pnpm alias and
  patch names and NuGet's bracketed exact versions, fixed in grove.
- Licenses: Maven, all 67 packages of the three Java repositories, against Maven's effective POM
  (offline) or, where a parent POM's build extensions stop Maven offline, Syft's local-repository
  parent resolver. Crates, all 434 Cargo reads, against `cargo metadata --all-features` (19 more
  are in a fuzz lock Cargo itself refuses as stale). Go modules, npm, Composer and Python
  (pydantic's locked wheels installed into a venv, no builds), against Syft: no package where
  Syft has a license and Prism has none; the differences are spellings, Prism's SPDX id for a
  name, and files Syft could not identify, which Prism notes. Found and fixed: Latin-1 parent
  POMs unread, license files in subdirectories missed, an unrecognized second license file
  dropped silently.
- Structure: the 43 documents are valid under the official CLI, which rejects a broken one.

Not checked on real repositories: pnpm and yarn licenses (no `node_modules` installed) and NuGet
licenses beyond the five packages cached here; fixtures cover both.

**CBOM.** Sites are grove's capability and external-reference records in the cryptography scope.
A catalog (`cryptocatalog.go`) gives each key one decision: an asset the key names, an asset an
argument names (parsed from the recorded constant; a non-constant leaves an unresolved asset of
the family's primitive), an operation on an object whose algorithm was chosen where it was made,
or not an asset (exceptions, comparisons, encodings, providers). Names follow CycloneDX's
cryptography registry. Assets are components of type `cryptographic-asset` with
`cryptoProperties`; every asset site is an `evidence.occurrences` entry. An index written by another
resolver version is refused (`StaleIndexError`): on age, a CBOM from an index of the previous
build named 137 of 147 sites without saying so.

Tests, all required to show no miss:

- Every public name of the covered APIs is classified: 1,956 JDK, 2,383 Go (standard library and
  x/crypto v0.58.0) and 742 Node and WebCrypto keys, listed by programs under
  `internal/core/testdata/cbom/api`.
- The 312 keys the corpora use have reviewed decisions (`corpus-keys.golden`).
- Go, Java and TypeScript fixtures pin the exact CycloneDX output.
- `TestCBOMCorpora` (with `PRISM_CBOM_CORPORA`) compares 13 indexed repositories, 3 held out, with
  grove's compiler oracles: every oracle site reported and classified, nothing reported the
  oracle lacks, every asset site an occurrence, every constant argument recognized.
- `tools/bomschema` (its own module) validates the pinned documents against CycloneDX's
  published JSON Schema with formats asserted, and rejects broken ones; every corpus's SBOM and
  CBOM, prism's and grove's included, validated.

Not covered: cryptography in third-party libraries (BouncyCastle, npm packages) and in Python
and Kotlin; algorithm arguments computed at run time (commons-codec mostly calls
`MessageDigest.getInstance(name)` with a parameter).

### Dependency graph (2026-12-08)

The SBOM's `dependencies`, `prism deps --why` / `--tree` and the explorer's Libraries view share
one graph (`core.DependencyGraph`): build units and packages as nodes, an edge where one declares
the other, with a kind (`dev`, `optional`, `peer`, `indirect`, `provided`) and the file it came
from.

| Ecosystem | Edges from | Runs a tool? |
|---|---|---|
| npm, pnpm, yarn, Cargo, Composer, NuGet, uv, poetry | The lockfile's own edges (grove `RepositoryDependencyGraph`) | No |
| Go | Each selected module's `go.mod` in the module cache (download cache `.mod`, else the extracted copy) | No |
| Maven | The versions Maven selected for each module (the classpath the index recorded), joined with the POMs: parent chain, properties, `dependencyManagement` and imported BOMs, scopes, `optional`, exclusions carried along each path | No more than indexing (`dependency:build-classpath`) |
| Gradle | The resolution result the index's init script reports for the four classpath configurations; BOM and platform nodes are walked through | No more than indexing |

Maven's own `dependency:tree` and `gradle dependencies` were rejected as sources: a second build
tool run per index, and both resolve again (network, plugins). They are the test oracles instead.

Completeness: every package the inventory lists is a graph node. A direct package whose edges
are not known gets an edge from its unit and a gap; any other uncovered package is a gap. Gaps
mark the CycloneDX `dependencies` composition `incomplete` and are named in
`prism:dependencies:incomplete`. Known gaps: `requirements.txt` and `Pipfile.lock` (no edges
recorded), a C# project without `packages.lock.json`, a Python environment's own tools (`pip` in
a `.venv`), and a Maven module whose classpath could not be resolved (a reactor sibling not yet
installed: grove runs no `compile` phase).

Checked edge for edge, zero differences: `npm ls --all --package-lock-only` (5 lockfiles),
`cargo metadata --offline --locked` (6), `composer show --locked --tree` (2), `go mod graph` with
`-mod=readonly` (5 modules), `uv tree --frozen --universal` (2), `gradle dependencies` (a test
build with BOMs, `api`/`implementation`, `runtimeOnly` and test configurations), and
`mvn dependency:tree -Dverbose` (commons-codec, commons-compress, commons-net, commons-lang, a
two-module reactor). Not checked against their own tools: pnpm, yarn, poetry, NuGet (the tools
are not installed here).

### After the comparison with other tools (2026-12-08)

`prism sbom` and `prism cbom` were compared with Syft, Trivy and cdxgen (SBOM, 13 repositories)
and with IBM CBOMkit and cdxgen (CBOM, 13 repositories). The gaps found were fixed, within one
limit: Prism is not an SBOM tool. The two commands describe a source repository in the languages
grove indexes. Container images, operating-system packages, binaries and lockfiles of languages
grove does not index (Ruby, Dart) are out of scope, and so is a vulnerability database.

Fixed:

- **A crash.** A Gradle `includeBuild` that names its own directory, or two builds that include
  each other, overflowed the stack in grove's manifest scan. Workspace discovery now also survives
  a neighbour repository whose scan panics.
- **A silent miss.** With no Gradle or Maven to ask, the Java classpath is recorded empty with the
  reason. The SBOM listed no Java packages and still called itself complete. It is now incomplete
  and gives the reason.
- **SBOM correctness.** pnpm's package-manager document is not the project's lock; packages pip
  installed by hand into a `.venv` are left out when a lockfile exists; a Gradle platform or BOM
  stays in the graph (`?type=pom`); a Maven module whose siblings are not installed gets its
  versions from `dependency:collect`. The C# graph reads each project file once (143 s to 4 s on
  the C# repository of the comparison).
- **Licenses.** npm packages are read from the npm, pnpm (store v3, v10 and v11) and yarn (classic
  and berry) caches when `node_modules` is absent; a cached copy counts only when its name and
  version are the dependency's. `--fetch-licenses` asks deps.dev for the rest, never for a local
  package or one from a private npm registry.
- **More build files**, for languages grove indexes: `Package.resolved`, `Cartfile.resolved`,
  `Podfile.lock`, `conan.lock` and `vcpkg.json`.
- **CBOM: arguments that are not constants.** grove records where such an argument comes from (a
  parameter, another reference in the file, a byte array of known length, the alternatives of a
  local). Prism follows it through callers and helpers, so `MessageDigest.getInstance(name)` in a
  helper is named at each caller, and key sizes, cipher modes and the hash of an HMAC, HKDF, PBKDF2
  or RSA scheme are filled in.
- **CBOM: Python**, through the names a file imports (not compiler-resolved; the document says so
  and is incomplete).
- **CBOM: files.** Certificates, keys, keystores and cryptography settings in the repository's
  files, with their algorithms as assets. A key's value is never written.
- **CBOM: test code is marked**, and `serialVersionUID` is no asset.
- **No index needed first.** Both commands build a missing index, as query commands do.

Measured after the fixes, same corpora and ground truth (each ecosystem's own resolver):

| | Before | After |
|---|---|---|
| SBOM package recall | 100% on 13 of 13 | 100% on 13 of 13 |
| SBOM package precision below 100% | 3 repositories | 1 (7 exact NuGet pins without a lock, which the build does resolve) |
| SBOM npm licenses known (3 repositories, nothing installed) | 0%, 0%, 0% | 57%, 39%, 18% from caches on this machine |
| CBOM algorithms named, commons-codec | 2 | 15 |
| CBOM algorithms named, go-jose | 19 | 33 |
| CBOM algorithms named, pion/dtls | 41 | 46 |
| CBOM algorithms named, jose (TypeScript) | 10 | 18 |

The engine invariants (change-impact recall and precision, index determinism) are unchanged.

## Risks

| Risk | Effect | Handling |
|---|---|---|
| A new recorder derives a key the declaring side does not | Sites silently missing; reads as "no callers" | Recorder and `KeyFor` ship together; section 7 measures the pair |
| Completeness differs by machine (toolchain, trust, installed dependencies) | Same repository, different inventory on a laptop and in CI | Readiness states it; bundles record which passes completed |
| Python module to distribution mapping is incomplete | Sites without a version | Reported as "distribution not identified", never guessed |
| Bundles become more sensitive (resolved versions, capability sites) | A server leak shows which repositories run which versions | Capability sites are opt-in per push; existing per-token scopes apply; document it in `LINK_SERVER.md` |
| A dependency used only by build scripts or loaded reflectively looks unused | Wrong `--unused` entry | Output states the limit; never suggests removal |
| Calls through interfaces or reflection never name the allowlisted package | Capability list is incomplete | Stated in the output header; not presented as a full inventory |
| Catalog upkeep across languages and versions | Ongoing cost | Start with two categories (crypto, process execution) in four languages |

## Not verified

- Whether `go list` output cached by the Go pass carries module versions for every package. If so,
  it can cross-check `go.mod`.
- How much of a typical Rust repository the SCIP pass covers.
- What Go and Python record in an untrusted repository. Java is confirmed to lose its classpath.
- `Elements.getFileObjectOf` reporting javac's selected jar: shown by the Codex experiment on JDK 27
  with ordinary classpath jars; not reproduced here. Maven reactor and Gradle configuration
  selection are tested on fixtures and guava; JDK 17 fallback is untested.

## What this enables (separate decisions)

| Feature | Needs from this plan | Needs in addition |
|---|---|---|
| Advisory matching ("the affected version is present") | Step 1 | Advisory data supplied as a file; no network call from Prism |
| Reachability for Go advisories | Step 1 | OSV symbol lists; step 6 for standard-library advisories |
| Upgrade impact | Step 1 | `api-diff` between two versions of a dependency's source |
| Crypto inventory (CBOM) | Step 6 | **Built 2026-12-08** (`prism cbom`); see "Bills of materials" |
| Package inventory (SBOM) | Step 1 | **Built 2026-12-08** (`prism sbom`); see "Bills of materials" |
| Capability drift between dependency versions | Step 6 | Indexing dependency source |
| Source-to-sink candidate paths | Step 6 | Entry-point models (backlog MKT-04) |
