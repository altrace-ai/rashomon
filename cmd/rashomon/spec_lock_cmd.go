package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/backtest"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
)

// specLockInteractive reports whether stdin is an interactive terminal (not a
// pipe, file, or /dev/null). A test replaces it.
var specLockInteractive = stdinIsTTY

func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if nullInfo, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, nullInfo) {
		return false
	}
	return true
}

type specLockOptions struct {
	id              string
	protect         []string
	forbidCode      string
	forbidCommand   string
	paths           []string
	excludePaths    []string
	languages       []string
	clause          string
	why             string
	hardControl     string
	local           bool
	asJSON          bool
	failureSessions []string
}

type specLockDoc struct {
	RuleID          string   `json:"rule_id"`
	Kind            string   `json:"kind"`
	Path            string   `json:"path"`
	FalseBlocks     int      `json:"false_blocks"`
	TrueHits        int      `json:"true_hits"`
	TargetSessions  int      `json:"target_sessions,omitempty"`
	CleanSessions   int      `json:"clean_sessions"`
	Passed          bool     `json:"passed"`
	EvidenceStatus  string   `json:"evidence_status"`
	UpperFPR95      float64  `json:"upper_fpr_95"`
	SampleMaturity  string   `json:"sample_maturity,omitempty"`
	ScopeTier       string   `json:"scope_tier,omitempty"`
	FailureSessions []string `json:"failure_sessions,omitempty"`
	AutoSelected    bool     `json:"auto_selected,omitempty"`
	Wrote           bool     `json:"wrote"`
	Trusted         bool     `json:"trusted"`
}

func parseSpecLockArgs(args []string) (specLockOptions, error) {
	var opts specLockOptions
	one := map[string]*string{
		"--id":             &opts.id,
		"--forbid-code":    &opts.forbidCode,
		"--forbid-command": &opts.forbidCommand,
		"--clause":         &opts.clause,
		"--why":            &opts.why,
		"--hard-control":   &opts.hardControl,
	}
	list := map[string]*[]string{
		"--protect":         &opts.protect,
		"--path":            &opts.paths,
		"--exclude-path":    &opts.excludePaths,
		"--language":        &opts.languages,
		"--failure-session": &opts.failureSessions,
	}
	alone := map[string]*bool{"--local": &opts.local, "--json": &opts.asJSON}
	for i := 0; i < len(args); i++ {
		name := args[i]
		if on := alone[name]; on != nil {
			*on = true
			continue
		}
		if one[name] == nil && list[name] == nil {
			return opts, fmt.Errorf("unknown argument %q", name)
		}
		if i++; i == len(args) || args[i] == "" {
			return opts, fmt.Errorf("%s needs a value", name)
		}
		if to := list[name]; to != nil {
			*to = append(*to, args[i])
			continue
		}
		if *one[name] != "" {
			return opts, fmt.Errorf("%s is given twice", name)
		}
		*one[name] = args[i]
	}
	return opts, validateSpecLockOpts(opts)
}

func validateSpecLockOpts(opts specLockOptions) error {
	if opts.id == "" {
		return errors.New("spec lock needs --id")
	}
	modes := 0
	if len(opts.protect) > 0 {
		modes++
	}
	if opts.forbidCode != "" {
		modes++
	}
	if opts.forbidCommand != "" {
		modes++
	}
	if modes != 1 {
		return errors.New("spec lock needs exactly one of --protect, --forbid-code, or --forbid-command")
	}
	return nil
}

// boundedSourceRef joins failure session IDs within spec.RuleOrigin.SourceRef's
// 300-byte limit, summarizing the tail as "(+N more)" when needed.
func boundedSourceRef(ids []string) string {
	const limit = 280
	if len(ids) == 0 {
		return ""
	}
	joined := strings.Join(ids, ",")
	if len(joined) <= limit {
		return joined
	}
	var kept []string
	size := 0
	for i, id := range ids {
		add := len(id)
		if i > 0 {
			add++
		}
		suffix := fmt.Sprintf(" (+%d more)", len(ids)-i)
		if size+add+len(suffix) > limit {
			if len(kept) == 0 {
				return id[:min(len(id), limit-len(suffix))] + suffix
			}
			return strings.Join(kept, ",") + suffix
		}
		kept = append(kept, id)
		size += add
	}
	return strings.Join(kept, ",")
}

