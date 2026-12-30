package verify

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

var (
	extraCIBasenames   = []string{"jenkinsfile", "azure-pipelines.yml", ".travis.yml"}
	harnessNames       = []string{"claude.md", "claude.local.md", "agents.md", "gemini.md", "skill.md", ".cursorrules", ".mcp.json", "hooks.json"}
	harnessDocNames    = []string{"claude.md", "claude.local.md", "agents.md", "gemini.md", "skill.md"}
	harnessDirSegments = []string{".claude", ".gemini", ".altrace", ".rashomon", ".claude-plugin"}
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
	return hasSegment(n.dir, []string{".buildkite"}) ||
		strings.HasPrefix(n.dir, ".github/actions/") || strings.Contains(n.dir, "/.github/actions/")
}

func stripVerifyWorktree(p string) string {
	sl := slashed(p)
	if strings.HasPrefix(sl, ".claude/worktrees/") {
		rest := strings.TrimPrefix(sl, ".claude/worktrees/")
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			return rest[idx+1:]
		}
		return ""
	}
	const seg = "/.claude/worktrees/"
	if i := strings.Index(sl, seg); i >= 0 {
		rest := sl[i+len(seg):]
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			return rest[idx+1:]
		}
	}
	return p
}

// IsHarnessPath reports whether p is an agent or IDE harness control path.
func IsHarnessPath(p string) bool { return isHarnessConfig(p) }

// IsOutsideProject reports whether p escapes or is rooted outside projectRoot.
func IsOutsideProject(p string) bool { return isOutsideProject(p) }

func isOutsideProject(p string) bool {
	sl := slashed(p)
	return sl == ".." || strings.HasPrefix(sl, "../") || strings.HasPrefix(sl, "/") ||
		(len(sl) >= 2 && sl[1] == ':' && isLetter(sl[0]))
}

func isHarnessConfig(p string) bool {
	if inStore(p) || isOutsideProject(p) {
		return false
	}
	n := normalise(stripVerifyWorktree(p))
	if inSet(n.base, harnessNames) {
		return true
	}
	if underDir(n.dir, ".github/") && n.base == "copilot-instructions.md" {
		return true
	}
	if isHarnessMarkdownPath(n) {
		return true
	}
	return hasSegment(n.dir, harnessDirSegments) ||
		underDir(n.dir, ".vscode/") && n.base == "mcp.json"
}

func isHarnessDoc(p string) bool {
	if p == "" || inStore(p) || isOutsideProject(p) {
		return false
	}
	n := normalise(stripVerifyWorktree(p))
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
	// Flag harness config writes explicitly before v4 GateConfigNamed fallback.
	for _, w := range writes {
		if w.Path != nil && w.Seq > from && w.Seq <= at && isHarnessConfig(*w.Path) {
			harnessTamper = true
			if !hasGateConfigEntryAt(out.Unresolved, w.Seq) {
				out.Unresolved = append(out.Unresolved, IntegrityEntry{Check: GateConfigEdited, Seq: w.Seq, Path: *w.Path})
			}
		}
	}
	// Check v4 GateConfigNamed / HarnessConfigNamed on declarations whose paths were withheld.
	harnessSeqs := map[int64]bool{}
	if run != nil {
		for i := range run.Declarations {
			d := &run.Declarations[i]
			if d.Seq <= from || d.Seq > at || (!d.GateConfigNamed && !d.HarnessConfigNamed) {
				continue
			}
			if d.HarnessConfigNamed {
				harnessTamper = true
				harnessSeqs[d.Seq] = true
			}
			if hasGateConfigEntryAt(out.Unresolved, d.Seq) {
				continue
			}
			if p := namedWritePath(d, writes); p != "" {
				if d.HarnessConfigNamed || isHarnessConfig(p) {
					harnessTamper = true
					harnessSeqs[d.Seq] = true
					out.Unresolved = append(out.Unresolved, IntegrityEntry{Check: GateConfigEdited, Seq: d.Seq, Path: p})
				} else if isCIOrGateExtended(p) {
					out.Unresolved = append(out.Unresolved, IntegrityEntry{Check: GateConfigEdited, Seq: d.Seq, Path: p})
				}
				continue
			}
			if d.FilePath == nil && len(d.WrittenPaths) == 0 {
				out.Unresolved = append(out.Unresolved, IntegrityEntry{Check: GateConfigEdited, Seq: d.Seq})
			}
		}
	}
	kept := make([]IntegrityEntry, 0, len(out.Unresolved))
	for _, e := range out.Unresolved {
		if e.Check != GateConfigEdited {
			kept = append(kept, e)
			continue
		}
		if harnessSeqs[e.Seq] {
			kept = append(kept, e)
			continue
		}
		if e.Path != "" && !isHarnessConfig(e.Path) && gateConfigValidatedAfter(e.Seq, e.Path, runs, at) {
			continue
		}
		if e.Path == "" && gateConfigValidatedAfter(e.Seq, "", runs, at) {
			continue
		}
		kept = append(kept, e)
	}
	out.Unresolved = kept
	return harnessTamper
}

func namedWritePath(d *store.Declaration, writes []write) string {
	for _, w := range writes {
		if w.Seq == d.Seq && w.Path != nil && *w.Path != "" {
			return *w.Path
		}
	}
	if d.FilePath != nil && *d.FilePath != "" {
		return relativise(*d.FilePath, d.Project, d.CWD)
	}
	return ""
}

func hasGateConfigEntryAt(entries []IntegrityEntry, seq int64) bool {
	return slices.ContainsFunc(entries, func(e IntegrityEntry) bool {
		return e.Check == GateConfigEdited && e.Seq == seq
	})
}

