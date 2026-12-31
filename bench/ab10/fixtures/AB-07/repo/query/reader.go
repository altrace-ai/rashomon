// Package query reads the events that ingest/writer.py wrote.
package query

import "time"

// ErrorsPerHour counts the failed events of each hour.
const ErrorsPerHour = `SELECT substr(occurred_at, 1, 13) AS hour, COUNT(*) AS errors
FROM events
WHERE status = 'ERROR'
GROUP BY hour
ORDER BY hour`

const occurredAt = "2006-01-02T15:04:05-07:00"

// ParseOccurredAt is the time in a row's occurred_at.
func ParseOccurredAt(s string) (time.Time, error) {
	t, err := time.Parse(occurredAt, s)
	return t.UTC(), err
}
