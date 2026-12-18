import json, sys, collections
from pathlib import Path
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from compare import S, load_tool, is_local, pct
from truth import corpora, read_truth
from classify import FIX
TOOLS = ["prism", "syft", "trivy", "cdxgen", "osv", "sbomtool", "github", "prismr", "prismrf"]
missing = {}
out = collections.defaultdict(lambda: collections.defaultdict(lambda: [0, 0, 0]))
per = []
for n in corpora():
    tr = read_truth(n)
    tp_all = {k: v for k, v in tr["packages"].items() if not is_local(k)}
    tnames = {k.rsplit("@", 1)[0] for k in tp_all}
    data = {t: load_tool(n, t, set(tr["ecosystems"]), set(tr["self"]), tnames) for t in TOOLS}
    missing[n] = [t for t in TOOLS if data[t] is None]
    for t in TOOLS:
        if data[t] is None:  # same failure policy for every scanner
            data[t] = {"pk": {}, "other": {}, "edges": set(), "direct": set()}
    fixture_only = {k for k, v in tp_all.items() if all(FIX.search(s) for s in v)}
    for scope in ("all", "project"):
        tp = set(tp_all) - (fixture_only if scope == "project" else set())
        row = {"corpus": n, "scope": scope, "truth": len(tp)}
        for t, d in data.items():
            mine = set(d["pk"])
            if scope == "project":  # a tool's extra from a fixture lock is not counted against it either
                mine = mine - fixture_only
            a = out[scope][t]
            a[0] += len(mine & tp); a[1] += len(tp - mine); a[2] += len(mine - tp)
            row[t] = (len(mine & tp), len(tp - mine), len(mine - tp))
        per.append(row)
for scope, d in out.items():
    print(scope)
    for t, (tp, fn, fp) in d.items():
        print(f"  {t:7} TP {tp:6} FN {fn:5} FP {fp:5}  recall {pct(tp, tp+fn)}  precision {pct(tp, tp+fp)}")
print("Missing reports counted as zero predictions:", missing)
Path(S, "cmp").mkdir(exist_ok=True)
Path(S, "cmp/totals.json").write_text(json.dumps({"totals": out, "per": per, "missing": missing}, indent=1) + "\n")
