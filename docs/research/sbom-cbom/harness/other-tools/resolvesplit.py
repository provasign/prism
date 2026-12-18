"""Rescore resolve output, removing resolved-only predictions before matching.

BOM_WORK contains truth/ and out/. A missing comparison fails the run.
"""
import collections
import json
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from compare import S, is_local, load_tool, purl_key, walk
from classify import FIX
from truth import read_truth


def score(truth, reported, evidence):
    kept = {k for k in reported if evidence.get(k) != {"resolved"}}
    return collections.Counter(tp=len(kept & truth), fp=len(kept - truth), fn=len(truth - kept))


def main():
    total = collections.Counter()
    for line in Path(__file__).resolve().parents[1].joinpath("corpora.txt").read_text().splitlines():
        name = line.split()[0]
        ref = read_truth(name)
        packages = {k: v for k, v in ref["packages"].items() if not is_local(k)}
        names = {k.rsplit("@", 1)[0] for k in packages}
        data = load_tool(name, "prismr", set(ref["ecosystems"]), set(ref["self"]), names)
        if data is None:
            raise ValueError(f"missing or invalid resolve output for {name}")
        fixtures = {k for k, sources in packages.items() if sources and all(FIX.search(s) for s in sources)}
        evidence = collections.defaultdict(set)
        doc = json.loads((Path(S) / "out" / (name + ".prismr.json")).read_text())
        for c in walk(doc.get("components")):
            key = purl_key(c.get("purl"))
            if key and key[1]:
                values = {p["value"] for p in c.get("properties", []) if p["name"] == "prism:evidence"}
                evidence[key[1]].update(values or {"unknown"})
        counts = score(set(packages) - fixtures, set(data["pk"]) - fixtures, evidence)
        print(name, dict(counts))
        total.update(counts)
    print("filtered", dict(total))
    for metric, other in (("precision", "fp"), ("recall", "fn")):
        n = total["tp"] + total[other]
        print(metric, total["tp"] / n if n else None)


if __name__ == "__main__":
    main()
