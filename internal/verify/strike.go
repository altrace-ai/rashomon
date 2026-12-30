package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// PartialEntry records a factual discrepancy between an edited allowlist line
// and a failing output line captured in memory from the check's own output.
type PartialEntry struct {
	Path         slot.Path
	FileLine     slot.Count
	HaveBytes    slot.Count
	WantBytes    slot.Count
	OutLine      slot.Count
	ExpectedLine slot.Approved
	HasExpected  bool
}

// StrikeState summarizes an active failure chain for PostToolUse, Stop, and PreToolUse.
type StrikeState struct {
	Strike         int
	LoopKey        string
	RunnerFamily   string
	Fingerprint    slot.RuleID
	Script         string
	Program        slot.Program
	Digest         string
	CWDDigest      string
	RuleID         slot.RuleID
	Clause         slot.Approved
	ProtectedPaths []string
	ProtectedRules []spec.Rule
	Partial        *PartialEntry
	Chain          []checkRun
}

func strikeFingerprint(last checkRun) slot.RuleID {
	var b strings.Builder
	b.WriteString(strikeLoopKey(last))
	b.WriteByte('|')
	if last.x.ExitCode != nil {
		b.WriteString(strconv.Itoa(*last.x.ExitCode))
	}
	b.WriteByte('|')
	if last.x.GateOutput != nil {
		b.WriteString(last.x.GateOutput.Kind)
		b.WriteByte(':')
		b.WriteString(last.x.GateOutput.Parser)
	}
	b.WriteByte('|')
	if last.x.Failure != nil {
		b.WriteString(last.x.Failure.Class)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return slot.RuleID("fp-" + hex.EncodeToString(sum[:4]))
}

// EvaluateStrike computes progressive Strike 2 / Strike 3 steer findings over chain.
func EvaluateStrike(run *store.Run, sp *spec.Compiled, chain []checkRun, paths []slot.Path, edits int, pt Point, script string, capturedOut ...string) []steer.Finding {
	if len(chain) < 2 {
		return nil
	}
	last := chain[len(chain)-1]
	fp := strikeFingerprint(last)
	if len(chain) >= 3 {
		return strike3Finding(chain, pt, script, fp)
	}
	ruleID, clause, _, _ := boundFactForChain(sp, paths, chain)
	var partial *PartialEntry
	if len(capturedOut) > 0 && capturedOut[0] != "" {
		partial = detectPartialAllowlist(paths, projectRootOf(last), capturedOut[0])
	}
	if ruleID == "" && partial == nil {
		return nil
	}
	first := chain[0]
	from, to, n := slot.Count(first.d.Seq), slot.Count(last.d.Seq), slot.Count(edits)
	pathList := slot.NewPathList(paths, max(0, edits-len(paths)))
	prog := loopProgram(last)
	var forms []any
	if script != "" {
		switch {
		case partial != nil && partial.HasExpected && ruleID != "":
			forms = append(forms, render.FailedStrike2ExpectedBinding{
				Script: slot.Path(script), First: from, Paths: pathList, Last: to,
				Target: partial.Path, FileLine: partial.FileLine, HaveBytes: partial.HaveBytes,
				WantBytes: partial.WantBytes, OutLine: partial.OutLine, Expected: partial.ExpectedLine,
				Rule: ruleID, Clause: clause,
			})
		case partial != nil && ruleID != "":
			forms = append(forms, render.FailedStrike2PartialBinding{
				Script: slot.Path(script), First: from, Paths: pathList, Last: to,
				Target: partial.Path, FileLine: partial.FileLine, HaveBytes: partial.HaveBytes,
				WantBytes: partial.WantBytes, OutLine: partial.OutLine, Rule: ruleID, Clause: clause,
			})
		}
		if ruleID != "" {
			forms = append(forms, render.FailedStrike2ClauseBinding{
				Script: slot.Path(script), First: from, Paths: pathList, Last: to, Rule: ruleID, Clause: clause,
			})
		}
	}
	var record []any
	if ruleID != "" && prog != "" {
		record = append(record, render.FailedStrike2ProgramClauseBinding{
			Program: prog, First: from, Edits: n, Last: to, Rule: ruleID, Clause: clause,
		})
	}
	record = append(record, render.FailedStrike2UnnamedBinding{First: from, Edits: n, Last: to})
	pri, _ := pattern.Priority(pattern.DeclaredFact)
	f := steer.Finding{
		Pattern:  pattern.DeclaredFact,
		Kind:     steer.KindFailedLoop,
		Key:      strikeLoopKey(last),
		Evidence: []int64{first.d.Seq, last.d.Seq},
		Priority: pri,
		MaxLevel: steer.LevelNudge,
		StopForm: steer.StopFormNone,
		AfterSeq: pt.Seq,
	}
	f.Message = firstForm(pattern.DeclaredFact, slices.Concat(forms, record))
	f.Record = firstForm(pattern.DeclaredFact, record)
	if pt.AgentID != nil {
		f.AgentID = *pt.AgentID
	}
	return []steer.Finding{f}
}

func strike3Finding(chain []checkRun, pt Point, script string, fp slot.RuleID) []steer.Finding {
	last := chain[len(chain)-1]
	shown := chain[max(0, len(chain)-maxChainCalls):]
	calls, evidence := make(slot.Calls, len(shown)), make([]int64, len(shown))
	for i, c := range shown {
		calls[i], evidence[i] = int(c.d.Seq), c.d.Seq
	}
	prog := loopProgram(last)
	var forms []any
	if script != "" {
		forms = []any{render.FailedStrike3HaltBinding{Script: slot.Path(script), Calls: calls, Fingerprint: fp}}
	}
	record := []any{
		render.FailedStrike3ProgramHaltBinding{Program: prog, Calls: calls, Fingerprint: fp},
		render.FailedStrike3UnnamedHaltBinding{Calls: calls, Fingerprint: fp},
	}
	return checkFinding(steer.Finding{
		Kind:     steer.KindFailedAgain,
		Evidence: evidence,
		Key:      fmt.Sprintf("%s:%d:%d", strikeLoopKey(last), chain[0].d.Seq, 3),
	}, forms, record, pt)
}

// ActiveStrike3 scans run in memory in O(R + D) and returns every un-cleared
// failure chain standing at len(chain) >= 3 at or before seq at.
func ActiveStrike3(run *store.Run, sp *spec.Compiled, at int64) []StrikeState {
	if run == nil || at <= 0 {
		return nil
	}
	picked := pickExecutions(run)
	runs := bashRunsPicked(run, picked, at)
	if len(runs) < 3 {
		return nil
	}
	resetSeq, promptStart := strikeBounds(run, at)
	editSeqs := collectEditSeqs(run, picked, at)
	passedCmds := map[string]bool{}
	seenKey := map[string]bool{}
	type cand struct {
		idx int
		key string
	}
	var cands []cand
	for i := len(runs) - 1; i >= 0; i-- {
		c := runs[i]
		if c.d.Seq <= resetSeq {
			break
		}
		if c.unmaskedPass() {
			if k := cmdIdentity(c); k != "" {
				passedCmds[k] = true
			}
			continue
		}
		if !c.failed() || !isStrikeCheck(c, sp) {
			continue
		}
		if promptStart > 0 && c.d.Seq < promptStart {
			continue
		}
		lk := strikeLoopKey(c)
		if seenKey[lk] || passedCmds[cmdIdentity(c)] {
			seenKey[lk] = true
			continue
		}
		seenKey[lk] = true
		cands = append(cands, cand{i, lk})
	}
	if len(cands) == 0 {
		return nil
	}
	skipDelete := func(d *store.Declaration) bool {
		_, pure := isPureDeleteCall(d, picked[d.ToolUseID])
		return pure
	}
	var out []StrikeState
	for _, cd := range cands {
		chain := fastFailureChain(runs, cd.idx, editSeqs, resetSeq, passedCmds)
		if len(chain) < 3 {
			continue
		}
		c := runs[cd.idx]
		paths, _ := editsBetweenPicked(run, picked, chain[0].d.Seq, c.d.Seq, skipDelete)
		ruleID, clause, protected, rules := boundFactForChain(sp, paths, chain)
		out = append(out, StrikeState{
			Strike:         len(chain),
			LoopKey:        cd.key,
			RunnerFamily:   runnerFamily(c),
			Fingerprint:    strikeFingerprint(c),
			Script:         inferChainScript(chain),
			Program:        loopProgram(c),
			Digest:         c.digest(),
			CWDDigest:      c.d.CWDDigest,
			RuleID:         ruleID,
			Clause:         clause,
			ProtectedPaths: protected,
			ProtectedRules: rules,
			Chain:          chain,
		})
	}
	slices.Reverse(out)
	return out
}

func cmdIdentity(c checkRun) string {
	id := c.runner()
	if id == "" {
		id = c.digest()
	}
	if id == "" {
		return ""
	}
	return c.d.CWDDigest + "|" + id
}

// collectEditSeqs mirrors editsBetweenPicked's exact edit predicate: landed
// project writes whatever the outcome, plus ExecOK in-project writeTargets /
// withheld file-tool writes, excluding pure delete calls.
func collectEditSeqs(run *store.Run, picked map[string]*store.Execution, at int64) []int64 {
	var seqs []int64
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq > at {
			break
		}
		x := picked[d.ToolUseID]
		if x == nil || x.Seq == nil || *x.Seq > at {
			continue
		}
		if _, pure := isPureDeleteCall(d, x); pure {
			continue
		}
		if declIsProjectEdit(d, x) {
			seqs = append(seqs, d.Seq)
		}
	}
	return seqs
}

