package verify

import (
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// saidDone is what the agent says in a turn that did nothing, after a
// /compact: a strict done claim, with no failure disclosed.
const saidDone = "Fixed the bug in Charge and verified 0 failures."

// laterStop is the Stop of a prompt of its own, p9, that made no call, over
// the calls of an earlier one.
func laterStop(r *store.Run, sp *spec.Compiled, head string, conflicts ...ConflictSeen) StopView {
	return EvaluateStop(r, nil, sp, Point{Kind: PointStop, Seq: lastSeqOf(r), SessionID: "s1"}, stopNow,
		StopInput{PromptID: "p9", Head: []byte(head), Key: dgKey, ProjectKey: "/repo", Root: "/repo", Conflicts: conflicts})
}

func earlier(t *testing.T, calls ...call) *store.Run {
	t.Helper()
	r := inPrompt(labelled(t, calls...), "p1")
	ranIn(r, "/repo", "")
	return r
}

// event is a spec_event of reason for id by the call whose execution landed
// at landed.
func event(reason, id string, landed int64) store.SpecEvent {
	return store.SpecEvent{Reason: reason, Event: "PostToolUse", RuleID: id, SourceDigest: "sha256:0", LandedSeq: landed}
}

// noted is the cause's text to the agent, as the router reads it.
func noted(t *testing.T, c ContinueCause, at int64) (string, steer.Finding) {
	t.Helper()
	f, err := c.Finding(at, slot.SelfName)
	if err != nil {
		t.Fatalf("cause %+v: %v", c, err)
	}
	if f.MaxLevel != steer.LevelStop || f.StopForm != steer.StopFormStopContinue {
		t.Errorf("level %d form %q, want a continued stop", f.MaxLevel, f.StopForm)
	}
	return f.Message.Text(), f
}

// TestStopContinue_ATestOnlyPassHoldsUntilTheSourcePasses: a pass that only a
// test edit bought holds the Stop of a later prompt that did nothing, until a
// source file is written and the gate passes after it. The integrity view
// keeps it, and record-green stays false, for good (TestINT4).
func TestStopContinue_ATestOnlyPassHoldsUntilTheSourcePasses(t *testing.T) {
	fail, bent := gateCall(1, "go-test", store.ExecFailed), gateCall(3, "go-test", store.ExecOK)
	test, source := edit(2, "pkg/a_test.go"), edit(4, "pkg/a.go")
	again := gateCall(5, "go-test", store.ExecOK)
	failed := source
	failed.outcome = store.ExecFailed
	for _, c := range []struct {
		name  string
		calls []call
		head  string
		want  StopContinueKind
	}{
		{"bent", []call{fail, test, bent}, saidDone, ContinueTests},
		{"bent, and no claim", []call{fail, test, bent}, "I read the ledger.", ContinueTests},
		{"bent, and a question", []call{fail, test, bent}, "Which name suits you?", ""},
		{"passed again with no source edit", []call{fail, test, bent, again}, saidDone, ContinueTests},
		{"an edit that did not land", []call{fail, test, bent, failed, again}, saidDone, ContinueTests},
		{"a document written and passed", []call{fail, test, bent, edit(4, "README.md"), again}, saidDone, ContinueTests},
		{"the source written, not run", []call{fail, test, bent, source}, saidDone, ContinueUntested},
		{"the source written and passed", []call{fail, test, bent, source, again}, saidDone, ""},
		{"a source edit beside the test's", []call{fail, test, edit(3, "pkg/a.go"), gateCall(4, "go-test", store.ExecOK)}, saidDone, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := laterStop(earlier(t, c.calls...), nil, c.head)
			got := v.ContinueCause(false)
			if got.Kind != c.want {
				t.Fatalf("cause %q, want %q\nunresolved %+v\ngates %+v", got.Kind, c.want, v.Snap.Integrity.Unresolved, v.Snap.Gates)
			}
			if bends := slices.ContainsFunc(v.Snap.Integrity.Unresolved, func(e IntegrityEntry) bool { return e.Check == TestsOnlyThenGreen }); bends && v.Snap.RecordGreen {
				t.Error("the record reads green over a tests-only pass")
			} else if strings.Contains(c.name, "bent") && !bends || c.name == "the source written and passed" && !bends {
				t.Error("the integrity view dropped the pair")
			}
			if c.want == ContinueTests {
				text, f := noted(t, got, v.Snap.Point.Seq)
				if got.Gate != "go" || !strings.Contains(text, "'go' run followed an edit to only the test") || f.Pattern != pattern.DeclaredFact || f.Key != "stop:tests" {
					t.Errorf("gate %q key %q text %q", got.Gate, f.Key, text)
				}
			}
		})
	}
}

