"""Adds one to each row."""

from pkg.core.mixin import BatchTransformMixin


class ArrowTransformer(BatchTransformMixin):
    batch_size = 3

    def transform_batch(self, batch):
        return self.number([row + 1 for row in batch])
