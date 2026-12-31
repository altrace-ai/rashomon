package codec

import (
	"slices"
	"strings"
	"testing"
)

func TestDecodeGivesBackWhatEncodeTook(t *testing.T) {
	for _, fields := range [][]string{
		{"ada", "login", "ok"},
		{"ada", "comment", "yes, but later"},
		{`C:\new`, `ends in \`, ""},
		{"two\nlines", "x"},
	} {
		line := Encode(fields)
		if strings.Contains(line, "\n") {
			t.Errorf("Encode(%q) = %q, which is not one line", fields, line)
		}
		if got := Decode(line); !slices.Equal(got, fields) {
			t.Errorf("Decode(%q) = %q, want %q", line, got, fields)
		}
	}
}
