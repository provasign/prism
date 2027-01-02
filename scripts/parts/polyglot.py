"""Replay real caller switches and provider withdrawals in a disposable component tree."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
# Group related variants together, keep jobs and programs in different components.
CASES = [
    ("frontend", "ts/route.ts", "tsLeft", "tsRight"),
    ("frontend", "tsx/route.tsx", "tsxLeft", "tsxRight"),
    ("frontend", "js/route.js", "jsLeft", "jsRight"),
    ("frontend", "jsx/route.jsx", "jsxLeft", "jsxRight"),
    ("api", "go/route.go", "GoLeft", "GoRight"),
    ("analytics", "python/route.py", "pyLeft", "pyRight"),
    ("jvm", "java/JavaRoute.java", "javaLeft", "javaRight"),
    ("jvm", "kotlin/Route.kt", "ktLeft", "ktRight"),
    ("worker", "rust/lib.rs", "rs_left", "rs_right"),
    ("native", "c/route.c", "cLeft", "cRight"),
    ("native", "cpp/route.cpp", "cppLeft", "cppRight"),
    ("dotnet", "csharp/Route.cs", "CsLeft", "CsRight"),
    ("portal", "php/route.php", "phpLeft", "phpRight"),
    ("ios", "swift/Route.swift", "swiftLeft", "swiftRight"),
    ("ios", "objc/route.m", "objcLeft:", "objcRight:"),
    ("batch", "cobol/CRUN.cbl", "LPROG", "RPROG"),
    ("scheduler", "jcl/work.jcl", "LPROG", "RPROG"),
]


def require(ok, detail):
    if not ok:
        raise RuntimeError(detail)


def replay(work, binary, isolated, buckets=0):
    tree = work / "tree"
    store, replica = work / "local", work / "replica"
    receiver = work / "receiver"
    receiver.mkdir(mode=0o700)
    uid = os.geteuid()
    (receiver / "access.json").write_text(json.dumps(dict(Repository="components", Readers=[uid], Writers=[uid])))
    public = ["-repository", "components"]
    ci = None
    if os.environ.get("PRISM_PARTS_TEST_CI") == "1":
        from ci_replay import FreshCI
        ci = FreshCI(work, binary, "components")
    pins = {}
    head = ""
    paths = {}
    for group, name, left, right in CASES:
        lang = name.split("/")[0]
        target = tree / "components" / group
        if isolated and group != isolated:
            continue
        shutil.copytree(ROOT / "internal/parts/testdata/mixed/probes" / lang, target / lang)
        (target / "Makefile").write_text("# marker\n")
        paths[lang] = ((target / name).relative_to(tree).as_posix(), left, right)
    require(paths, "unknown component")
    # JCL's only provider is in the separate batch component.
    if isolated == "scheduler":
        shutil.copytree(ROOT / "internal/parts/testdata/mixed/probes/cobol", tree / "components/batch/cobol")
        (tree / "components/batch/Makefile").write_text("# marker\n")
    opt = ["-repo", tree, "-jobs", "4"]
    if buckets:
        opt.extend(["-buckets", str(buckets)])

    def call(cmd, *args, db=store):
        return json.loads(subprocess.check_output([binary, cmd, "-store", db, *args]))

    def edges(key, path, name):
        result = call("callers", "-snapshot", key, name, db=replica)
        remote = call("callers", *public, "-snapshot", pins[key], name, db=receiver)
        require(remote["References"] == result["References"], ("published callers", name, key))
        return [e for e in result["References"] or [] if e["From"].startswith("sym:" + path + "::")]

    rows = []

    def publish(label, parsed, deleted=0):
        nonlocal head
        result = call("index", "-resolver", *opt)
        if parsed is not None:
            require((result["Parsed"], result["Deleted"]) == (parsed, deleted), (label, result))
        copy = call("sync", "-to", replica)
        verified = call("verify", *opt, db=replica)
        require(verified["ComparedToSource"] and result["Snapshot"] == verified["Snapshot"], label)
        key = result["Snapshot"]
        if key not in pins:
            upload = work / f"stage-{len(rows)}"
            stage = call("stage", *public, "-to", upload, "-base", head)
            accepted = call("receive", *public, "-from", upload, db=receiver)
            require(accepted == stage, ("admission", label))
            head = pins[key] = accepted["Snapshot"]
        checked = call("verify", *public, "-snapshot", pins[key], db=receiver)
        require(checked["Verified"] and checked["Snapshot"] == pins[key], ("offline", label))
        rows.append(dict(edit=label, mode=result["Mode"], parsed=result["Parsed"], deleted=result["Deleted"],
                         facts=result["FactsChanged"], links=result["LinksChanged"], parts=result["Parts"],
                         transferred=copy["Bytes"], resolver=result["Resolver"], verified=True))
        if ci:
            rows[-1]["ci"] = ci.update(tree, opt[2:], pins[key])
        return result["Snapshot"]

    def switch(path, left, right):
        file = tree / path
        before, match, after = file.read_text().rpartition(left)
        require(match, path)
        file.write_text(before + right + after)

    parent = publish("base", None)
    require(parent == publish("unchanged", 0), "unstable snapshot")
    require(rows[-1]["transferred"] == 0, "unchanged replica received objects")
    missing = {}
    for lang, (path, left, right) in paths.items():
        calls = edges(parent, path, left)
        require(calls and not edges(parent, path, right), ("initial", lang))
        if lang == "jcl":
            require(any("components/batch/" in c["To"] for c in calls), "missing cross-component execution")
        targets = tuple(sorted({c["To"].removeprefix("sym:").split("::")[0] for c in calls}))
        missing.setdefault(targets, []).append(lang)
        switch(path, left, right)
        now = publish(lang, 1)
        require(not edges(now, path, left) and edges(now, path, right), ("current", lang))
        require(edges(parent, path, left) == calls, ("lost parent", lang))
        require(len(rows[-1]["facts"]) == len(rows[-1]["links"]) == 1, rows[-1])
        parent = now

    for path, left, right in paths.values():
        switch(path, right, left)
    base = publish("simultaneous restore", len(paths))
    for path, left, right in paths.values():
        require(edges(base, path, left) and not edges(base, path, right), ("restore", path))

    if not isolated:
        selected = ["go", "ts", "java", "cpp", "swift"]
        for lang in selected:
            switch(*paths[lang])
        together = publish("mixed bodies", len(selected))
        for lang in selected:
            path, left, right = paths[lang]
            require(edges(together, path, right) and not edges(together, path, left), ("joint", lang))
            switch(path, right, left)
        publish("mixed revert", len(selected))
        for targets, langs in missing.items():
            saved = {tree / target: (tree / target).read_bytes() for target in targets}
            for file in saved:
                file.unlink()
            gone = publish("withdraw " + "+".join(langs), 0, len(saved))
            for lang in langs:
                path, left, _ = paths[lang]
                require(not edges(gone, path, left) and edges(base, path, left), ("withdraw", lang))
            for file, data in saved.items():
                file.write_bytes(data)
            restored = publish("restore " + "+".join(langs), len(saved))
            for lang in langs:
                path, left, _ = paths[lang]
                require(edges(restored, path, left), ("reappearance", lang))
    return rows


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", type=Path, default=ROOT / "bin/prism-ci")
    parser.add_argument("--buckets", type=int, default=0, help="use fixed buckets instead of automatic sizing")
    components = sorted({c[0] for c in CASES})
    selection = parser.add_mutually_exclusive_group()
    selection.add_argument("--component", choices=components)
    selection.add_argument("--all-components", action="store_true")
    args = parser.parse_args()
    results = {}
    for group in ([None, *components] if args.all_components else [args.component]):
        with tempfile.TemporaryDirectory(prefix="parts-language-") as tmp:
            results[group or "combined"] = replay(Path(tmp), args.binary.resolve(), group, args.buckets)
    print(json.dumps(results, indent=2))
