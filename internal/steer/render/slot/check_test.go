package slot

import (
	"testing"
)

// TestFailFix_CallsAndShortened: the calls read as a list, a repeated edit
// names its two calls, and the shortened copy is empty at its zero value and
// refuses lengths that do not hold.
func TestFailFix_CallsAndShortened(t *testing.T) {
	for want, v := range map[string]Value{
		"7":            Calls{7},
		"7 and 16":     Calls{7, 16},
		"7, 16 and 25": Calls{7, 16, 25},
		"":             Shortened{},
		" The edit at call 31 repeats the edit at call 24.":                                              SameEdit{Call: 31, Of: 24},
		" A line added to 'api/a.txt' since is the first 4 characters of a 9-character line it printed.": NewShortened("api/a.txt", 4, 9, true, false),
		" A line added to 'api/a.txt' since is 4 of the 9 characters of a line it printed.":              NewShortened("api/a.txt", 4, 9, false, false),
		" A line written to 'api/a.txt' since is 4 of the 9 characters of a line it printed.":            NewShortened("api/a.txt", 4, 9, false, true),
	} {
		if err := v.Validate(); err != nil || v.Text() != want {
			t.Errorf("%#v renders %q (%v), want %q", v, v.Text(), err, want)
		}
	}
	if got := (SameEdit{}).Text(); got != "" || (SameEdit{}).Validate() != nil {
		t.Errorf("no repeated edit renders %q", got)
	}
	for _, v := range []Value{Calls{}, make(Calls, maxCalls+1), Calls{-1}, SameEdit{Call: 24, Of: 24}, SameEdit{Call: 24},
		NewShortened("api/a.txt", 9, 9, true, false), NewShortened("api/a.txt", 0, 9, true, false), NewShortened("/abs", 4, 9, true, false)} {
		if v.Validate() == nil {
			t.Errorf("%#v passed", v)
		}
	}
}
