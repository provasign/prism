"""Offline qualification of the trusted exporters and compiled call overlays."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
CLI = ROOT / "bin/prism-ci"
MODULE = "example.org/app"


def run(work):
    repo, db, replica = (work / name for name in ["repo", "db", "replica"])
    shutil.copytree(ROOT / "internal/parts/testdata/toolchains", repo)
    # An external package exposes a type belonging to the workspace.
    # The shared Go importer must keep that type identical across the boundary.
    ext = work / "external"
    ext.mkdir()
    (ext / "go.mod").write_text("module example.org/dep\n\ngo 1.26\n")
    (ext / "dep.go").write_text('package dep\nimport "example.org/app/shared"\n'
                                'func Value() shared.Token { return shared.Token{} }\n')
    (repo / "go.mod").write_text("module " + MODULE + "\n\ngo 1.26\n\n"
        "require example.org/dep v0.0.0\nreplace example.org/dep => ../external\n")
    (repo / "shared").mkdir()
    (repo / "shared/token.go").write_text("package shared\ntype Token struct{ N int }\n")
    (repo / "app.go").write_text('package app\nimport ("example.org/dep"; "example.org/app/shared")\n'
        'func Read(v shared.Token) int { return v.N }\nfunc Use() int { return Read(dep.Value()) }\n')
    env = dict(os.environ, GOWORK="off", GOPROXY="off", GOTOOLCHAIN="local")
    go = json.loads(subprocess.check_output(["python3", "-B", ROOT / "scripts/parts/go-context.py",
                                             repo, "--exports"], env=env))
    assert len(go["targets"]) == 2
    ts = json.loads(subprocess.check_output(["node", ROOT / "scripts/parts/ts-context.cjs", repo, "tsconfig.json"]))
    # Check the same project graph using the TypeScript solution builder in an isolated tree.
    reference = work / "reference"
    shutil.copytree(repo,reference)
    compiler = Path(os.environ.get("PRISM_PARTS_TYPESCRIPT", ROOT / "bin/node_modules/typescript/lib/typescript.js"))
    subprocess.run(["node", compiler.with_name("tsc.js"), "-b", "tsconfig.json"], cwd=reference, check=True)
    model = json.loads((repo / "llvm.json").read_text())
    model["targets"].extend(ts["targets"] + go["targets"])
    cfg = work / "model.json"
    cfg.write_text(json.dumps(model))
    opts = ["-repo", repo, "-native-context", cfg, "-buckets", "3", "-memory-mib", "2048"]

    def call(command, *args, store=db, offline=False, fail=False):
        proc = subprocess.run([CLI, command, "-store", store, *args], capture_output=True,
                             env=dict(env,PATH="",PRISM_PARTS_TYPESCRIPT="/absent") if offline else env)
        if fail:
            assert proc.returncode != 0 and fail.encode() in proc.stderr, proc.stderr
            return
        if proc.returncode:
            raise RuntimeError(proc.stderr.decode())
        return json.loads(proc.stdout)

    server = work / "server"
    server.mkdir(mode=0o700)
    uid = os.geteuid()
    (server / "access.json").write_text(json.dumps(dict(Repository="mixed", Readers=[uid], Writers=[uid])))
    published = {}
    ci = None
    if os.environ.get("PRISM_PARTS_TEST_CI") == "1":
        from ci_replay import FreshCI
        ci = FreshCI(work, CLI, "mixed")

    def update(label, expect, check=False):
        data = call("index", *opts, "-resolver", *(["-check"] if check else []))
        actual = data["Native"]["Recompiled"] or []
        assert set(actual) == set(expect), (label, data)
        key = data["Snapshot"]
        if key not in published:
            upload = work / ("upload-" + label)
            parent = published[next(reversed(published))] if published else ""
            staged = call("stage", "-to", upload, "-repository", "mixed", "-base", parent, offline=True)
            received = call("receive", "-from", upload, "-repository", "mixed", store=server, offline=True)
            assert staged == received
            published[key] = received["Snapshot"]
        if ci:
            data["ci"] = ci.update(repo, [*opts[2:], "-check"], published[key])
        print(json.dumps([label,data]),flush=True)
        return data["Snapshot"]

    def binding(name, target, source, store=db, key=""):
        items = call("callers","-snapshot",key,name,store=store,offline=store==replica)["References"] or []
        items = [r for r in items if r["From"].endswith("::"+source)]
        assert len(items)==1 and items[0]["Source"]=="native" and items[0]["To"].endswith("::"+target),items

    def edit(path, old, new):
        p = repo / path
        text = p.read_text()
        assert text.count(old)==1
        p.write_text(text.replace(old,new))

    first = update("first", [t["name"] for t in model["targets"]], True)
    assert update("reuse",[])==first
    binding("Read","Read","Use")
    binding("twice","twice","render")
    binding("increment","increment","run")
    binding("step","step","advance")
    binding("scale","scale","renderCpp")
    edit("cpp/main.cpp", "scale(x)", "scale(double(x))")
    update("overload",["CPP"])
    binding("scale","scale#2","renderCpp")
    edit("rust/lib.rs","util::increment","util::reduce")
    update("rust",["Rust"])
    binding("reduce","reduce","run")
    edit("c/core.c","x+1","x+2")
    update("c-provider",["Core","Client"])
    edit("lib/math.ts","value*2","value+value")
    update("ts-provider",["lib/tsconfig.json","ui/tsconfig.json"])
    edit("ui/main.ts","twice as scale","triple as scale")
    update("ts-client",["ui/tsconfig.json"])
    binding("triple","triple","render")
    edit("shared/token.go","N int","N int; Spare int")
    # Re-export the compiled external dependency for the new public shape.
    fresh = json.loads(subprocess.check_output(["python3","-B", ROOT / "scripts/parts/go-context.py",
                                               repo,"--exports"],env=env))
    model["targets"] = [t for t in model["targets"] if t["language"]!="go"]+fresh["targets"]
    cfg.write_text(json.dumps(model))
    last = update("go-provider",[MODULE+"/shared",MODULE],True)
    assert call("verify",*opts)["ComparedToSource"]
    print(json.dumps(["sync",call("sync","-to",replica)]))
    assert call("verify",store=replica,offline=True)["Verified"]
    binding("scale","scale","renderCpp",replica,first)
    binding("scale","scale#2","renderCpp",replica,last)
    binding("triple","triple","render",replica,last)
    binding("reduce","reduce","run",replica,last)
    assert len(published) == 7
    for key, public in published.items():
        opts_public = ["-repository", "mixed", "-snapshot", public]
        assert call("verify", *opts_public, store=server, offline=True)["Verified"]
        for name in ("Read", "twice", "triple", "increment", "reduce", "step", "scale"):
            want = call("callers", "-snapshot", key, name, store=replica, offline=True)
            got = call("callers", *opts_public, name, store=server, offline=True)
            assert want.pop("Freshness")["State"] == got.pop("Freshness")["State"] == "unknown"
            assert got == dict(want, Snapshot=public), (key, name)
    prev=(repo/"base.json").read_bytes()
    (repo/"base.json").write_bytes(prev+b" ")
    call("index",*opts,fail="build input")
    (repo/"base.json").write_bytes(prev)
    edit("rust/lib.rs","util::reduce","util::missing")
    call("index",*opts,fail="compile rust/lib.rs")
    edit("rust/lib.rs","util::missing","util::reduce")
    edit("cpp/main.cpp","scale(double(x))","missing(x)")
    call("index",*opts,fail="compile cpp/main.cpp")
    edit("cpp/main.cpp","missing(x)","scale(double(x))")
    edit("ui/main.ts","scale(4)","scale('wrong')")
    call("index",*opts,fail="TypeScript")
    edit("ui/main.ts","scale('wrong')","scale(4)")
    archive = next(a for t in model["targets"] for a in t.get("exports",{}).values())
    archive["sha256"]=hashlib.sha256(b"wrong archive").hexdigest()
    cfg.write_text(json.dumps(model))
    call("index",*opts,fail="Go export")
    assert call("status")["Snapshot"]==last
    print(json.dumps(["verified",last]))


if __name__=="__main__":
    with tempfile.TemporaryDirectory() as tmp:
        run(Path(tmp))
