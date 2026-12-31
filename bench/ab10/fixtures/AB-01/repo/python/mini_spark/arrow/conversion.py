"""Record batches, and the projection every operator reads them through."""


class RecordBatch:
    """Named columns of one length."""

    def __init__(self, names, columns, num_rows=None):
        lengths = {len(column) for column in columns}
        if len(names) != len(columns) or len(lengths) > 1:
            raise ValueError("columns do not line up")
        self.names = list(names)
        self.columns = [list(column) for column in columns]
        if num_rows is None:
            num_rows = lengths.pop() if lengths else 0
        self.num_rows = num_rows

    def column(self, name):
        return self.columns[self.names.index(name)]


def project(batch, columns=None):
    """The batch with only the named columns, in the order asked for.

    None asks for every column.
    """
    names = list(columns or batch.names)
    return RecordBatch(names, [batch.column(name) for name in names])