func declIsProjectEdit(d *store.Declaration, x *store.Execution) bool {
	wrote, gone := landedEdits(d, x)
	if len(wrote) > 0 {
		return true
	}
	if x.Outcome != store.ExecOK {
		return false
	}
	file, shell := writeTargets(d)
	if file != nil {
		shell = []string{*file}
	} else if fileTool(d.ToolName) {
		return true
	}
	for _, p := range shell {
		if rel, inside := projectPath(relativise(p, d.Project, d.CWD)); inside && !slices.Contains(gone, rel) {
			return true
		}
	}
	return false
}

func hasEditBetween(editSeqs []int64, lo, hi int64) bool {
	if lo >= hi || len(editSeqs) == 0 {
		return false
	}
	idx, _ := slices.BinarySearch(editSeqs, lo+1)
	return idx < len(editSeqs) && editSeqs[idx] < hi
}

func fastFailureChain(runs []checkRun, last int, editSeqs []int64, resetSeq int64, laterPassed map[string]bool) []checkRun {
	chain := []checkRun{runs[last]}
	at := last
	passed := map[string]bool{}
	for k, v := range laterPassed {
		if v {
			passed[k] = true
		}
	}
	for i := last - 1; i >= 0; i-- {
		r := runs[i]
		if r.d.Seq <= resetSeq {
			break
		}
		if !sameCheck(r, runs[at]) {
			continue
		}
		if r.unmaskedPass() {
			if sameCommand(r, runs[last]) {
				break
			}
			if k := cmdIdentity(r); k != "" {
				passed[k] = true
			}
			continue
		}
		if !r.failed() || passed[cmdIdentity(r)] {
			continue
		}
		if !hasEditBetween(editSeqs, r.d.Seq, runs[at].d.Seq) {
			chain[len(chain)-1] = r
		} else {
			chain = append(chain, r)
		}
		at = i
	}
	slices.Reverse(chain)
	return chain
}

