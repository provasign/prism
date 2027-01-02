# Prism CI indexing worker

`prism-ci` builds immutable, partitioned indexes from trusted checkouts. The
existing `prism ci` command runs change checks. The existing link server
continues to serve cross-repository references. This worker supports local
staging and receipt of snapshots. It does not deploy a hosted service.

## Build

From Prism, use `GOWORK=off make build-ci` for the pinned Grove module.
An optional development workspace can use both modules side by side.
The worker calls Grove's public backend. The `-resolver` option enables
a private catalog for eligible edits.

## Try two jobs on one machine

Run this example from the Prism repository on macOS or Linux. It uses
the small mixed-language fixture and creates a separate, private cache and
receiver. Only the current user has access.

```sh
(
  set -eu
  umask 077
  work=$(mktemp -d)
  mkdir "$work/receiver"
  printf '{"Repository":"demo","Readers":[%s],"Writers":[%s]}\n' \
    "$(id -u)" "$(id -u)" > "$work/receiver/access.json"
  for job in first unchanged
  do
    bin/prism-ci ci-plan -store "$work/receiver" -repository demo > "$work/plan"
    bin/prism-ci ci -store "$work/cache" -repo internal/parts/testdata/mixed \
      -repository demo -plan "$work/plan" -to "$work/$job" -resolver -check
    if [ "$job" = first ]; then
      bin/prism-ci receive -store "$work/receiver" -repository demo -from "$work/$job"
    fi
  done
  bin/prism-ci verify -store "$work/receiver" -repository demo
  printf 'Private demo directory %s\n' "$work"
)
```

The first job sends a checkpoint. The unchanged job reports zero new
objects. A production sender checks `Unchanged` before delivering a bundle.
Use `python3 -B scripts/parts/ci_replay.py` to exercise separate checkouts,
an edit, cache loss and recovery with local directories.

## Ownership and trust

- Grove owns parsing, graph resolution, incremental eligibility, compiler
  analysis and application of exact call sites. Its SQLite path and this
  worker share the batch driver.
- Prism screens inputs, validates build models, manages tool execution and
  memory limits, and stores and publishes partitions. Helpers under
  `scripts/parts/` export trusted build inputs. Run build tools only in a
  trusted builder.
- Keep the checkout, compiler inputs, resolver catalog and private checkpoint
  cache inside the builder boundary. Transfer only the staged public bundle
  to an authorized receiver. The example uses filesystem permissions and a
  local access file. Remote authentication and delivery need separate setup.

For compiler tests set `JAVA_HOME` to JDK 17 and `PRISM_PARTS_TYPESCRIPT`
to the absolute path of TypeScript's `lib/typescript.js`. With Go, Node,
Clang and Rust installed, run `python3 -B scripts/parts/toolchains.py` and
`python3 -B scripts/parts/polyglot.py --all-components`.

## Compiler analysis

`-analyzers` on `index` and `ci` runs the compiler passes a laptop runs when
it indexes the repository. Give it `all`, or a list: `go`, `js-ts`, `python`,
`java`, `kotlin`, `rust`, `c-cpp`, `csharp`, `php`. Use the same selection on
later jobs and on `verify -repo TREE`. Keep it apart from stores made with
`-java-context` or `-native-context`. Those older, explicit compiler models
link fewer calls and do not give the laptop's graph.

### Trust

By default no build tool of the repository runs. The passes see a private
copy of the screened files, module downloads are off and no C compiler runs.
Calls which depend on types from Maven, Gradle or cgo packages can be missing.

`-trust-build` runs the passes in the checkout with its own build tools, as
Prism does on a laptop. The call graph is then the laptop's, less what
touches withheld files. Maven, Gradle and compiler plugins run any code they
like, so the choice belongs to whoever writes the pipeline. No file in a
repository can turn it on. `GROVE_UNTRUSTED=1` turns it off.

Maven, Gradle and Go download what the runner's cache lacks. Prism installs
no npm, Python or NuGet packages: do that earlier in the job, or calls that
depend on their types can be missing.

| Code | `-trust-build` |
| --- | --- |
| Your company's own repositories | yes |
| Outside code: forks, vendored or imported | no |

Set it once in the shared pipeline template. Run the job after a merge: a
repository has one index, and each upload moves it for everyone.

Run `ci` and `receive` as two jobs. The job that runs the build needs no
right to write to the receiver, and should not have it.

Trust changes nothing else. Withheld files stay out of the index: the
compilers may read them, and what they say about them is dropped before it
is stored. That covers names too. Code can use a withheld type without
writing its name, which the compiler knows. A word that only withheld files
contain becomes a numbered stand-in such as `_withheld1`, and a constant's
value is kept only when admitted code spells it out. Screening runs, and the receiver checks every upload and runs no
build. The snapshot records the choice, and a store keeps it until a fresh
checkpoint replaces its history.

### Results

`Incomplete` lists the analyzers that did not finish, for want of a tool,
project files or time. Their languages have parsed links only. With `all`
that is a warning; an analyzer you name must finish or the job fails.
`Partial` lists the analyzers that finished without some of the types, so
part of their calls can be missing. A name on neither list does not prove
that every target was covered.

