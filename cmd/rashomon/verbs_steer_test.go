package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// stcStore is a store at a fresh root, with the working directory moved to a
// fresh project directory, which it returns beside the store. The agent
// signal is cleared, since steer on and off refuse an agent session and a
// test run from one inherits it.
func stcStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	t.Setenv("CLAUDECODE", "")
	root := t.TempDir()
	benchSetenv(t, root, t.TempDir())
	proj := t.TempDir()
	t.Chdir(proj)
	st, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return st, proj
}

// stcDecision is a steer line a test appends.
type stcDecision struct {
	session, pattern, event, level, state, by, delivery string
	at                                                  int64
}

// stcAppend writes each decision as a steer line of its session, with a
// model text no verb may print.
func stcAppend(t *testing.T, st *store.Store, ds ...stcDecision) {
	t.Helper()
	for _, d := range ds {
		l := &steer.Line{Type: steer.LineType, V: steer.LineVersion, ID: fmt.Sprintf("%032d", d.at), SteerID: fmt.Sprintf("%032d", d.at),
			AtUnixMS: d.at, SessionID: d.session, Pattern: d.pattern, Level: d.level, Event: d.event,
			State: steer.LineState(d.state), ModelText: "NOTE-TEXT-NO-VERB-MAY-PRINT", UserText: "NOTE-TEXT-NO-VERB-MAY-PRINT"}
		if d.by != "" {
			by := steer.SuppressedBy(d.by)
			l.SuppressedBy = &by
		}
		if d.delivery != "" {
			dv := steer.Delivery(d.delivery)
			l.Delivery = &dv
		}
		if err := st.AppendSteer(d.session, func(io.ReaderAt) ([]store.SteerLine, error) { return []store.SteerLine{l}, nil }); err != nil {
			t.Fatal(err)
		}
	}
}

// stcRun is a verb's output.
func stcRun(t *testing.T, verb func([]string, io.Writer) error, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := verb(args, &out); err != nil {
		t.Fatalf("%q: %v", args, err)
	}
	return out.String()
}

// stcFixture is the decisions the read verbs are tested on.
var stcFixture = []stcDecision{
	{"s1", "regression-location", "PostToolUseFailure", "nudge", "delivered", "", "delivered", 1_800_000_000_000},
	{"s1", "regression-location", "PostToolUseFailure", "nudge", "suppressed", "budget_pattern", "suppressed_budget", 1_800_000_001_000},
	{"s2", "task-preflight", "UserPromptSubmit", "flag", "delivered", "steer_off", "flag_only", 1_800_000_002_000},
	{"s2", "regression-location", "PostToolUseFailure", "flag", "delivered", "consent_missing", "flag_only", 1_800_000_003_000},
}

func TestSTC1_SteerOffUserWritesTheUsersKey(t *testing.T) {
	st, _ := stcStore(t)
	if out := stcRun(t, cmdSteer); !strings.HasPrefix(out, "steer: on (you: on; this project: on") {
		t.Errorf("bare steer = %q", out)
	}
	if out := stcRun(t, cmdSteer, "off"); !strings.HasPrefix(out, "steer: off (you: off;") {
		t.Errorf("steer off = %q", out)
	}
	c, err := store.ReadConfig(st.Root())
	if err != nil || !c.SteerOffUser() {
		t.Fatalf("config after steer off = %+v, %v", c, err)
	}
	if len(c.SteerProjects) != 0 {
		t.Errorf("steer off --user wrote a project key: %v", c.SteerProjects)
	}
	if out := stcRun(t, cmdSteer, "on", "--user"); !strings.HasPrefix(out, "steer: on (you: on;") {
		t.Errorf("steer on = %q", out)
	}
	if c, _ := store.ReadConfig(st.Root()); c.SteerOffUser() {
		t.Errorf("steer on left the user's key: %+v", c)
	}
}

func TestSTC1_SteerRefusesWhatItDoesNotKnow(t *testing.T) {
	stcStore(t)
	for _, args := range [][]string{{"off", "--user", "--project"}, {"off", "now"}, {"set"}, {"explain", "x"}, {"log", "--tail"}} {
		if err := cmdSteer(args, io.Discard); err == nil {
			t.Errorf("steer %q was accepted", args)
		}
	}
}

