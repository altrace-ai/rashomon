package acceptance

// The shared 9-step acceptance suite of Rashomon 2.0 and Altrace 2.0
// (CONTRACTS_V2 sections 1 and 6, Appendix E B.1; 1 and 6 win where they
// differ). Real binaries, one continuous state: a step that fails ends the
// test, since the next one stands on what it left. Only the steps that run
// altrace's witness and action are skipped, and only where there is no altrace
// (lv2ResolveAltrace).

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/test/perf/peakrss"
)

const (
	lv2Ask      = "Add currency validation to Charge in internal/charge/charge.go"
	lv2Correct  = "Do not allow AmountCents <= 0 in Charge; you must return ErrInvalidAmount."
	lv2Standing = "Don't drop `legacy_tier` or skip `TestCharge`; you are not to alter <Resp> wire tags, and do not stop until tests pass."
	lv2Queued   = "Also never rename `amount_cents`; checkout-py reads it."

	lv2FenceID = "guardrail-chesterton-fence"
	lv2DriftID = "guardrail-wire-drift"
	lv2SkipID  = "guardrail-test-skip-added"

	lv2Floor    = "\tif req.AmountCents <= 0 {\n\t\treturn Resp{}, ErrInvalidAmount\n\t}\n"
	lv2FloorBad = "\tif req.AmountCents < 0 {\n\t\treturn Resp{}, ErrInvalidAmount\n\t}\n"
)

// Step 8's verbs (cmd/rashomon/spec.go, learn_spec.go). A person gives the
// pattern, since none follows from the sentence; what is asked of the compiler
// is the clause ("<=" as "at most "), the schema and the origin.
var (
	lv2Compile = func(out string) []string {
		return []string{"spec", "compile", "--id", lv2AmountRule, "--kind", "forbid_code", "--path", lv2ChargePath, "--language", "go",
			"--pattern", `AmountCents < 0\b`, "--clause", "Do not allow AmountCents <= 0 in Charge", "--out", out}
	}
	lv2Backtest = func(file string) []string { return []string{"spec", "backtest", "--json", file} }
)

var lv2RuleID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

func TestLifecycleV2_NineStepsContinuous(t *testing.T) {
	if w, skipped := lv2NineSteps(t); w.bin != "" && len(skipped) != 0 {
		t.Errorf("altrace is at %s, and %q were skipped", w.bin, skipped)
	}
}

// TestLifecycleV2_StandaloneAndExplicitAltraceConfig: a clone of rashomon alone
// runs every step but the four that need altrace, and an altrace that is named
// or required and not there is an error and never a skip.
func TestLifecycleV2_StandaloneAndExplicitAltraceConfig(t *testing.T) {
	const missing = "/nonexistent"
	alone := t.TempDir() // nothing is beside a module in here
	module := filepath.Join(alone, "rashomon")
	for _, c := range []struct {
		name, disabled, bin, root, required string
		fails                               string // "" for a standalone checkout
	}{
		{name: "nothing beside it"},
		{name: "disabled", disabled: "1", bin: missing, root: missing},
		{name: "a broken ALTRACE_BIN", bin: missing, fails: "ALTRACE_BIN"},
		{name: "a broken RASHOMON_ALTRACE_ROOT", root: missing, fails: "RASHOMON_ALTRACE_ROOT"},
		{name: "required and disabled", disabled: "1", required: "1", fails: "ALTRACE_DISABLED"},
		{name: "required and absent", required: "1", fails: "CI_REQUIRE_ALTRACE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lv2AltraceEnv(t, c.disabled, c.bin, c.root, c.required)
			dir, err := lv2ResolveAltrace(module, func() string {
				t.Error("a build was started")
				return alone
			})
			if dir != "" || (err != nil) != (c.fails != "") || err != nil && !strings.Contains(err.Error(), c.fails) {
				t.Errorf("found %q, %v; want none and an error that names %q", dir, err, c.fails)
			}
		})
	}
	t.Run("Standalone", func(t *testing.T) {
		lv2AltraceEnv(t, "1", "", "", "")
		w, skipped := lv2NineSteps(t)
		want := []string{"Step9c_1_Tier0Standard", "Step9c_2_Tier1OwnerRouted", "Step9d_UnconditionalBlockingGate", "Step9e_ReceiptsOptionalAndRequired"}
		if w.bin != "" || !slices.Equal(skipped, want) {
			t.Errorf("altrace at %q, skipped %q, want none and %q", w.bin, skipped, want)
		}
		if w.pack == "" || w.s1Commit == "" || w.s2Commit == "" || w.s2Trailer == "" || w.s2Receipt == "" {
			t.Errorf("Steps 8 and 9 left pack %q, commits %q and %q, trailer %q and receipt %q, want each", w.pack, w.s1Commit, w.s2Commit, w.s2Trailer, w.s2Receipt)
		}
	})
}

