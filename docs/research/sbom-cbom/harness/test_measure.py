import contextlib
import gzip
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

import compare
import measure
import score_bearer
import truth

sys.path.insert(0, str(Path(__file__).parent / "other-tools"))
from resolvesplit import score


class Scores(unittest.TestCase):
    def test_removed_predictions(self):
        counts = score({"hit", "pinned"}, {"hit", "pinned", "extra", "unknown"},
                       {"hit": {"resolved"}, "extra": {"resolved"}, "pinned": {"resolved", "locked"}})
        self.assertEqual(counts, {"tp": 1, "fp": 1, "fn": 1})

    def test_package_report(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(compare, "S", tmp), patch.object(truth, "S", tmp):
            base = Path(tmp)
            (base / "truth").mkdir()
            (base / "out").mkdir()
            (base / "truth/demo.json").write_text(json.dumps({
                "packages": {"pypi:a@1.0": ["a"], "pypi:b@1": ["b"]}, "ecosystems": ["pypi"],
                "self": [], "direct": ["pypi:a@1"], "edges": [["pypi:a@1.0", "pypi:b@1"]]}))
            report = base / "out/demo.prism.json"
            report.write_text('{"bomFormat":"CycloneDX","components":[{"purl":"pkg:pypi/a@1.0.0"}]}')
            row = compare.compare("demo")["tools"]["prism"]
            self.assertEqual((row["tp"], row["edge_recall"], row["direct_recall"]), (1, 0, 0))
            report.with_suffix(".time").write_text("rc=1 0.5")
            self.assertIsNone(compare.load_tool("demo", "prism", set(), set(), set()))

    def test_site_types_and_absent_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "repos.txt").write_text("demo\n")
            (root / "crypto-reference.json").write_text('[{"repo":"demo","file":"f","line":1,"api":"rsa","what":"rsa"}]')
            with self.assertRaises(FileNotFoundError):
                measure.measure(root, root, "")
            with gzip.open(root / "demo.json.gz", "wt") as stream:
                json.dump({"sites": [{"file": "f", "line": 1, "decision": "not-asset"}],
                           "assets": [{"sites": [{"file": "f", "line": 2}]}]}, stream)
            self.assertEqual(measure.measure(root, root, "")["rows"], ["11101000"])

    def test_fourth_set_label_comparison(self):
        record = json.loads(score_bearer.SAVED.read_bytes())
        self.assertEqual(score_bearer.score(record)["qv"], [283, 73, 64, 72])
        self.assertEqual(sum(len(r["findings"]) for r in record["reports"].values()), 74)
        saved = json.loads((score_bearer.SAVED.parent / "v2.12.0.json").read_bytes())
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            measure.report(score_bearer.ROOT, saved)
        self.assertIn("qv,283,178,174,162,160,139,135,106,103\n", out.getvalue())

    def test_recount(self):
        for i, expected in enumerate([(319, 73, 55), (211, 76, 46), (317, 103, 69), (283, 186, 126), (283, 185, 125)], 1):
            root = measure.DATA / measure.SETS[min(i, 4) - 1]
            # Raw reports stay out of the repository (.gitignore): recount
            # from the compact per-row records saved beside the others.
            filename = "fixed.json" if i == 5 else f"set{i}.json"
            saved = json.loads((measure.DATA / "checks-2026-12-18" / filename).read_text())
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                measure.report(root, saved)
            row = next(s for s in out.getvalue().splitlines() if s.startswith("qv,")).split(",")
            self.assertEqual(tuple(int(row[k]) for k in (1, 4, 8)), expected)


if __name__ == "__main__":
    unittest.main()
