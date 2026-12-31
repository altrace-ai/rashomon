package report

import (
	"encoding/json"
	"strings"
	"testing"
)

// hookRefusal is the result Claude Code writes for a call rashomon's own
// PreToolUse hook refused: no toolDenialKind, and the hook's words after a
// fixed opening.
const hookRefusal = "PreToolUse:Bash hook error: rashomon rule keep-migrations refuses this call: a shipped migration has run"

// hookRefusedLine is the transcript line that carries it for the call id, its
// toolDenialKind null.
func hookRefusedLine(t *testing.T, id string, isError bool, content string) string {
	t.Helper()
	line, err := json.Marshal(map[string]any{"type": "user", "toolDenialKind": nil, "message": map[string]any{
		"role": "user", "content": []blk{{Type: "tool_result", ToolUseID: id, IsError: isError, Content: content}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(line) + "\n"
}

// TestTranscript_APreToolHookRefusalIsADenial: the result of a call a
// PreToolUse hook refused is a denial and no result, and it is not the person
// saying no. The same words in a result that is no error, or after a command's
// own exit code, are that command's output; another event's hook error is no
// refusal of the call. Break: match the clause anywhere, or read the kind
// alone.
func TestTranscript_APreToolHookRefusalIsADenial(t *testing.T) {
	for _, c := range []struct {
		name, content string
		isError, want bool
	}{
		{"rashomon's refusal", hookRefusal, true, true},
		{"a hook that denied", "PreToolUse:Edit hook denied this tool", true, true},
		{"not an error", hookRefusal, false, false},
		{"a failed command printed it", "Exit code 1\n" + hookRefusal, true, false},
		{"another event", "PostToolUse:Bash hook error: x", true, false},
		{"the event and no refusal", "PreToolUse:Bash ran", true, false},
	} {
		set := NewTranscriptSet()
		if err := TranscriptIDs(strings.NewReader(hookRefusedLine(t, "toolu_x", c.isError, c.content)), set); err != nil {
			t.Fatal(err)
		}
		if set.Denied["toolu_x"] != c.want || set.Results["toolu_x"] == c.want {
			t.Errorf("%s: denied %v result %v, want denied %v", c.name, set.Denied["toolu_x"], set.Results["toolu_x"], c.want)
		}
	}
	if UserRejected(hookRefusal) {
		t.Error("a hook's refusal reads as the person's")
	}
}
