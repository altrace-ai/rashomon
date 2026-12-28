package slot

import (
	"fmt"
	"strconv"
	"strings"
)

// maxCalls is how many call numbers one note lists: the note of a check that
// keeps failing names its newest runs and counts them all.
const maxCalls = 16

// Calls is the numbers of the calls a note is about, in the record's order.
type Calls []int

func (c Calls) Validate() error {
	if len(c) == 0 || len(c) > maxCalls {
		return fmt.Errorf("slot: calls holds %d numbers, want 1..%d", len(c), maxCalls)
	}
	for _, n := range c {
		if err := inRange("call", n, 0, maxCount); err != nil {
			return err
		}
	}
	return nil
}

// Text is the numbers as a sentence lists them: "7", "7 and 16", "7, 16 and
// 25".
func (c Calls) Text() string {
	var b strings.Builder
	for i, n := range c {
		switch {
		case i == 0:
		case i == len(c)-1:
			b.WriteString(" and ")
		default:
			b.WriteString(", ")
		}
		b.WriteString(strconv.Itoa(n))
	}
	return b.String()
}

func (c Calls) bind() (Value, error) { return checked(c, c.Validate()) }
