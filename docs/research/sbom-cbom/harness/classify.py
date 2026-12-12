"""Group each tool's misses and extras per corpus into categories, with examples, for adjudication."""
import json, os, re, sys
from collections import defaultdict

S = "/private/tmp/claude-501/s/313679434905/scratchpad"
FIX = re.compile(r"(^|/)(fixtures?|__fixtures__|tests?|testdata|test-data|examples?|e2e|playground|sandbox|samples?|benchmarks?|docs?|website)(/|$)", re.I)


def cat_miss(row, tool):
    srcs = row["truth"] or []
    if srcs and all(s.startswith(".") or "/." in s for s in srcs):
        return "miss:hidden-dir"
    if srcs and all(FIX.search(s) for s in srcs):
        return "miss:fixture-or-example-lock"
    if any(v for v in row["tool_versions"].get(tool, [])):
        return "miss:other-version"
    if srcs and all(s.startswith(".") or "/." in s for s in srcs):
        return "miss:hidden-dir"
    return "miss:plain"


def cat_extra(row, tool):
    k = row["key"]
    name, ver = k.rsplit("@", 1)
    bare = name.split(":", 1)[1]
    if not ver or bare in ("*", "") or "/" in bare and bare.startswith("."):
        return "extra:malformed"
    if bare.startswith(".") or bare.startswith("../"):
        return "extra:malformed"
    if row["truth_versions"]:
        return "extra:other-version"
    return "extra:not-in-truth"


if __name__ == "__main__":
    names = sys.argv[1:] or sorted(f[:-5] for f in os.listdir(S + "/cmp") if f.endswith(".json") and f not in ("summary.json", "classified.json", "cbom.json"))
    out = {}
    for n in names:
        r = json.load(open(f"{S}/cmp/{n}.json"))
        per = defaultdict(lambda: defaultdict(list))
        for row in r["rows"]:
            for t in row["lacks"]:
                if row["truth"]:
                    per[t][cat_miss(row, t)].append(row["key"])
            for t in row["has"]:
                if not row["truth"]:
                    per[t][cat_extra(row, t)].append(row["key"])
        out[n] = {t: {c: v for c, v in d.items()} for t, d in per.items()}
        for t in ("prism", "syft", "trivy", "cdxgen"):
            if t in per:
                print(f"{n:17}{t:7} " + "  ".join(f"{c}={len(v)}" for c, v in sorted(per[t].items())))
    json.dump(out, open(f"{S}/cmp/classified.json", "w"), indent=1)
