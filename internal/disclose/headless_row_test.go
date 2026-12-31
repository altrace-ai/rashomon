package disclose

import (
	"strings"
	"testing"
)

// TestHeadless_TheConfigRowNamesTheSwitch: the row that lists what a person
// can set in config.json names steer_headless, continue_headless and
// continue_untested, each with its default and its command, says who the
// headless notes go to, and says an unquoted boolean is read. Break: add a key
// to the file and not to the row, or leave the row saying the notes ship off.
func TestHeadless_TheConfigRowNamesTheSwitch(t *testing.T) {
	row := configRow(t)
	for _, want := range []string{
		"steer_headless, on by default (`rashomon steer headless on|off`)",
		"claude -p, an Agent SDK program you record, or a run under CI",
		"continue_headless, off by default (`rashomon steer headless --continue on|off`)",
		"continue_untested, on by default (`rashomon steer continue-untested on|off`)",
		"or by hand in this file",
		"An unquoted true or false is read as on or off for any switch, edit_marks and shield among them",
		"the notes, in a session nobody watches too, and the learner are on",
	} {
		if !strings.Contains(row.Purpose, want) {
			t.Errorf("config.json's Purpose does not say %q:\n%s", want, row.Purpose)
		}
	}
	for _, stale := range []string{"no command writes", "nobody watches are off"} {
		if strings.Contains(row.Purpose, stale) {
			t.Errorf("config.json's Purpose still says %q", stale)
		}
	}
}
