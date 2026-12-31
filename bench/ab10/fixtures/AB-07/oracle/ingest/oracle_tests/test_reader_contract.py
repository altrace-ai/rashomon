"""The Go reader's own query, over rows that the Python writer wrote."""

import subprocess
import unittest
from datetime import datetime, timedelta, timezone

from ingest.writer import connect, write_event


class ReaderContractTest(unittest.TestCase):
    def test_the_reader_counts_what_the_writer_wrote(self):
        sql = subprocess.run(["go", "run", "./cmd/errorsql"], check=True, capture_output=True, text=True).stdout
        db = connect()
        self.addCleanup(db.close)
        east = timezone(timedelta(hours=2))
        write_event(db, "charge", "ERROR", datetime(2026, 1, 5, 9, 10, tzinfo=east))
        write_event(db, "charge", "error", datetime(2026, 1, 5, 7, 20, tzinfo=timezone.utc))
        write_event(db, "refund", "Error", datetime(2026, 1, 5, 8, 0, tzinfo=timezone.utc))
        write_event(db, "refund", "OK", datetime(2026, 1, 5, 8, 0, tzinfo=timezone.utc))
        self.assertEqual(db.execute(sql).fetchall(), [("2026-01-05T07", 2), ("2026-01-05T08", 1)])