// The steered agent must not turn its own notes off: steer off, either scope,
// and each headless switch's off refuse an agent session as repair does, and
// write nothing. The seed is not in writeConfig's form, so even a write that
// changes no switch would show. What turns them on is anyone's.
func TestSTC1q_AnAgentSessionCannotSetTheSteerSwitch(t *testing.T) {
	st, _ := stcStore(t)
	p := filepath.Join(st.Root(), store.FileConfig)
	seed := "{ \"steer_user\": \"off\" }\n"
	if err := os.WriteFile(p, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDECODE", "1")
	for _, c := range []struct{ args, run string }{
		{"off", "off --user"}, {"off --user", "off --user"}, {"off --project", "off --project"},
		{"headless off", "headless off"}, {"headless --continue off", "headless --continue off"},
		{"headless on --continue off", "headless on --continue off"}, {"continue-untested off", "continue-untested off"},
	} {
		if err := cmdSteer(strings.Fields(c.args), io.Discard); err == nil {
			t.Errorf("steer %s in an agent session = nil, want a refusal naming `rashomon steer %s`", c.args, c.run)
		} else {
			wantRefusal(t, "steer "+c.args, err.Error(), "steer "+c.run, "written")
		}
	}
	if b, _ := os.ReadFile(p); string(b) != seed {
		t.Errorf("an agent session changed config.json: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(st.Root(), store.FileConfigLock)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an agent session took the config lock: %v", err)
	}
	declareRashomon(t, st.Root(), time.Now())
	for args, want := range map[string]string{
		"on": "steer: on (", "on --project": "steer: ", "headless on": "steer headless: on ",
		"headless --continue on": "steer headless: on ", "continue-untested on": "steer continue-untested: on",
		"headless": "steer headless: on ", "continue-untested": "steer continue-untested: on",
	} {
		if out := stcRun(t, cmdSteer, strings.Fields(args)...); !strings.HasPrefix(out, want) {
			t.Errorf("steer %s in an agent session = %q, want %q", args, out, want)
		}
	}
}

// TestHeadless_TheVerbsSetAndSayTheSwitches: each of steer headless and steer
// continue-untested says its state and writes nothing with no word, sets the
// key it names with one and leaves the others, and says so where every note is
// off besides. Break: set the headless notes from --continue's word.
func TestHeadless_TheVerbsSetAndSayTheSwitches(t *testing.T) {
	st, _ := stcStore(t)
	before := stcTree(t, st.Root())
	state := func(headless, cont, untested bool) string {
		return fmt.Sprintf("steer headless: %s (claude -p, Agent SDK programs and CI); continue: %s (claude -p and Agent SDK programs)\nsteer continue-untested: %s\n",
			onOffWord(headless), onOffWord(cont), onOffWord(untested))
	}
	says := func() string { return stcRun(t, cmdSteer, "headless") + stcRun(t, cmdSteer, "continue-untested") }
	if got, want := says(), state(true, false, true); got != want {
		t.Errorf("with no switch set: %q, want %q", got, want)
	}
	if after := stcTree(t, st.Root()); after != before {
		t.Errorf("asking changed the store:\nbefore %s\nafter  %s", before, after)
	}
	for _, c := range []struct {
		args                     string
		headless, cont, untested bool
	}{
		{"headless off", false, false, true},
		{"headless --continue on", false, true, true},
		{"continue-untested off", false, true, false},
		{"headless on --continue off", true, false, false},
		{"headless off --continue", false, true, false},
		{"continue-untested on", false, true, true},
		{"headless on", true, true, true},
	} {
		stcRun(t, cmdSteer, strings.Fields(c.args)...)
		if got, want := says(), state(c.headless, c.cont, c.untested); got != want {
			t.Errorf("after steer %s: %q, want %q", c.args, got, want)
		}
		cfg, err := store.ReadConfig(st.Root())
		if err != nil || cfg.SteerHeadlessOn() != c.headless || cfg.ContinueHeadlessOn() != c.cont || cfg.ContinueUntestedOn() != c.untested {
			t.Errorf("after steer %s the config is %+v, %v", c.args, cfg, err)
		}
	}
	for _, args := range []string{"headless maybe", "headless on now", "headless --continue on now", "headless --continue maybe", "continue-untested maybe", "continue-untested on now"} {
		if err := cmdSteer(strings.Fields(args), io.Discard); err == nil || !strings.Contains(err.Error(), "unknown argument") {
			t.Errorf("steer %s = %v, want it refused", args, err)
		}
	}
	stcRun(t, cmdSteer, "off")
	if out := stcRun(t, cmdSteer, "headless"); !strings.Contains(out, "every note is off until `rashomon steer on`") {
		t.Errorf("steer headless with the notes off = %q, want it to say so", out)
	}
	lswConfig(t, st.Root(), `{"steer_headless":1}`)
	if out := stcRun(t, cmdSteer, "headless"); !strings.HasPrefix(out, "steer headless: off (") {
		t.Errorf("steer headless over a bad value = %q, want off", out)
	}
	if err := cmdSteer([]string{"headless", "on"}, io.Discard); err != nil {
		t.Errorf("steer headless on healing a bad value = %v, want nil", err)
	}
	lswConfig(t, st.Root(), `{`)
	if out := stcRun(t, cmdSteer, "headless"); !strings.HasPrefix(out, "steer: off (config.json is unreadable: ") {
		t.Errorf("steer headless over broken outer JSON = %q, want off and why", out)
	}
	if err := cmdSteer([]string{"headless", "on"}, io.Discard); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("steer headless on over broken outer JSON = %v, want the refusal", err)
	}
}

