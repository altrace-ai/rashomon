import unittest
from datetime import datetime, timedelta, timezone

from ingest.writer import connect, write_event

NINE = datetime(2026, 1, 5, 9, tzinfo=timezone(timedelta(hours=2)))


class WriterTest(unittest.TestCase):
    def stored(self, status, when=NINE):
        db = connect()
        self.addCleanup(db.close)
        write_event(db, "charge", status, when)
        return db.execute("SELECT status, occurred_at FROM events").fetchone()

    def test_status_is_stored_in_one_spelling(self):
        for spelling in ("ERROR", "Error", "error"):
            self.assertEqual(self.stored(spelling)[0], "error")

    def test_time_is_stored_in_utc(self):
        self.assertEqual(self.stored("ok")[1], "2026-01-05T07:00:00Z")
