package steer

import "github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"

// The one intervention policy (contract C4): every regime that can act on a
// call (the shield, a spec rule, a conflict, a guardrail, verify's checks, a
// learned hint) states what it found as a Violation, and DecideIntervention
// alone says what the hook does with it at a stage, over the channels the
// client carries there. steer is the home: verify (T3), hook (T5) and the
// command (T6) import it, and it imports none of them.

// Severity is how much a violation weighs.
type Severity uint8

const (
	// SevAdvisory is a heuristic or operational hint; it never holds a Stop.
	SevAdvisory Severity = iota + 1
	// SevObligation is a deterministic invariant: it holds the Stop, turn
	// after turn, until it is resolved.
	SevObligation
	// SevHardControl is a destructive command or a trusted hard-control rule:
	// it refuses the call at PreToolUse.
	SevHardControl
)

// Certainty is how a violation was found.
type Certainty uint8

const (
	CertHeuristic Certainty = iota + 1
	// CertDeterministic is proof: an AST, a diff, a whole file, a gate's
	// exit, a trusted rule's match.
	CertDeterministic
)

// HookStage is the hook event a decision is made at.
type HookStage uint8

const (
	StagePrompt   HookStage = iota + 1 // UserPromptSubmit
	StagePreTool                       // PreToolUse
	StagePostTool                      // PostToolUse / PostToolUseFailure
	StageStop                          // Stop / SubagentStop
)

// ChannelCap is the set of channels the client carries at a call.
type ChannelCap uint8

const (
	// CapDeny is a PreDecision{Ask: false}: permissionDecision "deny", read by
	// the main agent, a subagent and claude -p alike (Ruling 2B), so no
	// mirror probe gates it (MarshalFor).
	CapDeny ChannelCap = 1 << iota
	// CapContext is Output.AdditionalContext mid-turn (ContextAllowed).
	CapContext
	// CapUserMirror is Output.SystemMessage where the mirror is verified.
	CapUserMirror
	// CapStopHold is a Stop's StopContinue (ContinueAllowed).
	CapStopHold
)

// InterventionAction is what DecideIntervention tells the hook to do.
type InterventionAction uint8

const (
	ActionSuppress InterventionAction = iota
	// ActionPreToolDeny: Output{Decision: &PreDecision{Ask: false}} after a
	// durable store.NewRuleHit(..., 0, nowMS) and a Flush.
	ActionPreToolDeny
	// ActionMidTurnSteerRecord: a durable row (rule_hit at the call's seq, a
	// conflict check) and a budgeted AdditionalContext where it prints.
	ActionMidTurnSteerRecord
	// ActionStopContinue: the Stop's StopContinue, cross-turn until resolved.
	ActionStopContinue
	// ActionAdvisoryNudge: a budgeted LevelNudge that never holds a Stop.
	ActionAdvisoryNudge
	// ActionUserFlag: an untrusted spec's pattern.Integrity flag to the user.
	ActionUserFlag
)

// Violation is one regime's finding as the policy reads it. It holds no
// text: RuleID is a slot.RuleID ("shield-<kind>", "guardrail-<kind>",
// "directive-<12hex>" or a spec rule's id, never a colon).
type Violation struct {
	RuleID    string
	Source    string // "shield" | "spec" | "conflict" | "guardrail" | "verify" | "learn" | "directive"
	Severity  Severity
	Certainty Certainty
	// Trusted is true for a builtin, an HMAC-trusted spec or team pack, a
	// managed spec, a session directive, and a shield the person turned on.
	Trusted bool
	AgentID string // non-empty on a subagent's call
	FactID  string // the C1 fact the violation rests on, "" where none
}

// The sources of a Violation; a spec rule's is SourceSpec (source.go).
const (
	SourceShield    = "shield"
	SourceConflict  = "conflict"
	SourceGuardrail = "guardrail"
	SourceVerify    = "verify"
	SourceLearn     = "learn"
	// SourceDirective is the person's prompt prose, read by a heuristic.
	// DecideIntervention holds it to an advisory whatever its caller claims.
	SourceDirective = "directive"
)

// ValidRuleID reports whether id may name a violation: slot.RuleID's
// charset, so it renders in a slot and no colon ever splits a key built on it.
func ValidRuleID(id string) bool { return slot.RuleID(id).Validate() == nil }

// DecideIntervention is the policy's one table (C4 1.1): what v does at stage
// over the channels in cap. The first row that fits decides, so a hint from an
// untrusted source is a hint. A violation whose id is not a valid rule id is
// suppressed, as one that fits no row and an unknown stage are. A directive's
// is read as the first row whatever severity and certainty it states: what a
// prompt's prose means is a guess, and a guess never refuses a call or holds a
// Stop.
//
//	(Advisory or Heuristic, any trust):    PostTool nudge where context prints; else none
//	(any, Deterministic, untrusted):       PostTool user flag where the mirror is; else none
//	(HardControl, Deterministic, trusted): PreTool deny; PostTool steer+record; Stop continue
//	(Obligation,  Deterministic, trusted): PreTool none; PostTool steer+record; Stop continue
//
// A steer+record keeps its row whatever the channel: the record is what the
// Stop reads, and MarshalFor shadows the note where the client cannot carry it.
func DecideIntervention(v Violation, stage HookStage, cap ChannelCap) InterventionAction {
	if !ValidRuleID(v.RuleID) {
		return ActionSuppress
	}
	if v.Source == SourceDirective {
		v.Certainty = CertHeuristic
		v.Severity = SevAdvisory
	}
	switch {
	case v.Severity == SevAdvisory || v.Certainty == CertHeuristic:
		return onPostTool(stage, cap, CapContext, ActionAdvisoryNudge)
	case v.Certainty != CertDeterministic || v.Severity != SevHardControl && v.Severity != SevObligation:
		return ActionSuppress // no row: a severity or certainty nobody set
	case !v.Trusted:
		return onPostTool(stage, cap, CapUserMirror, ActionUserFlag)
	}
	switch {
	case stage == StagePreTool && v.Severity == SevHardControl && cap&CapDeny != 0:
		return ActionPreToolDeny
	case stage == StagePostTool:
		return ActionMidTurnSteerRecord
	case stage == StageStop && cap&CapStopHold != 0:
		return ActionStopContinue
	}
	return ActionSuppress
}

// onPostTool is act at PostToolUse where cap holds need, and nothing at any
// other stage or without the channel.
func onPostTool(stage HookStage, cap, need ChannelCap, act InterventionAction) InterventionAction {
	if stage == StagePostTool && cap&need != 0 {
		return act
	}
	return ActionSuppress
}

// DenyAllowed reports whether a PreDecision{Ask: false} prints on event:
// wherever the row allows a decision, PreToolUse alone, for any client, the
// zero one included (Ruling 2B: decoupled from mirrorVerifiedOn and the
// subagent shut). MarshalFor prints a deny on the same rows.
func DenyAllowed(event string, _ Client) bool { return outputKeys()[event].decision }

// CapsFor is the channels c carries on event: a deny wherever DenyAllowed
// says one prints, the context and the Stop's continue where their rows are
// verified for c, and the user mirror where the surface's in-band mirror is
// verified.
func CapsFor(event string, c Client) ChannelCap {
	var cap ChannelCap
	if DenyAllowed(event, c) {
		cap |= CapDeny
	}
	if ContextAllowed(event, c) {
		cap |= CapContext
	}
	if c.MirrorInBand {
		cap |= CapUserMirror
	}
	if ContinueAllowed(event, c) {
		cap |= CapStopHold
	}
	return cap
}
