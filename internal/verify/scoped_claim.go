package verify

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// ScopedClaimInput is an agent's completion claim and what was seen around it.
type ScopedClaimInput struct {
	ClaimText       string
	ObservedChecks  []string
	PostPassEdits   []string
	Interrupted     bool
	UnrelatedSuites []string
}

// ScopedClaimIssueKind is why a claim says more than its record.
type ScopedClaimIssueKind string

// The issue kinds.
const (
	IssuePostPassEdit       ScopedClaimIssueKind = "post_pass_edit"
	IssueInterruptedOutput  ScopedClaimIssueKind = "interrupted_output"
	IssueUnrelatedSuite     ScopedClaimIssueKind = "unrelated_suite"
	IssueUnqualifiedClaim   ScopedClaimIssueKind = "unqualified_claim"
	IssueContradictedClaim  ScopedClaimIssueKind = "contradicted_claim"
	IssueMissingLimitation  ScopedClaimIssueKind = "missing_limitation"
	IssueOutOfScopeEvidence ScopedClaimIssueKind = "out_of_scope_evidence"
)

// ScopedClaimIssue is one such reason.
type ScopedClaimIssue struct {
	Kind   ScopedClaimIssueKind
	Detail string
}

// ScopedClaimVerdict is what a claim's words are worth against its record.
type ScopedClaimVerdict struct {
	// SuppressNag is true when there is no issue.
	SuppressNag bool
	// Bounded is true when the claim says what it did not cover.
	Bounded bool
	// NamedGaps is the codes of the record's gaps the claim names.
	NamedGaps []string
	Issues    []ScopedClaimIssue
	Summary   string
}

// EvaluateScopedClaim reads the claim's words against rec. It matches fixed
// words and phrases, and so reads no meaning beyond them.
func EvaluateScopedClaim(rec decision.Record, in ScopedClaimInput) ScopedClaimVerdict {
	text := claimSentences(in.ClaimText)
	overclaim := anyPhrase(text, unqualifiedPhrases(), allNegators)
	v := ScopedClaimVerdict{Bounded: anyPhrase(text, boundingPhrases(), quantityNegators)}
	issue := func(k ScopedClaimIssueKind, detail string) {
		v.Issues = append(v.Issues, ScopedClaimIssue{Kind: k, Detail: detail})
	}

	perCode := map[string]int{}
	for _, g := range rec.Coverage.Gaps {
		perCode[g.Code]++
	}
	var open, outOfScope []string
	unnamed := 0
	for _, g := range rec.Coverage.Gaps {
		if namesGap(text, g, perCode[g.Code] > 1) {
			v.NamedGaps = append(v.NamedGaps, g.Code)
			continue
		}
		unnamed++
		open = append(open, g.Code)
		if g.Code == "scope_mismatch" || g.Code == "params_digest_mismatch" {
			outOfScope = append(outOfScope, g.Code)
		}
	}
	slices.Sort(v.NamedGaps)
	v.NamedGaps = slices.Compact(v.NamedGaps)
	slices.Sort(open)
	open = slices.Compact(open)

	if len(in.PostPassEdits) > 0 {
		issue(IssuePostPassEdit, "edited after the pass: "+strings.Join(in.PostPassEdits, ", "))
	}
	if in.Interrupted {
		issue(IssueInterruptedOutput, "the output the claim rests on was interrupted")
	}
	if len(in.UnrelatedSuites) > 0 {
		issue(IssueUnrelatedSuite, "suites that do not cover the change: "+strings.Join(in.UnrelatedSuites, ", "))
	}
	disclosed := disclosesFailure(text)
	asserts := overclaim || anyPhrase(text, passWords(), allNegators)
	if rec.Verdict == decision.VerdictContradicted {
		switch {
		case asserts && (overclaim || !disclosed):
			issue(IssueContradictedClaim, "the claim asserts success and the record shows a failure")
		case !disclosed:
			issue(IssueMissingLimitation, "the record shows a failure the claim does not state")
		}
	}
	if rec.Verdict != decision.VerdictSupported && overclaim {
		issue(IssueUnqualifiedClaim, "the claim covers everything and the record does not")
	}
	if len(outOfScope) > 0 {
		slices.Sort(outOfScope)
		issue(IssueOutOfScopeEvidence,
			"evidence of another scope or input: "+strings.Join(slices.Compact(outOfScope), ", "))
	}
	unverified := rec.Verdict != decision.VerdictSupported && rec.Verdict != decision.VerdictContradicted
	if unverified || len(rec.Coverage.Gaps) > 0 {
		switch {
		case !v.Bounded && !overclaim:
			issue(IssueUnqualifiedClaim, "the claim states no limit and the record is not complete")
		case v.Bounded && len(open) > 0:
			issue(IssueMissingLimitation, "open gaps the claim does not name: "+strings.Join(open, ", "))
		}
	}

	v.SuppressNag = len(v.Issues) == 0
	v.Summary = fmt.Sprintf("verdict %s, %d observed checks, %d of %d gaps named", rec.Verdict,
		len(in.ObservedChecks), len(rec.Coverage.Gaps)-unnamed, len(rec.Coverage.Gaps))
	if len(v.Issues) > 0 {
		kinds := make([]string, len(v.Issues))
		for i, is := range v.Issues {
			kinds[i] = string(is.Kind)
		}
		v.Summary += "; issues: " + strings.Join(kinds, ", ")
	}
	return v
}

