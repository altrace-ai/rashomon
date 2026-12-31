package store

// PretoolDenied is the PreToolUse hook's record of a call it refused: the
// call's own tool_use_id beside the rule that refused it. A refusal's rule_hit
// (specevent.go) names no call, so a reader had to guess which one it was from
// the order of the records around it, and hooks at once interleave theirs. It
// is a kind of its own for the reason an after_hit is (a spec_event's keys are
// frozen at v5), at EventSchemaVersion and critical.
//
// RuleID is the rule's id as its source declares it, Regime the steer source
// that refused (shield, spec), and SourceDigest the rule_hit's: the content
// digest of the spec file that declared the rule, or a builtin's own name.
// Nothing here is command text.
type PretoolDenied struct {
	EventHeader
	ToolUseID    string `json:"tool_use_id"`
	RuleID       string `json:"rule_id"`
	Regime       string `json:"regime"`
	SourceDigest string `json:"source_digest"`
}

// NewPretoolDenied is a pretool_denied for session's call toolUseID, stamped
// at its kind's version with critical true.
func NewPretoolDenied(sessionID, toolUseID, ruleID, regime, sourceDigest string, recordedAtMS int64) *PretoolDenied {
	return &PretoolDenied{
		EventHeader: EventHeader{Type: TypePretoolDenied, SchemaVersion: EventSchemaVersion, Critical: true,
			RecordedAtMS: recordedAtMS, SessionID: sessionID},
		ToolUseID: toolUseID, RuleID: ruleID, Regime: regime, SourceDigest: sourceDigest,
	}
}

// Kind is the pair the record carries, which AppendRecord checks.
func (e *PretoolDenied) Kind() (string, int) { return e.Type, e.SchemaVersion }

// SetSeq is the seq the store allocated the record under the run's lock.
func (e *PretoolDenied) SetSeq(seq *int64) { e.Seq = seq }

// readPretoolDenied files a pretool_denied line in run, one that is the run's
// own (ownEvent).
func readPretoolDenied(run *Run, line []byte, kind string, version int) error {
	var rec PretoolDenied
	if err := decodeAs(line, &rec, kind, version); err != nil {
		return err
	}
	if err := ownEvent(run, &rec.EventHeader); err != nil {
		return err
	}
	run.PretoolDenied = append(run.PretoolDenied, rec)
	return nil
}

// HookDeniedIDs is the tool_use_ids of the calls the hook refused before they
// ran, nil where the run records none. A call with an execution ran whatever
// its pretool_denied says (another client may not hold a refusal), so it is
// not one.
func (r *Run) HookDeniedIDs() map[string]bool {
	if len(r.PretoolDenied) == 0 {
		return nil
	}
	executed := make(map[string]bool, len(r.Executions))
	for i := range r.Executions {
		executed[r.Executions[i].ToolUseID] = true
	}
	denied := make(map[string]bool, len(r.PretoolDenied))
	for i := range r.PretoolDenied {
		if id := r.PretoolDenied[i].ToolUseID; id != "" && !executed[id] {
			denied[id] = true
		}
	}
	return denied
}
