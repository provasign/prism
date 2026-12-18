# BOM verification · 18 December 2026

**Use Prism for pre-build dependency inventory and source-level investigation.** The strongest
workflow links a package version or algorithm to a build unit, source references, callers and tests.
A zero needs coverage context. This work does not establish deployment contents, exploitability,
runtime negotiation, or compliance.

## What changed in the fourth-set replay

The same 12 [pinned projects](data/fourth-2026-12-17/repos.txt) were read with saved indexes,
in untrusted mode, without executing project builds or requesting external enrichment. This
isolates reporting changes. Clean indexing and fresh package resolution may give different results.

| Check | Before these changes | Updated replay |
|---|---:|---:|
| Schema-valid CBOM documents | 11/12 | 12/12 |
| Schema-valid SBOM documents | 12/12 | 12/12 |
| Schema-valid combined documents | Unmeasured | 12/12 |
| Direct packages disconnected from the CycloneDX root | 6 | 0 |
| Third-party Maven components with only recorded dev inputs and no dev flag | 91 | 0 |
| Nearby vulnerable labels on 283 quantum-related reference rows | 125 | 125 |

The 6,663 package records include local modules. Five pac4j modules with only incoming
development edges are themselves build units and remain first-party. Marking a third-party
jar as development-only describes the recorded paths. Partial graphs can miss production paths.

Of 160 historical Prism claims with AI verdicts, 108/110 judged correct, 31/31 partial and
7/19 judged wrong still have the same name at the same repository, path and line. The previous
implementation retained 8/19 judged wrong. The updated scan drops a supported-algorithms list
in discovery metadata. Both missing correct names already disappeared before this change.
This checks retention. It supplies no new blind precision estimate.

## What the CBOM counts mean

Each row below uses the historical regular expression on the reference API and description.
It is a proxy for a quantum-related site. A strict hit accepts a recorded site other than
`not-asset` or `unclassified`, including forwarded calls, plus asset-linked operations.
A label hit additionally requires a nearby asset classified as quantum-vulnerable.
Nearby means the same repository and file within one line. Exact requires the same line.
Neither rule verifies a specific algorithm against a human judgment. A single observation
may satisfy more than one row. The rows cluster within projects.

| Run | Reference rows | Strict nearby | Strict exact | Vulnerable label nearby | Vulnerable label exact |
|---|---:|---:|---:|---:|---:|
| First candidate | 319 | 73 | 63 | 55 | 40 |
| Second candidate | 211 | 76 | 69 | 46 | 43 |
| Third candidate | 317 | 103 | 93 | 69 | 59 |
| Fourth Prism v2.12.0 | 283 | 162 | 160 | 106 | 103 |
| Fourth frozen candidate | 283 | 186 | 182 | 126 | 122 |
| Fourth updated replay | 283 | 185 | 178 | 125 | 118 |

The updated replay also has 394/483 nearby strict standard-API hits and 634/1,208
nearby strict hits across the full reference. The exact-line figures are 390 and 603.
These are historical references used during development.

### Comparing the fourth set with Bearer

For the same 283 rows, Prism v2.12.0 had a nearby vulnerable label for **106 (37.5%)**,
the frozen candidate for **126 (44.5%)**, and the updated replay for **125 (44.2%)**.
Bearer 2.1.3 with Cycode's PQC rules matched **73 (25.8%)**, with 64 exact-line
matches. The ratios to Bearer's 73 are 1.45, 1.73 and 1.71 respectively. Prism's
historical strict matches of 162 (57.2%) and 186 (65.7%) answer a broader question.

The [74 original Bearer findings](data/checks-2026-12-18/bearer.json) are preserved
as relative locations, rule IDs and titles with input hashes. One matched row in upspin
comes from a classical TLS groups rule. The TLS maximum-version rule in electerm matches
no quantum-related row. Counting only titles beginning with “Quantum-vulnerable”
gives 72 nearby matches. These tools cover different constructs. The comparison
measures proximity to rows selected by the same keyword rule, without judging whether
the two tools identified the same cryptographic operation.

### Recount the saved evidence

Run from the repository root with Python 3.11 or newer.

