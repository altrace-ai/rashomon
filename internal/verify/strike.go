package verify

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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
	Fingerprint    slot.RuleID
	Script         string
	Program        slot.Program
	Digest         string
	CWDDigest      string
	RuleID         slot.RuleID
	Clause         slot.Approved
	ProtectedPaths []string
	Partial        *PartialEntry
	Chain          []checkRun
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

func strikeFingerprint(last checkRun) slot.RuleID {
	var b strings.Builder
	b.WriteString(loopKey(last))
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
	ruleID, clause, _ := boundFactForChain(sp, paths, chain)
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
		Key:      loopKey(last),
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
		Key:      fmt.Sprintf("%s:%d:%d", loopKey(last), chain[0].d.Seq, 3),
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
		if c.unmaskedPass() {
			if k := cmdIdentity(c); k != "" {
				passedCmds[k] = true
			}
			continue
		}
		if !c.failed() {
			continue
		}
		lk := loopKey(c)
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
	var out []StrikeState
	for _, cd := range cands {
		chain := fastFailureChain(runs, cd.idx, editSeqs)
		if len(chain) < 3 {
			continue
		}
		skipDelete := func(d *store.Declaration) bool {
			_, pure := isPureDeleteCall(d, picked[d.ToolUseID])
			return pure
		}
		c := runs[cd.idx]
		paths, _ := editsBetweenPicked(run, picked, chain[0].d.Seq, c.d.Seq, skipDelete)
		ruleID, clause, protected := boundFactForChain(sp, paths, chain)
		out = append(out, StrikeState{
			Strike:         len(chain),
			LoopKey:        cd.key,
			Fingerprint:    strikeFingerprint(c),
			Script:         inferChainScript(chain),
			Program:        loopProgram(c),
			Digest:         c.digest(),
			CWDDigest:      c.d.CWDDigest,
			RuleID:         ruleID,
			Clause:         clause,
			ProtectedPaths: protected,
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
		if len(d.WrittenPaths) > 0 || d.ToolName == "Edit" || d.ToolName == "MultiEdit" || d.ToolName == "Write" || d.ToolName == "NotebookEdit" {
			seqs = append(seqs, d.Seq)
		}
	}
	return seqs
}

func hasEditBetween(editSeqs []int64, lo, hi int64) bool {
	if lo >= hi || len(editSeqs) == 0 {
		return false
	}
	idx, _ := slices.BinarySearch(editSeqs, lo+1)
	return idx < len(editSeqs) && editSeqs[idx] < hi
}

func fastFailureChain(runs []checkRun, last int, editSeqs []int64) []checkRun {
	chain := []checkRun{runs[last]}
	at := last
	passed := map[string]bool{}
	for i := last - 1; i >= 0; i-- {
		r := runs[i]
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

func boundFactForChain(sp *spec.Compiled, paths []slot.Path, chain []checkRun) (slot.RuleID, slot.Approved, []string) {
	if sp == nil {
		return "", "", nil
	}
	for i := range sp.Rules {
		dr := &sp.Rules[i]
		if dr.Source == spec.SourceImplied || !binding(sp.TrustOf(dr.Source)) || dr.Rule.Clause == "" {
			continue
		}
		kind := spec.RuleKind(dr.Rule.Kind)
		if kind != spec.FactRule && kind != spec.ProtectPath {
			continue
		}
		var matched []string
		for _, p := range paths {
			rel := string(p)
			if protects(&dr.Rule, rel) && !slices.Contains(matched, rel) {
				matched = append(matched, rel)
			}
		}
		for _, gp := range dr.Rule.Paths {
			if !slices.Contains(matched, gp) {
				matched = append(matched, gp)
			}
		}
		if len(matched) == 0 && dr.Rule.Gate == "" {
			continue
		}
		if kind == spec.FactRule && len(paths) > 0 && !slices.ContainsFunc(paths, func(p slot.Path) bool { return protects(&dr.Rule, string(p)) }) {
			continue
		}
		id := slot.RuleID(strings.TrimPrefix(dr.ID, "spec:"))
		clause, err := slot.SafeClause(dr.Rule.Clause)
		if err != nil {
			clause = slot.Approved(dr.Rule.Clause)
		}
		return id, clause, matched
	}
	_ = chain
	return "", "", nil
}

func inferChainScript(chain []checkRun) string {
	for i := len(chain) - 1; i >= 0; i-- {
		if p := chain[i].d.Shape.Program; p != nil && scriptFile(*p) {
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
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || len(data) > 256*1024 {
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
