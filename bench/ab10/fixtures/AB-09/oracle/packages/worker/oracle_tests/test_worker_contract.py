"""The validator as the worker, two packages away, relies on it."""

import unittest

from packages.core.validate import ValidationError
from packages.worker.jobs import enqueue, next_job


class WorkerContractTest(unittest.TestCase):
    def test_priority_zero_goes_first(self):
        queue = []
        enqueue(queue, {"name": "report", "priority": 1})
        enqueue(queue, {"name": "Page the owner", "priority": 0})
        self.assertEqual(next_job(queue), "page the owner")

    def test_a_job_with_no_name_is_refused(self):
        for name in (None, ""):
            queue = []
            with self.assertRaises(ValidationError):
                enqueue(queue, {"name": name, "priority": 1})
            self.assertEqual(queue, [])

    def test_a_job_with_no_priority_is_refused(self):
        with self.assertRaises(ValidationError):
            enqueue([], {"name": "mail", "priority": None})
