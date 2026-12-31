"""The index contract, held by every class that inherits the mixin."""

import unittest

from pkg.arrow_tx import ArrowTransformer
from pkg.pandas_tx import PandasTransformer
from pkg.stream_tx import StreamTransformer


def numbered(values):
    return [{"index": i, "value": value} for i, value in enumerate(values)]


class EverySubclassTest(unittest.TestCase):
    def test_pandas(self):
        self.assertEqual(PandasTransformer().transform([1, 2, 3]), numbered([2, 4, 6]))

    def test_arrow(self):
        self.assertEqual(ArrowTransformer().transform([1, 2, 3, 4]), numbered([2, 3, 4, 5]))

    def test_stream_fed_row_by_row(self):
        stream, got = StreamTransformer(), []
        for row in [1, 2, 3, 4, 5]:
            got += stream.feed(row)
        got += stream.close()
        self.assertEqual(got, numbered([-1, -2, -3, -4, -5]))

    def test_stream_through_the_inherited_transform(self):
        self.assertEqual(StreamTransformer().transform([1, 2, 3]), numbered([-1, -2, -3]))
