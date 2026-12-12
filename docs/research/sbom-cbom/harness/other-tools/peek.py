import json,sys,collections
N="/private/tmp/claude-501/s/105085785202/scratchpad"
tool=sys.argv[1]
for n in sys.argv[2:]:
    r=json.load(open(f"{N}/cmp/{n}.json"))
    miss=[x for x in r["rows"] if x["truth"] and tool in x["lacks"]]
    extra=[x for x in r["rows"] if not x["truth"] and tool in x["has"]]
    print(f"== {n} miss {len(miss)} extra {len(extra)}")
    for x in miss[:3]: print("  -",x["key"],"truth src",x["truth"][:1],"tool vers",x["tool_versions"].get(tool))
    for x in extra[:3]: print("  +",x["key"],"src",x["src"].get(tool,[])[:2],"truth vers",x["truth_versions"][:3])
