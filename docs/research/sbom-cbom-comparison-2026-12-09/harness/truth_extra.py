"""Add to the ground truth what truth.py does not read: bun.lock, PEP 751 pylock*.toml, and
pip-compile `# via` edges in requirements*.txt.

Reads truth/<n>.orig.json (saved on first run) and writes truth/<n>.json, so it can be rerun.
Rules:
- bun.lock: every entry under "packages" (Bun installs peer dependencies, so they are listed too);
  edges from each entry's dependencies/optionalDependencies/peerDependencies, resolved by Bun's
  nested keys ("a/b" before "b").
- pylock*.toml: packages with a version; edges from "dependencies". A pylock file in a directory
  that also has Pipfile.lock, poetry.lock or uv.lock is not counted (pipenv writes both and keeps
  Pipfile.lock current).
- requirements*.txt from pip-compile: "pkg==v" followed by "# via a, b" gives edges a -> pkg when
  a is pinned in the same file; "-r file" means the project (a direct dependency). In such a
  file only those are direct (truth.py counts every pin as direct).
"""
import json, os, re, sys, shutil, tomllib
S = "/private/tmp/claude-501/s/313679434905/scratchpad"
sys.path.insert(0, S + "/h")
from truth import files, norm, corpora, C  # noqa: E402


def jsonc(text):
    text = re.sub(r",(\s*[}\]])", r"\1", text)
    return json.loads(text)


def bun(repo, p, e, d):
    for lf in files(repo, "bun.lock"):
        lock = jsonc(open(lf).read())
        pk = lock.get("packages") or {}
        keyof = {}
        for key, ent in pk.items():
            ident = ent[0]
            name, _, ver = ident.rpartition("@")
            if not name or ver.startswith(("workspace:", "file:", "link:")):
                continue
            k = norm("npm", name, ver)
            keyof[key] = k
            p.setdefault(k, set()).add(os.path.relpath(lf, repo))
        for key, ent in pk.items():
            if key not in keyof or len(ent) < 3 or not isinstance(ent[2], dict):
                continue
            meta = ent[2]
            for sect in ("dependencies", "optionalDependencies", "peerDependencies"):
                for dep in (meta.get(sect) or {}):
                    parts = key.split("/")
                    if key.startswith("@"):
                        parts = [parts[0] + "/" + parts[1]] + parts[2:]
                    to = None
                    for i in range(len(parts), -1, -1):
                        cand = "/".join(parts[:i] + [dep]) if i else dep
                        if cand in keyof:
                            to = keyof[cand]
                            break
                    if to:
                        e.add((keyof[key], to))
        root = (lock.get("workspaces") or {}).get("") or {}
        for sect in ("dependencies", "devDependencies", "optionalDependencies"):
            for dep in (root.get(sect) or {}):
                if dep in keyof:
                    d.add(keyof[dep])


def pylock(repo, p, e, d):
    out = []
    for name in ("pylock.toml", "pylock.*.toml"):
        out += files(repo, name)
    for lf in sorted(set(out)):
        dr = os.path.dirname(lf)
        if any(os.path.exists(os.path.join(dr, f)) for f in ("Pipfile.lock", "poetry.lock", "uv.lock")):
            continue
        lock = tomllib.load(open(lf, "rb"))
        byname = {}
        for pkg in lock.get("packages", []):
            if pkg.get("version"):
                k = norm("pypi", pkg["name"], pkg["version"])
                byname.setdefault(norm("pypi", pkg["name"], "x").rsplit("@", 1)[0], []).append(k)
                p.setdefault(k, set()).add(os.path.relpath(lf, repo))
        for pkg in lock.get("packages", []):
            src = norm("pypi", pkg["name"], pkg["version"]) if pkg.get("version") else None
            for dep in pkg.get("dependencies", []):
                n = norm("pypi", dep["name"], "x").rsplit("@", 1)[0]
                cands = byname.get(n, [])
                if dep.get("version"):
                    cands = [c for c in cands if c.endswith("@" + dep["version"])] or cands
                for to in cands[:1]:
                    if src:
                        e.add((src, to))
                    else:
                        d.add(to)  # the project's own directory entry


PIN = re.compile(r"^([A-Za-z0-9_.\-]+)(\[[^\]]*\])?\s*==\s*([^\s;\\]+)")


def via(repo, e, d):
    for lf in files(repo, "requirements*.txt"):
        lines = open(lf).read().split("\n")
        pins, vias, cur, inv = {}, {}, None, False
        for raw in lines:
            m = PIN.match(raw)
            if m:
                cur = norm("pypi", m.group(1), m.group(3))
                pins[cur.rsplit("@", 1)[0]] = cur
                vias[cur] = []
                inv = False
                continue
            s = raw.strip()
            if cur is None or not s.startswith("#"):
                continue
            body = s.lstrip("#").strip()
            if body.startswith("via"):
                rest = body[3:].strip()
                inv = rest == ""
                if rest:
                    vias[cur].append(rest)
            elif inv and body:
                vias[cur].append(body)
            else:
                inv = False
        if any(vias.values()):
            # pip-compile output: truth.py counted every pin as direct; only
            # those "via -r/-c" are.
            d.difference_update(vias.keys())
        for k, parents in vias.items():
            for par in parents:
                if par.startswith("-r") or par.startswith("-c"):
                    d.add(k)
                    continue
                n = norm("pypi", par.split()[0], "x").rsplit("@", 1)[0]
                if n in pins:
                    e.add((pins[n], k))


def composer_replace(repo, p, e, d):
    """A require of a name no package in composer.lock has, but one replaces (laravel/framework
    replaces illuminate/*), is an edge to the replacing package."""
    for lf in files(repo, "composer.lock"):
        lock = json.load(open(lf))
        pk = {x["name"].lower(): x for x in (lock.get("packages") or []) + (lock.get("packages-dev") or [])}
        key = {nm: norm("composer", nm, x.get("version", "")) for nm, x in pk.items()}
        repl = {}
        for nm, x in pk.items():
            for r in (x.get("replace") or {}):
                repl.setdefault(r.lower(), nm)
        for nm, x in pk.items():
            for r in (x.get("require") or {}):
                r = r.lower()
                if r in pk or r not in repl or repl[r] == nm or key[nm] not in p:
                    continue
                to = key[repl[r]]
                if to in p:
                    e.add((key[nm], to))


if __name__ == "__main__":
    for n in sys.argv[1:] or corpora():
        tf = f"{S}/truth/{n}.json"
        of = f"{S}/truth/{n}.orig.json"
        if not os.path.exists(of):
            shutil.copy(tf, of)
        t = json.load(open(of))
        repo = os.path.join(C, n)
        p = {k: set(v) for k, v in t["packages"].items()}
        e = {tuple(x) for x in t["edges"]}
        d = set(t["direct"])
        before = (len(p), len(e))
        bun(repo, p, e, d)
        pylock(repo, p, e, d)
        via(repo, e, d)
        composer_replace(repo, p, e, d)
        if (len(p), len(e)) != before:
            eco = set(t["ecosystems"])
            if any(k.startswith("npm:") for k in p):
                eco.add("npm")
            if any(k.startswith("pypi:") for k in p):
                eco.add("pypi")
            t["ecosystems"] = sorted(eco)
            print(f"{n:18} packages {before[0]} -> {len(p)}  edges {before[1]} -> {len(e)}")
        t["packages"] = {k: sorted(v) for k, v in sorted(p.items())}
        t["edges"] = sorted([a, b] for a, b in e)
        t["direct"] = sorted(d)
        json.dump(t, open(tf, "w"), indent=0)
