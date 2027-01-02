# Shared compiler analysis for Prism and Prism CI

**Proposal for review.** Grove should own one analyzer and merge path for
each language. Prism CI would continue to own screening, job isolation,
private checkpoints and publication. The receiver would run no build tools.

1. **Expose the existing Grove passes.** Add a typed entry point in
   `pkg/backend` that runs `internal/native` against the same structural
   symbols and returns coverage, diagnostics, call sites and provenance.
   Route both products through Grove's existing resolution and merge rules,
   including method sets, dispatch, function fields, self-calls and removal
   of stale structural candidates. Start with Go.
2. **Capture the build context.** In a trusted CI job, pin toolchain versions,
   target platform, flags, build tags, module and workspace roots, test
   variants, generated inputs and dependency digests. Use the project's
   resolved build model where available. Discover Go packages including
   tests, TypeScript project references, Rust targets and C/C++ compilation
   databases. Report missing tools, timeouts and excluded targets explicitly.
   A required pass that did not finish leaves coverage incomplete.
3. **Isolate the inputs.** Materialize only admitted files at preserved
   relative paths and approved, digest-checked dependencies. Screen generated
   sources, headers and configs too. Block access to the original checkout,
   credentials, network and arbitrary build hooks during analysis. Exclude
   dependent targets when an input is withheld.
4. **Reuse verified results.** Key private evidence by Grove epochs, analyzer
   version, policy, toolchain and normalized input closure. Let Grove track
   changed declarations, dependent callers and unfinished work. Invalidate
   on any incompatible key. Keep binaries, class files and model paths
   private. A cold rebuild must yield the same graph.
5. **Handle Java explicitly.** Export source sets, ordered classpaths,
   release levels, modules and generated roots from trusted Gradle or Maven
   jobs. Pass them to Grove's existing Java attribution path with a pinned
   JDK. Compare overloads, overrides, dispatch and missing dependencies.
   Keep compiler objects outside public snapshots.
6. **Retire duplicate implementations gradually.** Keep existing explicit
   target formats as adapters. Run the old `pkg/backend` explicit compilers
   as comparison oracles during migration, never merge the two outputs.
   Remove each independent compiler and helper after its parity gate passes
   and its consumers migrate. Keep unsupported contexts visibly incomplete.

## Repository-wide gate

Use pinned revisions and matched toolchains for independent laptop and CI
checkouts. Enable analyzers on both. Include tests and generated sources.
Compare cold, warm, edited, deleted and recovered snapshots. Count directed
call pairs by endpoint files in the common screened inventory, retaining
missing symbol IDs as differences. Also compare call-site positions, source
and reason. Report excluded files and analyzer coverage separately. Require
the expected target roster so a smaller inventory cannot make the test pass.

**Proposed pass threshold** is zero missing or extra call pairs, zero
unexplained site or provenance differences, full expected analyzer coverage
and identical cold and warm results on every fixture. Keep the small
`TestGroveNativeParity` smoke test. Add three full Go repositories and
multi-module Java and polyglot fixtures to the release gate. Any exception
requires a documented review before a parity claim.