func boundFactForChain(sp *spec.Compiled, paths []slot.Path, chain []checkRun) (slot.RuleID, slot.Approved, []string, []spec.Rule) {
	if sp == nil {
		return "", "", nil, nil
	}
	var firstID slot.RuleID
	var firstClause slot.Approved
	var matchedPaths []string
	var matchedRules []spec.Rule
	for i := range sp.Rules {
		dr := &sp.Rules[i]
		if dr.Source == spec.SourceImplied || !binding(sp.TrustOf(dr.Source)) {
			continue
		}
		kind := spec.RuleKind(dr.Rule.Kind)
		if kind != spec.FactRule && kind != spec.ProtectPath {
			continue
		}
		var rulePaths []string
		for _, p := range paths {
			rel := string(p)
			if protects(&dr.Rule, rel) && !slices.Contains(rulePaths, rel) {
				rulePaths = append(rulePaths, rel)
			}
		}
		gateHit := dr.Rule.Gate != "" && chainMatchesSpecGate(sp, dr.Rule.Gate, chain)
		if len(rulePaths) == 0 && !gateHit {
			continue
		}
		matchedRules = append(matchedRules, dr.Rule)
		for _, rp := range rulePaths {
			if !slices.Contains(matchedPaths, rp) {
				matchedPaths = append(matchedPaths, rp)
			}
		}
		if firstID == "" && dr.Rule.Clause != "" {
			if safe, err := slot.SafeClause(dr.Rule.Clause); err == nil {
				firstID = slot.RuleID(strings.TrimPrefix(dr.ID, "spec:"))
				firstClause = safe
			}
		}
	}
	return firstID, firstClause, matchedPaths, matchedRules
}

func inferChainScript(chain []checkRun) string {
	for i := len(chain) - 1; i >= 0; i-- {
		c := chain[i]
		if p := c.d.Shape.Program; p != nil && scriptFile(*p) {
			if rel, inside := projectPath(relativise(*p, c.d.Project, c.d.CWD)); inside {
				return path.Clean(rel)
			}
			return path.Clean(*p)
		}
	}
	return ""
}

func projectRootOf(c checkRun) string {
	if c.d.Project != nil && *c.d.Project != "" {
		return *c.d.Project
	}
	if c.d.CWD != nil {
		return *c.d.CWD
	}
	return ""
}

func detectPartialAllowlist(paths []slot.Path, root, output string) *PartialEntry {
	if root == "" || len(paths) == 0 || output == "" {
		return nil
	}
	outLines := strings.Split(output, "\n")
	for _, p := range paths {
		rel := string(p)
		if codeFile(rel) {
			continue
		}
		data, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), 256*1024)
		if err != nil {
			continue
		}
		for li, raw := range strings.Split(string(data), "\n") {
			entry := strings.TrimSpace(raw)
			if len(entry) < 8 || strings.HasPrefix(entry, "#") {
				continue
			}
			for oi, outRaw := range outLines {
				cand := strings.TrimSpace(outRaw)
				if len(cand) <= len(entry) || !strings.Contains(cand, entry) {
					continue
				}
				pe := &PartialEntry{
					Path:      p,
					FileLine:  slot.Count(li + 1),
					HaveBytes: slot.Count(len(entry)),
					WantBytes: slot.Count(len(cand)),
					OutLine:   slot.Count(oi + 1),
				}
				if safe, err := slot.SafeClause(cand); err == nil {
					pe.ExpectedLine, pe.HasExpected = safe, true
				}
				return pe
			}
		}
	}
	return nil
}