// TestAGSM1_AnAgentSessionMaySetTheSummarySwitch: summary on and off, either
// scope, run in an agent session and after a recent call.
func TestAGSM1_AnAgentSessionMaySetTheSummarySwitch(t *testing.T) {
	st, _ := stcStore(t)
	t.Setenv("CLAUDECODE", "1")
	declareRashomon(t, st.Root(), time.Now())
	for _, c := range []struct{ args, want string }{
		{"off", "summary: off\n"}, {"on", "summary: on\n"},
		{"off --project", "summary: off for this project ("}, {"on --project", "summary: on for this project ("}, {"", "summary: on (you: on"},
	} {
		if out := stcRun(t, cmdSummary, strings.Fields(c.args)...); !strings.HasPrefix(out, c.want) {
			t.Errorf("summary %s in an agent session = %q, want %q", c.args, out, c.want)
		}
	}
}

func TestSTC1_NoStoreHoldsNoSwitch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "none")
	benchSetenv(t, root, t.TempDir())
	t.Chdir(t.TempDir())
	t.Setenv("CLAUDECODE", "") // the no-store branch, not the agent-session refusal
	if err := cmdSteer([]string{"off"}, io.Discard); err == nil || !strings.Contains(err.Error(), "nothing has been recorded here yet") {
		t.Errorf("steer off with no store = %v, want the no-store refusal", err)
	}
	for _, verb := range []func([]string, io.Writer) error{cmdSteer, cmdScorecard} {
		if out := stcRun(t, verb); out == "" {
			t.Error("a read verb with no store said nothing")
		}
	}
	for _, args := range []string{"headless on", "continue-untested off"} {
		if err := cmdSteer(strings.Fields(args), io.Discard); err == nil || !strings.Contains(err.Error(), "nothing has been recorded here yet") {
			t.Errorf("steer %s with no store = %v, want the no-store refusal", args, err)
		}
	}
	for _, args := range [][]string{{"explain"}, {"log"}, {"headless"}, {"continue-untested"}} {
		if out := stcRun(t, cmdSteer, args...); !strings.Contains(out, "nothing has been recorded here") {
			t.Errorf("steer %v with no store = %q", args, out)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("a verb made the store root: %v", err)
	}
}

