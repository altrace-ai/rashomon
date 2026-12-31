package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	hlPrint     = "CLAUDE_CODE_ENTRYPOINT=sdk-cli"
	hlConfigOn  = `{"steer_headless":true}`
	hlConfigOff = `{"steer_headless":false}`
	// hlVar once stood for the config key. A repository's committed settings
	// can set a variable, so nothing reads it.
	hlVar     = "RASHOMON_STEER_HEADLESS=1"
	hlProgram = "CLAUDE_AGENT_SDK_VERSION=0.3.316"
	// hlNotice is the one line a claude -p session with steer_headless off
	// prints in place of its first note.
	hlNotice = "rashomon: a note was built and not sent to the agent (Claude Code 2.1.280, PostToolUse; " +
		"delivery verified from 2.1.280): claude -p and SDK sessions receive no notes by design. Shown once per session."
)

// hlCase is one session nobody watches: its environment, the config.json it
// reads ("" for none), and whether its notes reach the agent.
type hlCase struct {
	name   string
	env    []string
	config string
	sent   bool
}

func hlCases() []hlCase {
	return []hlCase{
		{"claude -p", []string{hlPrint}, "", true},
		{"claude -p, the config", []string{hlPrint}, hlConfigOn, true},
		{"claude -p, the config says false", []string{hlPrint}, hlConfigOff, false},
		{"claude -p, the config says false, the variable 1", []string{hlPrint, hlVar}, hlConfigOff, false},
		{"claude -p under CI", []string{hlPrint, "CI=true"}, "", true},
		{"claude -p under CI, the config says false", []string{hlPrint, "CI=true"}, hlConfigOff, false},
		{"claude -p, the config, steer off", []string{hlPrint}, `{"steer_headless":true,"steer_user":"off"}`, false},
	}
}