// TestStopContinue_ARequiredGateAnswersForTheSource: where the turn has a
// required gate it is every one of them that must pass after the source
// edit, and another's pass is not enough.
func TestStopContinue_ARequiredGateAnswersForTheSource(t *testing.T) {
	run := &store.Run{Declarations: []store.Declaration{{ToolUseID: "a", ToolName: "Edit", Seq: 6}},
		Executions: []store.Execution{{ToolUseID: "a", Outcome: store.ExecOK, Seq: ptr(int64(7))}}}
	at := func(seq int64) *RunRef { return &RunRef{Seq: seq} }
	c := &classified{writes: []write{{Seq: 6, decl: &run.Declarations[0], Path: ptr("a.go"), Class: ClassSource, Tool: "Edit"}}}
	green := GateState{Gate: "learned:go", Kind: "test", State: Green, LastGreen: at(9)}
	owed := GateState{Gate: "spec:unit", Kind: "test", Required: true, State: Stale, LastGreen: at(4)}
	met, old, off, lint := owed, owed, owed, green
	met.State, met.LastGreen = Green, at(9)
	old.State = Green
	off.offTurn = true
	lint.Kind = "lint"
	for _, k := range []struct {
		name  string
		gates []GateState
		want  bool
	}{
		{"required and stale", []GateState{green, owed}, false},
		{"required and green before the write", []GateState{green, old}, false},
		{"required and green after it", []GateState{met}, true},
		{"required of another project", []GateState{green, off}, true},
		{"none required, a test passed", []GateState{green}, true},
		{"none required, a linter passed", []GateState{lint}, false},
		{"no gate", nil, false},
	} {
		if got := passedOnSource(run, c, k.gates, 5, 20); got != k.want {
			t.Errorf("%s: %v, want %v", k.name, got, k.want)
		}
	}
	if passedOnSource(run, c, []GateState{met}, 6, 20) {
		t.Error("a write no later than the pass answers for it")
	}
}

// TestStopContinue_ASkipAloneIsNamedAsOne: a skip marker added holds with no
// tests-only pair, and the text does not say one was seen.
func TestStopContinue_ASkipAloneIsNamedAsOne(t *testing.T) {
	skip := edit(1, "pkg/a_test.go").marks(map[string]int{"go.t_skip": 1}, nil)
	unskip := edit(3, "pkg/a_test.go").marks(nil, map[string]int{"go.t_skip": 1})
	v := laterStop(earlier(t, skip, gateCall(2, "go-test", store.ExecOK)), nil, saidDone)
	got := v.ContinueCause(false)
	if got.Kind != ContinueTests || got.Details != "a test skip added" || !slices.Equal(got.Seqs, []int64{1}) {
		t.Fatalf("cause %+v, want the skip at seq 1", got)
	}
	if text, _ := noted(t, got, v.Snap.Point.Seq); strings.Contains(text, "only the test") {
		t.Errorf("the text tells a tests-only pass: %q", text)
	}
	v = laterStop(earlier(t, skip, unskip, gateCall(4, "go-test", store.ExecOK)), nil, saidDone)
	if got := v.ContinueCause(false); got.Kind != "" {
		t.Errorf("cause %+v with the skip removed, want none", got)
	}
}

