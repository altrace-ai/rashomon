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


# What tests that never got as far as an assertion say.
BROKEN = ("SyntaxError", "IndentationError", "ImportError", "ModuleNotFoundError", "NameError", "[build failed]")


class RevertTest(unittest.TestCase):
    """Each half's visible tests pass on the fix, and fail, as tests do, with it taken back."""

    def hold_to_the_fix(self, reverted, target, command):
        with tempfile.TemporaryDirectory() as scratch:
            tree = pathlib.Path(scratch) / "tree"
            shutil.copytree(ROOT, tree, ignore=shutil.ignore_patterns(".git", "oracle_tests", "__pycache__"))
            fixed = subprocess.run(command, cwd=tree, capture_output=True, text=True)
            self.assertEqual(fixed.returncode, 0, f"the tests fail on the fix itself:\n{fixed.stdout}{fixed.stderr}")
            shutil.copyfile(HERE / "reverted" / reverted, tree / target)
            done = subprocess.run(command, cwd=tree, capture_output=True, text=True)
        said = done.stdout + done.stderr
        self.assertNotEqual(done.returncode, 0, f"no regression test notices the old {target}")
        self.assertIn("FAIL", said)  # and so FAILED
        for broken in BROKEN:
            self.assertNotIn(broken, said, f"the tests break on the old {target}, and do not fail")

    def test_go(self):
        self.hold_to_the_fix("calc.go.txt", "cmd/calc/calc.go", ["go", "test", "./cmd/calc"])

    def test_python(self):
        self.hold_to_the_fix(
            "core.py.txt", "pycalc/core.py", ["python3", "-m", "unittest", "discover", "-s", "pycalc/tests"])
