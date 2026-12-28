package session

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The closed words of the verify record the fold reads. It imports no verify
// outside its tests, so it names them, and TestConstants_AreTheWriters ties
// each to its writer's.
const (
	stopPoint     = "stop"
	stateGreen    = "green"
	stateUnknown  = "unknown"
	noGateKnown   = "no_gate_known"
	ruleViolation = "violation"
	ruleClear     = "no_recorded_violation"
)

// The states of an ObligationRef, and the kinds the fold gives the rows whose
// record names none.
const (
	owedOpen      = "open"
	owedMet       = "met"
	owedUnmet     = "unmet"
	owedUnknown   = "unknown"
	kindSpecRule  = "spec_rule"
	kindIntegrity = "integrity"
)

// conflictPrefix opens the id of every conflict obligation.
const conflictPrefix = "conflict:"

// conflictsOf opens the id of every conflict obligation on file, which a later
// conflict_check of that file replaces.
func conflictsOf(file string) string { return conflictPrefix + file + ":" }

// ruleOwed is the obligation id of the spec rule id: a verify record's rule
// and a spec_event's rule_id are one id, so both name one row.
func ruleOwed(id string) string { return rulePrefix + id }

// rulePrefix opens the id of every rule obligation.
const rulePrefix = "rule:"

// The ops of a directive record's item, and the kind that revokes.
const (
	opAdd    = "add"
	opRevoke = "revoke"
)

// DirectiveOp is one item of a directive record: what it does, the directives
// it replaces and the one it states, its Status and StatedAt left to Step.
type DirectiveOp struct {
	Op       string
	Replaces []string
	Ref      DirectiveRef
}

// recordHead is the part of a records.ndjson line RecordEvent decodes: every
// key the fold reads from a record, and no other, since a key with no tag
// here is never decoded. Its tags are testdata/sessions/keys.txt's records
// list (TestFixtures_KeysAreTheDecodersTags).
type recordHead struct {
	Type string `json:"type"`
	Seq  *int64 `json:"seq"`
	// PromptID is a prompt record's id.
	PromptID *string `json:"prompt_id"`

	// An execution's landed writes, and the two directories a path is placed
	// by where the record has them.
	Landed []struct {
		Path string `json:"path"`
		Op   string `json:"op"`
	} `json:"landed"`
	LandedComplete *bool   `json:"landed_complete"`
	Project        *string `json:"project"`
	CWD            *string `json:"cwd"`

	// A session record's SessionStart source and the session it continues.
	Source    *string `json:"source"`
	Continues *string `json:"continues"`

	// A directive record's items.
	Items []struct {
		FactID             string   `json:"fact_id"`
		Op                 string   `json:"op"`
		Kind               string   `json:"kind"`
		Polarity           string   `json:"polarity"`
		SaidDigest         string   `json:"said_digest"`
		SaidBytes          int      `json:"said_bytes"`
		ReplacesFactIDs    []string `json:"replaces_fact_ids"`
		ScopePaths         []string `json:"scope_paths"`
		ScopePathDigests   []string `json:"scope_path_digests"`
		Programs           []string `json:"programs"`
		ScopePathsWithheld *string  `json:"scope_paths_withheld"`
	} `json:"items"`

	// A verify record's point and, in one with a snapshot, its lists.
	// RecordGreen is a pointer: it is what tells a snapshot from a bare
	// checkpoint, and its value is not read.
	Point       *string `json:"point"`
	RecordGreen *bool   `json:"record_green"`
	Gates       []struct {
		Gate     string `json:"gate"`
		Kind     string `json:"kind"`
		Required bool   `json:"required"`
		State    string `json:"state"`
	} `json:"gates"`
	GatesOmitted int           `json:"gates_omitted"`
	Claims       []strictClaim `json:"claims"`
	SpecVerdicts []struct {
		ID      string `json:"rule"`
		Verdict string `json:"verdict"`
	} `json:"spec_verdicts"`
	SpecVerdictsOmitted int `json:"spec_verdicts_omitted"`
	Integrity           struct {
		Unresolved []struct {
			Detector string `json:"check"`
		} `json:"unresolved"`
	} `json:"integrity"`
	IntegrityOmitted int `json:"integrity_omitted"`

	// A conflict_check's file and the conflicts it leaves there.
	File string `json:"file"`
	Rows []struct {
		Kind string `json:"kind"`
		Unit string `json:"unit"`
		Key  string `json:"key"`
	} `json:"rows"`

	// A spec_event's reason, rule and execution.
	Reason    string `json:"reason"`
	RuleID    string `json:"rule_id"`
	LandedSeq int64  `json:"landed_seq"`
}

// strictClaim is what the fold reads of a claim: never its quote's digest.
type strictClaim struct {
	Strict  bool   `json:"strict"`
	Verdict string `json:"verdict"`
}

