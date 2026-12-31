"""The cancelled state, held by the contract and by the Python client of it."""

import json
import pathlib
import re
import unittest

from client import stub

CANCELLED = json.dumps({"plan_id": "p", "state": 5, "rows_done": 4})
PROTO = pathlib.Path(__file__).resolve().parents[2] / "proto" / "connect.proto"


class CancelledContractTest(unittest.TestCase):
    def test_the_proto_declares_it(self):
        self.assertRegex(PROTO.read_text(), re.compile(r"^\s*PLAN_STATE_CANCELLED\s*=\s*5\s*;", re.M))

    def test_the_client_knows_it(self):
        self.assertEqual(stub.decode(CANCELLED).state.name, "CANCELLED")

    def test_wait_ends_on_it(self):
        self.assertEqual(stub.wait(lambda: CANCELLED, polls=2).rows_done, 4)
