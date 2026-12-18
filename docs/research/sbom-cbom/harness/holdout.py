"""Two-stage offline holdout. Prepare references before invoking the candidate."""
import argparse
import ast
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import sysconfig

MODULES = ["tools@v0.46.0", "crypto@v0.45.0", "net@v0.47.0", "text@v0.37.0", "mod@v0.38.0"]
HASHES = {"md5", "sha1", "sha224", "sha256", "sha384", "sha512", "sha3_256", "sha3_512", "blake2b", "blake2s"}
CALLS = {"hashlib": HASHES | {"new", "pbkdf2_hmac", "scrypt"}, "hmac": {"new", "digest"},
         "ssl": {"SSLContext", "create_default_context", "wrap_socket", "RAND_bytes"},
         "secrets": {"token_bytes", "token_hex", "token_urlsafe"}}
ENV = dict(os.environ, GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off", PRISM_UNTRUSTED="1")


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def prepare(root):
    root.mkdir(parents=True, exist_ok=False)
    lib = Path(sysconfig.get_path("stdlib"))
    py = root / "stdlib"
    py.mkdir()
    (py / "requirements.txt").touch()
    ref = {"python": sys.version.split()[0], "files": {}, "calls": [], "modules": {}}
    # Syntactically explicit module.function calls only. No inferred aliases.
    for src in sorted([*lib.glob("*.py"), *lib.glob("*/*.py")]):
        name = src.relative_to(lib)
        if name.parts[0] in {"test", "site-packages", "dist-packages", "ensurepip"}:
            continue
        rows = set()
        for node in ast.walk(ast.parse(src.read_bytes())):
            if not isinstance(node, ast.Call) or not isinstance(node.func, ast.Attribute):
                continue
            fn = node.func
            if isinstance(fn.value, ast.Name) and fn.attr in CALLS.get(fn.value.id, set()):
                rows.add((str(name), fn.lineno, fn.value.id, fn.attr))
        if rows:
            dst = py / name
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(src, dst)
            ref["files"][str(name)] = digest(dst)
            ref["calls"].extend(sorted(rows))
    cache = Path(subprocess.check_output(["go", "env", "GOMODCACHE"], env=ENV, text=True).strip())
    for module in MODULES:
        dst = root / module
        dst.mkdir()
        mod = dst / "go.mod"
        shutil.copyfile(cache / "golang.org/x" / module / "go.mod", mod)
        raw = json.loads(subprocess.check_output(["go", "mod", "edit", "-json"], cwd=dst, env=ENV))
        ref["modules"][module] = {"sha256": digest(mod), "requirements": sorted(
            [r["Path"], r["Version"], not r.get("Indirect", False)] for r in raw.get("Require") or [])}
    (root / "reference.json").write_text(json.dumps(ref, indent=2) + "\n")


def score(root, binary):
    ref = json.loads((root / "reference.json").read_text())
    def scan(command, folder):
        path = root / (folder + ".json")
        subprocess.run([binary, command, "--dir", root / folder, "--json", "-o", path], check=True, env=ENV)
        return json.loads(path.read_text())

    for f, sha in ref["files"].items():
        if digest(root / "stdlib" / f) != sha:
            raise ValueError(f)
    cb = scan("cbom", "stdlib")
    sites = {(s["file"], s["line"], s["key"]) for s in cb["sites"] if s["decision"] in ("asset", "operation")}
    hits = [row for row in ref["calls"] if (row[0], row[1], "py:" + row[2] + "#" + row[3]) in sites]
    print("exact Python file, line and API", len(hits), "/", len(ref["calls"]), "across", len(ref["files"]), "files")
    for row in ref["calls"]:
        if row not in hits:
            print("miss", *row)
    for name, record in ref["modules"].items():
        if digest(root / name / "go.mod") != record["sha256"]:
            raise ValueError(name)
        sb = scan("sbom", name)
        truth = {(p, v): d for p, v, d in record["requirements"]}
        actual = {(c["name"], c["version"]): c.get("direct", False) for c in sb["components"] if c["ecosystem"] == "go"}
        shared = truth.keys() & actual.keys()
        print(name, "matches", len(shared), "misses", len(truth) - len(shared), "extras", len(actual) - len(shared),
              "wrong direct flag", sum(truth[k] != actual[k] for k in shared))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("work", type=Path)
    parser.add_argument("--candidate", type=Path, help="Score a previously prepared directory")
    args = parser.parse_args()
    if args.candidate:
        score(args.work, args.candidate.resolve())
    else:
        prepare(args.work)
