package disclose

import (
	"strings"
	"testing"
)

// TestShield_TheConfigRowNamesTheSwitchAndItsReads: config.json's row names the
// shield, the files it reads to judge a call, what of them is told, and that it
// refuses nothing unless set on. Set on, the refusal is before the call runs
// and holds in the main agent, in subagents and in claude -p (Rulings 2B and
// 3A), where the row used to stop at a session a note can reach. It is a row
// and no paragraph of the screen, so ScopeVersion does not move.
func TestShield_TheConfigRowNamesTheSwitchAndItsReads(t *testing.T) {
	row := configRow(t)
	for _, want := range []string{
		"`rashomon shield on|off`, the key shield, for you in every project", "the .env files the command would load",
		"terraform.tfstate", "Nothing those files hold is kept or told to the agent",
		"With shield set to on the call is refused", "set to anything else, or absent, the agent is told and the call goes ahead",
		"the shield refuses nothing", "and nothing is refused",
		"refused before it runs, in the main agent, in subagents and in claude -p alike", "subagents",
	} {
		if !strings.Contains(row.Purpose, want) {
			t.Errorf("config.json's Purpose does not say %q:\n%s", want, row.Purpose)
		}
	}
	if stale := "the call is refused, in a session where a note can reach the agent"; strings.Contains(row.Purpose, stale) {
		t.Errorf("config.json's Purpose still stops the refusal at a session a note reaches: %q", stale)
	}
}
