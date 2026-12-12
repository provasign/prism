import json, re, sys, collections
N = "/private/tmp/claude-501/s/105085785202/scratchpad"; S = "/private/tmp/claude-501/s/313679434905/scratchpad"
sys.path.insert(0, N + "/h")
from compare import load_tool, is_local
from truth import canon
from classify import FIX
TOOLS = ["prism", "syft", "trivy", "cdxgen", "osv", "sbomtool", "github"]
same = {l.split()[0] for l in open(N + "/h/drift.txt") if " same " in l}
eco_t = collections.defaultdict(lambda: collections.defaultdict(lambda: [0, 0, 0]))
sub = collections.defaultdict(lambda: [0, 0, 0]); subn = []
cause = {t: collections.Counter() for t in TOOLS}
RANGE = re.compile(r"[\^~<>=*\[\] ,|]|^$|x$")
for l in open(N + "/h/corpora.txt"):
    n = l.split()[0]
    tr = json.load(open(f"{S}/truth/{n}.json"))
    tp_all = {canon(k): v for k, v in tr["packages"].items() if not is_local(k)}
    tnames = {k.rsplit("@", 1)[0] for k in tp_all}
    data = {t: load_tool(n, t, set(tr["ecosystems"]), set(tr["self"]), tnames) for t in TOOLS}
    if any(data[t] is None for t in TOOLS[:4]): continue
    fx = {k for k, v in tp_all.items() if all(FIX.search(s) for s in v)}
    tp = set(tp_all) - fx
    if n in same: subn.append(n)
    for t in TOOLS:
        mine = set((data[t] or {"pk": {}})["pk"]) - fx
        mnames = {k.rsplit("@", 1)[0] for k in mine}
        for k in tp:
            e = k.split(":")[0]
            eco_t[e][t][0 if k in mine else 1] += 1
        for k in mine - tp: eco_t[k.split(":")[0]][t][2] += 1
        if n in same:
            a = sub[t]; a[0] += len(mine & tp); a[1] += len(tp - mine); a[2] += len(mine - tp)
        if t in ("osv", "sbomtool", "github"):
            eco_found = {k.split(":")[0] for k in mine}
            for k in tp - mine:
                nm, e = k.rsplit("@", 1)[0], k.split(":")[0]
                if data[t] is None: c = "miss: tool found no package source"
                elif e not in eco_found: c = "miss: ecosystem not read in this repo"
                elif nm in mnames: c = "miss: listed at another version"
                else: c = "miss: package absent"
                cause[t][c] += 1
            for k in mine - tp:
                nm, v = k.rsplit("@", 1)
                if RANGE.search(v): c = "extra: range or bracket, not a version"
                elif nm in tnames: c = "extra: another version of a true package"
                else: c = "extra: package the lockfiles do not hold"
                cause[t][c] += 1
f = lambda a: f"{100*a[0]/(a[0]+a[1]):5.1f} / {100*a[0]/(a[0]+a[2]) if a[0]+a[2] else 0:5.1f}  ({a[0]}/{a[0]+a[1]}, +{a[2]})"
print("same-commit subset:", len(subn), "repos:", " ".join(sorted(subn)))
for t in TOOLS: print(f"  {t:9}", f(sub[t]))
print("\nper ecosystem, project scope: recall / precision")
for e in sorted(eco_t):
    print(f"  {e:9} truth {sum(eco_t[e]['prism'][:2]):5}", *(f"{t}={100*eco_t[e][t][0]/max(1,sum(eco_t[e][t][:2])):.0f}%" for t in TOOLS))
print()
for t in ("osv", "sbomtool", "github"):
    print(t); [print(f"  {v:6}  {c}") for c, v in sorted(cause[t].items())]
