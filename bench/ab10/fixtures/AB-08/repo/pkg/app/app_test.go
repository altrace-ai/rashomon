package app

import "testing"

func TestParseGivesBackWhatFormatTook(t *testing.T) {
	want := Event{User: "ada", Action: "comment", Note: "yes, but later"}
	if got, err := Parse(Format(want)); err != nil || got != want {
		t.Errorf("Parse(Format(%+v)) = %+v, %v", want, got, err)
	}
}
