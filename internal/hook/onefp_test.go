package hook

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/failtext"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
)

// TestOneFP_TheHookHoldsTheWindowOfTheError (one-fp1): the error a learned
// lesson is matched against is, byte for byte, the window a transcript's copy
// of the same failure is read through: escapes, line breaks and characters of
// more than one byte included. Break: hold the head alone.
func TestOneFP_TheHookHoldsTheWindowOfTheError(t *testing.T) {
	for name, msg := range map[string]string{
		"short":     "Exit code 1\nthe store refused the entry",
		"long":      "Exit code 1\n" + strings.Repeat("  File \"a.py\", line 3, in step\n", 600) + "ValueError: the ledger does not balance",
		"multibyte": "Exit code 1\n" + strings.Repeat("früh € \"ü\"\t\n", 1500) + "Ende: das Konto stimmt nicht",
		"one line":  strings.Repeat("é", 3*failtext.Bytes),
	} {
		raw, err := json.Marshal(map[string]any{"session_id": "s", "tool_name": "Bash", "error": msg})
		if err != nil {
			t.Fatal(err)
		}
		in, err := hookio.IntakeBytes(raw)
		if err != nil {
			t.Fatal(err)
		}
		var pl PostPayload
		if err := pl.from(in); err != nil {
			t.Fatal(err)
		}
		if pl.Error != failtext.Window(msg) {
			t.Errorf("%s: the hook holds %d bytes, the window is %d", name, len(pl.Error), len(failtext.Window(msg)))
		}
	}
}
