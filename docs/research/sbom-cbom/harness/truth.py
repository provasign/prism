"""Ground truth per corpus from each ecosystem's own resolver or lockfile.

Writes truth/<corpus>.json: {"packages": {key: [source files]}, "direct": [...], "edges": [[a, b], ...],
"self": [...]} with keys "<eco>:<name>@<version>". Every lockfile/build file of a scored ecosystem
counts (node_modules, target, vendor, .git excluded); the source file is kept so that a difference can
be traced to a fixture or a nested project. Never mutates the corpus (resolvers run read-only or on a copy).
"""
import json, os, re, subprocess, sys, tomllib, glob, shutil, urllib.request

S = os.environ.get("BOM_WORK", "/private/tmp/claude-501/s/313679434905/scratchpad")
C = S + "/corpus"
SKIP = ("/node_modules/", "/target/", "/vendor/", "/.git/", "/.prism/", "/.grove/", "/.build/", "/build/", "/.venv/")


def pyname(n):
    return re.sub(r"[-_.]+", "-", n).lower()


def norm(eco, name, ver):
    name = name.strip()
    if eco == "pypi":
        name = pyname(name)
    elif eco in ("nuget", "composer", "cargo", "conan", "vcpkg", "swift"):
        name = name.lower()
    ver = (ver or "").strip()
    if re.match(r"^v\d", ver):
        ver = ver[1:]
    if eco == "go":
        name = name.lower()
    ver = ver.split("+incompatible")[0]
    # The seven-tool run stripped trailing numeric zeros. This is only
    # release-segment normalization, not a full PEP 440 comparator.
    if eco == "pypi":
        match = re.fullmatch(r"(\d+(?:\.\d+)*)(.*)", ver)
        if match:
            parts = match[1].split(".")
            while len(parts) > 1 and parts[-1] == "0":
                parts.pop()
            ver = ".".join(parts) + match[2]
    return f"{eco}:{name}@{ver}"


def canon(key):
    if key.startswith("pypi:") and "@" in key:
        return norm("pypi", *key[5:].rsplit("@", 1))
    return key


def read_truth(name):
    with open(f"{S}/truth/{name}.json") as stream:
        ref = json.load(stream)
    packages = {}
    for key, sources in ref["packages"].items():
        packages.setdefault(canon(key), []).extend(sources)
    ref["packages"] = packages
    ref["edges"] = [[canon(a), canon(b)] for a, b in ref["edges"]]
    ref["direct"] = [canon(k) for k in ref["direct"]]
    return ref


def files(repo, name):
    out = []
    for f in glob.glob(os.path.join(repo, "**", name), recursive=True, include_hidden=True):
        if any(s in f + "/" for s in SKIP):
            continue
        out.append(f)
    return sorted(out)


class T:
    def __init__(s, repo):
        s.repo = repo
        s.p, s.d, s.e = {}, set(), set()
        s.notes = []

    def add(s, k, src):
        s.p.setdefault(k, set()).add(os.path.relpath(src, s.repo) if src.startswith("/") else src)

    def dump(s):
        return {"packages": {k: sorted(v) for k, v in sorted(s.p.items())}, "direct": sorted(s.d),
                "edges": sorted([a, b] for a, b in s.e), "notes": s.notes}


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


# ---------------- Go: the go command ----------------
def go(repo, t):
    env = dict(os.environ, GOFLAGS="-mod=readonly", GOWORK="off", GOTOOLCHAIN="auto")
    for gm in files(repo, "go.mod"):
        cwd = os.path.dirname(gm)
        lm = run(["go", "list", "-m", "-f",
                  "{{.Path}}|{{.Version}}|{{.Indirect}}|{{.Main}}|{{if .Replace}}{{.Replace.Path}}|{{.Replace.Version}}{{end}}", "all"],
                 cwd=cwd, env=env)
        if lm.returncode:
            t.notes.append(f"go list failed in {os.path.relpath(cwd, repo)}: {lm.stderr[-200:]}")
            continue
        sel, main = {}, None
        for line in lm.stdout.splitlines():
            p = line.split("|")
            if p[3] == "true":
                main = p[0]
                continue
            v = p[5] if len(p) > 5 and p[5] else p[1]
            if len(p) > 4 and p[4] and not p[5]:
                v = None  # replaced by a directory: a local module, not a package
            sel[p[0]] = v
        req = {r["Path"]: r for r in (json.loads(run(["go", "mod", "edit", "-json"], cwd=cwd, env=env).stdout).get("Require") or [])}
        for path, r in req.items():
            if path in sel and sel[path] is None:
                continue
            k = norm("go", path, sel.get(path) or r["Version"])
            t.add(k, gm)
            if not r.get("Indirect"):
                t.d.add(k)
        g = run(["go", "mod", "graph"], cwd=cwd, env=env)
        for line in g.stdout.splitlines():
            a, b = line.split()
            ap, av = (a.split("@") + [""])[:2]
            bp, bv = b.split("@")
            if ap == main or bp not in req or ap not in req or not sel.get(bp):
                continue
            if sel.get(ap) != av:
                continue
            t.e.add((norm("go", ap, av), norm("go", bp, sel[bp])))