The job prints the reason for each to its error output. A reason can quote
paths and compiler messages, so it is never stored or uploaded.

Without trust, an exact match of inputs and tools reuses the last graph. A
trusted build also depends on installed packages, generated files and
withheld sources, so it runs every time. If it finds the same graph the job
still reports `Unchanged` and uploads nothing. Any other change rebuilds the
whole graph, even with `-resolver`.

## Screening and coverage

The worker applies Prism's `sensitive_paths` rules from `prism.yaml` and
`prism.yml`, including nested and inherited settings. A held path is
removed before parsing and text packing. The settings themselves stay
private. Configure `.prismignore` on both the builder and receiver for
additional repository-wide exclusions the receiver must enforce independently.
The receiver also applies its own root Prism settings during admission.

Some names are private by themselves. Source code is withheld by name only
where the laptop calls the name sensitive (`credentials.py`, `secrets.go`,
`id_rsa*`), so `secret.go` and `serviceaccount/types.go` are judged by what
they contain. Any other file is withheld when its name or a folder above it
says secret, credential, password, private key, service account and the like.

The content screen is heuristic. It excludes a whole file when a value is
bound to a name such as `password`, `dbPass` or `api_key`, is passed where a
known call takes a password, sits in a connection string, or has the shape of
a provider's token. References such as `${{ github.token }}` and
`os.environ.get("KEY")` are not values. A secret under an unusual name passes. Mark sensitive code explicitly, even in packages named `sensitive`.
If a native target includes excluded source, the report counts that target and
its dependent targets under `Native.ExcludedTargets`. An entirely excluded
model fails the job.

## Replace history after a policy change

A receiver accepts ordinary uploads only as a first checkpoint, a direct
child or an exact retry. A built-in screen change, changed `.prismignore`
or tightened receiver settings denies reads of the old generation, including
explicit IDs. An older plain `ACCEPTED` pointer also requires a reset.
A writer can obtain the old ID for this operation without reading the old
manifest. The ID is a concurrency check. Authorization comes from the
receiver's writer grant.

**Automatic suspension.** An authorized CI manifest offer or direct
delta with a changed sensitive-path digest suspends reads under the writer
lock before returning an error. This includes already-open pins on their next
manifest read. The old head remains available as an opaque reset token.
Resume with a fresh screened checkpoint. An offline checkout edit or failed
build cannot notify the receiver. For protection before a job reaches the
receiver, deploy effective rules independently to the receiver root, with
nested patterns translated to repository-relative paths. Mirror
`.prismignore` on both sides.

The screen admits unquoted alphabetic comment labels such as
`# password: optional`. Use explicit path rules for sensitive prose.

The example assumes `receiver`, `repo`, `tree` and `cache` identify the
configured receiver, repository ID, trusted checkout and private cache.
Include the usual compiler context flags on the checkpoint build.

```sh
set -eu
umask 077
job=$(mktemp -d)
prism-ci ci-plan -store "$receiver" -repository "$repo" -reset-policy > "$job/reset.json"
expected=$(jq -er .Expected "$job/reset.json")
prism-ci ci -store "$cache" -repo "$tree" -repository "$repo" \
  -checkpoint -check -to "$job/bundle"
prism-ci receive -store "$receiver" -repository "$repo" -from "$job/bundle" \
  -reset-policy -base "$expected"
prism-ci scrub -store "$receiver" -repository "$repo" -history
```

Deliver the **entire** checkpoint through the trusted upload channel. No
objects can be omitted against the previous parent. The receiver verifies
the bundle under the current rules, syncs the objects and atomically replaces
the accepted head and root. A losing writer must inspect the current head
before deciding whether to start over. After an interrupted reset, compare
the writer's reset token with the intended new snapshot. If the head still
equals the expected old ID, retry the same bundle. A successful reset
starts a new chain. Old pins lose access on subsequent manifest reads.

This operation leaves old objects on disk. Restrict access to the store,
backups, replicas and exported bundles. Previously downloaded copies cannot
be recalled.

### Proposed policy notification and purge design

A trusted configuration service should publish a per-repository, monotonic
revision and canonical effective rules over an authenticated channel. Include
root, nested and inherited rules. Require receiver and replica acknowledgement
before opening reads under the new revision. Reject stale revisions and bind
plans, pins and cache keys to that revision. Keep the rules independent of
untrusted uploads.

A future administrative purge would inventory reachable objects from all
authorized roots under the writer lock, including shared pages and evidence.
Provide a dry-run report of unreachable objects and retention holds. Require
an approved operation that rechecks the head, waits for old readers, and
audits completion for replicas, CI caches and backups. Enforce revocation on
restore. No purge command is implemented.

See [the parity checks](PRISM-CI-PARITY.md) for how the graph is compared with a laptop's.

## Platform limits

The Windows worker uses a native exclusive file lock and flushes files before
replacement. Windows provides no POSIX directory sync in this implementation.
The local access-file receiver requires POSIX user IDs. Run receiver commands
on a supported Unix host. Process memory accounting requires Linux or macOS
with CGO.