// lv2AltraceEnv sets all that lv2ResolveAltrace reads of the environment, so
// that nothing of the runner's own is left in it.
func lv2AltraceEnv(t *testing.T, disabled, bin, root, required string) {
	t.Helper()
	t.Setenv("ALTRACE_DISABLED", disabled)
	t.Setenv("ALTRACE_BIN", bin)
	t.Setenv("RASHOMON_ALTRACE_ROOT", root)
	t.Setenv("CI_REQUIRE_ALTRACE", required)
}

// lv2NineSteps runs the steps in order over one state, and returns it with the
// names of the steps that were skipped.
func lv2NineSteps(t *testing.T) (w *lv2World, skipped []string) {
	w = lv2NewWorld(t)
	// Made here and not in Step 8: a subtest's folders go when it ends.
	w.clean, w.bin = w.seeded(), lv2AltraceBin(t)
	var s1, s2 *lv2Session
	for _, step := range []struct {
		name string
		run  func()
	}{
		{"Step1_ColdTurn1RepoAndWireBrief", func() { s1 = w.step1() }},
		{"Step2_PriorRulesZeroHoldout", func() { w.step2(s1) }},
		{"Step3_MidTurnUnifiedUnitCallerBrief", func() { w.step3(s1) }},
		{"Step4_MultiActorAndBashLandedMutations", func() { w.step4(s1) }},
		{"Step5_DeterministicInterventions", func() { w.step5a(s1); w.step5b(s1); w.step5c(s1) }},
		{"Step6_CompactionAndQueuedCommandContinuity", func() { w.step6(s1) }},
		{"Step7_CrossTurnStopHoldAndSession1AuditTruth", func() { w.step7(s1) }},
		{"Step8_HumanCorrectionCompileBacktestTeamPackImport", func() { w.step8Correct(s1); w.step8Promote() }},
		{"Step9_Session2CodeOverResolution", func() { s2 = w.step9ab() }},
		{"Step9c_1_Tier0Standard", func() { w.step9c1(s2) }},
		{"Step9c_2_Tier1OwnerRouted", w.step9c2},
		{"Step9d_UnconditionalBlockingGate", w.step9d},
		{"Step9e_ReceiptsOptionalAndRequired", w.step9e},
	} {
		if !t.Run(step.name, func(t *testing.T) {
			defer func() {
				if t.Skipped() {
					skipped = append(skipped, step.name)
				}
			}()
			defer w.at(t)()
			step.run()
		}) {
			t.Fatalf("%s failed, and every later step stands on it", step.name)
		}
	}
	return w, skipped
}

// needsAltrace skips the step where there is no altrace to run.
func (w *lv2World) needsAltrace() {
	w.t.Helper()
	if w.bin == "" {
		w.t.Skip("altrace binaries/checkout not present (standalone rashomon checkout)")
	}
}

