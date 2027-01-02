"""Compare portable CI to the ordinary builder from independent job directories."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time

from ci_transfer import transfer


class FreshCI:
    def __init__(self, root, cli, repository):
        self.cli = cli
        self.repository = repository
        self.root = root / "fresh-ci"
        self.receiver = self.root / "receiver"
        self.receiver.mkdir(mode=0o700, parents=True)
        uid = os.geteuid()
        (self.receiver / "access.json").write_text(json.dumps(
            dict(Repository=repository, Readers=[uid], Writers=[uid])))
        self.archive = self.root / "archive"

    def call(self, command, *args, cache=None):
        env = dict(os.environ)
        if cache is None:
            # The receiver gets no toolchain, source or private cache parameter.
            env.pop("PRISM_CACHE_DIR", None)
            env.update(PATH="", PRISM_PARTS_TYPESCRIPT="/absent")
            args = ("-store", self.receiver, *args)
        else:
            env.update(PRISM_CACHE_DIR=str(cache))
        proc = subprocess.run([self.cli, command, "-repository", self.repository, *args],
                              capture_output=True, env=env)
        if proc.returncode:
            raise RuntimeError(proc.stderr.decode())
        return json.loads(proc.stdout)

    def update(self, tree, options, expected, *, recover=False):
        with tempfile.TemporaryDirectory(dir=tree.parent) as checkout, tempfile.TemporaryDirectory(dir=self.root) as job:
            checkout, job = Path(checkout), Path(job)
            shutil.copytree(tree, checkout, dirs_exist_ok=True)
            cache, bundle, inbox = job / "cache", job / "bundle", job / "inbox"
            plan = self.call("ci-plan")
            (job / "plan").write_text(json.dumps(plan))
            args = ["-repo", checkout, "-plan", job / "plan", "-to", bundle, "-resolver", *options]
            start = time.monotonic()
            if recover:
                (job / "base").write_text(json.dumps(self.call("ci-base")))
                args.extend(["-recover-from", job / "base"])
            elif plan["Action"] == "delta":
                key = plan["CacheKey"]
                shutil.copytree(self.archive / key, cache / key)
            restored = time.monotonic()
            result = self.call("ci", *args, cache=cache)
            indexed = time.monotonic()
            key = result["CacheKey"]
            if not result["Unchanged"] or recover and not (self.archive / key).exists():
                shutil.copytree(cache / key, self.archive / key)
            saved = time.monotonic()
            if result["Unchanged"]:
                if result["Snapshot"] != plan["Base"] or bundle.exists():
                    raise RuntimeError("no-op advanced or emitted a publication")
                if recover and not (cache / key / "CHECKPOINT").is_file():
                    raise RuntimeError("recovery did not recreate checkpoint")
                offer, need = {"Bytes": 0}, {"Bytes": 0}
            else:
                offer = transfer(bundle, inbox, result)
                response = self.call("ci-plan", "-from", inbox)
                need = transfer(bundle, inbox, result, response)
                if offer["Bytes"] + need["Bytes"] != result["Bytes"]:
                    raise RuntimeError("transfer totals differ")
                accepted = self.call("receive", "-from", inbox)
                if any(accepted[k] != result[k] for k in ("Snapshot", "Objects", "Bytes", "Revisions")):
                    raise RuntimeError("receiver and builder disagree")
            received = time.monotonic()
            if expected is not None and result["Snapshot"] != expected:
                raise RuntimeError(("publication differs from persistent builder", expected, result["Snapshot"]))
            index = result["Index"]
        # Both the fresh checkout and the job-local cache are gone.
        if not self.call("verify", "-snapshot", result["Snapshot"])["Verified"]:
            raise RuntimeError("offline verification failed")
        row = dict(snapshot=result["Snapshot"], mode=index["Mode"], parsed=index["Parsed"],
                   files=index["Files"], offer=offer["Bytes"], payload=need["Bytes"],
                   cache_bytes=sum(f.stat().st_size for f in (self.archive / key).rglob("*") if f.is_file()),
                   restore_ms=round(1000*(restored-start), 2), build_stage_ms=round(1000*(indexed-restored), 2),
                   save_ms=round(1000*(saved-indexed), 2), upload_receive_ms=round(1000*(received-saved), 2))
        with (self.root / "samples.jsonl").open("a") as log:
            print(json.dumps(row), file=log)
        return row


def run():
    root = Path(__file__).resolve().parents[2]
    with tempfile.TemporaryDirectory() as folder:
        work = Path(folder)
        tree = work / "source"
        for language in ["go", "ts", "java", "cpp", "swift"]:
            shutil.copytree(root / "internal/parts/testdata/mixed/probes" / language, tree / language)
            (tree / language / "Makefile").touch()
        ci = FreshCI(work, root / "bin/prism-ci", "demo")
        for label, change, parsed in [("initial", None, 16), ("unchanged", None, 0),
                                      ("edit", "right", 1), ("recovery", "left", 16),
                                      ("recover-identical", None, 16), ("after-recovery", "right", 1)]:
            path = tree / "go/route.go"
            if change:
                old, new = ("Left", "Right") if change == "right" else ("Right", "Left")
                path.write_text(path.read_text().replace("Go" + old, "Go" + new))
            if label == "recover-identical":
                shutil.rmtree(ci.archive)
            row = ci.update(tree, ["-check"], None, recover=label.startswith("recover"))
            if row["parsed"] != parsed:
                raise RuntimeError(row)
            for side in ("left", "right"):
                hits = ci.call("callers", "Go" + side.title())["References"]
                if bool(hits) != (side == (change or "left")):
                    raise RuntimeError((label, side, hits))
            print(json.dumps(dict(label=label, **row)), flush=True)
        audit = ci.call("scrub", "-history")
        if audit["Revisions"] != 4 or audit["SealHits"] != 0:
            raise RuntimeError(audit)


if __name__ == "__main__":
    run()