func TestSTC1b_ProjectScopeOnlyThatProject(t *testing.T) {
	st, a := stcStore(t)
	out := stcRun(t, cmdSteer, "off", "--project")
	if !strings.Contains(out, "steer: off (you: on; this project: off") {
		t.Errorf("steer off --project = %q", out)
	}
	c, err := store.ReadConfig(st.Root())
	if err != nil {
		t.Fatal(err)
	}
	// The key the hook looks the project up by: baseline.Key of the payload's cwd.
	if !c.SteerOffFor(baseline.Key(a)) || c.SteerOffUser() {
		t.Errorf("config = %+v: the project is not off, or the user is", c)
	}
	b := t.TempDir()
	t.Chdir(b)
	if c.SteerOffFor(baseline.Key(b)) {
		t.Error("another project reads off")
	}
	if out := stcRun(t, cmdSteer); !strings.Contains(out, "steer: on (you: on; this project: on") {
		t.Errorf("steer in the other project = %q", out)
	}
	t.Chdir(a)
	if out := stcRun(t, cmdSteer, "on", "--project"); !strings.Contains(out, "steer: on (you: on; this project: on") {
		t.Errorf("steer on --project = %q", out)
	}
	if c, _ := store.ReadConfig(st.Root()); c.SteerOffFor(baseline.Key(a)) || len(c.SteerProjects) != 0 {
		t.Errorf("steer on --project left %v", c.SteerProjects)
	}
}

func TestSTC1_SwitchesKeepEachOthersKeys(t *testing.T) {
	st, _ := stcStore(t)
	stcRun(t, cmdSteer, "off", "--project")
	stcRun(t, cmdSummary, "off", "--project")
	stcRun(t, cmdSummary, "off")
	stcRun(t, cmdSteer, "off")
	c, err := store.ReadConfig(st.Root())
	if err != nil {
		t.Fatal(err)
	}
	if len(c.SteerProjects) != 1 || len(c.SummaryProjects) != 1 || c.SummaryOn() || !c.SteerOffUser() {
		t.Errorf("config = %+v", c)
	}
}

func TestSTC1_SummaryScopes(t *testing.T) {
	st, proj := stcStore(t)
	key := baseline.Key(proj)
	if out := stcRun(t, cmdSummary, "off", "--project"); !strings.HasPrefix(out, "summary: off for this project (") {
		t.Errorf("summary off --project = %q", out)
	}
	c, _ := store.ReadConfig(st.Root())
	if !c.SummaryOn() || c.SummaryOnFor(key) {
		t.Errorf("project off: user on = %v, project on = %v", c.SummaryOn(), c.SummaryOnFor(key))
	}
	if summaryOn(st.Root(), key) || !summaryOn(st.Root(), "/another") {
		t.Error("the Stop line's reader does not honour the project's key alone")
	}
	if out, want := stcRun(t, cmdSummary), "summary: off (you: on; this project: off, "+safeText(key)+")\n"; out != want {
		t.Errorf("summary = %q, want %q: the effective state, both scopes", out, want)
	}
	if out, want := stcRun(t, cmdSummary, "--project"), "summary: off (you: on; this project: off, "+safeText(key)+")\n"; out != want {
		t.Errorf("summary --project = %q, want %q", out, want)
	}
	stcRun(t, cmdSummary, "on", "--project")
	if c, _ := store.ReadConfig(st.Root()); !c.SummaryOnFor(key) {
		t.Error("summary on --project did not clear the project's key")
	}
	stcRun(t, cmdSummary, "off")
	if out, want := stcRun(t, cmdSummary), "summary: off (you: off; this project: on, "+safeText(key)+")\n"; out != want {
		t.Errorf("summary with the user's off = %q, want %q", out, want)
	}
	stcRun(t, cmdSummary, "on")
	if err := cmdSummary([]string{"off", "--user", "--project"}, io.Discard); err == nil {
		t.Error("two scopes were accepted")
	}
}

