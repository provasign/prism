# Contributing to Prism

Prism welcomes bug reports, benchmark cases, documentation improvements, and
focused code changes. Correctness and explicit uncertainty take priority over
adding broad but unmeasured behavior.

## Before opening a change

1. Search existing issues and describe the user-visible failure or capability.
2. For graph correctness, include a minimal fixture with expected and forbidden
   edges. A recall fix without a negative precision case is incomplete.
3. Keep generated files, local caches, credentials, and proprietary corpora out
   of commits.

## Development

Prism requires the Go version declared in `go.mod`.

```bash
go test ./...
go test ./... -race -count=1
go vet ./...
```

Changes to public operations must document completeness semantics and add tests
for success, degraded, and error paths. Changes to existing symbols should use
`prism change-impact` before editing. `prism verify` is optional for unchecked
callers, especially in Python, JavaScript without typechecking, and PHP. Skip
the routine call after a complete build/typecheck of affected targets.

## Pull requests

Keep each pull request narrowly scoped. Include the problem, intended behavior,
tests run, compatibility impact, benchmark evidence for quality claims, and any
security or data-retention impact.

## Maintainers: main and releases

Maintainers push to main. Every check runs there once: the tests on each
platform, lint, the reproducible build, `prism ci` against the last release,
and the engine invariants. When one is red, fix it on main; users install
releases, never main. A large or risky change still goes through a pull request.

A release is a tag on a commit all of that passed on:

```sh
sha=$(git rev-parse origin/main)
.github/scripts/test-here.sh "$sha"                               # on a Mac with Apple silicon, see below
.github/scripts/passed.sh "$sha"                                  # must say passed three times
git tag -a --cleanup=verbatim -F notes.md vX.Y.Z "$sha"           # the notes are the tag's message
git push origin vX.Y.Z
```

GitHub often has no Mac with Apple silicon free for hours. `test-here.sh` runs
the same tests on yours, on a fresh checkout of the commit, and puts the result
on the commit as a status. A release needs one of the two to have passed, and
neither to have failed.

The release workflow asks the same question and publishes nothing when the
answer is no. It builds, signs and publishes; it tests nothing again. To rehearse
it: `gh workflow run release.yml`.

By contributing, you agree that your contribution is licensed under the Apache
License 2.0.
