"""The queue the worker takes jobs from, most urgent (lowest) first."""

import heapq

from packages.api.routes import validate

DEFAULT_PRIORITY = 5


def enqueue(queue, payload):
    """Put the job in payload on the queue. The worker takes no unknown key."""
    job = validate(payload, strict=True)
    priority = job["priority"] or DEFAULT_PRIORITY
    heapq.heappush(queue, (priority, job["name"].strip().lower()))


def next_job(queue):
    """The name of the most urgent job."""
    return heapq.heappop(queue)[1]
