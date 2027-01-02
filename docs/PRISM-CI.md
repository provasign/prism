# Prism CI indexing worker

`prism-ci` builds immutable, partitioned indexes from trusted checkouts. The
existing `prism ci` command runs change checks. The existing link server
continues to serve cross-repository references. This worker supports local
staging and receipt of snapshots. It does not deploy a hosted service.

## Build both branches together

Use the `central-index` branches of Grove and Prism side by side. Until
Prism pins a Grove revision that exports `pkg/backend`, use a Go workspace.
In their parent directory, run `go work init ./grove ./prism` once if there
is no workspace yet. Then run these commands from the Prism repository.

```sh
GOWORK="$PWD/../go.work" make build-ci test-ci
GOWORK="$PWD/../go.work" PRISM_ALLOW_LOCAL_GROVE=1 go test ./...
bin/prism-ci --help
```

The ordinary Prism build retains its pinned dependency policy. The worker
uses Grove's public backend directly, including the scoped resolver. The
`-resolver` option enables a private catalog for eligible edits.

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

## Screening and coverage

The worker applies Prism's `sensitive_paths` rules from `prism.yaml` and
`prism.yml`, including nested and inherited settings. A held path is
removed before parsing and text packing. The settings themselves stay
private. Configure `.prismignore` on both the builder and receiver for
additional repository-wide exclusions the receiver must enforce independently.
The receiver also applies its own root Prism settings during admission.

The content screen is heuristic. It still excludes whole files on credential
matches. Mark sensitive code explicitly, even in packages named `sensitive`.
If a native target includes excluded source, the report counts that target and
its dependent targets under `Native.ExcludedTargets`. An entirely excluded
model fails the job. Partial coverage and structural parity do not establish
equivalence with a laptop's automatic compiler discovery.

The new screening rules invalidate old screening caches. Seed a new receiver
with a fresh checkpoint when upgrading from the earlier experimental policy.
Reindexing does not retract copies of already published data. If held files
reached an old receiver, restrict access to it and handle its stored snapshots,
backups and replicas as sensitive.

## Platform limits

The Windows worker uses a native exclusive file lock and flushes files before
replacement. Windows provides no POSIX directory sync in this implementation.
The local access-file receiver requires POSIX user IDs. Run receiver commands
on a supported Unix host. Process memory accounting requires Linux or macOS
with CGO.