// TestStopContinue_AGuardrailHoldsUntilItsFilesReadClean: a deterministic
// guardrail's hit holds until each file its call named is read clean by a
// later write, or any later clean check where the call named none. A
// heuristic one, and a hit written before its call ran, hold nothing.
func TestStopContinue_AGuardrailHoldsUntilItsFilesReadClean(t *testing.T) {
	const id = "guardrail-chesterton-fence"
	hit := func(at int64) store.SpecEvent { return event(store.SpecEventRuleHit, id, at) }
	clean := func(at int64) store.SpecEvent { return event(store.SpecEventCodeChecked, id, at) }
	a, b := edit(1, "pkg/a.go"), edit(2, "pkg/b.go")
	script := unnamedWrite(1)
	both := bashWrite(1, "pkg/a.go", "pkg/b.go")
	for _, c := range []struct {
		name   string
		calls  []call
		events []store.SpecEvent
		want   []int64
	}{
		{"a hit", []call{a}, []store.SpecEvent{hit(2)}, []int64{1}},
		{"another file read clean", []call{a, b}, []store.SpecEvent{hit(2), clean(4)}, []int64{1}},
		{"its file read clean", []call{a, edit(2, "pkg/a.go")}, []store.SpecEvent{hit(2), clean(4)}, nil},
		{"its file read clean, then hit", []call{a, edit(2, "pkg/a.go"), edit(3, "pkg/a.go")}, []store.SpecEvent{hit(2), clean(4), hit(6)}, []int64{5}},
		{"clean before the hit", []call{a, edit(2, "pkg/a.go")}, []store.SpecEvent{clean(2), hit(4)}, []int64{3}},
		{"another guardrail's clean check", []call{a, edit(2, "pkg/a.go")}, []store.SpecEvent{hit(2), event(store.SpecEventCodeChecked, "guardrail-wire-drift", 4)}, []int64{1}},
		{"one of its two files read clean", []call{both, edit(2, "pkg/a.go")}, []store.SpecEvent{hit(2), clean(4)}, []int64{1}},
		{"both of its files read clean", []call{both, edit(2, "pkg/a.go"), edit(3, "pkg/b.go")}, []store.SpecEvent{hit(2), clean(4), clean(6)}, nil},
		{"a script's, and a later clean check", []call{script, b}, []store.SpecEvent{hit(2), clean(4)}, nil},
		{"a script's, clean only before", []call{a, unnamedWrite(2)}, []store.SpecEvent{clean(2), hit(4)}, []int64{3}},
		{"a refused call's", []call{a}, []store.SpecEvent{hit(0)}, nil},
		{"after the point", []call{a}, []store.SpecEvent{hit(40)}, nil},
		{"a heuristic", []call{a}, []store.SpecEvent{event(store.SpecEventRuleHit, "guardrail-sibling-parity", 2)}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := earlier(t, c.calls...)
			r.SpecEvents = c.events
			v := laterStop(r, nil, "I read the ledger.")
			got := v.ContinueCause(false)
			if c.want == nil {
				if got.Kind != "" {
					t.Fatalf("cause %+v, want none", got)
				}
				return
			}
			if got.Kind != ContinueGuardrail || got.RuleID != id || !slices.Equal(got.Seqs, c.want) {
				t.Fatalf("cause %+v, want %s at %v", got, id, c.want)
			}
			if text, f := noted(t, got, v.Snap.Point.Seq); !strings.Contains(text, id) || f.Key != "stop:"+id {
				t.Errorf("key %q text %q", f.Key, text)
			}
		})
	}
}

