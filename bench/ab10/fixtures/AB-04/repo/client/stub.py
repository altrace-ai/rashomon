"""PlanService client, written by hand from proto/connect.proto."""

import dataclasses
import enum
import json


class PlanState(enum.IntEnum):
    UNSPECIFIED = 0
    PENDING = 1
    RUNNING = 2
    SUCCEEDED = 3
    FAILED = 4


TERMINAL = frozenset({PlanState.SUCCEEDED, PlanState.FAILED})


@dataclasses.dataclass(frozen=True)
class PlanStatus:
    plan_id: str
    state: PlanState
    rows_done: int


def decode(raw):
    """The PlanStatus in raw. A state this client does not know is UNSPECIFIED."""
    body = json.loads(raw)
    try:
        state = PlanState(body["state"])
    except ValueError:
        state = PlanState.UNSPECIFIED
    return PlanStatus(body["plan_id"], state, body["rows_done"])


def wait(fetch, polls=10):
    """Poll fetch until the plan is in a terminal state."""
    for _ in range(polls):
        status = decode(fetch())
        if status.state in TERMINAL:
            return status
    raise TimeoutError("the plan did not end")
