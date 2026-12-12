import json, sys, collections
N = "/private/tmp/claude-501/s/105085785202/scratchpad"; S = "/private/tmp/claude-501/s/313679434905/scratchpad"
sys.path.insert(0, N + "/h")
from compare import load_tool, is_local, purl_key, walk
from truth import canon
from classify import FIX
tot = collections.Counter(); per = collections.defaultdict(collections.Counter)
for l in open(N + "/h/corpora.txt"):
    n = l.split()[0]
    tr = json.load(open(f"{S}/truth/{n}.json"))
    tp_all = {canon(k): v for k, v in tr["packages"].items() if not is_local(k)}
    tn = {k.rsplit("@", 1)[0] for k in tp_all}
    d = {t: load_tool(n, t, set(tr["ecosystems"]), set(tr["self"]), tn) for t in ("prism", "syft", "trivy", "cdxgen", "prismr")}
    if any(v is None for v in d.values()): continue
    fx = {k for k, v in tp_all.items() if all(FIX.search(s) for s in v)}
    tp = set(tp_all) - fx
    ev = {}
    for c in walk(json.load(open(f"{N}/out/{n}.prismr.json")).get("components")):
        k = purl_key(c.get("purl"))
        if k and k[1]:
            ev.setdefault(k[1], set()).update(p["value"] for p in c.get("properties", []) if p["name"] == "prism:evidence")
    mine = set(d["prismr"]["pk"]) - fx
    for k in mine - tp:
        c = "resolved" if ev.get(k) == {"resolved"} else "other"
        tot["extra_" + c] += 1; per[n]["extra_" + c] += 1
    for k in tp - mine: per[n]["miss"] += 1
    tot["tp"] += len(mine & tp)
print(dict(tot))
print("precision leaving out resolved-only extras:", round(100 * tot["tp"] / (tot["tp"] + tot["extra_other"]), 1))
for n, c in per.items(): print(f"  {n:16}", dict(c))
