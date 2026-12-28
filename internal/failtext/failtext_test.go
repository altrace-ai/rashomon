package failtext

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestOneFP_TheWindowIsBothEndsOfALongText (one-fp1): a text at the
// cap is whole; a longer one keeps its first and last lines, no half line and
// no half character, and is its own window. Break: keep the head alone.
func TestOneFP_TheWindowIsBothEndsOfALongText(t *testing.T) {
	if s := strings.Repeat("a", Bytes); Window(s) != s {
		t.Error("a text at the cap was cut")
	}
	for name, unit := range map[string]string{"one byte": "frame of the stack\n", "three bytes": "frame of the stäck €\n"} {
		s := "Exit code 1\n" + strings.Repeat(unit, 2*Bytes/len(unit)) + "the last sentence says why"
		w := Window(s)
		if len(w) > Bytes || !utf8.ValidString(w) || Window(w) != w {
			t.Errorf("%s: %d bytes, valid %v, stable %v", name, len(w), utf8.ValidString(w), Window(w) == w)
		}
		if !strings.HasPrefix(w, "Exit code 1\n") || !strings.HasSuffix(w, "\nthe last sentence says why") {
			t.Errorf("%s: an end is lost", name)
		}
		for _, l := range strings.Split(w, "\n")[1:] {
			if l+"\n" != unit && l != "the last sentence says why" {
				t.Errorf("%s: half a line %q", name, l)
			}
		}
	}
	// One line with no break: there is no whole line to keep, so the ends stay.
	if w := Window(strings.Repeat("x", 3*Bytes)); len(w) != 2*Part+1 {
		t.Errorf("one long line: %d bytes", len(w))
	}
}