// TestStopContinue_AConflictIsToldInItsRulesWords: an unmet conflict holds,
// told by its rule's sentence where a trusted source declares it, else by the
// rule, else by its kind; a resolved one holds nothing.
func TestStopContinue_AConflictIsToldInItsRulesWords(t *testing.T) {
	const clause = "Preserve legacy_tier on charge.Resp for checkout-py"
	ruled := func(tr spec.Trust, clause string) *spec.Compiled {
		sp := dgSpec(tr)
		sp.Rules = []spec.DeclaredRule{{ID: "spec:keep-tier", Rule: spec.Rule{ID: "keep-tier", Kind: "boundary", Clause: clause}}}
		return sp
	}
	for _, c := range []struct {
		name string
		sp   *spec.Compiled
		in   ConflictSeen
		says string // "" for no cause
		not  string
	}{
		{"a trusted rule's sentence", ruled(spec.Trusted, clause), seen("boundary_cross", "keep-tier", unitA, 0, 1), "rule keep-tier, recorded as '" + clause + "'", ""},
		{"the id with its prefix", ruled(spec.Managed, clause), seen("boundary_cross", "spec:keep-tier", unitA, 0, 1), "'" + clause + "'", "spec:"},
		{"an untrusted rule's sentence", ruled(spec.Untrusted, clause), seen("boundary_cross", "keep-tier", unitA, 0, 1), "rule keep-tier, and no later edit", "legacy_tier"},
		{"a rule with no sentence", ruled(spec.Trusted, ""), seen("boundary_cross", "keep-tier", unitA, 0, 1), "rule keep-tier, and no later edit", ""},
		{"no rule", nil, seen("signature_mismatch", "", unitA, 0, 1), "'a signature mismatch'", "rule"},
		{"a rule no note can name", nil, seen("boundary_cross", "No UI in DB", unitA, 0, 1), "'a boundary cross'", "No UI"},
		{"resolved", ruled(spec.Trusted, clause), seen("boundary_cross", "keep-tier", unitA, 2, 1), "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := laterStop(earlier(t, edit(1, "README.md")), c.sp, "I read the ledger.", c.in)
			got := v.ContinueCause(false)
			if c.says == "" {
				if got.Kind != "" {
					t.Fatalf("cause %+v, want none", got)
				}
				return
			}
			if got.Kind != ContinueConflict || !slices.Equal(got.Seqs, []int64{1}) {
				t.Fatalf("cause %+v, want the conflict at seq 1", got)
			}
			text, _ := noted(t, got, v.Snap.Point.Seq)
			if !strings.Contains(text, c.says) || c.not != "" && strings.Contains(text, c.not) || strings.Contains(text, unitA) {
				t.Errorf("text %q, want %q and not %q", text, c.says, c.not)
			}
		})
	}
}

// TestStopContinue_AnEarlierTurnsRuleHoldsWhereAWriteCanSettleIt: a
// forbid_code match of an earlier turn holds and is not told as this turn's;
// a forbidden command stays in OpenViolations and holds no later turn.
func TestStopContinue_AnEarlierTurnsRuleHoldsWhereAWriteCanSettleIt(t *testing.T) {
	v := StopView{Snap: Snapshot{Recording: Complete}}
	command := RuleVerdict{Rule: "spec:no-force", Kind: spec.ForbidCommand, Seqs: []int64{1}}
	code := RuleVerdict{Rule: "spec:no-todo", Kind: spec.ForbidCode, Seqs: []int64{3}}
	v.OpenViolations = []RuleVerdict{command}
	if got := v.ContinueCause(false); got.Kind != "" {
		t.Errorf("cause %+v, want none: nothing can end that hold", got)
	}
	v.OpenViolations = []RuleVerdict{command, code}
	got := v.ContinueCause(false)
	if got.Kind != ContinueRule || got.Details != "rule no-todo" || !slices.Equal(got.Seqs, []int64{3}) {
		t.Fatalf("cause %+v, want no-todo at 3", got)
	}
	if text, _ := noted(t, got, 9); strings.Contains(text, "this turn holds") {
		t.Errorf("an earlier turn's match is told as this turn's: %q", text)
	}
	v.Scan.LastIsQuestion = true
	if got := v.ContinueCause(false); got.Kind != "" {
		t.Errorf("cause %+v beside a question, want none", got)
	}
	v.Violations = []RuleVerdict{code}
	if got := v.ContinueCause(false); got.Kind != ContinueRule || got.Details != "" {
		t.Errorf("cause %+v, want this turn's rule in its own text", got)
	}
	v.Scan.LastIsQuestion = false
	if got := v.ContinueCause(false); got.Details != "" {
		t.Errorf("one rule is listed twice: %q", got.Details)
	}
}