```sh
base=docs/research/sbom-cbom
checks=$base/data/checks-2026-12-18
python3 -B "$base/harness/test_measure.py"
python3 -B "$base/harness/measure.py" 1 --saved "$checks/set1.json"
python3 -B "$base/harness/measure.py" 2 --saved "$checks/set2.json"
python3 -B "$base/harness/measure.py" 3 --saved "$checks/set3.json"
python3 -B "$base/harness/measure.py" 4 --saved "$checks/v2.12.0.json"
python3 -B "$base/harness/measure.py" 4 --saved "$checks/set4.json"
python3 -B "$base/harness/measure.py" 4 --saved "$checks/fixed.json"
python3 -B "$base/harness/score_bearer.py"
python3 -B "$base/data/fourth-2026-12-17/prec-score.py"
```

The raw tool reports stay off the repository. Each saved file retains a bit for each
metric on each reference row in original order, plus input and reference SHA-256 digests.
They permit recounting and per-project analysis. Reclassifying assets requires the original
reports. Missing and malformed inputs are errors. The historical fourth-set `score.py`
requires all scanner outputs. Use `measure.py` for the compact candidate records.
To rebuild the two comparison inputs, set `OUT` to the original fourth-set output directory.

```sh
work=$(mktemp -d)
python3 -B "$base/harness/measure.py" 4 --raw "$OUT" --suffix .v2.12.0.sites --save "$work/v2.12.0.json"
python3 -B "$base/harness/score_bearer.py" --raw "$OUT" --save "$work/bearer.json"
cmp "$work/v2.12.0.json" "$checks/v2.12.0.json"
cmp "$work/bearer.json" "$checks/bearer.json"
```

To repeat the offline replay, set `CHECKOUTS` to the parent directory of the 12 previously
indexed checkouts named in the pins. The harness checks Git HEAD and requires compatible
indexes. Use unchanged trees. A matching commit alone cannot establish clean working files.

```sh
work=$(mktemp -d)
GOWORK=off go run "$base/harness/replay.go" "$base/data/fourth-2026-12-17/repos.txt" "$CHECKOUTS" "$work/out"
python3 -B "$base/harness/measure.py" 4 --raw "$work/out" --suffix '' --save "$work/rows.json"
python3 -B "$base/harness/check_replay.py" "$work/out"
(cd tools/bomschema && GOWORK=off go run . "$work"/out/*.cdx)
```

## Separate holdout

[The frozen reference](data/checks-2026-12-18/holdout.json) was prepared before the first
candidate scan. Its SHA-256 is `453d7b0d499cabdabbac68e01c04ec54ac52fcc46831fb34249870ec68acbbb5`.
The reference builders use the Python AST and `go mod edit -json` independently of Prism.
No reference row was edited after scoring.

* **15/15** explicit module-qualified Python calls matched file, line and API,
  counting asset and operation records. Nine files from the top two levels of the CPython
  3.15.0 standard library contained qualifying calls. The selector omits aliases, indirect
  calls and most wrappers. It cannot estimate general precision or quantum classification.
* **19/19** Go requirements across five independent manifest copies matched path and
  version, with zero extra records and zero directness errors. These five golang.org/x
  releases exercise manifest interpretation only. They share an ecosystem and do not
  measure actual installed trees or arbitrary builds.

The [per-module results](data/checks-2026-12-18/heldresults) use cached inputs. To reproduce,
use the listed Python version and Go modules already available in the local module cache.
Compare the reference before running the candidate.

```sh
work=$(mktemp -d)
python3 -B "$base/harness/holdout.py" "$work/cases"
cmp "$checks/holdout.json" "$work/cases/reference.json"
GOWORK=off go build -o "$work/prism" ./cmd/prism
python3 -B "$base/harness/holdout.py" "$work/cases" --candidate "$work/prism"
```

## SBOM comparison limits

The original 43-project package-level truth and paired scanner outputs were unavailable.
The saved aggregate counts can be checked. A corrected filtered resolve score, full license
coverage, the 41-case success matrix and timing distributions cannot be reconstructed from them.
The historical scores remain labelled with their original denominators.

For a new comparison use `BOM_WORK` with separate `corpus`, `truth`, `bin` and `out`
directories. Run only trusted builds. The generator can contact registries. Record exact tool
versions, image digests, commits, cache state and settings. `other-tools/totals2.py` records
missing reports and counts zero predictions consistently. `langtotals.py` counts missing edges
and direct flags even for an empty graph. `other-tools/resolvesplit.py` removes resolved-only
predictions before matching and requires all inputs. These policies differ from the historical
comparison. A complete rerun needs the individual inputs and tools.
