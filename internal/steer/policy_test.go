package steer

import (
	"strings"
	"testing"
)

// allStages is every stage and one no event has.
var allStages = []HookStage{StagePrompt, StagePreTool, StagePostTool, StageStop, 0, 99}

// allCaps is every set of the four channels.
func allCaps() []ChannelCap {
	var out []ChannelCap
	for c := ChannelCap(0); c <= CapDeny|CapContext|CapUserMirror|CapStopHold; c++ {
		out = append(out, c)
	}
	return out
}

// TestC4_DecideInterventionIsTheFourRowMatrix: every severity, certainty and
// trust at every stage over every set of channels gives its row's action and
// needs only its row's channel. The rows are written out here, not read from
// the code: a hint is a hint whoever wrote it, an untrusted rule's proof only
// flags the user, and only a trusted proof denies or holds a Stop. A value
// outside a vocabulary fits no row.
func TestC4_DecideInterventionIsTheFourRowMatrix(t *testing.T) {
	type cell struct {
		act  InterventionAction
		need ChannelCap // 0: whatever the channels
	}
	advisory := map[HookStage]cell{StagePostTool: {ActionAdvisoryNudge, CapContext}}
	untrusted := map[HookStage]cell{StagePostTool: {ActionUserFlag, CapUserMirror}}
	hard := map[HookStage]cell{StagePreTool: {ActionPreToolDeny, CapDeny}, StagePostTool: {ActionMidTurnSteerRecord, 0},
		StageStop: {ActionStopContinue, CapStopHold}}
	obligation := map[HookStage]cell{StagePostTool: {ActionMidTurnSteerRecord, 0}, StageStop: {ActionStopContinue, CapStopHold}}
	for _, tc := range []struct {
		name    string
		sev     Severity
		cert    Certainty
		trusted bool
		row     map[HookStage]cell
	}{
		{"hard control, proven, trusted", SevHardControl, CertDeterministic, true, hard},
		{"obligation, proven, trusted", SevObligation, CertDeterministic, true, obligation},
		{"hard control, proven, untrusted", SevHardControl, CertDeterministic, false, untrusted},
		{"obligation, proven, untrusted", SevObligation, CertDeterministic, false, untrusted},
		{"advisory, heuristic, trusted", SevAdvisory, CertHeuristic, true, advisory},
		{"advisory, heuristic, untrusted", SevAdvisory, CertHeuristic, false, advisory},
		{"advisory, proven, trusted", SevAdvisory, CertDeterministic, true, advisory},
		{"advisory, proven, untrusted", SevAdvisory, CertDeterministic, false, advisory},
		{"obligation, heuristic, trusted", SevObligation, CertHeuristic, true, advisory},
		{"obligation, heuristic, untrusted", SevObligation, CertHeuristic, false, advisory},
		{"hard control, heuristic, trusted", SevHardControl, CertHeuristic, true, advisory},
		{"hard control, heuristic, untrusted", SevHardControl, CertHeuristic, false, advisory},
		{"no severity", 0, CertDeterministic, true, nil},
		{"no certainty", SevHardControl, 0, true, nil},
		{"no certainty, untrusted", SevHardControl, 0, false, nil},
	} {
		v := Violation{RuleID: "shield-db-reset", Source: SourceShield, Severity: tc.sev, Certainty: tc.cert, Trusted: tc.trusted}
		for _, stage := range allStages {
			for _, cap := range allCaps() {
				want := ActionSuppress
				if c, ok := tc.row[stage]; ok && cap&c.need == c.need {
					want = c.act
				}
				if got := DecideIntervention(v, stage, cap); got != want {
					t.Errorf("%s: stage %d, channels %04b = %d, want %d", tc.name, stage, cap, got, want)
				}
			}
		}
	}
}

// TestC4_ADirectiveIsNeverMoreThanAHint: a violation read from the person's
// prose is a nudge after a tool where context prints and nothing anywhere
// else, whatever severity, certainty and trust its caller states and whatever
// the client carries. The same violation from a spec denies, which is the
// proof the source is what holds it back. Break: drop the firewall, or set
// only one of the two fields.
func TestC4_ADirectiveIsNeverMoreThanAHint(t *testing.T) {
	for _, sev := range []Severity{0, SevAdvisory, SevObligation, SevHardControl, 99} {
		for _, cert := range []Certainty{0, CertHeuristic, CertDeterministic, 99} {
			for _, trusted := range []bool{true, false} {
				v := Violation{RuleID: "directive-0a1b2c3d4e5f", Source: SourceDirective, Severity: sev, Certainty: cert, Trusted: trusted}
				for _, stage := range allStages {
					for _, cap := range allCaps() {
						want := ActionSuppress
						if stage == StagePostTool && cap&CapContext != 0 {
							want = ActionAdvisoryNudge
						}
						if got := DecideIntervention(v, stage, cap); got != want {
							t.Errorf("%+v: stage %d, channels %04b = %d, want %d", v, stage, cap, got, want)
						}
					}
				}
			}
		}
	}
	v := Violation{RuleID: "directive-0a1b2c3d4e5f", Source: SourceSpec, Severity: SevHardControl, Certainty: CertDeterministic, Trusted: true}
	if got := DecideIntervention(v, StagePreTool, CapDeny); got != ActionPreToolDeny {
		t.Errorf("control: a spec's violation = %d, want a deny", got)
	}
}