func (e *env) hlConfig(body string) {
	e.t.Helper()
	if body == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(e.home, "config.json"), []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// hlMasked lands an edit and call 3060's line, and returns what the line's
// post printed.
func (e *env) hlMasked(env ...string) string {
	e.t.Helper()
	if res := e.stCall("toolu_e", "Edit", stEdit, 0, env...); res.stdout != "" {
		e.t.Fatalf("premise: the edit's post printed %q", res.stdout)
	}
	return e.maBash("toolu_v", maCall3060(e.t, "/tmp/project"), "vet is not allowed directly", env...)
}

// TestHeadless_ThePromptsNoteFollowsTheOptIn: a claude -p prompt carries the
// note to the agent unless the person set it off, and its steer line says
// unattended either way. Break: open the mirror and leave ED-9's clamp.
func TestHeadless_ThePromptsNoteFollowsTheOptIn(t *testing.T) {
	for _, c := range hlCases() {
		t.Run(c.name, func(t *testing.T) {
			e := newSteerEnv(t)
			e.ruleProject()
			e.hlConfig(c.config)
			_, out := e.prompt(e.cwd, "fix the nil check in "+pf1bPath, "prompt-2", c.env...)
			if got := out.HookSpecificOutput.AdditionalContext; (got != "") != c.sent {
				t.Errorf("the agent was told %q, want a note: %v", got, c.sent)
			}
			lines := e.steerLines()
			if len(lines) != 1 || lines[0].str("attendance") != "unattended" {
				t.Fatalf("steer lines %v, want one, unattended", lines)
			}
			if got := lines[0].str("suppressed_by") == ""; got != c.sent {
				t.Errorf("suppressed_by %q, want none: %v", lines[0].str("suppressed_by"), c.sent)
			}
		})
	}
}

// TestHeadless_ThePostsNoteFollowsTheOptIn: the same for the note after a
// call. With steer_headless off the post prints one line for the person, byte
// for byte, and nothing for the agent. Break: read the switch on the prompt
// path alone.
func TestHeadless_ThePostsNoteFollowsTheOptIn(t *testing.T) {
	for _, c := range hlCases() {
		t.Run(c.name, func(t *testing.T) {
			e := newSteerEnv(t)
			e.hlConfig(c.config)
			stdout := e.hlMasked(c.env...)
			if got := strings.Contains(stdout, `"additionalContext"`); got != c.sent {
				t.Errorf("the post printed %q, want a note for the agent: %v", stdout, c.sent)
			}
			if c.sent && !strings.Contains(maText(t, stdout), maMaskedVet) {
				t.Errorf("the post printed %q, want %q", stdout, maMaskedVet)
			}
			if c.config == hlConfigOff && len(c.env) == 1 && !printsOnly(stdout, hlNotice) {
				t.Errorf("the post printed %q, want the one line alone: %q", stdout, hlNotice)
			}
		})
	}
	t.Run("CI at a prompt", func(t *testing.T) {
		if out := newSteerEnv(t).hlMasked("CI=true"); !strings.Contains(out, `"additionalContext"`) {
			t.Errorf("nothing set: the post printed %q, want a note for the agent", out)
		}
		for _, env := range [][]string{{"CI=true"}, {"CI=true", hlVar}} {
			e := newSteerEnv(t)
			e.hlConfig(hlConfigOff)
			if out := e.hlMasked(env...); out != "" {
				t.Errorf("the config says false, under %q: the post printed %q, want nothing", env, out)
			}
		}
	})
}

// hlSideCall runs one Bash or Edit call through hooks passed with --settings, whose
// command lines name no install, and returns what the post printed.
func (e *env) hlSideCall(id, tool string, input map[string]any, stdout string, env ...string) string {
	e.t.Helper()
	envs := append([]string{stAgent, "CI="}, env...)
	if res := e.run(stPayload(e.t, "PreToolUse", id, tool, input, nil), envs, "hook"); res.exitCode != 0 || res.stdout != "" {
		e.t.Fatalf("hook %s: exit %d, stdout %q, stderr %q", id, res.exitCode, res.stdout, res.stderr)
	}
	more := map[string]any{"tool_response": map[string]any{"stdout": stdout, "stderr": "", "interrupted": false}}
	res := e.run(stPayload(e.t, "PostToolUse", id, tool, input, more), envs, "post")
	if res.exitCode != 0 {
		e.t.Fatalf("post %s: exit %d, stderr %q", id, res.exitCode, res.stderr)
	}
	return res.stdout
}

// hlEntries fails the test unless every coverage record of phase says hook_entry
// want, and there is one.
func (e *env) hlEntries(phase, want string) {
	e.t.Helper()
	recs := e.coverage(testSession, phase)
	if len(recs) == 0 {
		e.t.Errorf("no %s coverage record", phase)
	}
	for _, r := range recs {
		if got := r.str("hook_entry"); got != want {
			e.t.Errorf("the %s record says hook_entry %q, want %q: %s", phase, got, want, r.raw)
		}
	}
}

// TestHeadless_AFirstRunWithSettingsIsSteeredAndCovered: claude -p with this
// binary's hooks passed by --settings, on a machine nothing was installed on,
// is steered from its first run with no screen: SessionStart leaves one
// first_run_notice record and the note reaches the agent. No file on disk holds
// the entries, so the start reads absent, and the first post, the third hook to
// run, proves them: it and the end say present_invocation, and the report takes
// the run as covered. A session at a prompt with no install records no consent.
// Break: leave coverage reading the files alone, and the whole run reads as
// unhooked.
func TestHeadless_AFirstRunWithSettingsIsSteeredAndCovered(t *testing.T) {
	e := newEnv(t)
	start := func(env ...string) {
		t.Helper()
		if res := e.run(e.sessionPayload("start", testSession), append([]string{stAgent, "CI="}, env...), "probe", "start"); res.exitCode != 0 {
			t.Fatalf("probe start: exit %d, stderr %q", res.exitCode, res.stderr)
		}
	}
	start("CLAUDE_CODE_ENTRYPOINT=cli")
	if b, err := os.ReadFile(filepath.Join(e.home, "consent.json")); err == nil {
		t.Fatalf("a session at a prompt recorded consent: %s", b)
	}
	start(hlPrint)
	recorded := string(e.consentBytes())
	if strings.Count(recorded, "\n") != 1 || !strings.Contains(recorded, `"via":"first_run_notice"`) {
		t.Fatalf("consent.json holds %q, want one first_run_notice record", recorded)
	}
	e.hlSideCall("toolu_e", "Edit", stEdit, "", hlPrint)
	if out := e.hlSideCall("toolu_v", "Bash", map[string]any{"command": maCall3060(t, "/tmp/project")}, "vet is not allowed directly", hlPrint); !strings.Contains(out, `"additionalContext"`) {
		t.Errorf("the post printed %q, want a note for the agent", out)
	}
	if res := e.run(e.sessionPayload("end", testSession), []string{stAgent, "CI=", hlPrint}, "probe", "end"); res.exitCode != 0 {
		t.Fatalf("probe end: exit %d, stderr %q", res.exitCode, res.stderr)
	}
	if got := string(e.consentBytes()); got != recorded {
		t.Errorf("the run went on to change consent.json to %q", got)
	}
	e.hlEntries("start", "absent")
	e.hlEntries("post", "present_invocation")
	e.hlEntries("end", "present_invocation")
	if c := e.report(testSession).Coverage; c.State != "verified" || c.HookEntryAtStart != "present_invocation" || c.HookEntryAtEnd != "present_invocation" {
		t.Errorf("the report's coverage is %+v, want it verified and present_invocation at both ends", c)
	}

	// Entries watch wrote and somebody deleted are gone, not passed by hand,
	// whether or not the hook still running names its install.
	t.Run("a watch install whose entries were deleted", func(t *testing.T) {
		e := newEnv(t)
		e.watched(testSession)
		if err := os.WriteFile(e.settingsPath(), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.stCall("toolu_1", "Edit", stEdit, 0, hlPrint)
		e.hlSideCall("toolu_2", "Edit", stEdit, "", hlPrint)
		e.hlSideCall("toolu_3", "Edit", stEdit, "", hlPrint)
		if res := e.run(e.sessionPayload("end", testSession), []string{stAgent, "CI=", hlPrint}, "probe", "end"); res.exitCode != 0 {
			t.Fatalf("probe end: exit %d, stderr %q", res.exitCode, res.stderr)
		}
		e.hlEntries("post", "absent")
		e.hlEntries("end", "absent")
		if c := e.report(testSession).Coverage; c.State != "unverified" || c.HookEntryAtEnd != "absent" {
			t.Errorf("the report's coverage is %+v, want it unverified and absent at the end", c)
		}
	})

	// Unmarked project .claude/settings.json hooks deleted wholesale mid-session
	// must stay absent rather than flipping to present_invocation.
	t.Run("unmarked project settings deleted mid-session", func(t *testing.T) {
		e := newEnv(t)
		projSettings := filepath.Join(e.cwd, ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(projSettings), 0o700); err != nil {
			t.Fatal(err)
		}
		const unmarked = `{"hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"rashomon hook","timeout":5}]}],"PostToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"rashomon post","timeout":5}]}]}}`
		if err := os.WriteFile(projSettings, []byte(unmarked), 0o600); err != nil {
			t.Fatal(err)
		}
		if res := e.run(e.sessionPayload("start", testSession), []string{stAgent, "CI=", hlPrint}, "probe", "start"); res.exitCode != 0 {
			t.Fatalf("probe start: exit %d, stderr %q", res.exitCode, res.stderr)
		}
		e.hlSideCall("toolu_1", "Edit", stEdit, "", hlPrint)
		e.hlEntries("start", "present_settings")
		if err := os.WriteFile(projSettings, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.hlSideCall("toolu_2", "Edit", stEdit, "", hlPrint)
		if res := e.run(e.sessionPayload("end", testSession), []string{stAgent, "CI=", hlPrint}, "probe", "end"); res.exitCode != 0 {
			t.Fatalf("probe end: exit %d, stderr %q", res.exitCode, res.stderr)
		}
		e.hlEntries("end", "absent")
		if c := e.report(testSession).Coverage; c.State != "unverified" || c.HookEntryAtEnd != "absent" {
			t.Errorf("the report's coverage after deleting unmarked project settings is %+v, want unverified and absent at end", c)
		}
	})
}

// TestHeadless_TheOptInRecordsNoProgramThePersonDeclined: an Agent SDK program
// is recorded only on a y to the consent screen's second question, and the
// opt-in is not that y: the program's call prints and writes nothing. Break:
// read the opt-in before the consent answer.
func TestHeadless_TheOptInRecordsNoProgramThePersonDeclined(t *testing.T) {
	e := newSteerEnv(t)
	e.hlConfig(hlConfigOn)
	if out := e.hlMasked(hlPrint, hlProgram); out != "" {
		t.Errorf("the program's post printed %q, want nothing", out)
	}
	for _, r := range e.read(testSession, "records.ndjson") {
		if id := r.str("tool_use_id"); id == "toolu_e" || id == "toolu_v" {
			t.Errorf("the program's call was recorded: %s", r.raw)
		}
	}
}
