import json,sys,collections
S="/private/tmp/claude-501/s/313679434905/scratchpad"
n=sys.argv[1]; lim=int(sys.argv[2]) if len(sys.argv)>2 else 40
r=json.load(open(f"{S}/cmp/{n}.json"))
pat=collections.Counter()
for x in r["rows"]:
    pat[(("T" if x["truth"] else "-"),tuple(x["has"]))]+=1
for p,c in pat.most_common(): print(c,p)
for x in r["rows"][:lim]:
    print(x["key"], "T" if x["truth"] else "-", "has:",",".join(x["has"]), "tv:",x["truth_versions"][:3], "tool:",{t:v[:3] for t,v in x["tool_versions"].items() if v and t not in x["has"]}, x["src"] if not x["truth"] else x["truth"][:2])
