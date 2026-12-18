"""Per-language totals for every tool against the ground truth.

For each corpus, every package key is split by ecosystem
(the key prefix). Scope "project" leaves out packages found only in fixture/example/test-data
lockfiles (classify.FIX), for the truth and for each tool alike; "all" counts everything.
Edges and direct dependencies are counted by the ecosystem of their source/target package.
Writes cmp/langtotals.json and prints tables.
"""
import json, collections
from pathlib import Path
from compare import S, load_tool, is_local
from truth import read_truth
from classify import FIX  # noqa: E402

TOOLS = ["prism", "syft", "trivy", "cdxgen"]
LANG = {"go": "Go", "maven": "Java/Kotlin", "npm": "JavaScript/TypeScript", "pypi": "Python", "cargo": "Rust",
        "composer": "PHP", "nuget": "C#", "swift": "Swift", "conan": "C/C++", "vcpkg": "C/C++"}


def eco(k):
    return k.split(":", 1)[0]


z = lambda: [0, 0, 0]
pk = collections.defaultdict(lambda: collections.defaultdict(lambda: collections.defaultdict(z)))  # scope lang tool
ed = collections.defaultdict(lambda: collections.defaultdict(z))     # lang tool: edge tp fn fp (project)
di = collections.defaultdict(lambda: collections.defaultdict(z))     # lang tool: direct tp fn fp (project)
lic = collections.defaultdict(lambda: collections.defaultdict(lambda: [0, 0]))  # lang tool: licensed, found
repos = collections.defaultdict(set)
missing = {}
for l in Path(__file__).with_name("corpora.txt").read_text().splitlines():
    n = l.split()[0]
    tr = read_truth(n)
    tp_all = {k: v for k, v in tr["packages"].items() if not is_local(k)}
    tnames = {k.rsplit("@", 1)[0] for k in tp_all}
    data = {t: load_tool(n, t, set(tr["ecosystems"]), set(tr["self"]), tnames) for t in TOOLS}
    if any(d is None or "pk" not in d for d in data.values()):
        missing[n] = [t for t in TOOLS if data[t] is None]
        for t in TOOLS:
            if data[t] is None:
                data[t] = {"pk": {}, "edges": set(), "direct": set()}
    fixture_only = {k for k, v in tp_all.items() if all(FIX.search(s) for s in v)}
    for k in tp_all:
        repos[LANG.get(eco(k), eco(k))].add(n)
    te = {tuple(e) for e in tr["edges"]}
    td = set(tr["direct"])
    for scope in ("all", "project"):
        truth = set(tp_all) - (fixture_only if scope == "project" else set())
        for t, d in data.items():
            mine = set(d["pk"])
            if scope == "project":
                mine -= fixture_only
            for k in mine | truth:
                a = pk[scope][LANG.get(eco(k), eco(k))][t]
                if k in mine and k in truth:
                    a[0] += 1
                elif k in truth:
                    a[1] += 1
                else:
                    a[2] += 1
            if scope == "project":
                for k in mine & truth:
                    L = LANG.get(eco(k), eco(k))
                    lic[L][t][1] += 1
                    if d["pk"][k]["lic"]:
                        lic[L][t][0] += 1
    proj = set(tp_all) - fixture_only
    tep = {e for e in te if e[0] in proj and e[1] in proj}
    tdp = td & proj
    for t, d in data.items():
        # A valid report with no edges misses every reference edge.
        if d["edges"] or tep:
            me = {e for e in d["edges"] if e[0] not in fixture_only and e[1] not in fixture_only}
            for e in me | tep:
                a = ed[LANG.get(eco(e[0]), eco(e[0]))][t]
                if e in me and e in tep:
                    a[0] += 1
                elif e in tep:
                    a[1] += 1
                else:
                    a[2] += 1
        if d["direct"] or tdp:
            md = d["direct"] - fixture_only
            for k in md | tdp:
                if k not in proj and k not in d["pk"]:
                    continue
                a = di[LANG.get(eco(k), eco(k))][t]
                if k in md and k in tdp:
                    a[0] += 1
                elif k in tdp:
                    a[1] += 1
                else:
                    a[2] += 1


def pct(a, b):
    return None if not b else round(100 * a / b, 1)


out = {"missing": missing, "repos": {k: sorted(v) for k, v in repos.items()}, "packages": {}, "edges": {}, "direct": {}, "licensed": {}}
for scope in ("project", "all"):
    out["packages"][scope] = {}
    print(f"\n== packages, scope {scope} (recall / precision; TP FN FP)")
    for L in sorted(pk[scope]):
        out["packages"][scope][L] = {}
        row = []
        for t in TOOLS:
            tp, fn, fp = pk[scope][L][t]
            out["packages"][scope][L][t] = {"tp": tp, "fn": fn, "fp": fp, "recall": pct(tp, tp + fn), "precision": pct(tp, tp + fp)}
            row.append(f"{t} {pct(tp, tp+fn)}/{pct(tp, tp+fp)} ({tp} {fn} {fp})")
        print(f"{L:22} repos {len(repos[L]):2}  " + " | ".join(row))
for name, src in (("edges", ed), ("direct", di)):
    print(f"\n== {name} (project scope; recall / precision)")
    for L in sorted(src):
        out[name][L] = {}
        row = []
        for t in TOOLS:
            tp, fn, fp = src[L][t]
            out[name][L][t] = {"tp": tp, "fn": fn, "fp": fp, "recall": pct(tp, tp + fn), "precision": pct(tp, tp + fp)}
            row.append(f"{t} {pct(tp, tp+fn)}/{pct(tp, tp+fp)}")
        print(f"{L:22} " + " | ".join(row))
print("\n== licensed share of correctly found packages (project scope)")
for L in sorted(lic):
    out["licensed"][L] = {t: pct(*lic[L][t]) for t in TOOLS}
    print(f"{L:22} " + " | ".join(f"{t} {pct(*lic[L][t])}" for t in TOOLS))
print("\nmissing output counted as zero predictions:", missing)
Path(S, "cmp").mkdir(exist_ok=True)
Path(S, "cmp/langtotals.json").write_text(json.dumps(out, indent=1) + "\n")
