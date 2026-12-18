"""Check published pins' replay outputs for graph and claim regressions."""
from collections import Counter, defaultdict
import json
from pathlib import Path
import sys

DATA = Path(__file__).resolve().parents[1] / "data/fourth-2026-12-17"


def read(path):
    return json.loads(path.read_bytes())


def inspect(root):
    totals = Counter()
    names = set()
    for line in (DATA / "repos.txt").read_text().splitlines():
        repo = line.split()[0]
        sbom = read(root / (repo + ".sbom.json"))
        cdx = read(root / (repo + ".sbom.cdx"))
        cbom = read(root / (repo + ".cbom.cdx"))
        combined = read(root / (repo + ".crypto.cdx"))
        if not any(p["name"] == "prism:crypto:complete" for p in combined["metadata"]["properties"]):
            raise ValueError(f"{repo} lost crypto coverage")
        deps = {e["ref"]: e.get("dependsOn", []) for e in cdx["dependencies"]}
        seen = set()
        todo = [cdx["metadata"]["component"]["bom-ref"]]
        while todo:
            ref = todo.pop()
            if ref not in seen:
                seen.add(ref)
                todo.extend(deps.get(ref, []))
        incoming = defaultdict(set)
        for edge in sbom.get("edges", []):
            incoming[edge["to"]].add(edge.get("kind", ""))
        for c in sbom["components"]:
            if c.get("direct") and c["ref"] not in seen:
                raise ValueError(f"{repo}: direct package disconnected: {c['ref']}")
            if c["ecosystem"] == "maven" and incoming[c["ref"]] == {"dev"} and not c.get("dev"):
                totals["local units" if c.get("local") else "unmarked external"] += 1
        for component in cbom["components"]:
            for site in component.get("evidence", {}).get("occurrences", []):
                names.add((repo, site.get("location"), site.get("line"), component["name"]))
        totals["projects"] += 1
        totals["packages"] += len(sbom["components"])
    precision = DATA / "precision"
    key = read(precision / "prec-key.json")
    verdict = {v["id"]: v["verdict"] for f in precision.glob("verdicts*.json") for v in read(f)}
    claims = {c["id"]: c for f in precision.glob("batch*.json") for c in read(f)}
    if set(claims) != set(key) or set(verdict) != set(key):
        raise ValueError("incomplete judgments")
    for ident, claim in claims.items():
        if key[ident]["tool"] == "bearer":
            continue
        present = (claim["repo"], claim["file"], claim["line"], claim["claim"]["name"]) in names
        totals[verdict[ident] + (" retained" if present else " absent")] += 1
    print(json.dumps(totals, sort_keys=True, indent=2))
    if totals["unmarked external"]:
        raise ValueError("development-only external artifacts lack scope")


if __name__ == "__main__":
    inspect(Path(sys.argv[1]))
