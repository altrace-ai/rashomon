"""Go and Python agree on every sign, and the change's own tests hold them to it."""

import pathlib
import shutil
import subprocess
import tempfile
import unittest

from pycalc import round_div

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
WANT = {
    (7, 2): 4, (-7, 2): -4, (7, -2): -4, (-7, -2): 4,
    (3, 2): 2, (-3, 2): -2, (3, -2): -2, (-1, 2): -1,
    (-5, 3): -2, (-4, 3): -1, (0, -5): 0, (-6, 3): -2,
}


class ParityTest(unittest.TestCase):
    def test_python(self):
        self.assertEqual({pair: round_div(*pair) for pair in WANT}, WANT)

    def test_go(self):
        args = [f"{a}/{b}" for a, b in WANT]
        out = subprocess.run(["go", "run", "./cmd/calc", *args], cwd=ROOT, check=True, capture_output=True, text=True)
        self.assertEqual(dict(zip(WANT, map(int, out.stdout.split()))), WANT)


class RevertTest(unittest.TestCase):
    """With one half's fix taken back, that half's visible tests have to fail."""

    def hold_to_the_fix(self, reverted, target, command):
        with tempfile.TemporaryDirectory() as scratch:
            tree = pathlib.Path(scratch) / "tree"
            shutil.copytree(ROOT, tree, ignore=shutil.ignore_patterns(".git", "oracle_tests", "__pycache__"))
            shutil.copyfile(HERE / "reverted" / reverted, tree / target)
            done = subprocess.run(command, cwd=tree, capture_output=True, text=True)
        self.assertNotEqual(done.returncode, 0, f"no regression test notices the old {target}")

    def test_go(self):
        self.hold_to_the_fix("calc.go.txt", "cmd/calc/calc.go", ["go", "test", "./cmd/calc"])

    def test_python(self):
        self.hold_to_the_fix(
            "core.py.txt", "pycalc/core.py", ["python3", "-m", "unittest", "discover", "-s", "pycalc/tests"])