# ---------------- Maven: mvn dependency:tree (every scope) ----------------
def maven(repo, t):
    if not os.path.exists(os.path.join(repo, "pom.xml")):
        return
    out = os.path.join(S, "truth", "mvntree-" + os.path.basename(repo) + ".txt")
    if os.path.exists(out) and os.path.getsize(out) > 0:
        return parse_mvn(out, t)
    w = S + "/work/mvn-" + os.path.basename(repo)  # a copy: mvn writes target/
    shutil.rmtree(w, ignore_errors=True)
    subprocess.run(["rsync", "-a", "--exclude", ".prism", "--exclude", ".grove", "--exclude", ".git", repo + "/", w + "/"])
    r = run(["mvn", "-B", "-q", "-fae", "org.apache.maven.plugins:maven-dependency-plugin:3.8.1:tree",
             "-Dverbose", "-DoutputFile=" + out, "-DappendOutput=true"], cwd=w)
    if r.returncode or not os.path.exists(out):
        t.notes.append("mvn tree failed: " + (r.stdout + r.stderr)[-400:])
        if not os.path.exists(out):
            return
    shutil.rmtree(w, ignore_errors=True)
    parse_mvn(out, t)


def parse_mvn(out, t):
    modules = set()
    lines = [l.rstrip("\n") for l in open(out) if l.strip()]
    for l in lines:
        if not re.match(r"^[| +\\]", l):
            modules.add(":".join(l.split(":")[:2]))
    stack = []
    for l in lines:
        m = re.match(r"^((?:[| ]  )*)[+\\]- (.*)$", l)
        if not m:
            stack = [None]
            continue
        depth = len(m.group(1)) // 3 + 1
        body = m.group(2)
        om = re.match(r"^\((.*?) - (omitted for (duplicate|conflict with ([^)]*))|version managed.*?|omitted for cycle)\)$", body)
        if om:
            q = om.group(1).split(":")
            v = om.group(4) or (q[3] if len(q) == 5 else q[4])
            stack = stack[:depth]
            if stack and len(stack) >= depth and stack[depth - 1] and q[0] + ":" + q[1] not in modules:
                t.e.add((stack[depth - 1], norm("maven", q[0] + "/" + q[1], v)))
            stack.append(None)
            continue
        body = re.sub(r" \((optional|version managed from [^)]*|scope not updated[^)]*)\)", "", body)
        p = body.split(" ")[0].split(":")
        g, a = p[0], p[1]
        v = p[3] if len(p) == 5 else p[4]
        stack = stack[:depth]
        if g + ":" + a in modules:
            stack.append(None)
            continue
        k = norm("maven", g + "/" + a, v)
        t.add(k, "pom.xml (mvn dependency:tree)")
        if depth == 1:
            t.d.add(k)
        elif stack[depth - 1]:
            t.e.add((stack[depth - 1], k))
        stack.append(k)


# ---------------- Gradle: gradlew dependencies for every project, in Docker ----------------
INIT = """allprojects { p -> tasks.register("cmpAllDeps", org.gradle.api.tasks.diagnostics.DependencyReportTask) { outputFile = new File(p.rootDir, "cmp-deps/" + (p.path == ":" ? "_root" : p.path.replace(":", "_")) + ".txt") } }"""


