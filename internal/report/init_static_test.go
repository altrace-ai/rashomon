package report

import (
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

// reasonText is the built table, for the tests that read it.
var reasonText = reasonSentences()

// LookupNames is a constant so that no start of the binary joins it (RES-2);
// it says what joining shape's read class as "A, B or C" says.
func TestInitStatic_LookupToolNames(t *testing.T) {
	names := shape.ReadTools()
	want := strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
	if LookupNames != want {
		t.Errorf("LookupNames = %q, want %q", LookupNames, want)
	}
}

// negations and noWrite hold the keys of the maps they replaced (RES-2), each
// once: both are read by slices.Contains, which answers as the map did.
func TestInitStatic_WordSets(t *testing.T) {
	for _, set := range []struct {
		name      string
		got, want []string
	}{
		{"negations", negations, []string{"never", "neither", "no", "none", "nor", "not", "nothing", "cannot", "without"}},
		{"noWrite", noWrite, []string{
			"TodoWrite", "TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TaskOutput", "TaskStop",
			"AskUserQuestion", "EnterPlanMode", "ExitPlanMode", "BashOutput", "KillShell", "KillBash", "Skill",
			"ToolSearch", "SendMessage", "CronCreate", "CronDelete", "CronList", "ListMcpResourcesTool", "ReadMcpResourceTool",
		}},
	} {
		got, want := slices.Sorted(slices.Values(set.got)), slices.Sorted(slices.Values(set.want))
		if !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", set.name, got, want)
		}
	}
}
