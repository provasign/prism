# The same call graph on a laptop and in CI

Prism and `prism-ci` parse, resolve and merge with the same Grove code. With
`-analyzers all` they also run the same compiler passes, on the
same checkout, and give the same call graph. See
[Compiler analysis](PRISM-CI.md#compiler-analysis) for when not to trust a repository.

## What is compared

Every directed call between files that both sides hold: the pair, its call
positions, and the source and reason of the evidence. Calls that touch a
withheld file are left out. A missing symbol counts as a difference.

One difference is meant. CI does not parse a withheld file, so a call that
only the parser finds can be lost, or stay a guess among several methods of
that name, when its type is declared in one. Calls that a compiler resolves
do not have this gap. A large repository has some of each: packages that the
build tags leave out, or that do not type-check, have the parser's calls only.

Other kinds of link agree too, library references included, but for three
things CI leaves out on purpose: a constant argument whose value no admitted
file spells out (`http.StatusForbidden` is 403), a library name that only
withheld files write, which becomes a stand-in, and links to files under
`node_modules`.

`TestTrustedBuildParity` and the `TestGroveScreened` tests run with the
ordinary suite. For a pinned Go checkout, set `PRISM_PARITY_ROOT`,
`PRISM_PARITY_MODEL` (an independent version-1 target roster),
`PRISM_PARITY_TARGETS` (its size) and, for a trusted build,
`PRISM_PARITY_TRUST=1`. Work on a copy: the comparison indexes the checkout.

```sh
go test -count=1 -timeout 20m -v -run '^TestScreenedRepository(Parity|Coverage)$' ./internal/parts
```

The first test compares the receiver's cold, warm and recovered snapshots
with a fresh laptop index. The second requires compiler export data for every
production package in the roster.

A laptop has a filled dependency cache and a new CI runner has none. Compare
with an empty one on the CI side (`GRADLE_USER_HOME`, Maven's
`maven.repo.local`, `GOMODCACHE`): with a shared cache a download that never
happens goes unnoticed.

With `-untrusted` the two sides agree when the laptop is untrusted too
(`prism untrust`). Against a trusted laptop, calls that depend on build-tool
classpaths or cgo packages can be missing in CI. `Incomplete` and `Partial`
name the languages.

## What is left

- The explicit compilers behind `-java-context` and `-native-context` do not
  give the laptop's graph. Retire them once nobody depends on their stores.
- A change rebuilds the whole graph when compiler passes are on. Reusing the
  passes' results for unchanged packages needs Grove's own incremental state
  in the private checkpoint.