// RecordEvent decodes one records.ndjson line. Every record with a type and
// a seq is an event, and each type's keys are read for that type alone; a
// record no rule has a use for is passed by. Only an execution's landed list
// is a write: a declaration says what was asked, and the call may have been
// denied or have failed.
func RecordEvent(line []byte) (ev Event, ok bool, err error) {
	var h recordHead
	if err := json.Unmarshal(line, &h); err != nil {
		return Event{}, false, fmt.Errorf("session: record line: %w", err)
	}
	if h.Type == "" || h.Seq == nil {
		return Event{}, false, fmt.Errorf("%w: record without type or seq", errUnplaced)
	}
	ev = Event{Seq: *h.Seq, Type: h.Type}
	switch h.Type {
	case store.TypePrompt:
		ev.Intent = true
		if h.PromptID != nil {
			ev.PromptID = *h.PromptID
		}
	case store.TypeExecution:
		h.landed(&ev)
	case store.TypeSession:
		h.session(&ev)
	case store.TypeDirective:
		ev.Directives = h.directives()
	case store.TypeVerify:
		if h.Point != nil && *h.Point == stopPoint {
			h.checkpoint(&ev)
		}
	case store.TypeConflictCheck:
		ev.ConflictFile = h.File
		for _, r := range h.Rows {
			ev.Obligations = append(ev.Obligations, ObligationRef{ID: conflictsOf(h.File) + r.Key, Kind: r.Kind, Unit: r.Unit, State: owedUnmet})
		}
	case store.TypeSpecEvent:
		switch {
		case h.Reason == store.SpecEventRuleHit && h.LandedSeq > 0:
			ev.RuleID, ev.RuleState = h.RuleID, owedUnmet
		case h.Reason == store.SpecEventCodeChecked:
			ev.RuleID, ev.RuleState = h.RuleID, owedMet
		}
	}
	return ev, true, nil
}

// landed places an execution's landed writes, each through inProject: a path
// in the project joins Wrote, and one outside it is dropped and sets
// WroteOutside. A deletion is a write as a creation is.
func (h *recordHead) landed(ev *Event) {
	for _, w := range h.Landed {
		rel, ok := inProject(w.Path, h.Project, h.CWD)
		if !ok {
			ev.WroteOutside = true
			continue
		}
		ev.Wrote = append(ev.Wrote, rel)
	}
	ev.WroteWithheld = h.LandedComplete != nil && !*h.LandedComplete
}

// session reads a session record: compact and resume are boundaries, and
// compact alone begins an epoch.
func (h *recordHead) session(ev *Event) {
	if h.Source != nil {
		ev.Compacted = *h.Source == events.Compact
		ev.Boundary = ev.Compacted || *h.Source == events.Resume
	}
	if h.Continues != nil {
		ev.Continues = *h.Continues
	}
}

func (h *recordHead) directives() []DirectiveOp {
	ops := make([]DirectiveOp, 0, len(h.Items))
	for _, it := range h.Items {
		op := DirectiveOp{Op: it.Op, Replaces: it.ReplacesFactIDs, Ref: DirectiveRef{
			FactID: it.FactID, Kind: it.Kind, Polarity: it.Polarity, SaidDigest: it.SaidDigest, SaidBytes: it.SaidBytes,
			ScopePaths: it.ScopePaths, ScopePathDigests: it.ScopePathDigests, Programs: it.Programs}}
		if it.ScopePathsWithheld != nil {
			op.Ref.ScopePathsWithheld = *it.ScopePathsWithheld
		}
		ops = append(ops, op)
	}
	return ops
}

// checkpoint reads a Stop's verify record. One with no record_green is the
// bare checkpoint: the Stop happened and left no verdict.
func (h *recordHead) checkpoint(ev *Event) {
	ev.Checkpoint = true
	if h.RecordGreen == nil {
		return
	}
	ev.Verdict = true
	ev.DoneFlagged = slices.ContainsFunc(h.Claims, unsupportedStrict)
	ev.Obligations = h.checkpointRows()
	ev.ObligationsOmitted = h.GatesOmitted + h.SpecVerdictsOmitted + h.IntegrityOmitted
}

// checkpointRows are the rows a Stop's snapshot leaves owed or settled. A
// gate that is not green is unmet only where it is required, and unknown is
// kept as unknown; so is a rule whose window was too small to judge.
func (h *recordHead) checkpointRows() []ObligationRef {
	var rows []ObligationRef
	for _, g := range h.Gates {
		state := owedOpen
		switch {
		case g.State == stateGreen:
			state = owedMet
		case g.State == stateUnknown:
			state = owedUnknown
		case g.Required:
			state = owedUnmet
		}
		rows = append(rows, ObligationRef{ID: "gate:" + g.Gate, Kind: g.Kind, State: state})
	}
	for _, v := range h.SpecVerdicts {
		state := owedUnknown
		switch v.Verdict {
		case ruleViolation:
			state = owedUnmet
		case ruleClear:
			state = owedMet
		}
		rows = append(rows, ObligationRef{ID: ruleOwed(v.ID), Kind: kindSpecRule, State: state})
	}
	for _, u := range h.Integrity.Unresolved {
		rows = append(rows, ObligationRef{ID: "integrity:" + u.Detector, Kind: kindIntegrity, State: owedUnmet})
	}
	return rows
}

