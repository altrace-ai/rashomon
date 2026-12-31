import unittest

from packages.api.routes import create_job


class CreateJobTest(unittest.TestCase):
    def test_created(self):
        self.assertEqual(create_job({"name": "mail", "priority": 0}), (201, {"name": "mail", "priority": 0}))

    def test_refused(self):
        self.assertEqual(create_job({"priority": 1})[0], 422)
