package main

import (
	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/toolchain"
)

const preflightToolchainKey = "preflight:toolchain"

// preflightToolchainFinding emits a compact once-per-session runtime constraint
// note ONLY when a project has pin disagreements, legacy/strict floors, or
// legacy v1 lockfile dialects. Modern projects return false with zero output.
// Uses prefix "preflight:" so it never consumes the 3 mid-turn redirects.
func preflightToolchainFinding(st *store.Store, cwd string, lines [][]byte, afterSeq int64) (steer.Finding, bool) {
	if cwd == "" || alreadyGiven(lines, preflightToolchainKey) {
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
	san, ok := render.SanitizeClause(clauseSafeNames(note))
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
