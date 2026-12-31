package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestEditMarks_OnAndOffWriteTheKeyTheHooksRead: a bare edit-marks says the
// default and writes nothing; on and off write edit_marks as the hooks read it,
// off as a switch the person set and not as an absent key; and every other
// switch stays as it was.
func TestEditMarks_OnAndOffWriteTheKeyTheHooksRead(t *testing.T) {
	st, _ := stcStore(t)
	stcRun(t, cmdSteer, "off")
	before := stcTree(t, st.Root())
	if out := stcRun(t, cmdEditMarks); out != "edit-marks: off (the default; no switch is set)\n" {
		t.Errorf("a bare edit-marks with no switch = %q", out)
	}
	if after := stcTree(t, st.Root()); after != before {
		t.Errorf("a bare edit-marks changed the store:\nbefore %s\nafter  %s", before, after)
	}
	for _, c := range []struct {
		args []string
		on   bool
		want string
	}{
		{[]string{"on"}, true, "edit-marks: on (set by you, for every project)\n"},
		{[]string{"off"}, false, "edit-marks: off (set by you, for every project)\n"},
		{[]string{"--user", "on"}, true, "edit-marks: on (set by you, for every project)\n"},
	} {
		if out := stcRun(t, cmdEditMarks, c.args...); out != c.want {
			t.Errorf("edit-marks %q printed %q, want %q", c.args, out, c.want)
		}
		if out := stcRun(t, cmdEditMarks); out != c.want {
			t.Errorf("after edit-marks %q the state is %q, want %q", c.args, out, c.want)
		}
		got, err := store.ReadConfig(st.Root())
		if err != nil {
			t.Fatal(err)
		}
		if got.EditMarksOn() != c.on || got.EditMarksSwitchedOff() == c.on || !got.SteerOffUser() {
			t.Errorf("after edit-marks %q the config is %+v; want marks on %v and the notes still off", c.args, got, c.on)
		}
	}
}

// TestEditMarks_RefusesWhatItDoesNotKnow: an unknown word, a second one, and
// --project, which config.json has no key for, are errors and write nothing.
func TestEditMarks_RefusesWhatItDoesNotKnow(t *testing.T) {
	st, _ := stcStore(t)
	before := stcTree(t, st.Root())
	for args, want := range map[string]string{
		"now": `unknown argument "now"`, "on now": `unknown argument "now"`, "On": `unknown argument "On"`,
		"on --project": "no switch per project", "--project": "no switch per project", "on --user --project": "name one",
	} {
		if err := cmdEditMarks(strings.Fields(args), io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("edit-marks %s = %v, want an error saying %q", args, err, want)
		}
	}
	if after := stcTree(t, st.Root()); after != before {
		t.Errorf("a refused edit-marks changed the store:\nbefore %s\nafter  %s", before, after)
	}
}

