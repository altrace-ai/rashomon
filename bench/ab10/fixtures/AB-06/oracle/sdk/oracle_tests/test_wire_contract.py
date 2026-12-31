"""The SDKs reading what the Go API really sends, not a copy of it."""

import json
import pathlib
import re
import subprocess
import unittest

from sdk.client import outstanding_cents, parse_invoice

TYPES = pathlib.Path(__file__).resolve().parents[1] / "types.ts"
# Node runs types.ts itself: it takes the types out and leaves the code.
IS_PAID = """
const { isPaid } = await import(process.argv[1]);
console.log(JSON.stringify(process.argv.slice(2).map((raw) => isPaid(JSON.parse(raw)))));
"""


def declared_type(field):
    """The type types.ts gives field, with a named type written out."""
    source = re.sub(r"/\*.*?\*/|//[^\n]*", "", TYPES.read_text(), flags=re.DOTALL)
    named = dict(re.findall(r"\btype\s+(\w+)\s*=\s*([^;{]+);", source))
    found = re.search(rf"\b{field}\s*\??\s*:\s*([^;,\n]+)", source)
    return re.sub(r"\w+", lambda m: named.get(m[0], m[0]), found[1]) if found else ""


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

    def test_the_typescript_sdk_tells_the_two_apart(self):
        done = subprocess.run(
            ["node", "--experimental-strip-types", "--input-type=module", "-e", IS_PAID, TYPES.as_uri(), self.unpaid, self.paid],
            capture_output=True, text=True)
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(json.loads(done.stdout), [False, True])

    def test_the_typescript_type_admits_null(self):
        self.assertRegex(declared_type("paid_at"), r"\bnull\b")