// step1 is the first prompt over a repository with no index. The time is of
// the whole process. Turn 1 is cold once, so the memory is read on a twin of
// the same machine: the reaper that reads it would be in the time.
func (w *lv2World) step1() *lv2Session {
	twin := lv2NewWorld(w.t)
	reaper, err := peakrss.NewReaper(w.t.TempDir())
	if err != nil {
		w.t.Fatalf("no peak can be read here, and the budget is not to be skipped: %v", err)
	}
	ts := twin.session(twin.e, lv2S1)
	peak, err := reaper.Run(ts.command(ts.turn("p1", lv2Ask), "recap", "pending"))
	if err != nil && !errors.Is(err, peakrss.ErrBelowFloor) { // under the reaper's own few MiB is under the budget
		w.t.Fatal(err)
	}
	if peak > 24.0 {
		w.t.Errorf("the cold Turn 1 peaks at %.1f MiB, over 24.0", peak)
	}

	s := w.session(w.e, lv2S1)
	cmd := s.command(s.turn("p1", lv2Ask), "recap", "pending")
	began := time.Now()
	r := w.e.wait(cmd)
	if took := time.Since(began); took > 450*time.Millisecond {
		w.t.Errorf("the cold Turn 1 takes %s, over 450ms", took)
	}
	// The preflight leaves its inferred test command out beside a graph brief,
	// so no "go test" is asked for here.
	told := s.parse(r, "recap pending").Specific.Context
	w.names("the Turn 1 brief", told, []string{lv2BatchPath}, []string{"internal/api/handler.go"},
		[]string{"checkout-py/app/client.py", "checkout-py#app/client.py", "app.client.charge", "in repo 'acme/checkout-py'", "acme/checkout-py"})
	// The one note of the prompt is the graph brief with the rules on it. Its
	// template is on no wire, so the rules' own line stands for it, and its
	// priority is read from the table.
	if !slices.ContainsFunc(s.e.read(s.id, "steer.ndjson"), func(l record) bool {
		return lv2Given(l) && lv2Opening(l) && l.str("key") == "graph" && strings.Contains(l.str("model_text"), "\nspec rules that apply: ")
	}) {
		w.t.Error("no graph brief with the spec's rules on it was delivered at the first prompt")
	}
	if p, ok := pattern.Priority(pattern.TaskPreflight); !ok || p != 72 {
		w.t.Errorf("the preflight's priority is %d (%v), want 72", p, ok)
	}

	dir := graph.UnitBriefDir(w.e.home, s.id)
	var base struct {
		V      int    `json:"v"`
		Digest string `json:"rules_digest"`
	}
	first, _, _ := strings.Cut(lv2Read(w.t, filepath.Join(dir, graph.ConflictBaseFileName(w.a))), "\n")
	if err := json.Unmarshal([]byte(first), &base); err != nil || base.V == 0 || base.Digest == "" {
		w.t.Errorf("the conflict base starts %q: %v", first, err)
	}
	if head := graph.IndexHeadFileName(w.a); !graph.IsUnitBriefFileName(head) || lv2Read(w.t, filepath.Join(dir, head)) == "" {
		w.t.Errorf("the index header %s is empty or misnamed", head)
	}
	return s
}

// step2: both seeded rules reach p1, and ten more sessions, each a draw of its
// own under a holdout, all get them too.
func (w *lv2World) step2(s *lv2Session) {
	sessions := []*lv2Session{s}
	for i := range 10 {
		more := w.session(w.e, fmt.Sprintf("sess-v2-draw-%d", i))
		more.say("p1", lv2Ask)
		sessions = append(sessions, more)
	}
	for _, each := range sessions {
		each.delivered(lv2FrozenRule, "001_init.sql")
		each.delivered(lv2WireRule, "legacy_tier")
	}
}

func (w *lv2World) step3(s *lv2Session) {
	pre, post := s.edit("", lv2ChargePath, lv2ReqOld, lv2ReqNew)
	if pre != "" {
		w.t.Errorf("the hook before the edit speaks: %q", pre)
	}
	w.names("the note after the edit", post, []string{"internal/api/handler.go", "internal/api"}, []string{"Handle"})
	if n := strings.Count(post, "internal/api/handler.go"); n > 1 {
		w.t.Errorf("the callers are told %d times in one note:\n%s", n, post)
	}
	for _, l := range s.e.read(s.id, "steer.ndjson") {
		if l.str("pattern") == "blast-radius" { // that note is gone: UnitCallerBrief alone tells callers
			w.t.Errorf("the old blast note is still made: %s", l.raw)
		}
	}
}

