package slot

import (
	"errors"
	"strconv"
)

// The slot of the note about a line added to a file that is a shortened copy
// of one a check printed.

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
