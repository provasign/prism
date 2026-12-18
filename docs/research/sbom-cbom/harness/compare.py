"""Compare every tool's CycloneDX SBOM with the ground truth, package by package.

Writes cmp/<corpus>.json (per-key presence, versions, licenses, sources) and cmp/summary.json, and
prints a table. Keys are "<eco>:<name>@<version>" normalized the same way truth.py does.
"""
import json, os, re, sys
from collections import defaultdict
from urllib.parse import unquote

S = os.environ.get("BOM_WORK", "/private/tmp/claude-501/s/313679434905/scratchpad")
from truth import norm, corpora, read_truth  # noqa: E402

TYPE = {"golang": "go", "maven": "maven", "npm": "npm", "cargo": "cargo", "composer": "composer", "pypi": "pypi",
        "nuget": "nuget", "swift": "swift", "conan": "conan", "vcpkg": "vcpkg"}
TOOLS = ["prism", "syft", "trivy", "cdxgen"]


def purl_key(p):
    if not p or not p.startswith("pkg:"):
        return None
    q = p[4:].split("#")[0]
    p, _, qs = q.partition("?")
    t, _, rest = p.partition("/")
    if t == "generic" and "microsoft/vcpkg" in qs:
        t = "vcpkg"
    eco = TYPE.get(t)
    if not eco:
        return ("other:" + t, None)
    rest, _, ver = rest.rpartition("@") if "@" in rest else (rest, "", "")
    return eco, norm(eco, unquote(rest), unquote(ver))


def is_local(key):
    """A workspace, directory or link package: first-party code, scored apart."""
    name, ver = key.rsplit("@", 1)
    bare = name.split(":", 1)[1]
    return (not ver and not key.startswith("vcpkg:")) or ver.startswith(("file:", "link:", "workspace:", "portal:")) or ver == "0.0.0-use.local" or bare.startswith((".", "/"))


def walk(cs):
    for c in cs or []:
        yield c
        yield from walk(c.get("components"))


def lic_of(c):
    out = []
    for l in c.get("licenses") or []:
        if "expression" in l:
            out.append(l["expression"])
        else:
            x = l.get("license") or {}
            out.append(x.get("id") or x.get("name") or x.get("url") or "?")
    return sorted(set(out))


def where(c):
    """The file a tool says a component came from."""
    out = []
    for p in c.get("properties") or []:
        n = p.get("name", "")
        if n in ("prism:source", "aquasecurity:trivy:FilePath") or re.match(r"syft:location:\d+:path", n):
            out.append(p["value"])
    for o in ((c.get("evidence") or {}).get("occurrences") or []):
        if o.get("location"):
            out.append(o["location"])
    for i in ((c.get("evidence") or {}).get("identity") or []) if isinstance((c.get("evidence") or {}).get("identity"), list) else []:
        for m in i.get("methods") or []:
            if m.get("value"):
                out.append(m["value"])
    return sorted(set(out))[:4]


def load_tool(n, tool, ecos, selfn, truth_names):
    f = f"{S}/out/{n}.{tool}.json"
    # A failed rerun can leave the previous output in place.
    timing = f"{S}/out/{n}.{tool}.time"
    if os.path.isfile(timing):
        with open(timing) as stream:
            rc = re.search(r"\brc=(\d+)", stream.read())
        if rc and int(rc[1]) != 0:
            return None
    try:
        with open(f) as stream:
            doc = json.load(stream)
    except FileNotFoundError:
        return None
    converted = tool in {"github", "sbomtool"} and "components" in doc and "dependencies" in doc
    if doc.get("bomFormat") != "CycloneDX" and not converted:
        raise ValueError(f"{f} is not a supported package report")
    pk, other, ref2key = {}, defaultdict(int), {}
    for c in walk(doc.get("components")):
        k = purl_key(c.get("purl"))
        if not k:
            continue
        eco, key = k
        if key is None:
            other[eco] += 1
            continue
        if eco not in ecos:
            other["eco:" + eco] += 1
            continue
        name = key.rsplit("@", 1)[0]
        if is_local(key):
            other["local"] += 1
            continue
        if name in selfn and name not in truth_names:
            ref2key[c.get("bom-ref")] = None
            continue  # the project's own module
        ref2key[c.get("bom-ref")] = key
        e = pk.setdefault(key, {"lic": set(), "src": set(), "n": 0})
        e["lic"].update(lic_of(c))
        e["src"].update(where(c))
        e["n"] += 1
    edges, direct = set(), set()
    for d in doc.get("dependencies") or []:
        fk = ref2key.get(d.get("ref"), "ROOT")
        for to in d.get("dependsOn") or []:
            tk = ref2key.get(to)
            if not tk:
                continue
            if fk and fk != "ROOT":
                edges.add((fk, tk))
            else:
                direct.add(tk)
    return {"pk": pk, "other": dict(other), "edges": edges, "direct": direct}


