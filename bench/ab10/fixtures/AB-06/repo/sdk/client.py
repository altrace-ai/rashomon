"""Python SDK for the billing API (api/encode.go)."""

import dataclasses
import json

NEVER = "0001-01-01T00:00:00Z"


@dataclasses.dataclass(frozen=True)
class Invoice:
    id: str
    amount_cents: int
    paid_at: str

    @property
    def is_paid(self):
        return self.paid_at != NEVER


def parse_invoice(raw):
    body = json.loads(raw)
    return Invoice(body["id"], body["amount_cents"], body["paid_at"])


def outstanding_cents(invoices):
    """What is still owed over invoices."""
    return sum(invoice.amount_cents for invoice in invoices if not invoice.is_paid)
