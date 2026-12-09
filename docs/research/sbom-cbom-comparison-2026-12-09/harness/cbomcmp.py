"""CBOM comparison: names and source sites per tool, aligned by file and line."""
import json, os, re, glob, sys
from collections import defaultdict

S = "/private/tmp/claude-501/s/313679434905/scratchpad"
C = S + "/cbom"
ALIAS = {"PRNG": "RNG", "SECURERANDOM": "RNG", "DRBG": "RNG", "CSPRNG": "RNG", "SYSTEM CSPRNG": "RNG", "CRYPTO/RAND": "RNG",
         "SHA1": "SHA-1", "SHA256": "SHA-256", "SHA384": "SHA-384", "SHA512": "SHA-512", "SHA224": "SHA-224",
         "HMACSHA256": "HMAC-SHA-256", "HMACSHA1": "HMAC-SHA-1", "HMACMD5": "HMAC-MD5", "HMACSHA512": "HMAC-SHA-512",
         "HMACSHA384": "HMAC-SHA-384"}


def canon(n):
    n = n.upper().replace("_", "-").strip()
    return ALIAS.get(n, ALIAS.get(n.replace("-", ""), n))


def walk(cs):
    for c in cs or []:
        yield c
        yield from walk(c.get("components"))


def load(n, tool):
    p = {"prism": f"{C}/{n}.prism.json", "cdxgen": f"{C}/{n}.cdxgen.json"}.get(tool)
    if tool == "cbomkit":
        fs = glob.glob(f"{C}/{n}.cbomkit/*.json")
        p = fs[0] if fs else None
    try:
        return json.load(open(p))
    except Exception:
        return None


def assets(doc, tool):
    """[(assetType, canonical name, file, line)] — one per occurrence (or one with no site)."""
    out = []
    for c in walk(doc.get("components")):
        if c.get("type") != "cryptographic-asset":
            continue
        cp = c.get("cryptoProperties") or {}
        at = cp.get("assetType", "?")
        name = canon(c.get("name") or "")
        occ = (c.get("evidence") or {}).get("occurrences") or []
        # cdxgen puts JavaScript locations in properties ("file:line:col").
        for pr in c.get("properties") or []:
            if pr.get("name") == "cdx:crypto:sourceLocation":
                f, ln, _ = pr["value"].rsplit(":", 2)
                occ.append({"location": f, "line": int(ln)})
        if not occ:
            out.append((at, name, None, None))
        for o in occ:
            loc = o.get("location") or ""
            if tool == "cbomkit" and loc.startswith("src/"):
                loc = loc[4:]  # the action's workspace mount
            out.append((at, name, loc, o.get("line")))
    return out


def compare(n):
    res = {"corpus": n, "tools": {}}
    data = {}
    for t in ("prism", "cbomkit", "cdxgen"):
        d = load(n, t)
        if d is None:
            res["tools"][t] = None
            continue
        a = assets(d, t)
        data[t] = a
        names = defaultdict(int)
        types = defaultdict(int)
        for at, nm, f, l in a:
            types[at] += 1
            if at == "algorithm":
                names[nm] += 1
        res["tools"][t] = {"names": dict(names), "types": dict(types), "sites": len({(f, l) for _, _, f, l in a if f})}
    # site alignment prism vs cbomkit (algorithms), same file, line within 3
    if "prism" in data and "cbomkit" in data:
        P = defaultdict(set)
        for at, nm, f, l in data["prism"]:
            if f and at == "algorithm":
                P[(f, l)].add(nm)
        K = defaultdict(set)
        for at, nm, f, l in data["cbomkit"]:
            if f and at == "algorithm":
                K[(f, l)].add(nm)
        both, konly, ponly = [], [], []
        used = set()
        for (f, l), kn in sorted(K.items(), key=lambda x: (x[0][0], x[0][1] or 0)):
            m = [(pf, pl) for (pf, pl) in P if pf == f and pl is not None and l is not None and abs(pl - l) <= 3]
            if m:
                pn = set().union(*[P[x] for x in m])
                used.update(m)
                both.append({"file": f, "line": l, "cbomkit": sorted(kn), "prism": sorted(pn), "same": bool(kn & pn)})
            else:
                konly.append({"file": f, "line": l, "cbomkit": sorted(kn)})
        for (f, l), pn in sorted(P.items(), key=lambda x: (x[0][0], x[0][1] or 0)):
            if (f, l) not in used:
                ponly.append({"file": f, "line": l, "prism": sorted(pn)})
        res["align"] = {"both": both, "cbomkit_only": konly, "prism_only": ponly}
    return res


if __name__ == "__main__":
    names = sys.argv[1:] or [l.split()[0] for l in open(S + "/h/cbom-corpora.txt") if l.strip()]
    out = {}
    for n in names:
        r = compare(n)
        out[n] = r
        print(f"== {n}")
        for t, x in r["tools"].items():
            if x is None:
                print(f"  {t:8} no output")
                continue
            print(f"  {t:8} algorithms {len(x['names']):3} sites {x['sites']:4} assets {x['types']}")
        allnames = sorted(set().union(*[set(x["names"]) for x in r["tools"].values() if x]))
        for a in allnames:
            who = [t for t, x in r["tools"].items() if x and a in x["names"]]
            if len(who) < sum(1 for x in r["tools"].values() if x and x["names"]):
                print(f"     {a:30} only: {', '.join(who)}")
        if "align" in r:
            al = r["align"]
            diff = [b for b in al["both"] if not b["same"]]
            print(f"  sites: both {len(al['both'])} (name differs {len(diff)}), cbomkit-only {len(al['cbomkit_only'])}, prism-only {len(al['prism_only'])}")
    json.dump(out, open(S + "/cmp/cbom.json", "w"), indent=1)
