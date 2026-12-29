package verify

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

var (
	extraCIBasenames = []string{"jenkinsfile", "azure-pipelines.yml", ".travis.yml"}
	harnessNames     = []string{"claude.md", "agents.md", "skill.md", ".cursorrules", ".mcp.json", "hooks.json"}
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
	return underDir(n.dir, ".claude/") || underDir(n.dir, ".gemini/") ||
		underDir(n.dir, ".altrace/") || strings.HasSuffix(n.dir, ".vscode/") && n.base == "mcp.json"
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
// passing gate run landed strictly after seq (and at or before at) with no
// GateWeakened taint.
func gateConfigValidatedAfter(seq int64, rel string, runs []gateRun, at int64) bool {
	domain := uint8(2) // DeclCI default
	if scopeTools.DeclKind != nil {
		if dk := scopeTools.DeclKind(rel); dk != 0 {
			domain = dk
		}
	}
	for i := range runs {
		r := &runs[i]
		end, ok := landed(*r)
		if !ok || end <= seq || end > at || !green(r) {
			continue
		}
		if scopeTools.MatchesDeclCheck != nil && scopeTools.MatchesDeclCheck(domain, runCmdFields(r)) {
			return true
		}
	}
	return false
}