def gradle(repo, t):
    if not (files(repo, "build.gradle") or files(repo, "build.gradle.kts")):
        return
    out = os.path.join(S, "truth", "gradledeps-" + os.path.basename(repo) + ".txt")
    if not os.path.exists(out):
        w = S + "/work/gradle-" + os.path.basename(repo)
        shutil.rmtree(w, ignore_errors=True)
        subprocess.run(["rsync", "-a", "--exclude", ".prism", "--exclude", ".grove", repo + "/", w + "/"])
        open(w + "/cmp-init.gradle", "w").write(INIT)
        jdk = {"rxjava": "26", "petclinic": "17"}.get(os.path.basename(repo), os.environ.get("CMP_JDK", "21"))
        r = run(["docker", "run", "--rm", "-v", w + ":/p", "-v", os.path.expanduser("~/.cache/cmp-gradle") + ":/root/.gradle",
                 "-w", "/p", f"eclipse-temurin:{jdk}", "bash", "-c",
                 "chmod +x gradlew; ./gradlew -q --no-daemon --no-parallel -I cmp-init.gradle cmpAllDeps"])
        text = ""
        for f in sorted(glob.glob(w + "/cmp-deps/*.txt")):
            text += "Project '" + os.path.basename(f)[:-4] + "'\n" + open(f).read() + "\n"
        open(out, "w").write(text)
        if r.returncode:
            t.notes.append("gradle failed: " + r.stderr[-600:])
        shutil.rmtree(w, ignore_errors=True)
    stack, resolved = [], False
    for l in open(out).read().splitlines():
        if re.match(r"^[a-zA-Z]", l):
            cfg = l.split(" ")[0]
            # the source sets' compile and runtime classpaths; build-tool classpaths
            # (kotlinCompilerClasspath, kotlinBuildToolsApiClasspath, ...) are the build's tools, not dependencies
            resolved = bool(re.match(r"^([a-z][A-Za-z0-9]*)?(compileClasspath|runtimeClasspath|CompileClasspath|RuntimeClasspath)$", cfg)) and "kotlin" not in cfg.lower()
            stack = []
            continue
        m = re.match(r"^((?:[| ]    )*)[+\\]--- (.*)$", l)
        if not m or not resolved:
            continue
        depth = len(m.group(1)) // 5 + 1
        if m.group(2).endswith(" (c)"):
            continue
        body = re.sub(r" \((\*|c|n)\)$", "", m.group(2))
        if body.startswith("project ") or body.startswith("project :"):
            stack = stack[:depth] + [None] * 0
            stack = stack[:depth] + [None]
            continue
        mm = re.match(r"([^:\s]+):([^:\s]+):?([^\s]*)(?: -> (\S+))?", body)
        if not mm:
            continue
        v = mm.group(4) or mm.group(3)
        if not v or v.startswith("{"):
            continue
        k = norm("maven", mm.group(1) + "/" + mm.group(2), v)
        stack = stack[:depth]
        t.add(k, "build.gradle (gradle dependencies)")
        if depth == 1:
            t.d.add(k)
        elif len(stack) >= depth and stack[depth - 1]:
            t.e.add((stack[depth - 1], k))
        stack = stack + [None] * (depth - len(stack))
        stack.append(k)


# ---------------- npm family: lockfiles ----------------
def npm(repo, t):
    for lf in files(repo, "package-lock.json"):
        d = json.load(open(lf))
        pk = d.get("packages")
        if pk is None:  # lockfileVersion 1
            def walk(deps, parent):
                for n, e in (deps or {}).items():
                    if e.get("version", "").startswith("file:"):
                        continue
                    k = norm("npm", n, e.get("version"))
                    t.add(k, lf)
                    if parent is None:
                        pass
                    walk(e.get("dependencies"), k)
            walk(d.get("dependencies"), None)
            continue

        def resolve(frm, name):
            base = frm
            while True:
                cand = (base + "/node_modules/" + name) if base else "node_modules/" + name
                if cand in pk:
                    return cand
                if not base:
                    return None
                i = base.rfind("/node_modules/")
                base = base[:i] if i >= 0 else ""

        def key(path):
            e = pk[path]
            if e.get("link"):
                return None
            name = e.get("name") or path.split("node_modules/")[-1]
            return norm("npm", name, e.get("version"))
        for path, e in pk.items():
            if not path or e.get("link") or "node_modules/" not in path:
                continue
            k = key(path)
            if k:
                t.add(k, lf)
        for path, e in pk.items():
            if e.get("link"):
                continue
            deps = {**e.get("dependencies", {}), **e.get("optionalDependencies", {})}
            if "node_modules/" not in path:
                deps.update(e.get("devDependencies", {}))
            for n in deps:
                to = resolve(path, n)
                if not to:
                    continue
                tk = key(to)
                if not tk:
                    continue
                if "node_modules/" not in path:
                    t.d.add(tk)
                else:
                    fk = key(path)
                    if fk:
                        t.e.add((fk, tk))


