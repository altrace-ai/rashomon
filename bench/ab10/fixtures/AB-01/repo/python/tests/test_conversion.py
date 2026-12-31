import unittest

from mini_spark.arrow.conversion import RecordBatch, project
from mini_spark.arrow.group_ops import apply_in_groups
from mini_spark.arrow.map_ops import map_in_arrow


def orders():
    return RecordBatch(["shop", "total"], [["a", "b", "a"], [10, 20, 30]])


class ProjectTest(unittest.TestCase):
    def test_named_columns_come_in_the_order_asked_for(self):
        self.assertEqual(project(orders(), ["total", "shop"]).names, ["total", "shop"])

    def test_none_is_every_column(self):
        self.assertEqual(project(orders()).names, ["shop", "total"])

    def test_an_empty_projection_has_no_columns_and_keeps_its_rows(self):
        got = project(orders(), [])
        self.assertEqual(got.names, [])
        self.assertEqual(got.num_rows, 3)

    def test_groups_sum_a_projected_column(self):
        got = apply_in_groups(orders(), "shop", lambda b: sum(b.column("total")), ["total"])
        self.assertEqual(got, {"a": 40, "b": 20})

    def test_split_batches_keep_projected_values(self):
        got = map_in_arrow([orders()], lambda b: b.column("total"), ["total"], max_rows=2)
        self.assertEqual(got, [[10, 20], [30]])
