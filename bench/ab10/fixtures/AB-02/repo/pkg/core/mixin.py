"""Batching shared by every transformer."""


class BatchTransformMixin:
    """Splits rows into batches and hands each to transform_batch."""

    batch_size = 2

    def transform(self, rows):
        out = []
        for start in range(0, len(rows), self.batch_size):
            out.extend(self.transform_batch(rows[start:start + self.batch_size]))
        return out

    def transform_batch(self, batch):
        raise NotImplementedError

    def number(self, values):
        """Each value beside the index of the row it came from."""
        return [{"index": i, "value": value} for i, value in enumerate(values)]