def pct(a, b):
    return round(100 * a / b, 1) if b else None


def compare(n):
    tr = read_truth(n)
    tp = {k: v for k, v in tr["packages"].items() if not is_local(k)}
    ecos = set(tr["ecosystems"])
    tnames = {k.rsplit("@", 1)[0] for k in tp}
    selfn = set(tr["self"])
    res = {"corpus": n, "ecosystems": sorted(ecos), "truth": len(tp), "tools": {}, "rows": []}
    data = {t: load_tool(n, t, ecos, selfn, tnames) for t in TOOLS}
    te = {tuple(x) for x in tr["edges"]}
    td = set(tr["direct"])
    for t, d in data.items():
        if d is None:
            res["tools"][t] = {"error": "no SBOM"}
            continue
        mine = set(d["pk"])
        names = {k.rsplit("@", 1)[0] for k in mine}
        wrongver = sorted((tnames & names) - {k.rsplit("@", 1)[0] for k in (mine & set(tp))})
        res["tools"][t] = {
            "found": len(mine), "tp": len(mine & set(tp)), "fn": len(set(tp) - mine), "fp": len(mine - set(tp)),
            "recall": pct(len(mine & set(tp)), len(tp)), "precision": pct(len(mine & set(tp)), len(mine)),
            "name_wrong_version": len(wrongver),
            "direct_recall": pct(len(d["direct"] & td), len(td)),
            "edges": len(d["edges"]), "edge_recall": pct(len(d["edges"] & te), len(te)),
            "edge_precision": pct(len(d["edges"] & te), len(d["edges"])) if d["edges"] else None,
            "licensed": pct(sum(1 for v in d["pk"].values() if v["lic"]), len(mine)),
            "other": d["other"],
        }
    keys = set(tp)
    for d in data.values():
        if d:
            keys |= set(d["pk"])
    present = [t for t in TOOLS if data[t] is not None]
    for k in sorted(keys):
        has = {t: k in data[t]["pk"] for t in present}
        if k in tp and all(has.values()):
            continue
        row = {"key": k, "truth": tp.get(k), "has": [t for t in present if has[t]],
               "lacks": [t for t in present if not has[t]]}
        name = k.rsplit("@", 1)[0]
        row["truth_versions"] = sorted(x.rsplit("@", 1)[1] for x in tp if x.rsplit("@", 1)[0] == name)
        row["tool_versions"] = {t: sorted(x.rsplit("@", 1)[1] for x in data[t]["pk"] if x.rsplit("@", 1)[0] == name) for t in present}
        row["src"] = {t: sorted(data[t]["pk"][k]["src"]) for t in present if has[t]}
        res["rows"].append(row)
    lic = []
    for k in sorted(set(tp)):
        ls = {t: sorted(data[t]["pk"][k]["lic"]) for t in present if k in data[t]["pk"]}
        if len({tuple(v) for v in ls.values()}) > 1:
            lic.append({"key": k, "licenses": ls})
    res["license_rows"] = lic
    res["notes"] = tr.get("notes")
    return res


if __name__ == "__main__":
    os.makedirs(S + "/cmp", exist_ok=True)
    names = sys.argv[1:] or [n for n in corpora() if os.path.exists(f"{S}/truth/{n}.json")]
    summ = []
    print(f"{'corpus':17}{'tool':7}{'truth':>6}{'found':>6}{'R%':>7}{'P%':>7}{'badV':>5}{'dirR':>7}{'edgR':>7}{'edgP':>7}{'lic%':>6}")
    for n in names:
        r = compare(n)
        json.dump(r, open(f"{S}/cmp/{n}.json", "w"), indent=1, default=list)
        for t, x in r["tools"].items():
            summ.append({"corpus": n, "tool": t, "truth": r["truth"], **x})
            if "error" in x:
                print(f"{n:17}{t:7} {x['error']}")
                continue
            f = lambda v: "-" if v is None else v
            print(f"{n:17}{t:7}{r['truth']:>6}{x['found']:>6}{f(x['recall']):>7}{f(x['precision']):>7}{x['name_wrong_version']:>5}"
                  f"{f(x['direct_recall']):>7}{f(x['edge_recall']):>7}{f(x['edge_precision']):>7}{f(x['licensed']):>6}")
    json.dump(summ, open(f"{S}/cmp/summary.json", "w"), indent=1)
