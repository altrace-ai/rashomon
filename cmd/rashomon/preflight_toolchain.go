package main

import (
	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/toolchain"
)

const preflightToolchainKey = "guardrail:toolchain-preflight"

// preflightToolchainFinding emits a compact once-per-session runtime constraint
// note ONLY when a project has pin disagreements, legacy/strict floors, or
// legacy v1 lockfile dialects. Modern projects return false with zero output.
func preflightToolchainFinding(st *store.Store, cwd string, lines [][]byte, afterSeq int64) (steer.Finding, bool) {
	if cwd == "" {
		return steer.Finding{}, false
	}
	if alreadyGiven(lines, preflightToolchainKey) {
		return steer.Finding{}, false
	}
	root := baseline.Key(cwd)
	if root == "" {
		return steer.Finding{}, false
	}
	note := lang.ToolchainPreflightNote(toolchain.Open(root))
	if note == "" {
		return steer.Finding{}, false
	}
	const rule = "toolchain-preflight"
	san, ok := render.SanitizeClause(note)
	if !ok {
		return steer.Finding{}, false
	}
	msg, err := render.New(pattern.DeclaredFact, render.GuardrailBinding{Rule: slot.RuleID(rule), Clause: san})
	if err != nil {
		return steer.Finding{}, false
	}
	prio, _ := pattern.Priority(pattern.DeclaredFact)
	return steer.Finding{
		Pattern: pattern.DeclaredFact, Kind: steer.Kind(rule), Key: preflightToolchainKey,
		Priority: prio, MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone,
		Message: msg, Record: msg, AfterSeq: afterSeq,
	}, true
}

// isGuardrailSessionCapped reports whether the session already spent its 3 redirects.
func isGuardrailSessionCapped(lines [][]byte) bool {
	return guardrailCount(lines) >= guardrailMaxSess
}

// ensure unused import stays harmless
var _ = hook.SteerReadBudget