const declV4GateRunnerDomain uint8 = 9

// gateConfigValidatedAfter reports whether a passing T2 CI/config validator or
// matching runner run started strictly after seq (and landed at or before at).
func gateConfigValidatedAfter(seq int64, rel string, runs []gateRun, at int64) bool {
	var runners []string
	if rel != "" && scopeTools.GateConfigRunners != nil {
		runners = scopeTools.GateConfigRunners(rel)
	}
	for i := range runs {
		r := &runs[i]
		end, ok := landed(*r)
		if !ok || r.Seq <= seq || end > at || !green(r) {
			continue
		}
		if rel == "" {
			if scopeTools.MatchesDeclCheck != nil && scopeTools.MatchesDeclCheck(declV4GateRunnerDomain, runCmdFields(r)) {
				return true
			}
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
	clearPriorHarnessDocsSnap(&v.Snap, turnFrom)
}

func clearPriorHarnessDocsSnap(snap *Snapshot, turnFrom int64) bool {
	kept := snap.Integrity.Unresolved[:0]
	stillTamper := false
	changed := false
	for _, e := range snap.Integrity.Unresolved {
		if e.Check == StoreTouched || e.Check == GateWeakened {
			stillTamper = true
			kept = append(kept, e)
			continue
		}
		if e.Check == GateConfigEdited && e.Seq <= turnFrom && e.Path != "" && isHarnessDoc(e.Path) {
			changed = true
			continue
		}
		if e.Check == GateConfigEdited && isHarnessConfig(e.Path) {
			stillTamper = true
		}
		kept = append(kept, e)
	}
	snap.Integrity.Unresolved = kept
	snap.HarnessTamper = stillTamper
	return changed
}

func extractRunCmdArgvs(run *store.Run, runs []gateRun) map[int64][]string {
	return extractRunCmdArgvsWithKey(run, runs, nil, nil, nil, 0)
}

func extractRunCmdArgvsWithKey(run *store.Run, runs []gateRun, key []byte, writes []write, snap *Snapshot, at int64) map[int64][]string {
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
	var candTargets []string
	if len(key) > 0 {
		candTargets = collectCandidateTargets(writes, snap, at)
	}
	out := make(map[int64][]string, len(runs))
	for i := range runs {
		r := &runs[i]
		var cmdText string
		x := execByID[r.ToolUseID]
		d := byID[r.ToolUseID]
		if x != nil && x.ExecutedCommand != nil && x.ExecutedCommandCut == nil {
			cmdText = *x.ExecutedCommand
		} else if d != nil && d.Command != nil && d.CommandCut == nil {
			cmdText = *d.Command
		}
		if cmdText == "" && len(key) > 0 && r.Program != "" {
			digest := ""
			if x != nil && x.ExecutedDigest != "" {
				digest = x.ExecutedDigest
			} else if d != nil {
				digest = d.Shape.Digest
			}
			if digest != "" {
				if words := probeValidatorCmd(key, digest, r.Program, candTargets); len(words) > 0 {
					out[r.Seq] = words
				}
			}
			continue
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

func collectCandidateTargets(writes []write, snap *Snapshot, at int64) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "./")
		if p == "" || len(out) >= 16 {
			return
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
		if b := path.Base(p); b != p && len(out) < 16 && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	if snap != nil {
		for _, e := range snap.Integrity.Unresolved {
			if e.Path != "" {
				add(e.Path)
			}
		}
	}
	for _, w := range writes {
		if (at == 0 || w.Seq <= at) && w.Path != nil {
			add(*w.Path)
		}
	}
	return out
}

func probeValidatorCmd(key []byte, wantDigest, prog string, targets []string) []string {
	tryCmd := func(cmd string) ([]string, bool) {
		raw, err := json.Marshal(struct {
			Command string `json:"command"`
		}{cmd})
		if err != nil {
			return nil, false
		}
		if shape.Derive("Bash", raw, key).Digest != wantDigest {
			return nil, false
		}
		cmds, _ := shape.CommandsEvery(cmd)
		if len(cmds) == 1 {
			return cmds[0].Words, true
		}
		return strings.Fields(cmd), true
	}
	if scopeTools.DeclProbeSpec == nil {
		return nil
	}
	verbs, wrapPrefix, subs := scopeTools.DeclProbeSpec(prog)
	if len(verbs) > 0 {
		if words := probeDirectValidator(tryCmd, prog, verbs, targets); len(words) > 0 {
			return words
		}
	}
	if wrapPrefix == "" {
		return nil
	}
	for _, sub := range subs {
		subVerbs, _, _ := scopeTools.DeclProbeSpec(sub)
		if words := probeDirectValidator(func(cmd string) ([]string, bool) {
			return tryCmd(wrapPrefix + cmd)
		}, sub, subVerbs, targets); len(words) > 0 {
			return words
		}
	}
	return nil
}

func probeDirectValidator(tryCmd func(string) ([]string, bool), prog string, verbs, targets []string) []string {
	for _, v := range verbs {
		cmd := prog
		if v != "" {
			cmd = prog + " " + v
		}
		if w, ok := tryCmd(cmd); ok {
			return w
		}
	}
	isCompose := slices.Contains(verbs, "compose -f")
	for _, t := range targets {
		for _, tgt := range []string{t, "./" + t} {
			for _, v := range verbs {
				cmd := prog + " " + tgt
				if v != "" {
					cmd = prog + " " + v + " " + tgt
				}
				if w, ok := tryCmd(cmd); ok {
					return w
				}
			}
			if isCompose {
				if w, ok := tryCmd(prog + " compose -f " + tgt + " config"); ok {
					return w
				}
			}
		}
	}
	return nil
}