// TestC4_NoCertaintyIsSuppressed: a violation whose caller never said how sure
// it is does nothing at any stage, from any source but a directive's: a
// forgotten field fails open to silence and never to a refusal.
func TestC4_NoCertaintyIsSuppressed(t *testing.T) {
	for _, source := range []string{SourceShield, SourceSpec, SourceConflict, SourceGuardrail, SourceVerify, SourceLearn, ""} {
		for _, sev := range []Severity{SevObligation, SevHardControl} {
			for _, stage := range allStages {
				for _, cap := range allCaps() {
					v := Violation{RuleID: "r1", Source: source, Severity: sev, Trusted: true}
					if got := DecideIntervention(v, stage, cap); got != ActionSuppress {
						t.Errorf("%+v: stage %d, channels %04b = %d, want it suppressed", v, stage, cap, got)
					}
				}
			}
		}
	}
}

// TestC4_AColonInARuleIDIsRefused: a rule id is slot.RuleID's, so the shield's,
// a guardrail's, a directive's and a spec's own ids decide, and one with a
// colon, or of any other shape, is suppressed at every stage over every
// channel, before its row is read.
func TestC4_AColonInARuleIDIsRefused(t *testing.T) {
	violation := func(id string) Violation {
		return Violation{RuleID: id, Source: SourceGuardrail, Severity: SevHardControl, Certainty: CertDeterministic, Trusted: true}
	}
	for _, id := range []string{"shield-db-reset", "shield-stack-destroy", "guardrail-generated-file",
		"guardrail-incident-fence", "directive-0a1b2c3d4e5f", "no-legacy-tier", "r1"} {
		if !ValidRuleID(id) {
			t.Errorf("ValidRuleID(%q) = false", id)
		}
		if got := DecideIntervention(violation(id), StagePostTool, 0); got != ActionMidTurnSteerRecord {
			t.Errorf("%q = %d, want the steer and its record", id, got)
		}
	}
	for _, id := range []string{"", "shield:db-reset", "guardrail:generated-file", "directive:0a1b2c3d4e5f", "spec:no-legacy-tier",
		"Shield-db-reset", "shield db-reset", "-shield", "shield_db", strings.Repeat("a", 49)} {
		if ValidRuleID(id) {
			t.Errorf("ValidRuleID(%q) = true", id)
		}
		for _, stage := range allStages {
			for _, cap := range allCaps() {
				if got := DecideIntervention(violation(id), stage, cap); got != ActionSuppress {
					t.Errorf("%q: stage %d, channels %04b = %d, want it suppressed", id, stage, cap, got)
				}
			}
		}
	}
}

// TestC4_CapsForIsWhatMarshalForPrints: each channel CapsFor names is one
// MarshalFor prints on, and a deny is one on PreToolUse for every client
// (Ruling 2B): a subagent's call, claude -p, an old client and the zero one.
func TestC4_CapsForIsWhatMarshalForPrints(t *testing.T) {
	for _, c := range []Client{
		{},
		verifiedClient,
		{Version: "2.1.354", Source: VersionSourceEnv, MirrorInBand: true},
		{Version: "2.1.354", Source: VersionSourceEnv, MirrorInBand: true, Subagent: true},
		{Version: "2.1.354", Source: VersionSourceEnv},
		{Version: "2.0.1", Source: VersionSourceEnv, MirrorInBand: true},
	} {
		for _, ev := range append(AllEvents(), "NotAnEvent") {
			e := string(ev)
			caps := CapsFor(e, c)
			if got, want := DenyAllowed(e, c), ev == EventPreToolUse; got != want || caps&CapDeny != 0 != want {
				t.Errorf("%s %+v: DenyAllowed %v, channels %04b; want deny %v", e, c, got, caps, want)
			}
			for _, tc := range []struct {
				cap ChannelCap
				o   Output
			}{
				{CapDeny, Output{Decision: &PreDecision{Reason: "r"}}},
				{CapContext, Output{AdditionalContext: "ctx"}},
				{CapStopHold, Output{StopContinue: "c"}},
			} {
				if _, err := tc.o.MarshalFor(e, c); (err == nil) != (caps&tc.cap != 0) {
					t.Errorf("%s %+v %+v: channels %04b, MarshalFor err %v", e, c, tc.o, caps, err)
				}
			}
			if caps&CapUserMirror != 0 != c.MirrorInBand {
				t.Errorf("%s %+v: channels %04b, want the user mirror %v", e, c, caps, c.MirrorInBand)
			}
		}
	}
}
