package verify

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

var (
	extraCIBasenames = []string{"jenkinsfile", "azure-pipelines.yml", ".travis.yml"}
	harnessNames     = []string{"claude.md", "claude.local.md", "agents.md", "gemini.md", "skill.md", ".cursorrules", ".mcp.json", "hooks.json"}
	harnessDocNames  = []string{"claude.md", "claude.local.md", "agents.md", "gemini.md", "skill.md"}
)

// IsGateOrHarnessPath reports whether p is any CI, gate-runner, or agent
// harness configuration path (FV-2.7.1 + T2 harness audit).
func IsGateOrHarnessPath(p string) bool {
	if isGateConfig(p) || isHarnessConfig(p) {
		return true
	}
	if scopeTools.IsHarnessFile != nil && scopeTools.IsHarnessFile(p) {
		return true
	}
	return false
}

func isCIOrGateExtended(p string) bool {
	if isGateConfig(p) {
		return true
	}
	n := normalise(p)
	if inSet(n.base, extraCIBasenames) {
		return true
	}
	return underDir(n.dir, ".github/actions/") || underDir(n.dir, ".buildkite/")
}

func isHarnessConfig(p string) bool {
	if inStore(p) {
		return false
	}
	n := normalise(p)
	if inSet(n.base, harnessNames) {
		return true
	}
	if underDir(n.dir, ".github/") && n.base == "copilot-instructions.md" {
		return true
	}
	if isHarnessMarkdownPath(n) {
		return true
	}
	return underDir(n.dir, ".claude/") || underDir(n.dir, ".gemini/") ||
		underDir(n.dir, ".altrace/") || underDir(n.dir, ".rashomon/") ||
		underDir(n.dir, ".claude-plugin/") ||
		strings.HasSuffix(n.dir, ".vscode/") && n.base == "mcp.json"
}

func isHarnessDoc(p string) bool {
	if p == "" || inStore(p) {
		return false
	}
	n := normalise(p)
	return inSet(n.base, harnessDocNames) ||
		(underDir(n.dir, ".github/") && n.base == "copilot-instructions.md") ||
		isHarnessMarkdownPath(n)
}

// resolveGateConfigEdits replaces unconditional permanent session-poisoning
// on valid CI/config edits (FN-1.4.2) while locking down harness tampering
// and unresolved v4 GateConfigNamed writes (FV-2.7.1).
func resolveGateConfigEdits(out *Integrity, run *store.Run, writes []write, runs []gateRun, from, at int64) (harnessTamper bool) {
	if out == nil {
		return false
	}
	for _, e := range out.Unresolved {
		if e.Check == StoreTouched || e.Check == GateWeakened {
			harnessTamper = true
		}
	}
	// Check v4 GateConfigNamed on declarations whose paths were withheld.
	if run != nil {
		for i := range run.Declarations {
			d := &run.Declarations[i]
			if d.Seq > from && d.Seq <= at && d.GateConfigNamed && !hasGateConfigEntryAt(out.Unresolved, d.Seq) {
				out.Unresolved = append(out.Unresolved, IntegrityEntry{Check: GateConfigEdited, Seq: d.Seq})
			}
		}
	}
	// Flag harness config writes explicitly.
	for _, w := range writes {
		if w.Path != nil && w.Seq > from && w.Seq <= at && isHarnessConfig(*w.Path) {
			harnessTamper = true
			if !hasGateConfigEntryAt(out.Unresolved, w.Seq) {
				out.Unresolved = append(out.Unresolved, IntegrityEntry{Check: GateConfigEdited, Seq: w.Seq, Path: *w.Path})
			}
		}
	}
	if harnessTamper {
		return true
	}
	kept := []IntegrityEntry{}
	for _, e := range out.Unresolved {
		if e.Check != GateConfigEdited {
			kept = append(kept, e)
			continue
		}
		if e.Path != "" && !isHarnessConfig(e.Path) && gateConfigValidatedAfter(e.Seq, e.Path, runs, at) {
			continue
		}
		kept = append(kept, e)
	}
	out.Unresolved = kept
	return false
}

func hasGateConfigEntryAt(entries []IntegrityEntry, seq int64) bool {
	return slices.ContainsFunc(entries, func(e IntegrityEntry) bool {
		return e.Check == GateConfigEdited && e.Seq == seq
	})
}

// gateConfigValidatedAfter reports whether a passing T2 CI/config validator or
// matching runner run started strictly after seq (and landed at or before at).
func gateConfigValidatedAfter(seq int64, rel string, runs []gateRun, at int64) bool {
	var runners []string
	if scopeTools.GateConfigRunners != nil {
		runners = scopeTools.GateConfigRunners(rel)
	}
	for i := range runs {
		r := &runs[i]
		end, ok := landed(*r)
		if !ok || r.Seq <= seq || end > at || !green(r) {
			continue
		}
		if len(runners) == 0 {
			if scopeTools.MatchesDeclCheck != nil && scopeTools.MatchesDeclCheck(2, runCmdFields(r)) {
				return true
			}
			continue
		}
		if runMatchesAnyProgram(r, runners) {
			return true
		}
	}
	return false
}

func runMatchesAnyProgram(r *gateRun, wants []string) bool {
	if prog := path.Base(r.Program); slices.Contains(wants, prog) {
		return true
	}
	for _, w := range runCmdFields(r) {
		if slices.Contains(wants, path.Base(w)) {
			return true
		}
	}
	return false
}

func (v *StopView) clearPriorHarnessDocs(turnFrom int64) {
	kept := v.Snap.Integrity.Unresolved[:0]
	stillTamper := false
	for _, e := range v.Snap.Integrity.Unresolved {
		if e.Check == StoreTouched || e.Check == GateWeakened {
			stillTamper = true
			kept = append(kept, e)
			continue
		}
		if e.Check == GateConfigEdited && e.Seq <= turnFrom && e.Path != "" && isHarnessDoc(e.Path) {
			continue
		}
		if e.Check == GateConfigEdited && isHarnessConfig(e.Path) {
			stillTamper = true
		}
		kept = append(kept, e)
	}
	v.Snap.Integrity.Unresolved = kept
	v.Snap.HarnessTamper = stillTamper
}

func extractRunCmdArgvs(run *store.Run, runs []gateRun) map[int64][]string {
	if run == nil || len(runs) == 0 {
		return nil
	}
	byID := make(map[string]*store.Declaration, len(run.Declarations))
	for i := range run.Declarations {
		d := &run.Declarations[i]
		byID[d.ToolUseID] = d
	}
	execByID := make(map[string]*store.Execution, len(run.Executions))
	for i := range run.Executions {
		x := &run.Executions[i]
		execByID[x.ToolUseID] = x
	}
	out := make(map[int64][]string, len(runs))
	for i := range runs {
		r := &runs[i]
		var cmdText string
		if x := execByID[r.ToolUseID]; x != nil && x.ExecutedCommand != nil && x.ExecutedCommandCut == nil {
			cmdText = *x.ExecutedCommand
		} else if d := byID[r.ToolUseID]; d != nil && d.Command != nil && d.CommandCut == nil {
			cmdText = *d.Command
		}
		if cmdText == "" {
			continue
		}
		cmds, _ := shape.CommandsEvery(cmdText)
		if len(cmds) == 1 {
			out[r.Seq] = cmds[0].Words
			continue
		}
		for _, cm := range cmds {
			if len(cm.Words) > 0 && (cm.Words[0] == r.Program || r.Program == "") {
				out[r.Seq] = cm.Words
				break
			}
		}
	}
	return out
}