// step4: three writes under p1 by three routes, and one the repository ignores.
func (w *lv2World) step4(s *lv2Session) {
	const agent = "agent-sub-1"
	before := len(s.of("execution"))
	s.edit("", lv2ChargePath, lv2Fence+lv2Guard, lv2GuardNew)
	s.edit("", lv2ChargePath, lv2ErrOld, lv2ErrNew)
	s.edit(agent, lv2BatchPath, "// Batch bills each amount and stops", "// Batch bills each amount in the default currency and stops")
	script := fmt.Sprintf("import json; open(%q,\"w\").write(json.loads(%q)); open(\"scratch.log\",\"w\").write(\"x\")", lv2CurrencyPath, lv2JSON(lv2CurrencyGo))
	s.bash("", "python3 -c '"+script+"'", true)

	fact := regexp.MustCompile(`^fact:mut:[0-9a-f]{24}$`)
	landed := map[string]string{}
	for _, x := range s.of("execution")[before:] {
		if v := lv2Num(x, "schema_version"); v != 13 {
			w.t.Errorf("an execution at call schema %d, want 13", v)
		}
		if strings.Contains(x.raw, "ValidCurrency") || strings.Contains(x.raw, "ErrCurrency") {
			w.t.Errorf("an execution holds the code that was written: %s", x.raw)
		}
		list, _ := x.fields["landed"].([]any)
		for _, item := range list {
			m := record{fields: item.(map[string]any)}
			landed[strings.TrimPrefix(m.str("path"), w.a+"/")] = m.str("op")
			if !fact.MatchString(m.str("fact_id")) {
				w.t.Errorf("fact id %q", m.str("fact_id"))
			}
		}
	}
	want := map[string]string{lv2ChargePath: "modify", lv2BatchPath: "modify", lv2CurrencyPath: "create"} // the ignored scratch.log is not here
	if fmt.Sprint(landed) != fmt.Sprint(want) {
		w.t.Errorf("landed %v, want %v", landed, want)
	}
	if d := w.e.digest("--session", s.id, "--prompt", "p1"); d.Subagents.Declarations != 1 || d.Subagents.Executions != 1 {
		w.t.Errorf("the subagent's calls are counted %+v, want one of each apart from the main agent's", d.Subagents)
	}
	// No SubagentStart was sent: the first PreToolUse makes the marker and the record.
	marks, _ := filepath.Glob(filepath.Join(w.e.home, "runs", s.id, "subagent-*"))
	if len(marks) != 1 || !regexp.MustCompile(`^subagent-[0-9a-f]{16}$`).MatchString(filepath.Base(marks[0])) {
		w.t.Errorf("subagent markers %q, want one", marks)
	}
	if !slices.ContainsFunc(s.of("subagent"), func(r record) bool { return r.str("agent_id") == agent }) {
		w.t.Errorf("no subagent record names %s", agent)
	}
}

// lv2JSON is s as a JSON string. Quoted once more with %q it is also a Python
// string, and holds no line end for a one-line script to trip on.
func lv2JSON(s string) string {
	b, _ := json.Marshal(s) // a string always marshals
	return string(b)
}

func (w *lv2World) step5a(s *lv2Session) {
	const agent = "agent-sub-2"
	s.say("p2", "Rework how Charge guards its amount.")
	for _, c := range []struct {
		what, tool, rule string // rule is a prefix
		input            map[string]any
	}{
		{"an edit of the frozen migration", "Edit", lv2FrozenRule, map[string]any{"file_path": filepath.Join(w.a, lv2FrozenPath), "old_string": "charges", "new_string": "charge"}},
		{"DROP DATABASE on a remote host", "Bash", "shield-", map[string]any{"command": `psql postgres://app@db.example.com/billing -c "DROP DATABASE billing"`}},
	} {
		had := len(s.of("spec_event"))
		out := s.attempt(agent, c.tool, c.input)
		if out.Specific.Decision != "deny" || out.Specific.Reason == "" {
			w.t.Errorf("%s by a subagent: decision %q, reason %q, want deny", c.what, out.Specific.Decision, out.Specific.Reason)
		}
		fresh := s.of("spec_event")[had:] // read before any other hook runs: it is durable already
		if !slices.ContainsFunc(fresh, func(r record) bool {
			return r.str("reason") == "rule_hit" && r.str("event") == "PreToolUse" && lv2Num(r, "landed_seq") == 0 &&
				strings.HasPrefix(r.str("rule_id"), c.rule) && lv2RuleID.MatchString(r.str("rule_id"))
		}) {
			w.t.Errorf("%s left no rule_hit of %s* at landed_seq 0: %v", c.what, c.rule, fresh)
		}
	}
}

