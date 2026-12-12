import json, sys, collections
N = "/private/tmp/claude-501/s/105085785202/scratchpad"; S = "/private/tmp/claude-501/s/313679434905/scratchpad"
sys.path.insert(0, N + "/h")
from compare import load_tool, is_local
from truth import canon
from classify import FIX
A = collections.Counter(); B = collections.Counter(); ex = collections.defaultdict(list)
for l in open(N + "/h/corpora.txt"):
    n = l.split()[0]
    tr = json.load(open(f"{S}/truth/{n}.json"))
    tp_all = {canon(k): v for k, v in tr["packages"].items() if not is_local(k)}
    tn = {k.rsplit("@", 1)[0] for k in tp_all}
    d = {t: load_tool(n, t, set(tr["ecosystems"]), set(tr["self"]), tn) for t in ("prism", "cdxgen", "trivy", "syft")}
    if any(v is None for v in d.values()): continue
    fx = {k for k, v in tp_all.items() if all(FIX.search(s) for s in v)}
    tp = set(tp_all) - fx
    p, c = set(d["prism"]["pk"]) & tp, set(d["cdxgen"]["pk"]) & tp
    for k in c - p:
        A[n] += 1; ex[n].append((k, tp_all[k][:1]))
    for k in p - c: B[n] += 1
    miss_both = tp - p - c
    if miss_both: B["(both miss) " + n] += 0; A["(both miss) " + n] += len(miss_both)
print("cdxgen finds, prism misses:")
for n, v in A.most_common():
    if n.startswith("(both"): continue
    print(f"  {n:16} {v:4}   e.g. {ex[n][0]}")
print("prism finds, cdxgen misses:")
for n, v in B.most_common():
    if v: print(f"  {n:16} {v:4}")
print("both miss:", {n[12:]: v for n, v in A.items() if n.startswith("(both")})
