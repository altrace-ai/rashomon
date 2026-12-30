package recap

import (
	"bytes"
	"strconv"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// AdherenceOutcome is whether a delivered AutoSteer note was adhered to,
// ignored, or unobservable from the session record.
type AdherenceOutcome string

const (
	OutcomeAdhered      AdherenceOutcome = "adhered"
	OutcomeIgnored      AdherenceOutcome = "ignored"
	OutcomeUnobservable AdherenceOutcome = "unobservable"
)

// NoteVerdict records the closed-loop join outcome for one delivered note.
type NoteVerdict struct {
	NoteID     string
	Pattern    string
	Kind       string
	Event      string
	NoteSeq    int64
	Outcome    AdherenceOutcome
	WitnessSeq int64
	Class      string // "contract", "gate", "rule_or_strike", "routing", ""
}

// PreventedWitness is a conservative lower-bound intervention witness where
// steering demonstrably eliminated extra agent search/retry round-trips.
type PreventedWitness struct {
	NoteID     string
	Pattern    string
	Mechanism  string // "direct_caller_jump" | "pre_gate_conflict_fix" | "strike3_loop_halt" | "stop_heal_resolution"
	NoteSeq    int64
	WitnessSeq int64
	SavedCalls int
}

// Telemetry is the read-time closed-loop note adherence and prevented
// round-trip summary derived strictly from existing session logs.
type Telemetry struct {
	Delivered       int
	Adhered         int
	Ignored         int
	Unobservable    int
	AdherencePct    *int // nil when Adhered + Ignored == 0
	PreventedCalls  int
	HoldoutTriggers int
	Verdicts        []NoteVerdict
	Witnesses       []PreventedWitness
}

var adherenceKeysOnce struct {
	sync.Once
	line  *jsonscan.KeySet
	slots *jsonscan.KeySet
}

func adherenceLineKeys() *jsonscan.KeySet {
	adherenceKeysOnce.Do(func() {
		adherenceKeysOnce.line = jsonscan.NewKeySet(
			"id", "state", "suppressed_by", "pattern", "kind",
			"event", "after_seq", "prompt_id", "key", "model_text", "slots",
		)
		adherenceKeysOnce.slots = jsonscan.NewKeySet("gate", "paths", "sites", "site1")
	})
	return adherenceKeysOnce.line
}

func adherenceSlotKeys() *jsonscan.KeySet {
	adherenceLineKeys()
	return adherenceKeysOnce.slots
}

type parsedSteerNote struct {
	id, state, suppressedBy, pattern, kind, event, promptID, key, modelText string
	afterSeq                                                                int64
	gateSlot                                                                string
	hasRoutingPaths                                                         bool
	hasContractSites                                                        bool
}

// TelemetryOf derives closed-loop note adherence and witnessed prevented
// round-trips from the session's recorded run, StopView, and steer.ndjson lines.
// Pure read-only join: 0 writes (TRU-23 = 96), 0 raw paths kept (NeverHolds).
func TelemetryOf(run *store.Run, v verify.StopView, steerLines [][]byte, _ []byte) Telemetry {
	var out Telemetry
	if run == nil {
		run = &store.Run{}
	}
	execByID := map[string]*store.Execution{}
	for i := range run.Executions {
		e := &run.Executions[i]
		execByID[e.ToolUseID] = e
	}
	for _, raw := range steerLines {
		n, ok := parseSteerLine(raw)
		if !ok {
			continue
		}
		if n.suppressedBy == "holdout" || n.suppressedBy == "arm_off" {
			out.HoldoutTriggers++
		}
		if n.state != "delivered" || n.modelText == "" {
			continue
		}
		out.Delivered++
		verdict, wit := judgeNote(n, run, execByID, v)
		out.Verdicts = append(out.Verdicts, verdict)
		switch verdict.Outcome {
		case OutcomeAdhered:
			out.Adhered++
		case OutcomeIgnored:
			out.Ignored++
		default:
			out.Unobservable++
		}
		if wit != nil {
			out.PreventedCalls += wit.SavedCalls
			out.Witnesses = append(out.Witnesses, *wit)
		}
	}
	if out.Adhered+out.Ignored > 0 {
		pct := (out.Adhered * 100) / (out.Adhered + out.Ignored)
		out.AdherencePct = &pct
	}
	return out
}

func parseSteerLine(raw []byte) (parsedSteerNote, bool) {
	var sp [11]jsonscan.Span
	if jsonscan.Top(raw, adherenceLineKeys(), sp[:]) != nil {
		return parsedSteerNote{}, false
	}
	n := parsedSteerNote{
		id:           spanStr(raw, sp[0]),
		state:        spanStr(raw, sp[1]),
		suppressedBy: spanStr(raw, sp[2]),
		pattern:      spanStr(raw, sp[3]),
		kind:         spanStr(raw, sp[4]),
		event:        spanStr(raw, sp[5]),
		promptID:     spanStr(raw, sp[7]),
		key:          spanStr(raw, sp[8]),
		modelText:    spanStr(raw, sp[9]),
	}
	if sp[6].Kind == jsonscan.Number {
		if v, err := strconv.ParseInt(string(sp[6].Raw(raw)), 10, 64); err == nil {
			n.afterSeq = v
		}
	}
	if sp[10].Kind == jsonscan.Object {
		var sl [4]jsonscan.Span
		if jsonscan.Field(raw, sp[10], adherenceSlotKeys(), sl[:]) == nil {
			n.gateSlot = spanStr(raw, sl[0])
			n.hasRoutingPaths = sl[1].Kind == jsonscan.Array && !bytes.Equal(bytes.TrimSpace(sl[1].Raw(raw)), []byte("[]"))
			n.hasContractSites = (sl[2].Kind == jsonscan.Array && !bytes.Equal(bytes.TrimSpace(sl[2].Raw(raw)), []byte("[]"))) ||
				sl[3].Kind == jsonscan.String
		}
	}
	return n, n.id != "" || n.pattern != ""
}

func spanStr(raw []byte, s jsonscan.Span) string {
	if s.Kind != jsonscan.String {
		return ""
	}
	v, _ := jsonscan.DecodeString(raw, s)
	return v
}

func judgeNote(n parsedSteerNote, run *store.Run, execByID map[string]*store.Execution, v verify.StopView) (NoteVerdict, *PreventedWitness) {
	nv := NoteVerdict{NoteID: n.id, Pattern: n.pattern, Kind: n.kind, Event: n.event, NoteSeq: n.afterSeq, Outcome: OutcomeUnobservable}
	switch noteClass(n) {
	case "contract":
		nv.Class = "contract"
		return judgeContractNote(nv, n, run, execByID, v)
	case "gate":
		nv.Class = "gate"
		return judgeGateNote(nv, n, run, execByID, v)
	case "rule_or_strike":
		nv.Class = "rule_or_strike"
		return judgeRuleOrStrikeNote(nv, n, run, execByID, v)
	case "routing":
		nv.Class = "routing"
		return judgeRoutingNote(nv, n, run)
	}
	return nv, nil
}

func noteClass(n parsedSteerNote) string {
	switch {
	case n.kind == "contract-delta" || strings.Contains(n.pattern, "blast-radius") || n.hasContractSites:
		return "contract"
	case n.pattern == "stale-evidence" || n.pattern == "regression-location" ||
		n.pattern == "claim-vs-record" || n.pattern == "subtask-gate" || n.pattern == "masked-status":
		return "gate"
	case n.pattern == "identical-retry" || n.pattern == "ordering-rule" || n.pattern == "integrity" ||
		n.kind == "failed-loop" || n.kind == "strike-3" || n.kind == "guardrail" ||
		n.kind == "pretool-fence" || n.pattern == "platform-rule":
		return "rule_or_strike"
	case n.pattern == "task-preflight":
		return "routing"
	}
	return ""
}

func judgeContractNote(nv NoteVerdict, n parsedSteerNote, run *store.Run, execByID map[string]*store.Execution, v verify.StopView) (NoteVerdict, *PreventedWitness) {
	blindSearches, steps := 0, 0
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq <= n.afterSeq {
			continue
		}
		steps++
		if steps > 12 {
			break
		}
		if d.ToolName == "Grep" || d.ToolName == "Glob" {
			blindSearches++
			continue
		}
		if d.ToolName == "Edit" || d.ToolName == "MultiEdit" || d.ToolName == "Read" {
			nv.Outcome, nv.WitnessSeq = OutcomeAdhered, d.Seq
			if steps <= 2 && blindSearches == 0 {
				return nv, &PreventedWitness{NoteID: n.id, Pattern: n.pattern, Mechanism: "direct_caller_jump", NoteSeq: n.afterSeq, WitnessSeq: d.Seq, SavedCalls: 2}
			}
			return nv, nil
		}
	}
	if v.Snap.RecordGreen && len(v.Conflicts) == 0 {
		nv.Outcome, nv.WitnessSeq = OutcomeAdhered, v.Snap.Point.Seq
		return nv, nil
	}
	if len(v.Conflicts) > 0 || steps > 0 {
		nv.Outcome = OutcomeIgnored
	}
	return nv, nil
}

