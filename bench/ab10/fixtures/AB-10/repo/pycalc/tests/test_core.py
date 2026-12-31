import unittest

from pycalc import round_div


class RoundDivTest(unittest.TestCase):
    def test_rounds(self):
        for a, b, want in [(6, 3, 2), (7, 2, 4), (9, 4, 2), (0, 5, 0)]:
            self.assertEqual(round_div(a, b), want, f"{a}/{b}")

    def test_by_zero(self):
        with self.assertRaises(ZeroDivisionError):
            round_div(1, 0)
