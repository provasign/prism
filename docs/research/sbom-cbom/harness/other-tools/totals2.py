import json, re, sys, collections
S = "/private/tmp/claude-501/s/313679434905/scratchpad"
N = "/private/tmp/claude-501/s/105085785202/scratchpad"
sys.path.insert(0, N + "/h")
from compare import load_tool, is_local
from truth import canon
from classify import FIX
TOOLS = ["prism", "syft", "trivy", "cdxgen", "osv", "sbomtool", "github", "prismr", "prismrf"]
ECO = {}
out = collections.defaultdict(lambda: collections.defaultdict(lambda: [0, 0, 0]))
per = []
for l in open(S + "/h/corpora.txt"):
    n = l.split()[0]
    tr = json.load(open(f"{S}/truth/{n}.json"))
    tr["packages"] = {canon(k): v for k, v in tr["packages"].items()}
    tr["edges"] = [[canon(a), canon(b)] for a, b in tr["edges"]]
    tr["direct"] = [canon(k) for k in tr["direct"]]
    tp_all = {k: v for k, v in tr["packages"].items() if not is_local(k)}
    tnames = {k.rsplit("@", 1)[0] for k in tp_all}
    data = {t: load_tool(n, t, set(tr["ecosystems"]), set(tr["self"]), tnames) for t in TOOLS}
    if any(data[t] is None for t in ("prism", "syft", "trivy", "cdxgen")):
        continue
    for t in TOOLS:
        if data[t] is None:  # the tool ran and found no package source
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
        print(f"  {t:7} TP {tp:6} FN {fn:5} FP {fp:5}  recall {100*tp/(tp+fn):5.1f}  precision {100*tp/(tp+fp):5.1f}")
json.dump({"totals": {s: {t: v for t, v in d.items()} for s, d in out.items()}, "per": per}, open(N + "/cmp/totals.json", "w"), indent=1)
