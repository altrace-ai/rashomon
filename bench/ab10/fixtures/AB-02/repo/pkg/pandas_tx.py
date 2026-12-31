"""Doubles each row."""

from pkg.core.mixin import BatchTransformMixin


class PandasTransformer(BatchTransformMixin):
    def transform_batch(self, batch):
        return self.number([row * 2 for row in batch])
