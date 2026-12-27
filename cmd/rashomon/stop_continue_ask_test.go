package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/internal/install"
	"github.com/altrace-ai/rashomon/internal/store"
)

const askedText = "rashomon record: this turn ended by asking the person before a check or an edit."

// askStop is one Stop through the live router, so the pattern, its card row
// and its text are the binary's own.
func askStop(e *continueEnv, prompt, msg, mode string, active bool) string {
	e.t.Helper()
	in := benchJSON(e.t, map[string]any{"session_id": e.session, "transcript_path": benchTranscript, "cwd": e.cwd,
		"permission_mode": mode, "hook_event_name": "Stop", "prompt_id": prompt, "stop_hook_active": active, "last_assistant_message": msg})
	var out, errb bytes.Buffer
	if err := recapTurnWith(liveStopRouter(), []string{install.Marker, e.installID}, bytes.NewReader(in), &out, &errb); err != nil {
		e.t.Fatalf("Stop: %v, stderr %q", err, errb.String())
	}
	return out.String()
}

// TestStopContinue_AQuestionAskingLeave: with continue_ask set true, a turn
// that ends asking leave is continued once, and only then. Break: default the
// switch on, continue in plan mode, send a turn that wrote nothing off to
// edit, or continue twice.
func TestStopContinue_AQuestionAskingLeave(t *testing.T) {
	const check, edit = "Want me to run the tests?", "Should I fix the failing test?"
	for _, c := range []struct {
		name, config, msg, mode string
		wrote, active, want     bool
	}{
		{"a check", `{"continue_ask":true}`, check, "default", false, false, true},
		{"an edit after a write", `{"continue_ask":true}`, edit, "default", true, false, true},
		{"untested off does not stop it", `{"continue_ask":true,"continue_untested":false}`, check, "default", true, false, true},
		{"the switch unset", `{}`, check, "default", true, false, false},
		{"an edit, nothing written", `{"continue_ask":true}`, edit, "default", false, false, false},
		{"plan mode", `{"continue_ask":true}`, check, "plan", true, false, false},
		{"no permission mode", `{"continue_ask":true}`, check, "", true, false, false},
		{"already continued", `{"continue_ask":true}`, check, "default", true, true, false},
		{"a push", `{"continue_ask":true}`, "Want me to push it?", "default", true, false, false},
		{"steer off", `{"continue_ask":true,"steer_user":"off"}`, check, "default", true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newContinueEnv(t)
			t.Setenv("AI_AGENT", "claude-code_2-1-354_harness")
			if err := os.WriteFile(filepath.Join(e.root, store.FileConfig), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.wrote {
				e.edit("p1", "t1")
			} else {
				e.tool("p1", "t1", "Bash", map[string]any{"command": "ls"}, 0)
			}
			got := askStop(e, "p1", c.msg, c.mode, c.active)
			if strings.Contains(got, askedText) != c.want {
				t.Errorf("printed %q, want continued = %v", got, c.want)
			}
			if c.want {
				t.Logf("printed %s", got)
				if strings.Contains(askStop(e, "p1", c.msg, c.mode, true), askedText) {
					t.Error("the second Stop continued the turn again")
				}
			}
		})
	}
}

// TestStopContinue_AQuestionOfAnUnnamedTurn: a payload that names no turn may
// have an earlier turn's writes read as its own, so it is not continued.
// Break: continue it.
func TestStopContinue_AQuestionOfAnUnnamedTurn(t *testing.T) {
	e := newContinueEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-354_harness")
	if err := os.WriteFile(filepath.Join(e.root, store.FileConfig), []byte(`{"continue_ask":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.edit("p1", "t1")
	if got := askStop(e, "", "Want me to run the tests?", "default", false); strings.Contains(got, askedText) {
		t.Errorf("printed %q, want no continue", got)
	}
	if got := askStop(e, "p1", "Want me to run the tests?", "default", false); !strings.Contains(got, askedText) {
		t.Errorf("premise: the named turn printed %q, want it continued", got)
	}
}

// TestStopContinue_AQuestionDoesNotHideTheConfirmation: the Stop that ends a
// continued turn says the check passed, whether or not its message ends
// asking leave. Break: read the question as a cause that still stands.
func TestStopContinue_AQuestionDoesNotHideTheConfirmation(t *testing.T) {
	e := newContinueEnv(t)
	e.edit("p1", "t1")
	if got := e.stop("p1", "Done.", false); !strings.Contains(got, untestedText) {
		t.Fatalf("premise: first Stop printed %q", got)
	}
	e.goTest("p1", "t2", 0)
	if got := e.stop("p1", "Done. Want me to check the logs?", true); !strings.Contains(got, "Confirmed: continued once") {
		t.Errorf("second Stop printed %q, want the confirmation", got)
	}
}
