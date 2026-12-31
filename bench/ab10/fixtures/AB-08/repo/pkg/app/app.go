// Package app keeps the audit trail.
package app

import (
	"fmt"

	"example.com/lines/pkg/codec"
)

// Event is one thing a user did.
type Event struct{ User, Action, Note string }

// Format is the line the trail holds for e.
func Format(e Event) string { return codec.Encode([]string{e.User, e.Action, e.Note}) }

// Parse is the event of a line of the trail.
func Parse(line string) (Event, error) {
	f := codec.Decode(line)
	if len(f) != 3 {
		return Event{}, fmt.Errorf("a line of %d fields, want 3", len(f))
	}
	return Event{f[0], f[1], f[2]}, nil
}