func judgeGateNote(nv NoteVerdict, n parsedSteerNote, run *store.Run, execByID map[string]*store.Execution, v verify.StopView) (NoteVerdict, *PreventedWitness) {
	if gSeq := findGreenGateSeq(v, n.gateSlot, n.afterSeq); gSeq > 0 {
		nv.Outcome, nv.WitnessSeq = OutcomeAdhered, gSeq
		return nv, nil
	}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq <= n.afterSeq {
			continue
		}
		ex := execByID[d.ToolUseID]
		if ex != nil && ex.Outcome == store.ExecOK && d.Shape.RunnerKind != nil && !ex.Backgrounded {
			nv.Outcome, nv.WitnessSeq = OutcomeAdhered, d.Seq
			return nv, nil
		}
	}
	if len(v.Snap.Gates) > 0 && !v.Snap.RecordGreen {
		nv.Outcome = OutcomeIgnored
	}
	return nv, nil
}

func findGreenGateSeq(v verify.StopView, gateSlot string, afterSeq int64) int64 {
	for i := range v.Snap.Gates {
		g := &v.Snap.Gates[i]
		if gateSlot != "" && g.Gate != gateSlot && g.Family != gateSlot {
			continue
		}
		if g.VerifiedGreen() && g.LastGreen != nil && g.LastGreen.Seq > afterSeq {
			return g.LastGreen.Seq
		}
	}
	return 0
}

