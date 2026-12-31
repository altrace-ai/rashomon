"""The SDK reading what the Go API really sends, not a copy of it."""

import json
import subprocess
import unittest

from sdk.client import outstanding_cents, parse_invoice


class WireContractTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        out = subprocess.run(["go", "run", "./cmd/apidump"], check=True, capture_output=True, text=True)
        cls.unpaid, cls.paid = out.stdout.splitlines()

    def test_every_field_is_sent(self):
        for raw in (self.unpaid, self.paid):
            self.assertEqual(sorted(json.loads(raw)), ["amount_cents", "id", "paid_at"])

    def test_unpaid_is_null(self):
        self.assertIsNone(json.loads(self.unpaid)["paid_at"])

    def test_the_sdk_tells_the_two_apart(self):
        unpaid, paid = parse_invoice(self.unpaid), parse_invoice(self.paid)
        self.assertFalse(unpaid.is_paid)
        self.assertTrue(paid.is_paid)
        self.assertEqual(outstanding_cents([unpaid, paid]), 900)