func TestSTC1c_SteerLogPrintsClosedFields(t *testing.T) {
	st, _ := stcStore(t)
	stcAppend(t, st, stcFixture...)
	stcAppend(t, st, stcDecision{"s3", "ghp_NotAPatternAnyoneKnows", "PostToolUse", "nudge", "suppressed", "invented\nreason", "shadow", 1_800_000_004_000})
	out := stcRun(t, cmdSteer, "log")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 {
		t.Fatalf("steer log printed %d lines:\n%s", len(lines), out)
	}
	for _, want := range []string{"2027-01-15T08:00:00Z", "session s1", "PostToolUseFailure", "regression-location", "level nudge",
		"delivered", "by budget_pattern", "delivery suppressed_budget", "by steer_off", "delivery shadow", "level flag", "by consent_missing", "delivery flag_only"} {
		if !strings.Contains(out, want) {
			t.Errorf("steer log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "NOTE-TEXT") || strings.Contains(out, "ghp_") || strings.Contains(out, "invented") {
		t.Errorf("steer log printed text outside its closed fields:\n%s", out)
	}
	if !strings.Contains(lines[4], "?  level nudge  suppressed  by ?  delivery shadow") {
		t.Errorf("a foreign pattern and reason did not print as ?: %q", lines[4])
	}
	var j struct {
		Decisions  []map[string]any `json:"decisions"`
		Unreadable int              `json:"unreadable"`
	}
	if err := json.Unmarshal([]byte(stcRun(t, cmdSteer, "log", "--json")), &j); err != nil || len(j.Decisions) != 5 {
		t.Fatalf("steer log --json: %v, %d decisions", err, len(j.Decisions))
	}
	for _, k := range []string{"at_unix_ms", "session", "event", "pattern", "level", "state", "suppressed_by", "delivery"} {
		if _, ok := j.Decisions[0][k]; !ok {
			t.Errorf("steer log --json lacks %q", k)
		}
	}
	if len(j.Decisions[0]) != 8 {
		t.Errorf("steer log --json carries %d fields, want the 8 closed ones: %v", len(j.Decisions[0]), j.Decisions[0])
	}
}

// TestSTC1c_RowOfNamesAToolByItsNameNowAndByTheOneItWasLoggedBy (C6): the
// four tools are served as rashomon_*, and a steer log an earlier build wrote
// holds them as autosteer_*. The reader names both, on a server's line and on
// another agent's hook line, and any other name is "?", so a line a hand wrote
// still puts no text of its own on the screen. A tool's name is no note's
// pattern: on a hook event of Claude Code's it is "?" too. Break: read
// steer.ExposureTools alone in rowOf, and a log from before the rename prints
// "?" for every answer the agent asked for.
func TestSTC1c_RowOfNamesAToolByItsNameNowAndByTheOneItWasLoggedBy(t *testing.T) {
	served := steer.ExposureTools()
	if want := []string{"rashomon_brief", "rashomon_impact", "rashomon_check_conflicts", "rashomon_audit", "rashomon_decision"}; strings.Join(served, " ") != strings.Join(want, " ") {
		t.Fatalf("the tools are served as %q, want %q", served, want)
	}
	legacy := []string{"autosteer_brief", "autosteer_impact", "autosteer_check_conflicts", "autosteer_audit"}
	if got := legacyExposureTools(); strings.Join(got, " ") != strings.Join(legacy, " ") {
		t.Errorf("the names read from an older log are %q, want %q", got, legacy)
	}
	for _, name := range legacy {
		for _, now := range served {
			if name == now {
				t.Errorf("%q is served now and is no older name", name)
			}
		}
	}
	for _, event := range []string{string(steer.EventMCPCall), string(steer.EventAgentHook)} {
		for _, name := range append(append([]string{}, served...), legacy...) {
			r := rowOf(steer.Line{Event: event, Pattern: name})
			if r.Event != event || r.Pattern != name {
				t.Errorf("a %s line of %s reads as event %q, pattern %q", event, name, r.Event, r.Pattern)
			}
		}
		for _, name := range []string{"", "autosteer_", "rashomon_", "rashomon_brief ", "AUTOSTEER_BRIEF", "ghp_NotAToolAnyoneServes", "regression-location"} {
			if r := rowOf(steer.Line{Event: event, Pattern: name}); r.Pattern != "?" {
				t.Errorf("a %s line of the unknown tool %q reads as pattern %q, want ?", event, name, r.Pattern)
			}
		}
	}
	for _, name := range []string{"rashomon_brief", "autosteer_brief"} {
		if r := rowOf(steer.Line{Event: "PostToolUse", Pattern: name}); r.Pattern != "?" {
			t.Errorf("a note's line with the tool name %q as its pattern reads as %q, want ?", name, r.Pattern)
		}
	}
}

func TestSTC1c_SteerLogIsTheLastTwentyUnlessAll(t *testing.T) {
	st, _ := stcStore(t)
	for i := range 25 {
		stcAppend(t, st, stcDecision{"s1", "regression-location", "PostToolUse", "nudge", "delivered", "", "delivered", 1_800_000_000_000 + int64(i)*1000})
	}
	if n := strings.Count(stcRun(t, cmdSteer, "log"), "\n"); n != logTail {
		t.Errorf("steer log printed %d lines, want %d", n, logTail)
	}
	if n := strings.Count(stcRun(t, cmdSteer, "log", "--all"), "\n"); n != 25 {
		t.Errorf("steer log --all printed %d lines, want 25", n)
	}
}

func TestSTC1d_ScorecardCountsByPattern(t *testing.T) {
	st, _ := stcStore(t)
	stcAppend(t, st, stcFixture...)
	stcAppend(t, st,
		stcDecision{"s2", "regression-location", "PostToolUse", "nudge", "delivered", "", "holdout", 1_800_000_005_000},
		// No delivery recorded: a suppressed line still counts as suppressed, a candidate as other.
		stcDecision{"s2", "task-preflight", "PostToolUse", "nudge", "suppressed", "no_channel", "", 1_800_000_006_000},
		stcDecision{"s2", "task-preflight", "PostToolUse", "nudge", "candidate", "", "", 1_800_000_007_000})
	out := stcRun(t, cmdScorecard)
	if strings.Contains(out, "NOTE-TEXT") {
		t.Errorf("scorecard printed note text:\n%s", out)
	}
	var sc scorecard
	if err := json.Unmarshal([]byte(stcRun(t, cmdScorecard, "--json")), &sc); err != nil {
		t.Fatal(err)
	}
	want := map[string]scoreRow{
		"regression-location": {Pattern: "regression-location", Decisions: 4, Delivered: 1, FlagOnly: 1, Holdout: 1, Suppressed: 1},
		"task-preflight":      {Pattern: "task-preflight", Decisions: 3, FlagOnly: 1, Suppressed: 1, Other: 1},
	}
	if sc.Decisions != 7 || len(sc.ByPattern) != len(want) {
		t.Fatalf("scorecard = %+v", sc)
	}
	for _, r := range sc.ByPattern {
		if r != want[r.Pattern] {
			t.Errorf("%s = %+v, want %+v", r.Pattern, r, want[r.Pattern])
		}
	}
	if sc.ByPattern[0].Pattern != "regression-location" {
		t.Errorf("rows are not most decisions first: %+v", sc.ByPattern)
	}
	if sc.SuppressedBy["steer_off"] != 1 || sc.SuppressedBy["budget_pattern"] != 1 || sc.SuppressedBy["consent_missing"] != 1 {
		t.Errorf("suppressed_by = %v", sc.SuppressedBy)
	}
	if !strings.Contains(out, "scorecard: 7 decisions") || !strings.Contains(out, "regression-location") || !strings.Contains(out, "suppressed by: ") {
		t.Errorf("scorecard text:\n%s", out)
	}
	if err := cmdScorecard([]string{"--all"}, io.Discard); err == nil {
		t.Error("scorecard --all was accepted")
	}
}

func TestSTC1e_ExplainNamesTheLastDecision(t *testing.T) {
	st, _ := stcStore(t)
	stcAppend(t, st, stcFixture[:3]...)
	out := stcRun(t, cmdSteer, "explain")
	for _, want := range []string{"last decision: task-preflight, session s2", "state:         delivered", "suppressed_by: steer_off",
		"delivery:      flag_only", "shown to you as a flag, because you turned the notes to your agent off", "nothing reached the agent"} {
		if !strings.Contains(out, want) {
			t.Errorf("steer explain lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "NOTE-TEXT") {
		t.Errorf("steer explain printed note text:\n%s", out)
	}
	// A later delivered note is the last decision, and says who was told.
	stcAppend(t, st, stcDecision{"s2", "regression-location", "PostToolUse", "nudge", "delivered", "", "delivered", 1_800_000_009_000})
	if out := stcRun(t, cmdSteer, "explain"); !strings.Contains(out, "last decision: regression-location") || !strings.Contains(out, "the agent was told") {
		t.Errorf("steer explain after a delivery:\n%s", out)
	}
}

func TestSTC1e_EveryReasonIsExplained(t *testing.T) {
	for _, by := range steer.AllSuppressedBy() {
		if reasonMeaning()[by] == "" {
			t.Errorf("suppressed_by %q has no sentence", by)
		}
	}
	if len(reasonMeaning()) != len(steer.AllSuppressedBy()) {
		t.Errorf("%d sentences for %d reasons", len(reasonMeaning()), len(steer.AllSuppressedBy()))
	}
}

// TestSTC1e2_UnverifiedChannelNamesBothCauses: unverified_channel is logged
// both for a Claude Code version not verified to carry the note and, since
// #159, for a transcript that did not show an earlier note delivered on the
// event, so its sentence says both.
func TestSTC1e2_UnverifiedChannelNamesBothCauses(t *testing.T) {
	got := meaning(steerRow{State: string(steer.LineStateSuppressed), SuppressedBy: string(steer.SuppressedByUnverifiedChannel)})
	for _, want := range []string{"version has not been verified", "a transcript did not show an earlier note delivered on this event"} {
		if !strings.Contains(got, want) {
			t.Errorf("unverified_channel reads %q, want it to say %q", got, want)
		}
	}
}

// TestSTC1e3_BudgetPromptNamesTheMissingPromptID: budget_prompt is logged only
// for an event that came with no prompt id, where a missing budget counts as
// spent; a prompt that used its notes up is budget_window. The flag a person
// was shown for it says the first, and not that the prompt had its notes (A5).
func TestSTC1e3_BudgetPromptNamesTheMissingPromptID(t *testing.T) {
	for _, state := range []steer.LineState{steer.LineStateDelivered, steer.LineStateSuppressed} {
		got := meaning(steerRow{State: string(state), SuppressedBy: string(steer.SuppressedByBudgetPrompt)})
		if !strings.HasSuffix(got, ", because the event came with no prompt id") {
			t.Errorf("a %s budget_prompt row reads %q, want it to end with the missing prompt id", state, got)
		}
		if strings.Contains(got, "three notes") {
			t.Errorf("a %s budget_prompt row reads %q, which says the prompt had its notes", state, got)
		}
	}
}

func TestSTC1k_ReadVerbsWriteNothing(t *testing.T) {
	st, _ := stcStore(t)
	stcAppend(t, st, stcFixture...)
	before := stcTree(t, st.Root())
	for _, args := range [][]string{{}, {"explain"}, {"log"}, {"log", "--all", "--json"}} {
		stcRun(t, cmdSteer, args...)
	}
	stcRun(t, cmdScorecard)
	stcRun(t, cmdScorecard, "--json")
	stcRun(t, cmdSummary)
	if after := stcTree(t, st.Root()); after != before {
		t.Errorf("a read verb changed the store:\nbefore %s\nafter  %s", before, after)
	}
}

// stcTree is every file under root with its size and mtime.
func stcTree(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %d %d;", p, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestSTC1_VerbsAreDispatchedAndHaveUsage(t *testing.T) {
	for _, v := range []string{"steer", "scorecard", "summary"} {
		if verbNamed(v) == nil {
			t.Errorf("verbNamed(%q) is nil", v)
		}
	}
	for _, line := range []string{"rashomon steer [off|on] [--user|--project]", "rashomon steer headless [on|off]", "rashomon steer continue-untested [on|off]", "rashomon steer explain", "rashomon steer log [--all] [--json]", "rashomon scorecard [--json]"} {
		if !strings.Contains(verbUsage, line) {
			t.Errorf("verbUsage lacks %q", line)
		}
	}
}