func judgeRuleOrStrikeNote(nv NoteVerdict, n parsedSteerNote, run *store.Run, execByID map[string]*store.Execution, v verify.StopView) (NoteVerdict, *PreventedWitness) {
	if n.kind == "strike-3" || n.pattern == "identical-retry" {
		failsAfter := 0
		for i := range run.Declarations {
			d := &run.Declarations[i]
			if d.Seq <= n.afterSeq {
				continue
			}
			if ex := execByID[d.ToolUseID]; ex != nil && ex.Outcome == store.ExecFailed {
				failsAfter++
			}
		}
		if failsAfter == 0 {
			nv.Outcome, nv.WitnessSeq = OutcomeAdhered, max(n.afterSeq, v.Snap.Point.Seq)
			return nv, &PreventedWitness{NoteID: n.id, Pattern: n.pattern, Mechanism: "strike3_loop_halt", NoteSeq: n.afterSeq, WitnessSeq: nv.WitnessSeq, SavedCalls: 2}
		}
		nv.Outcome = OutcomeIgnored
		return nv, nil
	}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq <= n.afterSeq {
			continue
		}
		ex := execByID[d.ToolUseID]
		if ex != nil && ex.Outcome == store.ExecOK && d.ToolName == "Bash" && d.Shape.RunnerKind != nil {
			nv.Outcome, nv.WitnessSeq = OutcomeAdhered, d.Seq
			return nv, &PreventedWitness{NoteID: n.id, Pattern: n.pattern, Mechanism: "pre_gate_conflict_fix", NoteSeq: n.afterSeq, WitnessSeq: d.Seq, SavedCalls: 1}
		}
	}
	if len(v.Violations) > 0 || v.Snap.ActiveStrike3 {
		nv.Outcome = OutcomeIgnored
	}
	return nv, nil
}

func judgeRoutingNote(nv NoteVerdict, n parsedSteerNote, run *store.Run) (NoteVerdict, *PreventedWitness) {
	if !n.hasRoutingPaths {
		return nv, nil
	}
	blind := 0
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq <= n.afterSeq {
			continue
		}
		if n.promptID != "" && (d.PromptID == nil || *d.PromptID != n.promptID) {
			continue
		}
		if d.ToolName == "Grep" || d.ToolName == "Glob" {
			blind++
			if blind > 3 {
				nv.Outcome = OutcomeIgnored
				return nv, nil
			}
			continue
		}
		if d.ToolName == "Read" || d.ToolName == "Edit" || d.ToolName == "MultiEdit" {
			if blind == 0 {
				nv.Outcome, nv.WitnessSeq = OutcomeAdhered, d.Seq
				return nv, nil
			}
			nv.Outcome = OutcomeIgnored
			return nv, nil
		}
	}
	return nv, nil
}