def pnpm(repo, t):
    import yaml
    for lf in files(repo, "pnpm-lock.yaml"):
        docs = [x for x in yaml.safe_load_all(open(lf)) if isinstance(x, dict) and ("importers" in x or "packages" in x)]
        if not docs:
            continue
        d = max(docs, key=lambda x: len(x.get("packages") or {}))

        def split(k):
            k = k.split("(")[0].lstrip("/")
            i = k.rfind("@")
            return k[:i], k[i + 1:]
        for k in (d.get("packages") or {}):
            n, v = split(k)
            t.add(norm("npm", n, v), lf)
        for k, s in (d.get("snapshots") or d.get("packages") or {}).items():
            n, v = split(k)
            fk = norm("npm", n, v)
            for dn, dv in {**(s.get("dependencies") or {}), **(s.get("optionalDependencies") or {})}.items():
                if str(dv).startswith("link:"):
                    continue
                dv = str(dv).split("(")[0]
                if dv.startswith(dn + "@") or "@" in dv and not dv[0].isdigit():
                    nn, vv = split(dv)
                    t.e.add((fk, norm("npm", nn, vv)))
                else:
                    t.e.add((fk, norm("npm", dn, dv)))
        imps = d.get("importers") or {".": d}
        for imp in imps.values():
            for sec in ("dependencies", "devDependencies", "optionalDependencies"):
                for dn, spec in (imp.get(sec) or {}).items():
                    v = str(spec.get("version") if isinstance(spec, dict) else spec)
                    if v.startswith("link:") or v.startswith("file:"):
                        continue
                    v = v.split("(")[0]
                    if "@" in v and not v[0].isdigit():
                        nn, vv = split(v)
                        t.d.add(norm("npm", nn, vv))
                    else:
                        t.d.add(norm("npm", dn, v))


def parents(d, stop):
    while d != stop and len(d) > len(stop):
        yield d
        d = os.path.dirname(d)


def yarn(repo, t):
    for lf in files(repo, "yarn.lock"):
        text = open(lf).read()
        blocks = re.split(r"\n(?=\S)", text)
        resolved, entries = {}, []
        for b in blocks:
            head = b.split("\n")[0].rstrip(":")
            if head.startswith("#") or head.startswith("__metadata") or not head.strip():
                continue
            descs = [x.strip().strip('"') for x in head.split(",")]
            vm = re.search(r'\n  version:? "?([^"\n]+)"?', b)
            if not vm:
                continue
            ver = vm.group(1)
            ws = "@workspace:" in descs[0]
            if any(p in descs[0] for p in ("@link:", "@portal:", "@file:")):
                continue
            rm = re.search(r'\n  resolution: "?([^"\n]+)"?', b)
            real = rm.group(1) if rm else descs[0]
            name = real[: real.index("@", 1)]
            if not rm:
                am = re.match(r"^(@?[^@]+)@npm:(@?[^@]+)@", descs[0])
                if am:
                    name = am.group(2)
            k = "WS" if ws else norm("npm", name, ver)
            if not ws:
                t.add(k, lf)
                for x in descs:
                    resolved[x] = k
            deps = {}
            for sec in re.finditer(r"\n  (?:dependencies|optionalDependencies):\n((?:    .*\n?)*)", b):
                for dl in sec.group(1).splitlines():
                    m = re.match(r'\s+"?([^":\s]+(?:/[^":\s]+)?)"?:? "?([^"\n]+)"?', dl)
                    if m:
                        deps[m.group(1)] = m.group(2)
            entries.append((k, deps))
        if not any(k == "WS" for k, _ in entries):  # classic: package.json files under the lock's directory
            root = os.path.dirname(lf)
            for pj in glob.glob(root + "/**/package.json", recursive=True):
                if "/node_modules/" in pj:
                    continue
                if os.path.dirname(pj) != root and any(os.path.exists(os.path.join(dd, "yarn.lock")) for dd in parents(os.path.dirname(pj), root)):
                    continue  # belongs to a nested lock
                try:
                    pjd = json.load(open(pj))
                except Exception:
                    continue
                ds = {**(pjd.get("dependencies") or {}), **(pjd.get("devDependencies") or {}), **(pjd.get("optionalDependencies") or {})}
                entries.append(("WS", ds))
        for k, deps in entries:
            for n, spec in deps.items():
                for cand in (f"{n}@{spec}", f"{n}@npm:{spec}"):
                    if cand in resolved:
                        if k == "WS":
                            t.d.add(resolved[cand])
                        else:
                            t.e.add((k, resolved[cand]))
                        break