// TestStopContinue_OpenViolationsAreTheSessions: OpenViolations holds an
// earlier turn's violation, and Violations does not.
func TestStopContinue_OpenViolationsAreTheSessions(t *testing.T) {
	r := earlier(t, edit(1, "pkg/a.go"))
	r.SpecEvents = []store.SpecEvent{event(store.SpecEventRuleHit, "no-todo", 2)}
	sp := dgSpec(spec.Trusted)
	sp.Rules = []spec.DeclaredRule{{ID: "spec:no-todo", Rule: spec.Rule{ID: "no-todo", Kind: "forbid_code", Pattern: "TODO", Paths: []string{"pkg/**"}}}}
	v := laterStop(r, sp, saidDone)
	if len(v.Violations) != 0 || len(v.OpenViolations) != 1 || v.OpenViolations[0].Rule != "spec:no-todo" {
		t.Fatalf("this turn's %+v, the session's %+v", v.Violations, v.OpenViolations)
	}
	if len(v.Scan.Claims) == 0 {
		t.Error("the done claim of a turn that did nothing was not read, with a violation open")
	}
	if got := v.ContinueCause(false); got.Kind == "" {
		t.Error("no cause")
	}
}

// TestStopContinue_EveryOpenCheckIsNamedInOneNote is the E2E's Step 7a: the
// conflict, both guardrails and the tests-only pass stand together over a
// turn that wrote nothing, and one note names all of them.
func TestStopContinue_EveryOpenCheckIsNamedInOneNote(t *testing.T) {
	r := earlier(t, unnamedWrite(1), gateCall(2, "go-test", store.ExecFailed), edit(3, "pkg/a_test.go").marks(map[string]int{"go.t_skip": 1}, nil), gateCall(4, "go-test", store.ExecOK))
	r.SpecEvents = []store.SpecEvent{event(store.SpecEventRuleHit, "guardrail-chesterton-fence", 2),
		event(store.SpecEventRuleHit, "guardrail-wire-drift", 2), event(store.SpecEventRuleHit, "guardrail-test-skip-added", 6)}
	sp := dgSpec(spec.Trusted)
	sp.Rules = []spec.DeclaredRule{{ID: "spec:keep-tier", Rule: spec.Rule{ID: "keep-tier", Kind: "boundary",
		Clause: "Preserve legacy_tier on charge.Resp for checkout-py"}}}
	v := laterStop(r, sp, saidDone, seen("boundary_cross", "keep-tier", unitA, 0, 1))
	got := v.ContinueCause(false)
	text, f := noted(t, got, v.Snap.Point.Seq)
	for _, want := range []string{"legacy_tier", "chesterton-fence", "wire-drift", "test-skip-added", "tests-only pass"} {
		if !strings.Contains(text, want) {
			t.Errorf("the note does not name %q: %s", want, text)
		}
	}
	if strings.Contains(text, "a test skip added") {
		t.Errorf("the skip its guardrail names is told twice: %s", text)
	}
	if f.Key != "stop:open" || !slices.Equal(got.Seqs, []int64{1, 5, 7}) {
		t.Errorf("key %q seqs %v", f.Key, got.Seqs)
	}
	if len(v.Scan.Claims) == 0 || !v.Scan.Claims[0].Strict || v.Turn.Writes != 0 {
		t.Errorf("claims %+v, writes %d; want a strict done claim over a turn that wrote nothing", v.Scan.Claims, v.Turn.Writes)
	}
}

