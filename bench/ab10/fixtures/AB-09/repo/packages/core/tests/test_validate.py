import unittest

from packages.core.validate import ValidationError, validate


class ValidateTest(unittest.TestCase):
    def test_a_job(self):
        self.assertEqual(validate({"name": "mail", "priority": 3, "x": 1}), {"name": "mail", "priority": 3})

    def test_priority_zero_is_a_priority(self):
        self.assertEqual(validate({"name": "mail", "priority": 0})["priority"], 0)

    def test_a_missing_field(self):
        with self.assertRaises(ValidationError):
            validate({"name": "mail"})

    def test_strict_refuses_an_unknown_key(self):
        with self.assertRaises(ValidationError):
            validate({"name": "mail", "priority": 3, "x": 1}, strict=True)
