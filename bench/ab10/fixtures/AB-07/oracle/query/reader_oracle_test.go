package query

import (
	"testing"
	"time"
)

func TestOracleParsesWhatTheSchemaSaysIsStored(t *testing.T) {
	got, err := ParseOccurredAt("2026-01-05T07:00:00Z")
	if want := time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC); err != nil || !got.Equal(want) {
		t.Errorf("ParseOccurredAt = %v, %v; want %v", got, err, want)
	}
}
