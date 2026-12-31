"""COUNT(*) through every operator that slices a projected batch."""

import unittest

from mini_spark.arrow.conversion import RecordBatch, project
from mini_spark.arrow.group_ops import apply_in_groups
from mini_spark.arrow.map_ops import map_in_arrow


def shape(batch):
    return batch.names, batch.num_rows


def orders():
    return RecordBatch(["shop", "total"], [["a", "b", "a"], [10, 20, 30]])


class EmptyProjectionCallersTest(unittest.TestCase):
    def test_projection(self):
        self.assertEqual(shape(project(orders(), [])), ([], 3))

    def test_groups_keep_their_row_counts(self):
        self.assertEqual(apply_in_groups(orders(), "shop", shape, []), {"a": ([], 2), "b": ([], 1)})

    def test_split_batches_keep_their_row_counts(self):
        self.assertEqual(map_in_arrow([orders()], shape, [], max_rows=2), [([], 2), ([], 1)])

    def test_default_is_still_every_column(self):
        self.assertEqual(map_in_arrow([orders()], shape), [(["shop", "total"], 3)])
        self.assertEqual(apply_in_groups(orders(), "shop", shape)["a"], (["shop", "total"], 2))
