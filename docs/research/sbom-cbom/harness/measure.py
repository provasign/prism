"""Score CBOM reference rows with explicit tolerances and claim types.

Accept original JSON, checked-in gzip reports or a compact record of which
rows were hit. A hit is not an adjudication of the algorithm or its use.
"""
import argparse
from collections import defaultdict
import gzip
from hashlib import sha256
import json
from pathlib import Path
import re

DATA = Path(__file__).resolve().parents[1] / "data"
SETS = ["fresh-2026-12-14", "validation-2026-12-14", "third-2026-12-15", "fourth-2026-12-17"]
QV = re.compile(r'\brsa|\bRS(256|384|512)\b|\bPS(256|384|512)\b|withrsa|pss|ecdsa|\bES(256|384|512)\b|ed25519|ed448|eddsa|ecdh|x25519|x448|curve25519|\bdsa\b|diffie|\bdh\b|elliptic|secp|p-?256|p-?384|p-?521|\bec\b|ecc|keypairgenerator|generatekeypair|rsa_|_rsa', re.I)
STD = re.compile(r'^(crypto[/.]|crypto$|encoding/pem|golang\.org/x/crypto|java\.security|javax\.crypto|javax\.net\.ssl|MessageDigest|Signature|Mac\b|Cipher|KeyFactory|KeyPairGenerator|SecureRandom|hashlib|hmac|secrets|cryptography|crypto\.)', re.I)

LABELS = ("any", "strict", "asset", "qv_label")
FIELDS = [label + suffix for label in LABELS for suffix in ("_near", "_exact")]


def load_raw(folder, repo, suffix):
    path = folder / (repo + suffix + ".json")
    if not path.exists():
        path = Path(str(path) + ".gz")
    with (gzip.open(path) if path.suffix == ".gz" else path.open("rb")) as f:
        data = f.read()
    return json.loads(data), sha256(data).hexdigest()


def positions(doc):
    by = defaultdict(set)
    for site in doc["sites"]:
        loc = (site["file"], site["line"])
        by["any"].add(loc)
        if site["decision"] not in ("unclassified", "not-asset"):
            by["strict"].add(loc)
    for asset in doc["assets"]:
        for site in asset["sites"]:
            loc = (site["file"], site["line"])
            for label in ("asset", "strict", "any"):
                by[label].add(loc)
            if asset.get("quantum", {}).get("class") == "quantum-vulnerable":
                by["qv_label"].add(loc)
    return by


def measure(root, raw, suffix):
    repos = [line.split()[0] for line in (root / "repos.txt").read_text().splitlines()]
    docs = {}
    checksums = {}
    for repo in repos:
        doc, checksums[repo] = load_raw(raw, repo, suffix)
        docs[repo] = positions(doc)
    rows = []
    for item in json.loads((root / "crypto-reference.json").read_bytes()):
        by = docs[item["repo"]]
        def hit(label, delta):
            return any((item["file"], item["line"] + offset) in by[label]
                       for offset in range(-delta, delta + 1))
        rows.append("".join(str(int(hit(label, d))) for label in LABELS for d in (1, 0)))
    return {"reference": sha256((root / "crypto-reference.json").read_bytes()).hexdigest(),
            "fields": FIELDS, "input_sha256": checksums, "rows": rows}


def report(root, results):
    raw = (root / "crypto-reference.json").read_bytes()
    ref = json.loads(raw)
    if results["reference"] != sha256(raw).hexdigest() or results["fields"] != FIELDS:
        raise ValueError("reference or metric definitions changed")
    if len(results["rows"]) != len(ref) or set(results["input_sha256"]) != {r.split()[0] for r in (root / "repos.txt").read_text().splitlines()}:
        raise ValueError("incomplete input set")
    groups = defaultdict(list)
    for e, bits in zip(ref, results["rows"], strict=True):
        if len(bits) != len(FIELDS) or set(bits) - {"0", "1"}:
            raise ValueError("invalid hit row")
        groups["all"].append(bits)
        if STD.match(e["api"]) and not e["api"].startswith("encoding/pem"):
            groups["standard"].append(bits)
        if QV.search(e["api"] + " " + e["what"]):
            groups["qv"].append(bits)
            groups["qv/" + e["repo"]].append(bits)
    print("subset", "references", *FIELDS, sep=",")
    for group, rows in sorted(groups.items()):
        print(group, len(rows), *(col.count("1") for col in zip(*rows, strict=True)), sep=",")


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("number", choices=range(1, 5), type=int)
    source = p.add_mutually_exclusive_group()
    source.add_argument("--raw", type=Path)
    source.add_argument("--saved", type=Path)
    p.add_argument("--suffix", help="filename segment between repository and .json, empty for replay.go")
    p.add_argument("--save", type=Path)
    args = p.parse_args()
    root = DATA / SETS[args.number - 1]
    suffix = args.suffix if args.suffix is not None else (".jose.sites" if args.number == 1 else ".cand.sites")
    results = json.loads(args.saved.read_text()) if args.saved else measure(root, args.raw or root / "tool-output", suffix)
    report(root, results)
    if args.save:
        args.save.write_text(json.dumps(results, indent=2) + "\n")