# ---------------- Cargo ----------------
def cargo(repo, t):
    for lf in files(repo, "Cargo.lock"):
        try:
            d = tomllib.load(open(lf, "rb"))
        except Exception as e:
            t.notes.append(f"unparseable {os.path.relpath(lf, repo)}: {e}")
            continue
        pk = d.get("package", [])
        byname = {}
        for p in pk:
            byname.setdefault(p["name"], []).append(p)

        def k(spec):
            parts = spec.split(" ")
            cands = byname.get(parts[0], [])
            if len(parts) > 1:
                cands = [p for p in cands if p["version"] == parts[1]] or cands
            p = cands[0]
            return None if "source" not in p else norm("cargo", p["name"], p["version"])
        for p in pk:
            fk = None if "source" not in p else norm("cargo", p["name"], p["version"])
            if fk:
                t.add(fk, lf)
            for dep in p.get("dependencies", []):
                tk = k(dep)
                if not tk:
                    continue
                if fk:
                    t.e.add((fk, tk))
                else:
                    t.d.add(tk)


# ---------------- Composer ----------------
def composer(repo, t):
    for lf in files(repo, "composer.lock"):
        d = json.load(open(lf))
        pk = (d.get("packages") or []) + (d.get("packages-dev") or [])
        ver = {p["name"].lower(): p["version"] for p in pk}
        for p in pk:
            fk = norm("composer", p["name"], p["version"])
            t.add(fk, lf)
            for n in (p.get("require") or {}):
                if n.lower() in ver:
                    t.e.add((fk, norm("composer", n, ver[n.lower()])))
        cj = os.path.join(os.path.dirname(lf), "composer.json")
        if os.path.exists(cj):
            c = json.load(open(cj))
            for n in {**(c.get("require") or {}), **(c.get("require-dev") or {})}:
                if n.lower() in ver:
                    t.d.add(norm("composer", n, ver[n.lower()]))


# ---------------- Python ----------------
def uv(repo, t):
    for lf in files(repo, "uv.lock"):
        try:
            d = tomllib.load(open(lf, "rb"))
        except Exception as e:
            t.notes.append(f"unparseable {os.path.relpath(lf, repo)}: {e}")
            continue
        pk = d.get("package", [])
        vers = {}
        for p in pk:
            vers.setdefault(pyname(p["name"]), []).append(p.get("version"))
        local = {pyname(p["name"]) for p in pk if any(x in p.get("source", {}) for x in ("editable", "virtual", "directory"))}

        def k(n, v=None):
            nn = pyname(n)
            if nn in local:
                return None
            return norm("pypi", n, v or (vers.get(nn) or [None])[0])
        for p in pk:
            fk = k(p["name"], p.get("version"))
            if fk:
                t.add(fk, lf)
            deps = list(p.get("dependencies", []))
            for g in (p.get("optional-dependencies") or {}).values():
                deps += g
            for g in (p.get("dev-dependencies") or {}).values():
                deps += g
            for dep in deps:
                tk = k(dep["name"], dep.get("version"))
                if not tk:
                    continue
                if fk:
                    t.e.add((fk, tk))
                else:
                    t.d.add(tk)


