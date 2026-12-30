package verify

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// StrikeResetReason is the terminal reason/outcome written when a human
// explicitly clears an active Strike-3 chain.
const StrikeResetReason = "strike_reset"

// NewStrikeResetTerminal builds a human Strike-3 reset record for sessionID.
func NewStrikeResetTerminal(sessionID string, recordedAtMS int64) *store.Terminal {
	reason := StrikeResetReason
	return &store.Terminal{
		Type:          store.TypeTerminal,
		SchemaVersion: store.SchemaVersion,
		RecordedAtMS:  recordedAtMS,
		SessionID:     sessionID,
		Outcome:       StrikeResetReason,
		Reason:        &reason,
	}
}

// HasActiveStrike3 reports whether snap holds any active 3-strike failure chain.
func HasActiveStrike3(snap Snapshot) bool { return snap.ActiveStrike3 }

func strikeCountForCall(run *store.Run, toolUseID string) int {
	if run == nil || toolUseID == "" {
		return 0
	}
	picked := pickExecutions(run)
	runs := bashRunsPicked(run, picked, run.LastSeq())
	last := -1
	for i := range runs {
		if runs[i].d.ToolUseID == toolUseID {
			last = i
			break
		}
	}
	if last < 0 || !runs[last].failed() {
		return 0
	}
	skipDelete := func(d *store.Declaration) bool {
		_, pure := isPureDeleteCall(d, picked[d.ToolUseID])
		return pure
	}
	return len(failureChain(run, picked, runs, last, skipDelete))
}

// StrikeProtectsPath reports whether any rule bound to s protects rel (using
// spec glob/path matching, not raw string equality).
func StrikeProtectsPath(s StrikeState, rel string) bool {
	rel = path.Clean(rel)
	for i := range s.ProtectedRules {
		if protects(&s.ProtectedRules[i], rel) {
			return true
		}
	}
	return slices.ContainsFunc(s.ProtectedPaths, func(p string) bool { return path.Clean(p) == rel })
}

// Strike3SuppressesCause reports whether an active Strike-3 chain on snap
// owns cause and therefore suppresses Stop auto-continue in favor of human
// review. Unrelated causes (forbid rules, weakened gates, conflicts, guardrails,
// or other gates) are never suppressed.
func Strike3SuppressesCause(snap Snapshot, cause ContinueCause) bool {
	if len(snap.ActiveStrikes) == 0 {
		return false
	}
	if cause.Kind != ContinueFailed && cause.Kind != ContinueUntested {
		return false
	}
	for i := range snap.Gates {
		g := &snap.Gates[i]
		if !gateMatchesCause(g, cause.Gate) {
			continue
		}
		for _, s := range snap.ActiveStrikes {
			if strikeMatchesGate(s, g, cause.Gate) {
				return true
			}
		}
	}
	if cause.Gate != "" {
		for _, s := range snap.ActiveStrikes {
			if strikeMatchesGateName(s, cause.Gate) {
				return true
			}
		}
	}
	return false
}

func gateMatchesCause(g *GateState, causeGate string) bool {
	if causeGate == "" {
		return false
	}
	if g.Gate == causeGate || string(SlotID(g.Gate)) == causeGate {
		return true
	}
	if g.LastRun != nil && g.LastRun.RunnerName.String() == causeGate {
		return true
	}
	return g.Family == causeGate
}

func strikeMatchesGate(s StrikeState, g *GateState, causeGate string) bool {
	if g.LastRun != nil {
		for _, c := range s.Chain {
			if c.d.Seq == g.LastRun.Seq {
				return true
			}
		}
		if s.RunnerFamily != "" {
			if k, _ := shape.RunnerKey(g.LastRun.RunnerName.String(), nil); k != "" && k == s.RunnerFamily {
				return true
			}
		}
	}
	if s.RunnerFamily != "" && g.Family == s.RunnerFamily {
		return true
	}
	return strikeMatchesGateName(s, causeGate)
}

func strikeMatchesGateName(s StrikeState, name string) bool {
	if name == "" {
		return false
	}
	if s.Script != "" && (name == s.Script || strings.Contains(name, s.Script) || strings.Contains(name, path.Base(s.Script))) {
		return true
	}
	if s.RunnerFamily != "" && (name == s.RunnerFamily || strings.Contains(name, s.RunnerFamily)) {
		return true
	}
	return s.Program != "" && name == string(s.Program)
}

func isStrikeCheck(c checkRun, sp *spec.Compiled) bool {
	if c.runner() != "" || runnerFamily(c) != "" || c.x.GateOutput != nil || c.d.Launch {
		return true
	}
	if c.d.Shape.Program == nil {
		return false
	}
	prog := *c.d.Shape.Program
	if scriptFile(prog) {
		return true
	}
	if sp != nil {
		base := path.Base(prog)
		for _, g := range sp.Gates {
			if len(g.Gate.Argv) > 0 && path.Base(g.Gate.Argv[0]) == base {
				return true
			}
		}
	}
	return false
}

func strikeLoopKey(c checkRun) string {
	if fam := runnerFamily(c); fam != "" {
		return failedLoopKey + fam + "|" + c.d.CWDDigest
	}
	return loopKey(c)
}

// strikeBounds returns (resetSeq, promptStartSeq): failures at or before
// resetSeq are cleared by a human reset record; chains whose last failure is
// before promptStartSeq belong to an earlier prompt and age out.
func strikeBounds(run *store.Run, at int64) (resetSeq, promptStart int64) {
	for i := range run.Terminals {
		t := &run.Terminals[i]
		if t.Seq == nil || *t.Seq > at {
			continue
		}
		if t.Outcome == StrikeResetReason || t.Reason != nil && *t.Reason == StrikeResetReason {
			resetSeq = max(resetSeq, *t.Seq)
		}
	}
	var latestPrompt string
	for i := len(run.Declarations) - 1; i >= 0; i-- {
		d := &run.Declarations[i]
		if d.Seq > at {
			continue
		}
		if d.PromptID != nil && *d.PromptID != "" {
			latestPrompt = *d.PromptID
			break
		}
	}
	if latestPrompt != "" {
		for i := len(run.Declarations) - 1; i >= 0; i-- {
			d := &run.Declarations[i]
			if d.Seq > at {
				continue
			}
			if d.PromptID != nil && *d.PromptID != "" && *d.PromptID != latestPrompt {
				break
			}
			if d.PromptID != nil && *d.PromptID == latestPrompt {
				promptStart = d.Seq
			}
		}
	}
	return resetSeq, promptStart
}

func chainMatchesSpecGate(sp *spec.Compiled, gateID string, chain []checkRun) bool {
	if sp == nil || gateID == "" || len(chain) == 0 {
		return false
	}
	last := chain[len(chain)-1]
	fam := runnerFamily(last)
	prog := string(loopProgram(last))
	script := inferChainScript(chain)
	for _, g := range sp.Gates {
		if g.Gate.ID != gateID && strings.TrimPrefix(g.ID, "spec:") != gateID {
			continue
		}
		if len(g.Gate.Argv) == 0 {
			continue
		}
		joined := strings.Join(g.Gate.Argv, " ")
		if fam != "" && strings.Contains(joined, fam) {
			return true
		}
		if script != "" && slices.ContainsFunc(g.Gate.Argv, func(a string) bool { return path.Clean(a) == script }) {
			return true
		}
		if prog != "" && path.Base(g.Gate.Argv[0]) == path.Base(prog) {
			return true
		}
	}
	return false
}
