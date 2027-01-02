"""Pin explicitly selected, trusted task outputs in a private Java model."""
import argparse
import hashlib
import json
import os
from pathlib import Path
from zipfile import ZipFile, BadZipFile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("model", type=Path, help="original Gradle export")
    parser.add_argument("output", type=Path, help="new private file outside the checkout")
    parser.add_argument("--jar", action="append", required=True, metavar="TASK=FILE",
                        help="matching task jar from a trusted build (repeatable)")
    args = parser.parse_args()
    try:
        data = json.loads(args.model.read_bytes())
        if data["version"] != 1:
            parser.error("expected Java model v1")
        tasks = {row["task"]: row for row in data["targets"]}
        if len(tasks) != len(data["targets"]):
            parser.error("duplicate task in export")
        for spec in args.jar:
            name, sep, jar = spec.partition("=")
            if not sep or not jar or name not in tasks:
                parser.error("expected a known TASK=FILE")
            if "binarySupport" in tasks[name]:
                parser.error("task already has a support pin")
            file = Path(jar).resolve(strict=True)
            if file.suffix != ".jar" or not file.is_file():
                parser.error("expected a regular .jar")
            with file.open("rb") as stream:
                with ZipFile(stream) as archive:
                    if not any(f.filename.endswith(".class") for f in archive.infolist()):
                        parser.error("expected a jar with class files")
                stream.seek(0)
                digest = hashlib.sha256()
                for chunk in iter(lambda: stream.read(1 << 20), b""):
                    digest.update(chunk)
            tasks[name]["binarySupport"] = {"jar": str(file), "sha256": digest.hexdigest()}
        payload = json.dumps(data, indent=2) + "\n"
        # Never replace an existing build export or follow an output symlink.
        with os.fdopen(os.open(args.output, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600),
                       "w", encoding="utf-8") as out:
            out.write(payload)
    except (OSError, ValueError, AttributeError, TypeError, KeyError, BadZipFile) as error:
        parser.error("cannot prepare model, check export, archives and output path (" +
                     type(error).__name__ + ")")


if __name__ == "__main__":
    main()
