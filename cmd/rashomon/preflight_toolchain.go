package main

import (
	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const preflightToolchainKey = "preflight:toolchain"

// toolchainStandsFirst reports whether a project has a runtime pin
// disagreement, legacy floor, or legacy v1 dialect that warrants speaking on
// a generic first request even when no spec rule or test gate is known yet.
func toolchainStandsFirst(projKey, cwd string) bool {
	root := projKey
	if root == "" {
		root = baseline.Key(cwd)
	}
	return root != "" && lang.ToolchainPreflightNote(toolchain.Open(root)) != ""
}

// withToolchainNote is found with the prompt's toolchain note added, where it
// has one (preflightToolchainFinding) and the repository graph has no brief
// for the prompt (graphNote). Beside a brief the note would take the brief's
// place as the prompt's one note, as a listed gate would, so it waits for a
// prompt with none: it is given once a session, and nothing is read of the
// toolchain while it waits.
func withToolchainNote(found []steer.Finding, graphNote bool, st *store.Store, projKey, cwd string, lines [][]byte, afterSeq int64) []steer.Finding {
	if graphNote {
		return found
	}
	if tf, ok := preflightToolchainFinding(st, projKey, cwd, lines, afterSeq); ok {
		found = append(found, tf)
	}
	return found
}

// preflightToolchainFinding emits a compact once-per-session runtime constraint
// note ONLY when a project has pin disagreements, legacy/strict floors, or
// legacy v1 lockfile dialects. Modern projects return false with zero output.
// Uses prefix "preflight:" so it never consumes the 3 mid-turn redirects.
func preflightToolchainFinding(st *store.Store, projKey, cwd string, lines [][]byte, afterSeq int64) (steer.Finding, bool) {
	if (projKey == "" && cwd == "") || alreadyGiven(lines, preflightToolchainKey) {
		return steer.Finding{}, false
	}
	root := projKey
	if root == "" {
		root = baseline.Key(cwd)
	}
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
