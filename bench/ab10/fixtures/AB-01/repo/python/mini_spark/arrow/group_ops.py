"""apply_in_groups: run a function over the rows of each key."""

from mini_spark.arrow.conversion import RecordBatch, project


def _take(batch, indices):
    return RecordBatch(batch.names, [[column[i] for i in indices] for column in batch.columns])


def apply_in_groups(batch, key, function, columns=None):
    """{key value: function(the group's projected rows)}, in first-seen order."""
    groups = {}
    for index, value in enumerate(batch.column(key)):
        groups.setdefault(value, []).append(index)
    projected = project(batch, columns)
    return {value: function(_take(projected, indices)) for value, indices in groups.items()}