func buildLockRule(opts specLockOptions, failureIDs []string) (spec.Rule, error) {
	clause := plainClause(opts.clause)
	r := spec.Rule{
		ID:           opts.id,
		Clause:       clause,
		Why:          cmp.Or(opts.why, clause, "Locked project rule."),
		HardControl:  cmp.Or(opts.hardControl, defaultHardControl),
		ExcludePaths: opts.excludePaths,
		Languages:    opts.languages,
		Origin: &spec.RuleOrigin{
			SourceKind: spec.OriginDeclared,
			SourceRef:  boundedSourceRef(failureIDs),
		},
	}
	switch {
	case len(opts.protect) > 0:
		r.Kind = string(spec.ProtectPath)
		r.Paths = opts.protect
	case opts.forbidCode != "":
		r.Kind = string(spec.ForbidCode)
		r.Pattern = opts.forbidCode
		r.Paths = opts.paths
	case opts.forbidCommand != "":
		words := strings.Fields(opts.forbidCommand)
		if len(words) == 0 {
			return r, errors.New("--forbid-command needs at least one word")
		}
		r.Kind = string(spec.ForbidCommand)
		r.Command = &spec.CommandMatch{Argv: words}
	}
	return r, nil
}

func latestSessionTime(s backtest.SessionTranscript) time.Time {
	var latest time.Time
	for _, c := range s.Calls {
		if c.DoneAt.After(latest) {
			latest = c.DoneAt
		}
		if c.At.After(latest) {
			latest = c.At
		}
	}
	return latest
}

func deniedCallsOnly(calls []backtest.Call) []backtest.Call {
	var out []backtest.Call
	for _, c := range calls {
		if c.Denied {
			out = append(out, c)
		}
	}
	return out
}