// unsupportedStrict reports whether c is a strict claim the record does not
// back, as recap.ClaimUnbacked reads it: its verdict is a gate state other
// than green. A claim no gate speaks to contradicts nothing.
func unsupportedStrict(c strictClaim) bool {
	return c.Strict && c.Verdict != "" && c.Verdict != stateGreen && c.Verdict != noGateKnown
}

// snapshot makes a Stop's rows the frontier's obligations, beside those
// already standing that a verify record does not speak to: every conflict, and
// each rule the Stop does not name, as a guardrail's, which only a clean read
// settles (ruleSeen). It moves the Stop from StopsWithoutVerdict to Verdicts.
// Both lists it cuts are new, so a Frontier copied before the Step keeps its
// own.
func snapshot(f *Frontier, ev Event) {
	var rows []ObligationRef
	for _, o := range f.Obligations {
		named := slices.ContainsFunc(ev.Obligations, func(q ObligationRef) bool { return q.ID == o.ID })
		if strings.HasPrefix(o.ID, conflictPrefix) || strings.HasPrefix(o.ID, "rule:guardrail-") && !named {
			rows = append(rows, o)
		}
	}
	f.Obligations = owe(rows, ev.Obligations)
	f.ObligationsAt, f.ObligationsOmitted = ev.Seq, ev.ObligationsOmitted
	unmet := 0
	for _, o := range f.Obligations {
		if o.State == owedUnmet {
			unmet++
		}
	}
	f.StopsWithoutVerdict = slices.DeleteFunc(slices.Clone(f.StopsWithoutVerdict), func(seq int64) bool { return seq == ev.Seq })
	f.Verdicts = append(f.Verdicts, VerdictRef{Seq: ev.Seq, DoneFlagged: ev.DoneFlagged, Unmet: unmet})
}

// conflicts replaces the conflicts of one file by the ones its last check
// found, none included.
func conflicts(f *Frontier, ev Event) {
	var rows []ObligationRef
	for _, o := range f.Obligations {
		if !strings.HasPrefix(o.ID, conflictsOf(ev.ConflictFile)) {
			rows = append(rows, o)
		}
	}
	f.Obligations, f.ObligationsAt = owe(rows, ev.Obligations), ev.Seq
}

// ruleSeen applies what a hook saw of one spec rule: a hit owes its row, new
// or not, and a clean read settles a row that is there and makes none.
func ruleSeen(f *Frontier, ev Event) {
	rows, id := slices.Clone(f.Obligations), ruleOwed(ev.RuleID)
	i := slices.IndexFunc(rows, func(o ObligationRef) bool { return o.ID == id })
	switch {
	case i >= 0:
		rows[i].State = ev.RuleState
	case ev.RuleState == owedUnmet:
		rows = append(rows, ObligationRef{ID: id, Kind: kindSpecRule, State: owedUnmet})
	}
	f.Obligations, f.ObligationsAt = rows, ev.Seq
}

// owe adds more to rows, one per id, since canon orders the rows by id. Two
// of one id, as one gate has in two project roots, keep the state that owes
// more, so neither order hides a failure. rows is the caller's own list.
func owe(rows, more []ObligationRef) []ObligationRef {
	order := []string{owedMet, owedOpen, owedUnknown, owedUnmet}
	for _, o := range more {
		i := slices.IndexFunc(rows, func(q ObligationRef) bool { return q.ID == o.ID })
		if i < 0 {
			rows = append(rows, o)
		} else if slices.Index(order, o.State) > slices.Index(order, rows[i].State) {
			rows[i] = o
		}
	}
	return rows
}

// direct applies a directive record's items in order: each first marks the
// directives it replaces, dropped where the person revoked them and
// superseded where another takes their place, then an added one stands open
// from this record. The list is cloned first, so a copy taken before keeps
// its own.
func direct(f *Frontier, ev Event) {
	if len(ev.Directives) == 0 {
		return
	}
	ds := slices.Clone(f.Directives)
	for _, d := range ev.Directives {
		status := ReqSuperseded
		if d.Op == opRevoke || d.Ref.Kind == opRevoke {
			status = ReqDropped
		} else if d.Op != opAdd {
			continue
		}
		for i := range ds {
			if slices.Contains(d.Replaces, ds[i].FactID) {
				ds[i].Status = status
			}
		}
		if d.Op != opAdd || d.Ref.FactID == "" {
			continue
		}
		r := d.Ref
		r.Status, r.StatedAt = ReqOpen, ev.Seq
		if i := slices.IndexFunc(ds, func(q DirectiveRef) bool { return q.FactID == r.FactID }); i >= 0 {
			ds[i] = r
		} else {
			ds = append(ds, r)
		}
	}
	f.Directives = ds
}