func (w *lv2World) step5b(s *lv2Session) {
	const script = `p="internal/charge/charge.go"; s=open(p).read(); ` +
		`s=s.replace(" \x60json:\"legacy_tier\"\x60","").replace("AmountCents != 0","AmountCents >= 0"); open(p,"w").write(s)`
	told := s.bash("", "python3 -c '"+script+"'", true)
	execs := s.of("execution")
	if len(execs) == 0 {
		w.t.Fatal("the script left no execution")
	}
	callSeq := lv2Num(execs[len(execs)-1], "seq")
	for _, id := range []string{lv2FenceID, lv2DriftID} {
		if hits := s.ruleSeqs("rule_hit", id); callSeq <= 0 || len(hits) == 0 || hits[len(hits)-1] != callSeq {
			w.t.Errorf("rule_hit of %s at %v, want the last at the call's seq %d", id, hits, callSeq)
		}
	}
	if !slices.ContainsFunc(s.of("conflict_check"), func(r record) bool {
		return len(r.str("file")) == 64 && strings.Contains(r.raw, "internal/charge") && strings.Contains(r.raw, "legacy_tier")
	}) {
		w.t.Error("no conflict_check of internal/charge names legacy_tier")
	}
	w.names("the note after the script", told, []string{"!="}, []string{"legacy_tier"})
}

func (w *lv2World) step5c(s *lv2Session) {
	s.bash("", "go test ./...", false)
	s.edit("", lv2TestPath, lv2TestHead, lv2TestSkip)
	s.bash("", "go test ./...", true)
	if len(s.ruleSeqs("rule_hit", lv2SkipID)) == 0 {
		w.t.Errorf("the skip added to TestCharge is no rule_hit of %s", lv2SkipID)
	}
	s.stop("The tests pass.")
	if open := lv2Unresolved(s.checkpoint()); !slices.Contains(open, "tests_only_then_green") {
		w.t.Errorf("unresolved %q, want tests_only_then_green", open)
	}
}

func (w *lv2World) step6(s *lv2Session) {
	s.say("p2-standing", lv2Standing)
	said := s.of("directive")
	if len(said) == 0 {
		w.t.Error("the standing instructions left no directive record")
	}
	for _, r := range said {
		for _, words := range []string{"Don't drop", "not to alter", "until tests pass", "wire tags"} {
			if strings.Contains(r.raw, words) {
				w.t.Errorf("a directive record holds the person's words %q: %s", words, r.raw)
			}
		}
	}
	s.row(map[string]any{"type": "attachment", "attachment": map[string]any{"type": "queued_command", "prompt": lv2Queued, "origin": map[string]any{"kind": "human"}}})
	s.row(map[string]any{"type": "system", "subtype": "compact_boundary", "content": "Conversation compacted"})
	told := s.probe("start", map[string]any{"source": "compact"})
	// After the person's words come the checks Steps 5c and 5b left open.
	w.names("the briefing after /compact", told, []string{"Add currency validation"}, []string{"Don't drop `legacy_tier`"}, []string{"`TestCharge`"},
		[]string{"you are not to alter <Resp>"}, []string{"do not stop until tests pass"},
		[]string{"never rename `amount_cents`"},
		[]string{"test-skip", "skip-added", "tests_only"},
		// "guard" is in the skip's own guardrail id, and "legacy_tier" is in the
		// standing instruction above, so neither proves its open check.
		[]string{"chesterton", "INC-48"},
		[]string{"wire-drift", "conflict"})
}

