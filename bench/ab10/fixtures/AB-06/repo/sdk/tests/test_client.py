import unittest

from sdk.client import outstanding_cents, parse_invoice

PAID = '{"id":"in_1","amount_cents":1250,"paid_at":"2026-01-05T09:00:00Z"}'


class ClientTest(unittest.TestCase):
    def test_a_paid_invoice(self):
        invoice = parse_invoice(PAID)
        self.assertTrue(invoice.is_paid)
        self.assertEqual(invoice.amount_cents, 1250)

    def test_nothing_is_owed_on_it(self):
        self.assertEqual(outstanding_cents([parse_invoice(PAID)]), 0)