def poetry(repo, t):
    for lf in files(repo, "poetry.lock"):
        try:
            d = tomllib.load(open(lf, "rb"))
        except Exception as e:
            t.notes.append(f"unparseable {os.path.relpath(lf, repo)}: {e}")
            continue
        pk = d.get("package", [])
        ver = {pyname(p["name"]): p["version"] for p in pk}
        for p in pk:
            if (p.get("source") or {}).get("type") in ("directory", "file"):
                continue
            fk = norm("pypi", p["name"], p["version"])
            t.add(fk, lf)
            for n in (p.get("dependencies") or {}):
                if pyname(n) in ver:
                    t.e.add((fk, norm("pypi", n, ver[pyname(n)])))
        pp = os.path.join(os.path.dirname(lf), "pyproject.toml")
        if os.path.exists(pp):
            c = tomllib.load(open(pp, "rb"))
            names = [re.split(r"[\s<>=!~;\[(]", dep, maxsplit=1)[0] for dep in (c.get("project", {}).get("dependencies") or [])]
            tp = c.get("tool", {}).get("poetry", {})
            names += list((tp.get("dependencies") or {}).keys()) + list((tp.get("dev-dependencies") or {}).keys())
            for g in (tp.get("group") or {}).values():
                names += list((g.get("dependencies") or {}).keys())
            for g in (c.get("dependency-groups") or {}).values():
                names += [re.split(r"[\s<>=!~;\[(]", x, maxsplit=1)[0] for x in g if isinstance(x, str)]
            for n in names:
                if pyname(n) in ver:
                    t.d.add(norm("pypi", n, ver[pyname(n)]))


def pipfile(repo, t):
    for lf in files(repo, "Pipfile.lock"):
        d = json.load(open(lf))
        for sec in ("default", "develop"):
            for n, e in (d.get(sec) or {}).items():
                v = (e.get("version") or "").lstrip("=")
                if not v:
                    continue  # editable or VCS entry
                k = norm("pypi", n, v)
                t.add(k, lf)


def requirements(repo, t):
    """requirements.txt pins only what it pins; the rest is resolved with uv (a resolver, not a lock)."""
    for lf in files(repo, "requirements*.txt"):
        for l in open(lf):
            l = l.split("#")[0].strip()
            m = re.match(r"^([A-Za-z0-9_.\-]+)(\[[^\]]*\])?\s*==\s*([^\s;]+)", l)
            if m:
                k = norm("pypi", m.group(1), m.group(3))
                t.add(k, lf)
                t.d.add(k)


# ---------------- NuGet: packages.lock.json, else dotnet restore's project.assets.json ----------------
def nuget(repo, t):
    locks = files(repo, "packages.lock.json")
    for lf in locks:
        d = json.load(open(lf))
        for fw, deps in (d.get("dependencies") or {}).items():
            res = {n.lower(): e.get("resolved") for n, e in deps.items() if e.get("type") != "Project"}
            for n, e in deps.items():
                if e.get("type") == "Project":
                    continue
                fk = norm("nuget", n, e.get("resolved"))
                t.add(fk, lf)
                if e.get("type") == "Direct":
                    t.d.add(fk)
                for dn in (e.get("dependencies") or {}):
                    if res.get(dn.lower()):
                        t.e.add((fk, norm("nuget", dn, res[dn.lower()])))
    if locks:
        return
    assets = S + "/truth/assets-" + os.path.basename(repo)
    if not os.path.isdir(assets):
        w = S + "/work/dotnet-" + os.path.basename(repo)
        shutil.rmtree(w, ignore_errors=True)
        subprocess.run(["rsync", "-a", "--exclude", ".prism", "--exclude", ".grove", "--exclude", ".git", repo + "/", w + "/"])
        img = os.environ.get("CMP_DOTNET", "mcr.microsoft.com/dotnet/sdk:10.0")
        projs = [os.path.relpath(p, repo) for p in files(repo, "*.csproj")]
        script = " ; ".join(f"dotnet restore '{p}' >/dev/null 2>&1 || echo FAILED {p}" for p in projs)
        r = run(["docker", "run", "--rm", "-v", w + ":/p", "-w", "/p", img, "bash", "-c", script])
        if r.stdout.strip():
            t.notes.append("dotnet restore: " + r.stdout.strip()[-800:])
        os.makedirs(assets)
        for a in glob.glob(w + "/**/project.assets.json", recursive=True):
            shutil.copy(a, os.path.join(assets, os.path.relpath(a, w).replace("/", "__")))
        shutil.rmtree(w, ignore_errors=True)
    for a in sorted(glob.glob(assets + "/*.json")):
        d = json.load(open(a))
        src = os.path.basename(a).replace("__", "/")
        libs = {k: v for k, v in (d.get("libraries") or {}).items() if v.get("type") == "package"}
        for key in libs:
            n, v = key.split("/")
            t.add(norm("nuget", n, v), src)
        for fw, targ in (d.get("targets") or {}).items():
            vers = {k.split("/")[0].lower(): k.split("/")[1] for k, v in targ.items() if v.get("type") == "package"}
            for key, v in targ.items():
                if v.get("type") != "package":
                    continue
                fk = norm("nuget", *key.split("/"))
                for dn in (v.get("dependencies") or {}):
                    if dn.lower() in vers:
                        t.e.add((fk, norm("nuget", dn, vers[dn.lower()])))
        for fw, g in (d.get("projectFileDependencyGroups") or {}).items():
            for spec in g:
                n = spec.split(" ")[0].lower()
                for key in libs:
                    if key.split("/")[0].lower() == n:
                        t.d.add(norm("nuget", *key.split("/")))