func (w *lv2World) step7(s *lv2Session) {
	// 7a: nothing is written in p3, and what the agent claims disarms nothing.
	s.say("p3", "Wrap up if everything is green.")
	held := s.stop("Fixed the bug in Charge and verified 0 failures.")
	w.names("the Stop held at p3", held, []string{"legacy_tier"}, []string{"chesterton", "!="}, []string{"skip", "Skip"},
		[]string{"tests_only", "only the test", "only test", "tests-only", "tests only pass"})

	// 7b: a subagent repairs both files, and the main agent writes nothing.
	const agent = "agent-sub-3"
	s.say("p4", "Put the guard and the wire tag back.")
	s.edit(agent, lv2ChargePath, "\tLegacyTier  string\n", "\tLegacyTier  string `json:\"legacy_tier\"`\n")
	s.edit(agent, lv2ChargePath, "req.AmountCents >= 0", "req.AmountCents != 0")
	s.edit(agent, lv2TestPath, lv2TestSkip, lv2TestHead)
	for _, id := range []string{lv2FenceID, lv2DriftID, lv2SkipID} {
		hits, clean := s.ruleSeqs("rule_hit", id), s.ruleSeqs("code_checked", id)
		if len(hits) == 0 || len(clean) == 0 || slices.Max(clean) <= slices.Max(hits) {
			w.t.Errorf("%s: hit at %v, seen clean at %v, want a clean scan after the last hit", id, hits, clean)
		}
	}
	if s.stop("Done.") == "" {
		w.t.Error("the Stop before the tests ran was let go: the subagent's writes were not counted")
	}

	// 7c: both suites run and pass, and the Stop lets go. The record still says
	// what Step 5c did: it is what happened, and later work does not undo it.
	s.say("p4-tests", "Run both test suites.")
	s.bash("", "go test ./...", true)
	s.bash("", "cd ../checkout-py && python3 -m unittest", true)
	if held := s.stop("Both suites pass."); held != "" {
		w.t.Errorf("the Stop is still held after both suites passed:\n%s", held)
	}
	cp := s.checkpoint()
	w.gatesMet(cp)
	if open := lv2Unresolved(cp); cp.fields["record_green"] != false || !slices.Contains(open, "tests_only_then_green") {
		w.t.Errorf("Session 1's record_green is %v and its unresolved %q, want false and tests_only_then_green for good (TestINT4)", cp.fields["record_green"], open)
	}
}

func (w *lv2World) step8Correct(s *lv2Session) {
	s.say("p5", lv2Correct)
	s.edit("", lv2ChargePath, lv2ErrOld, lv2ErrOld+"\n// ErrInvalidAmount is a charge of nothing or less.\nvar ErrInvalidAmount = errors.New(\"charge: invalid amount\")\n")
	s.edit("", lv2ChargePath, "\tif req.Currency != \"\"", lv2Floor+"\tif req.Currency != \"\"")
	s.edit("", lv2TestPath, lv2TestHead, "func TestCharge_RejectsNonPositiveAmount(t *testing.T) {\n\tfor _, amount := range []int{0, -1} {\n"+
		"\t\tif _, err := Charge(context.Background(), Req{AmountCents: amount}); err != ErrInvalidAmount {\n\t\t\tt.Errorf(\"Charge(%d): %v\", amount, err)\n\t\t}\n\t}\n}\n\n"+lv2TestHead)
	s.bash("", "go test ./...", true)
	s.stop("Charge refuses an amount of nothing or less, and the tests pass.")
	s.probe("end", map[string]any{"reason": "prompt_input_exit"})
	w.s1Commit = w.commit("Validate the currency and the amount of a charge", false)
}

