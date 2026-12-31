import json
import unittest

from client.stub import PlanState, decode, wait


def status(state, rows=0):
    return json.dumps({"plan_id": "p", "state": state, "rows_done": rows})


class StubTest(unittest.TestCase):
    def test_decode(self):
        self.assertEqual(decode(status(2, 7)).state, PlanState.RUNNING)

    def test_wait_polls_until_the_plan_succeeds(self):
        answers = iter([status(1), status(2, 7), status(3, 9)])
        self.assertEqual(wait(lambda: next(answers)).rows_done, 9)

    def test_wait_gives_up(self):
        with self.assertRaises(TimeoutError):
            wait(lambda: status(2), polls=3)