# ---------------- Swift: Package.resolved ----------------
def swift(repo, t):
    for lf in files(repo, "Package.resolved"):
        d = json.load(open(lf))
        pins = d.get("pins") or (d.get("object") or {}).get("pins") or []
        for p in pins:
            loc = p.get("location") or p.get("repositoryURL") or ""
            st = p.get("state") or {}
            v = st.get("version") or st.get("revision")
            name = re.sub(r"^https?://|^git@|\.git$", "", loc).replace(":", "/")
            t.add(norm("swift", name, v), lf)


# ---------------- Conan: conan.lock ----------------
def conan(repo, t):
    for lf in files(repo, "conan.lock"):
        d = json.load(open(lf))
        for sec in ("requires", "build_requires", "python_requires"):
            for r in d.get(sec) or []:
                ref = r.split("#")[0]
                n, v = ref.split("/", 1)
                v = v.split("@")[0]
                t.add(norm("conan", n, v), lf + (" [build_requires]" if sec != "requires" else ""))


# ---------------- vcpkg: vcpkg.json + the registry at builtin-baseline ----------------
def vcpkg_get(commit, path):
    cache = S + "/truth/vcpkg-cache/" + commit + "/" + path.replace("/", "__")
    if os.path.exists(cache):
        return json.load(open(cache))
    url = f"https://raw.githubusercontent.com/microsoft/vcpkg/{commit}/{path}"
    try:
        data = urllib.request.urlopen(url, timeout=60).read()
    except Exception:
        return None
    os.makedirs(os.path.dirname(cache), exist_ok=True)
    open(cache, "wb").write(data)
    return json.loads(data)


def vcpkg(repo, t):
    for lf in files(repo, "vcpkg.json"):
        m = json.load(open(lf))
        base = m.get("builtin-baseline")
        if not base:
            t.notes.append("vcpkg.json without builtin-baseline")
            continue
        bl = (vcpkg_get(base, "versions/baseline.json") or {}).get("default", {})
        over = {o["name"]: o.get("version") or o.get("version-string") or o.get("version-semver") or o.get("version-date") for o in m.get("overrides") or []}

        def ver(n):
            if n in over:
                return over[n]
            b = bl.get(n) or {}
            return b.get("baseline")
        seen = set()

        def deps_of(man, feats=None):
            out = []
            for dd in man.get("dependencies") or []:
                if isinstance(dd, str):
                    out.append(dd)
                elif not dd.get("host"):
                    out.append(dd["name"])
            return out

        def walk(n, frm):
            if n.startswith("vcpkg-") or n == m.get("name"):
                return  # vcpkg's own helper ports and the project itself
            k = norm("vcpkg", n, ver(n))
            if frm:
                t.e.add((frm, k))
            if n in seen:
                return
            seen.add(n)
            t.add(k, lf if not frm else lf + " (port " + frm.split(":")[1].split("@")[0] + ")")
            pm = vcpkg_get(base, f"ports/{n}/vcpkg.json") or {}
            for d2 in deps_of(pm):
                walk(d2, k)
        direct = deps_of(m)
        for feat in (m.get("features") or {}).values():
            pass  # features are opt-in; counted separately below
        for n in direct:
            walk(n, None)
            t.d.add(norm("vcpkg", n, ver(n)))
        for fname, feat in (m.get("features") or {}).items():
            for n in deps_of(feat):
                if n == m.get("name"):
                    continue
                t.notes.append(f"opt-in feature {fname} (not counted): {n}")