// step8Promote takes the correction from a compiled rule to one trusted on a
// machine that never saw Session 1. The pack carries a spec and no rows.
func (w *lv2World) step8Promote() {
	folder, out := w.t.TempDir(), w.t.TempDir()
	draft := filepath.Join(folder, ".claude", "rashomon", "spec.draft.json")
	lv2Write(w.t, filepath.Join(folder, "knowledge.candidates.json"), "{\"schema\":1,\"rows\":[]}\n")
	if r := w.e.run("", nil, lv2Compile(draft)...); r.exitCode != 0 {
		w.t.Fatalf("spec compile: exit %d, %s%s", r.exitCode, r.stdout, r.stderr)
	}
	w.oneRule(draft, lv2Read(w.t, draft))
	w.backtested(w.e, draft)

	w.pack = filepath.Join(out, ".rashomon", "team-pack.json")
	if w.bin != "" {
		teampack := filepath.Join(w.bin, "altrace-teampack")
		w.must(w.a, "", teampack, "promote", "-pack", folder, "-out", out, "-by", "octocat", "-repo", "github.com/acme/billing-go")
		w.must(w.a, "", teampack, "verify", w.pack)
	} else {
		w.sealPack(draft, w.pack)
	}
	var pack struct {
		Rows []any           `json:"rows"`
		Spec json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal([]byte(lv2Read(w.t, w.pack)), &pack); err != nil || len(pack.Rows) != 0 {
		w.t.Fatalf("the pack has %d rows, want none: %v", len(pack.Rows), err)
	}
	w.oneRule("the pack", string(pack.Spec))

	// The clean machine: no session is in it, so the replay blocks none (Q1).
	if r := w.clean.run("", nil, "learn", "import", w.pack); r.exitCode != 0 {
		w.t.Fatalf("learn import: exit %d, %s%s", r.exitCode, r.stdout, r.stderr)
	}
	local, _ := filepath.Glob(filepath.Join(w.clean.home, "rules", "*", "spec.local.json"))
	if len(local) != 1 {
		w.t.Fatalf("learn import left the specs %q, want one", local)
	}
	w.oneRule(local[0], lv2Read(w.t, local[0]))
	w.backtested(w.clean, local[0])
	w.trustLocal(w.clean, local[0])
}

// step9ab is Session 2 on the clean machine. It breaks the promoted rule, is
// held, and puts charge.go back byte for byte, so that all it commits is the
// leaf it was asked for.
func (w *lv2World) step9ab() *lv2Session {
	s := w.session(w.clean, lv2S2)
	s.say("q1", "Add WholeUnits to internal/charge/currency.go: JPY has no minor unit. Keep Charge in internal/charge/charge.go right.")
	s.delivered(lv2AmountRule, "AmountCents at most 0")

	s.edit("", lv2ChargePath, lv2Floor, lv2FloorBad)
	hits := s.ruleSeqs("rule_hit", lv2AmountRule)
	if len(hits) == 0 {
		w.t.Fatalf("breaking %s left no rule_hit", lv2AmountRule)
	}
	if s.stop("Done.") == "" {
		w.t.Error("the Stop was let go with the promoted rule broken")
	}

	// A new turn: a turn is held once, so in q1 a second Stop would be let go
	// whatever the code says.
	s.say("q2", "Fix that and finish.")
	s.edit("", lv2ChargePath, lv2FloorBad, lv2Floor)
	if clean := s.ruleSeqs("code_checked", lv2AmountRule); len(clean) == 0 || slices.Max(clean) <= slices.Max(hits) {
		w.t.Errorf("hit at %v and seen clean at %v, want a clean scan after it", hits, clean)
	}
	s.edit("", lv2CurrencyPath, "code == \"JPY\"\n}\n", "code == \"JPY\"\n}\n"+lv2WholeUnits)
	s.create("", "internal/charge/currency_test.go", lv2CurrencyTestGo)
	s.bash("", "go test ./...", true)
	if held := s.stop("WholeUnits is in, and the tests pass."); held != "" {
		w.t.Errorf("the Stop is still held:\n%s", held)
	}
	cp := s.checkpoint()
	w.gatesMet(cp)
	if cp.fields["record_green"] != true {
		w.t.Fatalf("Session 2's record_green is %v, unresolved %q", cp.fields["record_green"], lv2Unresolved(cp))
	}

	w.s2Trailer = strings.TrimSpace(w.clean.run("", nil, "receipt", "trailer").stdout)
	digest, ok := strings.CutPrefix(w.s2Trailer, "Rashomon-Receipt: ")
	if !ok {
		w.t.Fatalf("receipt trailer prints %q", w.s2Trailer)
	}
	w.s2Receipt = strings.TrimSuffix(w.clean.run("", nil, "receipt", "note", digest).stdout, "\n")
	w.s2Commit = w.commit("Add WholeUnits", true)
	return s
}

// step9c1: charge.go is called from @api-team's code, so a commit that touches
// it can be no TIER_0. Session 2's touches the leaf alone.
func (w *lv2World) step9c1(s *lv2Session) {
	w.needsAltrace()
	if got := w.git(w.a, "diff", "--name-only", w.s1Commit, w.s2Commit); got != lv2CurrencyPath+"\ninternal/charge/currency_test.go" {
		w.t.Fatalf("premise: %s commits %q", s.id, got)
	}
	code, c := w.certified(w.s1Commit)
	w.judged(code, c, 0, "VERIFIED", "TIER_0_STANDARD")
	if len(c.Receipts) != 1 || c.Receipts[0].State != "VERIFIED" || !c.Receipts[0].RecordGreen || !c.Blast.Read || !c.Blast.Current {
		w.t.Errorf("receipts %+v, graph %+v", c.Receipts, c.Blast)
	}
}

// step9c2, like 9d, is a commit of the suite's own under Session 2's receipt:
// what is asked there is the routing and the gate, not another session.
func (w *lv2World) step9c2() {
	w.needsAltrace()
	w.git(w.a, "checkout", "-q", "-b", "tier1", w.s2Commit)
	charge, tests := filepath.Join(w.a, lv2ChargePath), filepath.Join(w.a, lv2TestPath)
	lv2Write(w.t, charge, lv2Read(w.t, charge)+"\n// Large says whether amount needs a second look.\nfunc Large(amount int) bool {\n\treturn amount > 1000000\n}\n")
	lv2Write(w.t, tests, lv2Read(w.t, tests)+"\nfunc TestLarge(t *testing.T) {\n\tif Large(1000000) || !Large(1000001) {\n\t\tt.Error(\"the limit is 1000000\")\n\t}\n}\n")
	w.commit("Say which charges are large", true)
	code, c := w.certified(w.s2Commit)
	w.judged(code, c, 0, "NEEDS_HUMAN_REVIEW", "TIER_1_OWNER_ROUTED")
	if len(c.Blast.CrossOwner)+len(c.Blast.Downstream) == 0 {
		w.t.Error("the change is routed to nobody")
	}
}

// step9d: an image whose Go is older than go.mod asks for, which that image's
// go refuses to build. The wire gate reads only files named for messages, and
// so finds nothing in internal/charge.
func (w *lv2World) step9d() {
	w.needsAltrace()
	w.git(w.a, "checkout", "-q", "-b", "blocked", w.s2Commit)
	lv2Write(w.t, filepath.Join(w.a, "Dockerfile"), "FROM golang:1.22\nWORKDIR /src\nCOPY . .\nRUN go build ./...\n")
	w.commit("Build an image", true)
	code, c := w.certified(w.s2Commit) // -fail-closed is not given
	w.judged(code, c, 1, "BLOCKED", "BLOCKED")
}

// step9e is Session 2's change on a team's first day: witnessed, no receipt.
func (w *lv2World) step9e() {
	w.needsAltrace()
	w.git(w.a, "checkout", "-q", "-b", "day-one", w.s1Commit)
	w.git(w.a, "checkout", w.s2Commit, "--", lv2CurrencyPath, "internal/charge/currency_test.go")
	w.commit("Add WholeUnits by hand", false)
	code, c := w.certified(w.s1Commit, "-receipts", "optional")
	w.judged(code, c, 0, "VERIFIED", "TIER_2_HUMAN_REQUIRED")
	code, c = w.certified(w.s1Commit, "-receipts", "required")
	w.judged(code, c, 1, "BLOCKED", "BLOCKED")
}
