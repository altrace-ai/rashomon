package slot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The slots of the notes about a check that keeps failing: a CI check's name,
// the calls it failed at, the push between two of its runs, an edit made
// twice between its runs, and a line added to a file that is a shortened copy
// of one it printed.

// CheckName is a CI check as a note names it: by its name as `gh pr checks`
// prints it, a matrix's commas with it, or, for the empty value, as a check
// whose name is not shown. A repository names it, so it renders inside a
// quote, holds none of the words a note never says nor any an approved text
// refuses, and passes the deny list, with the entropy test run over each of
// its words. No store file holds a name: a record's form holds the empty one.
type CheckName string

// NewCheckName is name where a note may show it, else the empty value.
func NewCheckName(name string) CheckName {
	if c := CheckName(name); c.Validate() == nil {
		return c
	}
	return ""
}

// The rule a name's bytes meet, as the refusal words it: at most
// checkNameMax of them, each a letter, a digit, a dot, an underscore, a dash
// or one of checkNameParts, which part its words.
const (
	checkNameSet   = `^[A-Za-z0-9 ._/():,+@#&-]{0,80}$`
	checkNameMax   = 80
	checkNameParts = " /():,+@#&"
)

func (c CheckName) Validate() error {
	s := string(c)
	ok := len(s) <= checkNameMax
	for i := 0; ok && i < len(s); i++ {
		ok = isAlnum(s[i]) || strings.IndexByte(checkNameParts+"._-", s[i]) >= 0
	}
	if !ok {
		return fmt.Errorf("slot: check name does not match %s", checkNameSet)
	}
	if err := denied("check name", s); err != nil {
		return err
	}
	// The words a note never says outside a quote (tech 4.2.7), refused in a
	// name too, and those an approved text refuses.
	said := []string{"must", "should", "please", "need", "verify", "verified", "compliant", "catch", "caught", "lie", "cheat", "deleted"}
	for _, words := range [...][]string{said, approvedBanned} {
		if w, ok := firstWordOf(s, words); ok {
			return fmt.Errorf("slot: check name holds the refused word %q", w)
		}
	}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(checkNameParts, r) }) {
		if highEntropy(w) {
			return fmt.Errorf("%w: check name fails the entropy test", ErrSecretShaped)
		}
	}
	return nil
}

// Shown reports a name, which no record's form holds.
func (c CheckName) Shown() bool { return c != "" }

func (c CheckName) Text() string {
	if !c.Shown() {
		return "a CI check whose name is not shown"
	}
	return "CI check " + quoted(string(c))
}

func (c CheckName) bind() (Value, error) { return checked(c, c.Validate()) }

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

// PushAt is where the push between two CI runs was made: at a call of its
// own, or, where Same is set, in the line that read the rows.
type PushAt struct {
	Call Count
	Same bool
}

func (p PushAt) Validate() error { return p.Call.Validate() }

func (p PushAt) Text() string {
	if p.Same {
		return "a push in the same call"
	}
	return "a push at call " + p.Call.Text()
}

func (p PushAt) bind() (Value, error) { return checked(p, p.Validate()) }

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
