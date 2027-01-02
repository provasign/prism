"""Export the subset of a trusted Go build supported by prism-ci."""
import argparse
import collections
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys


def records(text):
    pos = 0
    decoder = json.JSONDecoder()
    while pos < len(text):
        if text[pos].isspace():
            pos += 1
            continue
        item, pos = decoder.raw_decode(text, pos)
        yield item


def select(root, packages, standard, exports=None):
    pending = {}
    skipped = {}
    for pkg in packages:
        name = pkg["ImportPath"]
        if name in pending or name in skipped:
            raise ValueError("duplicate package " + name)
        directory = Path(pkg.get("Dir", "/")).resolve()
        if pkg.get("Error"):
            skipped[name] = "go list error"
        elif not directory.is_relative_to(root) or (exports is None and not pkg.get("Module", {}).get("Main")):
            skipped[name] = "outside workspace"
        elif pkg.get("CgoFiles") or (pkg.get("EmbedFiles") and exports is None) or not pkg.get("GoFiles"):
            skipped[name] = "cgo, embeds or no Go files"
        else:
            pending[name] = (directory, pkg)
    accepted = {}
    while pending:
        previous = len(pending)
        for name, (directory, pkg) in list(pending.items()):
            imports = set(pkg.get("Imports", [])) - {"unsafe"}
            deps = sorted(imports - standard if exports is None else imports - exports.keys())
            if any(d not in pending and d not in accepted for d in deps):
                skipped[name] = "missing or unsupported dependency"
            elif any(d not in accepted for d in deps):
                continue
            else:
                files = sorted((directory / f).relative_to(root).as_posix() for f in pkg["GoFiles"])
                accepted[name] = dict(name=name, language="go", package=name, files=files, depends=deps)
                if exports is not None:
                    accepted[name]["exports"] = {d: exports[d] for d in sorted(imports & exports.keys())}
                    inputs = [directory / f for f in pkg.get("EmbedFiles", [])]
                    mod = pkg.get("Module", {}).get("GoMod")
                    if mod and Path(mod).is_relative_to(root):
                        inputs.extend([Path(mod), Path(mod).with_suffix(".sum")])
                    accepted[name]["inputs"] = {f.relative_to(root).as_posix(): hashlib.sha256(f.read_bytes()).hexdigest()
                                                for f in inputs if f.is_file()}
            del pending[name]
        if previous == len(pending):
            skipped.update(dict.fromkeys(pending, "cycle or dependency on cycle"))
            break
    return list(accepted.values()), skipped


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("repo", type=Path)
    p.add_argument("patterns", nargs="*", default=["./..."])
    p.add_argument("--skipped", type=Path, help="write a JSON map of exclusions")
    p.add_argument("--exports", action="store_true", help="build cached dependency export data for trusted Go modules")
    args = p.parse_args()
    root = args.repo.resolve(strict=True)
    if any(not pat.startswith("./") for pat in args.patterns):
        p.error("use relative patterns starting with ./")
    env = dict(os.environ, GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off", GOFLAGS="")
    def listing(*flags):
        return subprocess.check_output(["go", "list", "-mod=readonly", *flags],
                                       env=env, cwd=root, text=True)
    std = set(listing("std").splitlines())
    fields = "Dir,ImportPath,GoFiles,CgoFiles,Imports,Error,Module,EmbedFiles"
    exports = None
    if args.exports:
        fields += ",DepOnly,Export,Standard"
        listing_data = list(records(listing("-e", "-deps", "-export", "-json=" + fields, *args.patterns)))
        packages = [p for p in listing_data if not p.get("DepOnly")
                    or Path(p.get("Dir", "/")).resolve().is_relative_to(root)]
        used = {d for p in packages for d in p.get("Imports", [])}
        exports = {}
        for pkg in listing_data:
            name = pkg["ImportPath"]
            if name not in used or pkg.get("Error") or not pkg.get("Export"):
                continue
            if not pkg.get("Standard") and (pkg.get("Module", {}).get("Main")
                    or Path(pkg.get("Dir", "/")).resolve().is_relative_to(root)):
                continue
            archive = Path(pkg["Export"]).resolve(strict=True)
            exports[name] = {"path": str(archive), "sha256": hashlib.sha256(archive.read_bytes()).hexdigest()}
        # go list emits dependencies first. An external package can expose
        # types owned by the workspace. Load those local declarations before
        # decoding its export data, and invalidate all affected consumers.
        bridges = {}
        workspace = {pkg["ImportPath"] for pkg in packages}
        for pkg in listing_data:
            name = pkg["ImportPath"]
            required = set()
            for dep in pkg.get("Imports", []):
                if dep in workspace:
                    required.add(dep)
                else:
                    required.update(bridges.get(dep, ()))
            if name in workspace:
                pkg["Imports"] = sorted(set(pkg.get("Imports", [])) | required)
            else:
                bridges[name] = required
    else:
        packages = records(listing("-e", "-json=" + fields, *args.patterns))
    tasks, skipped = select(root, packages, std, exports)
    if args.exports:
        metadata = {name: hashlib.sha256((root / name).read_bytes()).hexdigest()
                    for name in ("go.mod", "go.sum", "go.work", "go.work.sum") if (root/name).is_file()}
        subprocess_platform = "/".join(subprocess.check_output(
            ["go", "env", "GOVERSION", "GOOS", "GOARCH"], cwd=root, env=env, text=True).splitlines())
        for task in tasks:
            task["inputs"].update(metadata)
            task["goPlatform"] = subprocess_platform
    print(len(tasks), "selected,", len(skipped), "excluded", dict(collections.Counter(skipped.values())),
          file=sys.stderr)
    if args.skipped:
        args.skipped.write_text(json.dumps(skipped, indent=2, sort_keys=True) + "\n")
    if not tasks:
        sys.exit("no supported Go packages")
    json.dump({"version": 1, "targets": tasks}, sys.stdout, indent=2)
    print()


if __name__ == "__main__":
    main()
