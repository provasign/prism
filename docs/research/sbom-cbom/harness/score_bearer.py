"""Recount fourth-set Bearer PQC findings without retaining code extracts."""
import argparse
from collections import defaultdict
from hashlib import sha256
import json
from pathlib import Path

from measure import DATA, SETS, QV, STD, load_raw

ROOT = DATA / SETS[3]
SAVED = DATA / "checks-2026-12-18/bearer.json"
REPOS = [line.split()[0] for line in (ROOT / "repos.txt").read_text().splitlines()]


def extract(folder):
    reports = {}
    for repo in REPOS:
        raw, digest = load_raw(folder, repo, ".bearer")
        findings = []
        for items in raw.values():
            for item in items:
                file = item["filename"].split(f"/corpus/{repo}/")[-1]
                if Path(file).is_absolute() or "_pqc_" not in item["id"]:
                    raise ValueError((repo, file, item["id"]))
                findings.append([file, item["line_number"], item["id"], item["title"]])
        reports[repo] = {"sha256": digest, "findings": sorted(findings)}
    return {"reference": sha256((ROOT / "crypto-reference.json").read_bytes()).hexdigest(), "reports": reports}


def score(record):
    raw = (ROOT / "crypto-reference.json").read_bytes()
    if sha256(raw).hexdigest() != record["reference"] or set(record["reports"]) != set(REPOS):
        raise ValueError("changed reference or incomplete Bearer inputs")
    sites = defaultdict(set)
    for repo, report in record["reports"].items():
        for file, line, rule, title in report["findings"]:
            sites["pqc"].add((repo, file, line))
            if title.startswith("Quantum-vulnerable "):
                sites["title"].add((repo, file, line))
    ref = json.loads(raw)
    subsets = {
        "qv": [e for e in ref if QV.search(e["api"] + " " + e["what"])],
        "standard": [e for e in ref if STD.match(e["api"]) and not e["api"].startswith("encoding/pem")],
        "all": ref,
    }
    def hits(rows, kind, delta):
        return sum(any((row["repo"], row["file"], row["line"] + d) in sites[kind]
                       for d in range(-delta, delta + 1)) for row in rows)
    return {name: [len(rows), hits(rows, "pqc", 1), hits(rows, "pqc", 0), hits(rows, "title", 1)]
            for name, rows in subsets.items()}


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--raw", type=Path, help="directory of original .bearer.json files")
    p.add_argument("--save", type=Path)
    args = p.parse_args()
    data = extract(args.raw) if args.raw else json.loads(SAVED.read_bytes())
    print("subset,references,pqc_near,pqc_exact,quantum_vulnerable_title_near")
    for name, row in score(data).items():
        print(name, *row, sep=",")
    if args.save:
        args.save.write_text(json.dumps(data, indent=2) + "\n")