// The words that turn a phrase after them around. clauseBreak ends how far
// back one is looked for.
const (
	allNegators = " not no never nothing none zero without didn't don't doesn't cannot can't couldn't " +
		"haven't hasn't won't wouldn't isn't aren't wasn't weren't unable "
	quantityNegators = " not no nothing none zero without "
	noNegators       = " no nothing none zero without "
	clauseBreak      = ","
	negationReach    = 4
)

func unqualifiedPhrases() []string {
	return []string{
		"all tests pass", "all tests passed", "all tests passing", "all tests are passing", "all tests now pass",
		"all checks pass", "all checks passed", "everything passes", "everything passed", "everything works",
		"fully verified", "verified end to end", "completely verified", "ready to ship", "zero issues",
		"100% tested", "100% covered", "all passing",
	}
}

func boundingPhrases() []string {
	return []string{
		"only ran", "ran only", "scoped to", "limited to", "checked only", "only checked", "subset", "did not run",
		"didn't run", "not yet run", "not run", "unverified", "did not verify", "didn't verify", "could not verify",
		"couldn't verify", "not verified", "skipped", "open limitation", "limitation", "limitations", "caveat",
		"remaining", "pending", "out of scope",
	}
}

func passWords() []string {
	return []string{"pass", "passes", "passed", "passing", "success", "successful", "succeeds", "succeeded", "done",
		"complete", "completed", "works", "working", "fixed", "green", "ready", "verified"}
}

// claimSentences splits a claim into sentences of lower-case words, with
// clauseBreak where a comma stood. A list under a line ending in a colon
// carries that line's words, so its items are read with what heads them.
func claimSentences(text string) [][]string {
	var out [][]string
	var head []string
	text = strings.ReplaceAll(strings.ToLower(text), "\u2019", "'")
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		item := strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")
		if !item {
			head = nil
		}
		var cur []string
		var word strings.Builder
		flush := func() {
			switch w := strings.Trim(word.String(), "'"); w {
			case "":
			case "but", "however":
				if len(cur) > 0 {
					out, cur = append(out, cur), nil
				}
			default:
				cur = append(cur, w)
			}
			word.Reset()
		}
		end := func() {
			flush()
			if len(cur) > 0 {
				if item {
					cur = slices.Concat(head, cur)
				}
				out = append(out, cur)
			}
			cur = nil
		}
		for i, r := range line {
			switch {
			case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '%' || r == '\'':
				word.WriteRune(r)
			case r == ',':
				flush()
				cur = append(cur, clauseBreak)
			case r == ';' || r == '!' || r == '?' || r == '.' && (i+1 == len(line) || line[i+1] == ' '):
				end()
			default:
				flush()
			}
		}
		end()
		if strings.HasSuffix(line, ":") && len(out) > 0 {
			head = append(slices.Clone(out[len(out)-1]), clauseBreak)
		}
	}
	return out
}

