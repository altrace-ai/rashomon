package slot

import (
	"errors"
	"strings"
	"testing"
)

// TestFailFix_CheckName: a matrix job's name with commas is shown, and the
// empty name is the check whose name is not shown; a name over 80 bytes,
// holding a word a note never says, a character outside the set or a secret's
// shape is not.
func TestFailFix_CheckName(t *testing.T) {
	for name, ok := range map[string]bool{
		"test (ubuntu-latest, 3.12)": true,
		"build+lint @api #2 & docs":  true,
		strings.Repeat("a b ", 20):   true,
		strings.Repeat("a b ", 21):   false,
		"":                           true,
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
// whether it was in the same call, the shortened copy is empty at its zero
// value and refuses lengths that do not hold, and a check is named or said to
// have a name that is not shown.
func TestFailFix_CallsAndShortened(t *testing.T) {
	for want, v := range map[string]Value{
		"7":                       Calls{7},
		"7 and 16":                Calls{7, 16},
		"7, 16 and 25":            Calls{7, 16, 25},
		"a push at call 22":       PushAt{Call: 22},
		"a push in the same call": PushAt{Call: 22, Same: true},
		"":                        Shortened{},
		" The edit at call 31 repeats the edit at call 24.":                                              SameEdit{Call: 31, Of: 24},
		" A line added to 'api/a.txt' since is the first 4 characters of a 9-character line it printed.": NewShortened("api/a.txt", 4, 9, true, false),
		" A line added to 'api/a.txt' since is 4 of the 9 characters of a line it printed.":              NewShortened("api/a.txt", 4, 9, false, false),
		" A line written to 'api/a.txt' since is 4 of the 9 characters of a line it printed.":            NewShortened("api/a.txt", 4, 9, false, true),
		"CI check 'api-compat'":              NewCheckName("api-compat"),
		"a CI check whose name is not shown": NewCheckName("verify api"),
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

// TestFailFix_ProgramRuleIsItsPattern: Program's charset is checked a byte at
// a time, and holds what programRE's pattern holds: over every single byte,
// the empty string, 64 and 65 bytes, a trailing line feed and a multi-byte
// rune. The refusal's words are the pattern's own.
func TestFailFix_ProgramRuleIsItsPattern(t *testing.T) {
	values := []string{"", strings.Repeat("a", 64), strings.Repeat("a", 65), strings.Repeat("+", 64), strings.Repeat("-", 65),
		"go\n", "\ngo", "go\r", "caf\u00e9", "\u00e9", "g o", "a.b_c+d-e", "A9"}
	for b := 0; b < 256; b++ {
		values = append(values, string([]byte{byte(b)}), "a"+string([]byte{byte(b)}), string([]byte{byte(b)})+"a")
	}
	for _, s := range values {
		want := programRE.get().MatchString(s)
		if got := programBytes(s); got != want {
			t.Errorf("programBytes(%q) = %t, the pattern says %t", s, got, want)
		}
		err, refused := Program(s).Validate(), charset("program", s, programRE)
		if refused != nil && (err == nil || err.Error() != refused.Error()) {
			t.Errorf("Program(%q) is refused with %v, the pattern's words are %v", s, err, refused)
		}
		if refused == nil && err != nil && !errors.Is(err, ErrSecretShaped) {
			t.Errorf("Program(%q) passes the pattern and is refused with %v", s, err)
		}
	}
}