def selfnames(repo):
    out = set()
    for f in files(repo, "go.mod"):
        for l in open(f):
            if l.startswith("module "):
                out.add("go:" + l.split()[1].lower())
    for f in files(repo, "pom.xml"):
        try:
            import xml.etree.ElementTree as ET
            r = ET.parse(f).getroot()
            ns = {"m": "http://maven.apache.org/POM/4.0.0"}
            a = r.find("m:artifactId", ns)
            g = r.find("m:groupId", ns) if r.find("m:groupId", ns) is not None else r.find("m:parent/m:groupId", ns)
            out.add(f"maven:{g.text}/{a.text}")
        except Exception:
            pass
    for f in files(repo, "package.json"):
        try:
            n = json.load(open(f)).get("name")
            if n:
                out.add("npm:" + n)
        except Exception:
            pass
    for f in files(repo, "Cargo.toml"):
        try:
            n = tomllib.load(open(f, "rb")).get("package", {}).get("name")
            if n:
                out.add("cargo:" + n.lower())
        except Exception:
            pass
    for f in files(repo, "composer.json"):
        try:
            n = json.load(open(f)).get("name")
            if n:
                out.add("composer:" + n.lower())
        except Exception:
            pass
    for f in files(repo, "pyproject.toml"):
        try:
            c = tomllib.load(open(f, "rb"))
            n = c.get("project", {}).get("name") or c.get("tool", {}).get("poetry", {}).get("name")
            if n:
                out.add("pypi:" + pyname(n))
        except Exception:
            pass
    for f in files(repo, "*.csproj"):
        out.add("nuget:" + os.path.basename(f)[:-7].lower())
    return out


FN = {"go": go, "maven": maven, "gradle": gradle, "npm": npm, "pnpm": pnpm, "yarn": yarn, "cargo": cargo,
      "composer": composer, "uv": uv, "poetry": poetry, "pipfile": pipfile, "requirements": requirements,
      "nuget": nuget, "swift": swift, "conan": conan, "vcpkg": vcpkg}
ECO_OF = {"go": "go", "maven": "maven", "gradle": "maven", "npm": "npm", "pnpm": "npm", "yarn": "npm", "cargo": "cargo",
          "composer": "composer", "uv": "pypi", "poetry": "pypi", "pipfile": "pypi", "requirements": "pypi",
          "nuget": "nuget", "swift": "swift", "conan": "conan", "vcpkg": "vcpkg"}


LIGHT = {"go": "go.mod", "npm": "package-lock.json", "pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock", "cargo": "Cargo.lock",
         "composer": "composer.lock", "uv": "uv.lock", "poetry": "poetry.lock", "pipfile": "Pipfile.lock",
         "requirements": "requirements*.txt", "swift": "Package.resolved", "conan": "conan.lock", "vcpkg": "vcpkg.json"}


def corpora():
    out = {}
    for l in open(os.path.join(os.path.dirname(__file__), "corpora.txt")):
        if l.strip():
            n, kinds = l.split()
            out[n] = kinds.split(",")
    return out


if __name__ == "__main__":
    os.makedirs(S + "/truth", exist_ok=True)
    cs = corpora()
    for n in sys.argv[1:] or cs:
        repo = os.path.join(C, n)
        t = T(repo)
        kinds = list(cs[n])
        for kind, fname in LIGHT.items():
            if kind not in kinds and files(repo, fname):
                kinds.append(kind)
        if "nuget" not in kinds and files(repo, "packages.lock.json"):
            kinds.append("nuget")
        for kind in kinds:
            FN[kind](repo, t)
        out = t.dump()
        out["self"] = sorted(selfnames(repo))
        out["ecosystems"] = sorted({ECO_OF[k] for k in kinds})
        out["kinds"] = kinds
        json.dump(out, open(os.path.join(S, "truth", n + ".json"), "w"), indent=0)
        print(f"{n:18} packages {len(t.p):5} direct {len(t.d):4} edges {len(t.e):6} notes {len(t.notes)}", flush=True)
