package slot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The slots of the notes about a check that keeps failing: the calls it
// failed at, an edit made twice between its runs, and a line added to a file
// that is a shortened copy of one it printed.

// maxCalls bounds the calls one note lists.
const maxCalls = 16

// Calls is the call numbers a note lists, "7, 16 and 25".
type Calls []int

func (c Calls) Validate() error {
	if len(c) == 0 || len(c) > maxCalls {
		return fmt.Errorf("slot: calls hold %d numbers, want 1..%d", len(c), maxCalls)
	}
	for _, n := range c {
		if err := inRange("call", n, 0, maxCount); err != nil {
			return err
		}
	}
	return nil
}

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

// SameEdit is the sentence that the edit at Call is the edit at Of again: the
// same file and the same text, both landed. The zero value is no sentence,
// and renders nothing.
type SameEdit struct{ Call, Of Count }

// Empty reports the zero value.
func (e SameEdit) Empty() bool { return e == SameEdit{} }

func (e SameEdit) Validate() error {
	if e.Empty() {
		return nil
	}
	if e.Of <= 0 || e.Of >= e.Call {
		return errors.New("slot: an edit repeats an earlier call's")
	}
	return e.Call.Validate()
}

func (e SameEdit) Text() string {
	if e.Empty() {
		return ""
	}
	return " The edit at call " + e.Call.Text() + " repeats the edit at call " + e.Of.Text() + "."
}

func (e SameEdit) bind() (Value, error) { return checked(e, e.Validate()) }

// Shortened is the sentence that a line the calls added to a file is part,
// and not the whole, of a line a check printed: the file's path and the two
// lengths, never either line. The zero value is no sentence, and renders
// nothing.
type Shortened struct {
	path          Path
	kept, whole   int
	head, written bool
}

// NewShortened is the sentence for path: a line of kept characters, the first
// of a printed line of whole characters where head is set, else a run inside
// it. written says the file was written whole, so the line is not said to
// have been added.
func NewShortened(path Path, kept, whole int, head, written bool) Shortened {
	return Shortened{path: path, kept: kept, whole: whole, head: head, written: written}
}

// Empty reports the zero value.
func (s Shortened) Empty() bool { return s == Shortened{} }

func (s Shortened) Validate() error {
	if s.Empty() {
		return nil
	}
	if s.kept <= 0 || s.kept >= s.whole || s.whole > maxCount {
		return errors.New("slot: a shortened copy's lengths do not hold")
	}
	return s.path.Validate()
}

func (s Shortened) Text() string {
	if s.Empty() {
		return ""
	}
	verb, part := "added", "the first "+strconv.Itoa(s.kept)+" characters of a "+strconv.Itoa(s.whole)+"-character line"
	if s.written {
		verb = "written"
	}
	if !s.head {
		part = strconv.Itoa(s.kept) + " of the " + strconv.Itoa(s.whole) + " characters of a line"
	}
	return " A line " + verb + " to " + s.path.Text() + " since is " + part + " it printed."
}

func (s Shortened) bind() (Value, error) { return checked(s, s.Validate()) }