// autoSelectFailureSessions selects ALL recorded sessions containing a denied
// call that the candidate rule actually stops. Probing only denied calls
// ensures an accepted edit in a session with an unrelated denial is never
// disguised as a target hit (P0-2). Returns nil when none match (never
// inventing provenance).
func autoSelectFailureSessions(f spec.File, root, scope string, sessions []backtest.SessionTranscript) ([]string, error) {
	type cand struct {
		idx int
		id  string
		at  time.Time
	}
	var denied []cand
	for i, s := range sessions {
		if slices.ContainsFunc(s.Calls, func(c backtest.Call) bool { return c.Denied }) {
			denied = append(denied, cand{idx: i, id: s.ID, at: latestSessionTime(s)})
		}
	}
	if len(denied) == 0 {
		return nil, nil
	}
	slices.SortFunc(denied, func(a, b cand) int {
		if !a.at.Equal(b.at) {
			if a.at.After(b.at) {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.id, a.id)
	})
	var matched []string
	for _, d := range denied {
		probe := backtest.SessionTranscript{
			ID:            d.id,
			TargetFailure: true,
			Calls:         deniedCallsOnly(sessions[d.idx].Calls),
		}
		score, err := backtest.ReplayCandidate(f, root, scope, []backtest.SessionTranscript{probe})
		if err != nil {
			return nil, err
		}
		if score.TrueHits > 0 {
			matched = append(matched, d.id)
		}
	}
	return matched, nil
}

func formatEvidenceCard(w io.Writer, rule spec.Rule, total int, doc specLockDoc) {
	verdict := "PASSED"
	if !doc.Passed {
		verdict = "CONFLICT"
	}
	target := "none"
	if len(doc.FailureSessions) > 0 {
		target = strings.Join(doc.FailureSessions, ", ")
		if doc.AutoSelected {
			target += " (auto-selected)"
		}
	}
	fmt.Fprintln(w, "=== Sommelier Evidence Card ===")
	fmt.Fprintf(w, "  rule:           %s (%s)\n", rule.ID, rule.Kind)
	fmt.Fprintf(w, "  why:            %s\n", rule.Why)
	fmt.Fprintf(w, "  evidence:       %s\n", doc.EvidenceStatus)
	fmt.Fprintf(w, "  replay:         %d sessions (%d hit, %d false blocks, %d clean)\n",
		total, doc.TrueHits, doc.FalseBlocks, doc.CleanSessions)
	fmt.Fprintf(w, "  upper_fpr_95:   %.3f — %s (one-sided 95%% Clopper-Pearson)\n", doc.UpperFPR95,
		backtest.FormatSampleMaturity(doc.FalseBlocks, doc.CleanSessions))
	fmt.Fprintf(w, "  failure_target: %s\n", target)
	fmt.Fprintf(w, "  target_spec:    %s (%s)\n", shown(doc.Path), doc.ScopeTier)
	fmt.Fprintf(w, "  status:         %s\n", verdict)
}

func cmdSpecLock(args []string, stdout io.Writer) error {
	if err := refuseSpecAgent("a locked spec rule becomes a note to your agent once trusted", "spec lock"); err != nil {
		return err
	}
	opts, err := parseSpecLockArgs(args)
	if err != nil {
		return err
	}
	r, err := buildLockRule(opts, opts.failureSessions)
	if err != nil {
		return err
	}
	f, err := compile.BuildSpec([]compile.Candidate{{Rule: &r, Origin: *r.Origin}})
	if err != nil {
		return err
	}
	if len(f.Rules) == 0 {
		return errors.New("a path or command word of the rule is shaped like a secret, so nothing was written")
	}
	root, sessions, scope, err := recordedSessionsFor(&f)
	if err != nil {
		return err
	}
	failures, autoSelected, err := resolveLockFailures(opts, f, root, scope, sessions)
	if err != nil {
		return err
	}
	if len(failures) > 0 {
		f.Rules[0].Origin.SourceRef = boundedSourceRef(failures)
	}
	for i := range sessions {
		if slices.Contains(failures, sessions[i].ID) {
			sessions[i].TargetFailure = true
		}
	}
	score, ok, err := backtest.VerifyPromotion(f.Rules[0].Origin, f, root, scope, sessions)
	if err != nil {
		return err
	}
	path, err := specTargetHere(opts.local)
	if err != nil {
		return err
	}
	bt := buildBacktestDoc(score, ok)
	doc := specLockDoc{
		RuleID: f.Rules[0].ID, Kind: f.Rules[0].Kind, Path: path,
		FalseBlocks: bt.FalseBlocks, TrueHits: bt.TrueHits, TargetSessions: bt.TargetSessions,
		CleanSessions: bt.CleanSessions, Passed: bt.Passed, EvidenceStatus: bt.EvidenceStatus,
		UpperFPR95: bt.UpperFPR95, FailureSessions: failures, AutoSelected: autoSelected,
		SampleMaturity: backtest.FormatSampleMaturity(bt.FalseBlocks, bt.CleanSessions), ScopeTier: "repository",
	}
	if opts.local {
		doc.ScopeTier = "local"
	}
	return finishSpecLock(opts, f, path, len(sessions), doc, stdout)
}

func resolveLockFailures(opts specLockOptions, f spec.File, root, scope string, sessions []backtest.SessionTranscript) ([]string, bool, error) {
	if len(opts.failureSessions) > 0 {
		known := make(map[string]bool, len(sessions))
		for _, s := range sessions {
			known[s.ID] = true
		}
		for _, id := range opts.failureSessions {
			if !known[id] {
				return nil, false, fmt.Errorf("unknown --failure-session %q: not present in recorded sessions", shown(id))
			}
		}
		return opts.failureSessions, false, nil
	}
	picked, err := autoSelectFailureSessions(f, root, scope, sessions)
	if err != nil || len(picked) == 0 {
		return nil, false, err
	}
	return picked, true, nil
}

func finishSpecLock(opts specLockOptions, f spec.File, path string, total int, doc specLockDoc, stdout io.Writer) error {
	if !doc.Passed {
		if opts.asJSON {
			_ = json.NewEncoder(stdout).Encode(doc)
		} else {
			formatEvidenceCard(stdout, f.Rules[0], total, doc)
		}
		return fmt.Errorf("%s would have stopped %d clean sessions, so nothing was written", shown(doc.RuleID), doc.FalseBlocks)
	}
	if err := upsertSpecFile(path, f); err != nil {
		return err
	}
	doc.Wrote = true
	if opts.asJSON {
		return json.NewEncoder(stdout).Encode(doc)
	}
	formatEvidenceCard(stdout, f.Rules[0], total, doc)
	if specLockInteractive() {
		if err := trustSpecAt(path, stdout); err != nil {
			return fmt.Errorf("wrote %s (untrusted); trust did not complete: %w", shown(path), err)
		}
		doc.Trusted = true
		return nil
	}
	return sayTrustNext(path, stdout)
}
