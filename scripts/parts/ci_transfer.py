"""Copy the CI offer or the receiver's exact remaining file list.

Use only a private staging directory. The source is the public bundle, never
the cache or the source checkout. This helper models a two-step transport.
"""
import argparse
import json
import os
from pathlib import Path
import re
import shutil


def transfer(bundle, inbox, result, plan=None):
    if result["Unchanged"]:
        raise ValueError("unchanged build has no upload")
    header = bundle / "PUBLICATION"
    if bundle.is_symlink() or header.is_symlink() or not header.is_file():
        raise ValueError("expected private staging directory and regular envelope")
    envelope = json.loads(header.read_bytes())
    offered = set(result["Offer"])
    files = {item.name for item in bundle.iterdir()}
    if (envelope["Snapshot"] != result["Snapshot"] or
            not {"PUBLICATION", result["Snapshot"]} <= offered <= files or
            len(offered) != len(result["Offer"]) or
            len(files) != result["Objects"] or
            any(not re.fullmatch("[0-9a-f]{64}", n) for n in files - {"PUBLICATION"})):
        raise ValueError("wrong bundle or invalid offer")
    if plan is None:
        inbox.mkdir(mode=0o700)
        names = offered
    else:
        names = set(plan["Need"])
        if (plan["Action"] != "upload" or plan["Snapshot"] != result["Snapshot"] or
                plan["Repository"] != envelope["Repository"] or plan["Base"] != envelope["Parent"] or
                names != files - offered or len(names) != len(plan["Need"])):
            raise ValueError("receiver requested a different publication or an unexpected file")
        if (inbox.is_symlink() or {p.name for p in inbox.iterdir()} != offered or
                any(p.is_symlink() or not p.is_file() for p in inbox.iterdir())):
            raise ValueError("wrong receiver inbox")
    size = 0
    for name in sorted(names):
        src = bundle / name
        if src.is_symlink() or not src.is_file():
            raise ValueError("expected regular staged object")
        with src.open("rb") as source, (inbox / name).open("xb") as dest:
            shutil.copyfileobj(source, dest)
            size += dest.tell()
    return {"Objects": len(names), "Bytes": size}


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ["bundle", "inbox", "result"]:
        parser.add_argument(name, type=Path)
    parser.add_argument("--plan", type=Path, help="upload response from ci-plan -from")
    args = parser.parse_args()
    plan = json.loads(args.plan.read_bytes()) if args.plan else None
    print(json.dumps(transfer(args.bundle, args.inbox, json.loads(args.result.read_bytes()), plan)))
