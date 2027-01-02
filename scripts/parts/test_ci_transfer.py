"""Sender-side transport rejection tests. Receiver checks remain independent."""
import json
from pathlib import Path
import tempfile
import unittest

from ci_transfer import transfer


class TransferTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.bundle = Path(temp.name) / "bundle"
        self.bundle.mkdir()
        self.inbox = Path(temp.name) / "inbox"
        self.snapshot, self.payload = "a"*64, "b"*64
        envelope = dict(Repository="demo", Snapshot=self.snapshot, Parent="")
        (self.bundle / "PUBLICATION").write_text(json.dumps(envelope))
        (self.bundle / self.snapshot).write_bytes(b"root")
        (self.bundle / self.payload).write_bytes(b"payload")
        self.result = dict(Unchanged=False, Objects=3, Offer=["PUBLICATION", self.snapshot], Snapshot=self.snapshot)
        self.plan = dict(Action="upload", Base="", Repository="demo", Snapshot=self.snapshot, Need=[self.payload])

    def test_wrong_request_copies_nothing(self):
        transfer(self.bundle, self.inbox, self.result)
        for change in [dict(Action="checkpoint"), dict(Base="f"*64), dict(Repository="other"),
                       dict(Snapshot="f"*64), dict(Need=[]), dict(Need=["../private"]),
                       dict(Need=[self.payload]*2), dict(Need=[self.snapshot])]:
            with self.subTest(change=change), self.assertRaises(ValueError):
                transfer(self.bundle, self.inbox, self.result, dict(self.plan, **change))
            self.assertEqual(set(p.name for p in self.inbox.iterdir()), set(self.result["Offer"]))
        self.assertEqual(transfer(self.bundle, self.inbox, self.result, self.plan), {"Objects": 1, "Bytes": 7})

    def test_symlink(self):
        transfer(self.bundle, self.inbox, self.result)
        path = self.bundle / self.payload
        path.unlink()
        path.symlink_to(self.bundle / "PUBLICATION")
        with self.assertRaises(ValueError):
            transfer(self.bundle, self.inbox, self.result, self.plan)
        self.assertFalse((self.inbox / self.payload).exists())

    def test_extra_file(self):
        (self.bundle / "CHECKPOINT").write_bytes(b"private")
        with self.assertRaises(ValueError):
            transfer(self.bundle, self.inbox, self.result)
        self.assertFalse(self.inbox.exists())


if __name__ == "__main__":
    unittest.main()
