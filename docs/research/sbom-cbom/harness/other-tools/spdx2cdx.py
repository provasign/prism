"""Turn an SPDX 2.x JSON SBOM into the minimal CycloneDX shape compare.py reads (purl, licenses, dependencies)."""
import json, sys
src, dst = sys.argv[1], sys.argv[2]
d = json.load(open(src))
d = d.get("sbom", d)
comps, ids = [], set()
for p in d.get("packages") or []:
    purl = next((r["referenceLocator"] for r in p.get("externalRefs") or [] if r.get("referenceType") == "purl"), None)
    if not purl:
        continue
    lic = [x for x in (p.get("licenseDeclared"), p.get("licenseConcluded")) if x and x not in ("NOASSERTION", "NONE")]
    comps.append({"bom-ref": p["SPDXID"], "purl": purl, "licenses": [{"expression": lic[0]}] if lic else []})
    ids.add(p["SPDXID"])
root = {r["relatedSpdxElement"] for r in d.get("relationships") or [] if r.get("relationshipType") == "DESCRIBES"}
deps = {}
for r in d.get("relationships") or []:
    if r.get("relationshipType") == "DEPENDS_ON":
        a = r["spdxElementId"]
        deps.setdefault("ROOT" if a in root or a not in ids else a, []).append(r["relatedSpdxElement"])
json.dump({"components": comps, "dependencies": [{"ref": k, "dependsOn": v} for k, v in deps.items()]}, open(dst, "w"))
