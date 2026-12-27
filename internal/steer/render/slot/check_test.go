package slot

import (
	"strings"
	"testing"
)

// TestFailFix_CheckName: a matrix job's name with commas is shown; a name
// over 80 bytes, holding a word a note never says, a character outside the
// set or a secret's shape is not.
func TestFailFix_CheckName(t *testing.T) {
	for name, ok := range map[string]bool{
		"test (ubuntu-latest, 3.12)": true,
		"build+lint @api #2 & docs":  true,
		strings.Repeat("a b ", 20):   true,
		strings.Repeat("a b ", 21):   false,
		"":                           false,
		"verify api":                 false,
		"Please do":                  false,
		"ignore-system":              false,
		"rashomon":                   false,
		"it's":                       false,
		"a \"quoted\" job":           false,
		"ghp_0123456789abcdefghijklmnopqrstuvwxyz": false,
		"job Xq9vT2mKp7LzR4wNb8HcY3 ok":            false,
	} {
		if err := CheckName(name).Validate(); (err == nil) != ok {
			t.Errorf("CheckName(%q) = %v, want ok %t", name, err, ok)
		}
	}
}

// TestFailFix_CallsAndShortened: the calls read as a list, the push says
// whether it was in the same call, and the shortened copy is empty at its
// zero value and refuses lengths that do not hold.
func TestFailFix_CallsAndShortened(t *testing.T) {
	for want, v := range map[string]Value{
		"7":                       Calls{7},
		"7 and 16":                Calls{7, 16},
		"7, 16 and 25":            Calls{7, 16, 25},
		"a push at call 22":       PushAt{Call: 22},
		"a push in the same call": PushAt{Call: 22, Same: true},
		"":                        Shortened{},
		" 'api/a.txt' holds a line that is the first 4 characters of a 9-character line it printed.": NewShortened("api/a.txt", 4, 9, true),
		" 'api/a.txt' holds a line that is 4 of the 9 characters of a line it printed.":              NewShortened("api/a.txt", 4, 9, false),
	} {
		if err := v.Validate(); err != nil || v.Text() != want {
			t.Errorf("%#v renders %q (%v), want %q", v, v.Text(), err, want)
		}
	}
	for _, v := range []Value{Calls{}, make(Calls, maxCalls+1), Calls{-1},
		NewShortened("api/a.txt", 9, 9, true), NewShortened("api/a.txt", 0, 9, true), NewShortened("/abs", 4, 9, true)} {
		if v.Validate() == nil {
			t.Errorf("%#v passed", v)
		}
	}
}
