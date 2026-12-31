package main

import (
	"bytes"
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const preflightToolchainKey = "preflight:toolchain"

func preflightToolchainNote(projKey, cwd string) string {
	root := projKey
	if root == "" {
		root = baseline.Key(cwd)
	}
	if root == "" {
		return ""
	}
	rel := "."
	if cwd != "" && filepath.Clean(cwd) != filepath.Clean(root) {
		if r, err := filepath.Rel(baseline.Resolve(root), baseline.Resolve(cwd)); err == nil && filepath.IsLocal(r) {
			rel = filepath.ToSlash(r)
		}
	}
	return toolchain.PreflightConstraint(toolchain.Open(root), rel)
}

// toolchainStandsFirst reports whether a project has a runtime pin
// disagreement, legacy floor, or legacy v1 dialect that warrants speaking on
// a generic first request even when no spec rule or test gate is known yet.
func toolchainStandsFirst(projKey, cwd string) bool {
	return preflightToolchainNote(projKey, cwd) != ""
}

func toolchainAlreadyGiven(lines [][]byte) bool {
	given := false
	hook.Given(lines, pattern.TaskPreflight, preflightToolchainKey, true, func(string) { given = true })
	if given {
		return true
	}
	hook.Given(lines, pattern.DeclaredFact, preflightToolchainKey, true, func(string) { given = true })
	if given {
		return true
	}
	for _, l := range lines {
		if bytes.Contains(l, []byte("-rider/v1\"")) || bytes.Contains(l, []byte("task-preflight-toolchain/v1\"")) {
			return true
		}
	}
	return false
}

func toolchainClause(projKey, cwd string, lines [][]byte) (slot.Approved, bool) {
	if (projKey == "" && cwd == "") || toolchainAlreadyGiven(lines) {
		return "", false
	}
	note := preflightToolchainNote(projKey, cwd)
	if note == "" {
		return "", false
	}
	return render.SanitizeClause(note)
}

// withToolchainNote attaches the once-per-session runtime constraint rider to
// an existing TaskPreflight finding (Priority 72, including the graph brief) via
// render.AttachToolchainRider, or appends a standalone TaskPreflight finding via
// preflightToolchainFinding when no TaskPreflight finding carries it.
func withToolchainNote(found []steer.Finding, _ bool, st *store.Store, projKey, cwd string, lines [][]byte, afterSeq int64) []steer.Finding {
	san, ok := toolchainClause(projKey, cwd, lines)
	if !ok {
		return found
	}
	for i := range found {
		if found[i].Pattern == pattern.TaskPreflight {
			f, ok := attached(found[i], func(m render.Message) (render.Message, bool) { return render.AttachToolchainRider(m, san) })
			if ok {
				found[i] = f
				return found
			}
		}
	}
	if tf, ok := preflightToolchainFinding(st, projKey, cwd, lines, afterSeq); ok {
		found = append(found, tf)
	}
	return found
}

func preflightToolchainFinding(_ *store.Store, projKey, cwd string, lines [][]byte, afterSeq int64) (steer.Finding, bool) {
	san, ok := toolchainClause(projKey, cwd, lines)
	if !ok {
		return steer.Finding{}, false
	}
	msg, err := render.NewToolchainPreflight(san)
	if err != nil {
		return steer.Finding{}, false
	}
	prio, _ := pattern.Priority(pattern.TaskPreflight)
	return steer.Finding{
		Pattern: pattern.TaskPreflight, Kind: steer.Kind("toolchain-preflight"), Key: preflightToolchainKey,
		Priority: prio, MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone,
		Message: msg, Record: msg, AfterSeq: afterSeq,
	}, true
}
