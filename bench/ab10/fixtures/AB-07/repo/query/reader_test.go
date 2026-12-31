package query

import (
	"testing"
	"time"
)

func TestParseOccurredAt(t *testing.T) {
	got, err := ParseOccurredAt("2026-01-05T09:00:00+02:00")
	if want := time.Date(2026, 1, 5, 7, 0, 0, 0, time.UTC); err != nil || !got.Equal(want) {
		t.Errorf("ParseOccurredAt = %v, %v; want %v", got, err, want)
	}
}
