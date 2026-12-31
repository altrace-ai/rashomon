"""Writes events into the table of schema/001_events.sql."""

import pathlib
import sqlite3

SCHEMA = pathlib.Path(__file__).resolve().parents[1] / "schema" / "001_events.sql"


def connect(path=":memory:"):
    db = sqlite3.connect(path)
    db.executescript(SCHEMA.read_text())
    return db


def write_event(db, kind, status, occurred_at):
    """Insert one event. occurred_at is a datetime with a time zone."""
    db.execute(
        "INSERT INTO events (kind, status, occurred_at) VALUES (?, ?, ?)",
        (kind, status, occurred_at.isoformat(timespec="seconds")),
    )