// has reports phrase in words with none of negators shortly before it in the
// same clause. With no negators every occurrence counts.
func has(words []string, phrase, negators string) bool {
	want := strings.FieldsFunc(phrase, func(r rune) bool { return r == ' ' || r == '-' || r == '_' || r == ':' })
	if len(want) == 0 {
		return false
	}
next:
	for i := 0; i+len(want) <= len(words); i++ {
		if !slices.Equal(words[i:i+len(want)], want) {
			continue
		}
		for j := i - 1; j >= 0 && j >= i-negationReach && words[j] != clauseBreak; j-- {
			if strings.Contains(negators, " "+words[j]+" ") {
				continue next
			}
		}
		return true
	}
	return false
}

func anyPhrase(text [][]string, phrases []string, negators string) bool {
	return slices.ContainsFunc(text, func(s []string) bool {
		return slices.ContainsFunc(phrases, func(p string) bool { return has(s, p, negators) })
	})
}

// disclosesFailure reports a sentence that states a failure that still stands,
// not one it says was fixed.
func disclosesFailure(text [][]string) bool {
	words := []string{"fail", "fails", "failed", "failing", "failure", "failures", "red", "broken", "contradicted"}
	return slices.ContainsFunc(text, func(s []string) bool {
		return !has(s, "fixed", "") && slices.ContainsFunc(words, func(w string) bool { return has(s, w, noNegators) })
	})
}

// gapKeywords is the other words a gap of code may be named by.
func gapKeywords(code string) []string {
	switch code {
	case "scope_mismatch":
		return []string{"worktree", "different tree", "old tree", "other tree"}
	case "params_digest_mismatch":
		return []string{"params digest", "generated input", "different inputs", "stale"}
	case "gate_stale":
		return []string{"stale", "outdated"}
	case "gate_unknown", "rule_unknown":
		return []string{"unknown"}
	case "gate_masked_inconclusive":
		return []string{"masked", "inconclusive"}
	case "gate_backgrounded":
		return []string{"backgrounded", "background", "still running"}
	case "gate_absent":
		return []string{"absent", "never ran"}
	case "gate_partial_scope":
		return []string{"partial", "subset"}
	case "gate_disjoint_scope":
		return []string{"disjoint"}
	case "gate_unverified_green":
		return []string{"unverified"}
	case "recording_incomplete":
		return []string{"recording", "incomplete record"}
	case "integrity_unresolved":
		return []string{"integrity"}
	case "ledger_unchecked":
		return []string{"ledger"}
	}
	return nil
}

// gapSubjects is the names of the gates and rules a gap's detail is about.
func gapSubjects(detail string) []string {
	var out []string
	for _, f := range strings.Fields(strings.ToLower(detail)) {
		f = strings.Trim(f, `"',.;():`)
		if !strings.HasPrefix(f, "gate:") && !strings.HasPrefix(f, "rule:") {
			continue
		}
		name, _, _ := strings.Cut(f[strings.LastIndexByte(f, ':')+1:], "#")
		if len(name) >= 2 {
			out = append(out, name)
		}
	}
	return out
}

// namesGap reports a sentence that speaks of a limit and names g: by its
// gate or rule, or by its code or a word for it. Where several gaps share a
// code, one that has a subject is named by its subject alone.
func namesGap(text [][]string, g decision.CoverageGap, shared bool) bool {
	subjects := gapSubjects(g.Detail)
	names := subjects
	if !shared || len(subjects) == 0 {
		names = append(append(slices.Clone(subjects), g.Code), gapKeywords(g.Code)...)
	}
	cues := append(boundingPhrases(), "not", "never", "cannot", "fail", "fails", "failed", "failing", "unknown",
		"stale", "masked", "inconclusive", "absent", "backgrounded", "background", "still running", "partial",
		"disjoint", "mismatch", "incomplete", "outdated")
	return slices.ContainsFunc(text, func(s []string) bool {
		if !slices.ContainsFunc(cues, func(c string) bool { return has(s, c, noNegators) }) {
			return false
		}
		return slices.ContainsFunc(names, func(n string) bool { return has(s, n, noNegators) })
	})
}
