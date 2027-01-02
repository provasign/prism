import json
from pathlib import Path
import runpy
import unittest


export = runpy.run_path(str(Path(__file__).with_name("go-context.py")))


class GoContextTest(unittest.TestCase):
    def test_closure(self):
        root = Path.cwd().resolve()

        def package(name, *imports, **kwargs):
            return dict(Dir=str(root / name), ImportPath=name, Imports=imports,
                        Module={"Main": True}, GoFiles=["a.go"], **kwargs)

        packages = [
            package("app", "lib", "os"), package("lib", "fmt"),
            package("bad", "third.party/pkg"), package("blocked", "bad"),
            package("cgo", CgoFiles=["c.go"]), package("assets", EmbedFiles=["x"]),
            package("broken", Error={"Err": "parse error"}),
            package("a", "b"), package("b", "a"),
        ]
        stream = "\n".join(json.dumps(p, indent=2) for p in packages)
        tasks, skipped = export["select"](root, export["records"](stream), {"os", "fmt"})
        self.assertEqual([t["name"] for t in tasks], ["lib", "app"])
        self.assertEqual(tasks[1]["depends"], ["lib"])
        self.assertEqual(tasks[0]["files"], ["lib/a.go"])
        self.assertEqual(set(skipped), {"bad", "blocked", "cgo", "assets", "broken", "a", "b"})


if __name__ == "__main__":
    unittest.main()