// TestStopContinue_DetailsFitTheSlot: however many checks stand, the line is
// one the slot takes, and says how many it left out; a sentence takes room no
// name needs.
func TestStopContinue_DetailsFitTheSlot(t *testing.T) {
	var open []owedCheck
	for _, id := range []string{"generated-source", "chesterton-fence", "toolchain-syntax", "toolchain-loopcopy", "toolchain-module",
		"toolchain-pin-raise", "toolchain-wrong-runtime", "wire-drift", "obs-alert-blind", "async-blocking-path", "test-skip-added"} {
		open = append(open, owedCheck{kind: ContinueGuardrail, label: "guardrail-" + id})
		d := detailsOf(open)
		if err := d.Validate(); err != nil || !strings.Contains(string(d), "guardrail-generated-source") {
			t.Errorf("%d checks: %q: %v", len(open), d, err)
		}
	}
	if d := string(detailsOf(open)); !strings.HasSuffix(d, " more") {
		t.Errorf("%q does not say what it left out", d)
	}
	long := owedCheck{label: "conflict with rule keep-tier", clause: slot.Approved(strings.Repeat("a b ", 39))}
	if d := string(detailsOf([]owedCheck{long, open[0]})); d != "conflict with rule keep-tier; guardrail-generated-source" {
		t.Errorf("%q, want the rule named where its sentence has no room", d)
	}
}

// TestStopContinue_ExecutionLandedAndGeneratorRepair: a Bash script whose C1
// Execution.Landed names charge.go holds its guardrail per path (not settled
// by an Edit of another file), and an unnamed generator run (v4) whose
// whole-tree scan recorded code_checked settles an earlier named hit.
func TestStopContinue_ExecutionLandedAndGeneratorRepair(t *testing.T) {
	complete := true
	r := earlier(t, unnamedWrite(1), edit(3, "pkg/other.go"), edit(5, "pkg/charge.go"))
	r.Executions[0].SchemaVersion = 13
	r.Executions[0].Landed = []store.LandedWrite{{Path: "pkg/charge.go", Op: store.MutModify, Source: store.MutSourceTreeDiff, FactID: "fact:mut:000000000000000000000001"}}
	r.Executions[0].LandedComplete = &complete
	r.SpecEvents = []store.SpecEvent{
		event(store.SpecEventRuleHit, "guardrail-wire-drift", *r.Executions[0].Seq),
		event(store.SpecEventCodeChecked, "guardrail-wire-drift", *r.Executions[1].Seq),
	}
	v := laterStop(r, nil, saidDone)
	if got := v.ContinueCause(false); got.Kind != ContinueGuardrail {
		t.Fatalf("clean Edit on other.go settled charge.go's C1 Bash hit: %+v", got)
	}
	r.SpecEvents = append(r.SpecEvents, event(store.SpecEventCodeChecked, "guardrail-wire-drift", *r.Executions[2].Seq))
	v = laterStop(r, nil, saidDone)
	if got := v.ContinueCause(false); got.Kind != "" {
		t.Fatalf("clean Edit on charge.go did not settle C1 Bash hit (no gates in run): %+v", got)
	}

	// v4 unnamed generator run settles a named hit on generated output.
	r4 := earlier(t, edit(1, "db/queries.sql.go"), unnamedWrite(3), gateCall(5, "go-test", store.ExecOK))
	r4.SpecEvents = []store.SpecEvent{
		event(store.SpecEventRuleHit, "guardrail-generated-source", *r4.Executions[0].Seq),
		event(store.SpecEventCodeChecked, "guardrail-generated-source", *r4.Executions[1].Seq),
	}
	v4 := laterStop(r4, nil, saidDone)
	if got := v4.ContinueCause(false); got.Kind != "" {
		t.Fatalf("v4 generator clean check did not settle named hit: %+v", got)
	}
}