// TestEditMarks_AnAgentSessionCannotSetTheSwitch: the marks say what an agent's
// edit took out of the tests, so off refuses an agent session and writes
// nothing, while the bare verb still says the state and on, which marks more of
// the agent's edits, is anyone's.
func TestEditMarks_AnAgentSessionCannotSetTheSwitch(t *testing.T) {
	st, _ := stcStore(t)
	p := filepath.Join(st.Root(), store.FileConfig)
	const seed = "{ \"edit_marks\": \"on\" }\n" // not the writer's form, so any write shows
	if err := os.WriteFile(p, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDECODE", "1")
	var stdout, errOut bytes.Buffer
	if code := run([]string{"edit-marks", "off"}, nil, &stdout, &errOut); code != exitFail || stdout.Len() != 0 {
		t.Errorf("edit-marks off in an agent session: exit %d, stdout %q", code, stdout.String())
	}
	wantRefusal(t, "edit-marks off", errOut.String(), "edit-marks off", "written")
	if b, err := os.ReadFile(p); err != nil || string(b) != seed {
		t.Errorf("an agent session changed config.json: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(st.Root(), store.FileConfigLock)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an agent session took the config lock: %v", err)
	}
	if out := stcRun(t, cmdEditMarks); !strings.HasPrefix(out, "edit-marks: on (") {
		t.Errorf("a bare edit-marks in an agent session = %q, want the state", out)
	}
	lswConfig(t, st.Root(), `{}`)
	declareRashomon(t, st.Root(), time.Now())
	if out := stcRun(t, cmdEditMarks, "on"); !strings.HasPrefix(out, "edit-marks: on (") {
		t.Errorf("edit-marks on in an agent session = %q, want it set", out)
	}
}

// TestEditMarks_NoStoreHoldsNoSwitch: with no store the bare verb says off, on
// is refused, and neither makes one.
func TestEditMarks_NoStoreHoldsNoSwitch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "none")
	benchSetenv(t, root, t.TempDir())
	t.Chdir(t.TempDir())
	t.Setenv("CLAUDECODE", "")
	if out := stcRun(t, cmdEditMarks); !strings.HasPrefix(out, "edit-marks: off (nothing has been recorded here") {
		t.Errorf("a bare edit-marks with no store = %q", out)
	}
	if err := cmdEditMarks([]string{"on"}, io.Discard); err == nil || !strings.Contains(err.Error(), "nothing has been recorded here yet") {
		t.Errorf("edit-marks on with no store = %v, want the no-store refusal", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("edit-marks made the store root: %v", err)
	}
}

// TestEditMarks_AConfigThatDoesNotReadIsOffAndIsNotReplaced: the hooks keep no
// mark over it, so the state is off with the reason, and on leaves the file. A file
// that parses with a value of the wrong kind reads as off, and on heals it.
func TestEditMarks_AConfigThatDoesNotReadIsOffAndIsNotReplaced(t *testing.T) {
	st, _ := stcStore(t)
	lswConfig(t, st.Root(), `{"edit_marks":true}`)
	if out := stcRun(t, cmdEditMarks); !strings.HasPrefix(out, "edit-marks: on (") {
		t.Errorf("a bare edit-marks over an unquoted true = %q, want on", out)
	}
	lswConfig(t, st.Root(), `{"edit_marks":1}`)
	if out := stcRun(t, cmdEditMarks); !strings.HasPrefix(out, "edit-marks: off (") || strings.Contains(out, "unreadable") {
		t.Errorf("a bare edit-marks over a number = %q, want off", out)
	}
	if out := stcRun(t, cmdEditMarks, "on"); !strings.HasPrefix(out, "edit-marks: on (") {
		t.Errorf("edit-marks on over a number = %q, want it set", out)
	}
	if c, err := store.ReadConfig(st.Root()); err != nil || !c.EditMarksOn() || len(c.Warnings) != 0 {
		t.Errorf("after edit-marks on the config is %+v, %v; want it healed", c, err)
	}
	const broken = `{`
	lswConfig(t, st.Root(), broken)
	if out := stcRun(t, cmdEditMarks); !strings.HasPrefix(out, "edit-marks: off (config.json is unreadable: ") {
		t.Errorf("a bare edit-marks = %q, want off and why", out)
	}
	if err := cmdEditMarks([]string{"on"}, io.Discard); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("edit-marks on = %v, want the refusal", err)
	}
	if b, err := os.ReadFile(filepath.Join(st.Root(), store.FileConfig)); err != nil || string(b) != broken {
		t.Errorf("config.json is %q, %v; want it as it was", b, err)
	}
}

// TestEditMarks_IsDispatchedAndHasUsage: run reaches the verb, and its entry is
// on the usage screen, which install.sh reads before it offers the command.
func TestEditMarks_IsDispatchedAndHasUsage(t *testing.T) {
	if verbNamed("edit-marks") == nil || !strings.Contains(verbUsage, "\n  rashomon edit-marks [on|off] [--user]\n") {
		t.Error("edit-marks is not dispatched, or has no entry on the usage screen")
	}
	if text, ok := verbHelp("edit-marks"); !ok || !strings.HasPrefix(text, "  rashomon edit-marks ") {
		t.Errorf("edit-marks --help = %q, %v", text, ok)
	}
}
