-- status is 'ok' or 'error', in lower case.
-- occurred_at is UTC, as 2026-01-05T09:00:00Z, so that it sorts as text.
CREATE TABLE events (
    id          INTEGER PRIMARY KEY,
    kind        TEXT NOT NULL,
    status      TEXT NOT NULL,
    occurred_at TEXT NOT NULL
);
CREATE INDEX events_by_time ON events (occurred_at);
