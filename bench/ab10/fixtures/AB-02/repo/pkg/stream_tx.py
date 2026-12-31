"""Negates rows that arrive one at a time."""

from pkg.core.mixin import BatchTransformMixin


class StreamTransformer(BatchTransformMixin):
    def __init__(self):
        self._pending = []

    def feed(self, row):
        """The transformed batch when row fills one, else nothing yet."""
        self._pending.append(row)
        if len(self._pending) < self.batch_size:
            return []
        return self._drain()

    def close(self):
        """What is left of the last batch."""
        return self._drain()

    def _drain(self):
        batch, self._pending = self._pending, []
        return self.transform_batch(batch)

    def transform_batch(self, batch):
        return self.number([-row for row in batch])
