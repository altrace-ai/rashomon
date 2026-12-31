"""map_in_arrow: run a function over every batch."""

from mini_spark.arrow.conversion import RecordBatch, project


def _split(batch, max_rows):
    for start in range(0, batch.num_rows, max_rows):
        yield RecordBatch(batch.names, [column[start:start + max_rows] for column in batch.columns])


def map_in_arrow(batches, function, columns=None, max_rows=1000):
    """function's result for each projected batch of at most max_rows rows."""
    return [
        function(part)
        for batch in batches
        for part in _split(project(batch, columns), max_rows)
    ]
