import unittest

from pkg.pandas_tx import PandasTransformer


class PandasTransformerTest(unittest.TestCase):
    def test_values(self):
        got = PandasTransformer().transform([1, 2, 3])
        self.assertEqual([row["value"] for row in got], [2, 4, 6])

    def test_the_index_runs_on_across_batches(self):
        got = PandasTransformer().transform([1, 2, 3, 4, 5])
        self.assertEqual([row["index"] for row in got], [0, 1, 2, 3, 4])

    def test_no_rows(self):
        self.assertEqual(PandasTransformer().transform([]), [])
