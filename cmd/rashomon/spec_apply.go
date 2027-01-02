package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/altrace-ai/rashomon/v2/internal/backtest"
	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

const maxEpisodeScanBytes = 16 << 20

// defaultSpecTarget is the spec file of the project at repoRoot: its
// repository spec, or with local the project's own under the store root
// (hook.LocalSpecPath), which no clone of the repository is given.
func defaultSpecTarget(repoRoot string, local bool) (string, error) {
	if !local {
		return filepath.Join(repoRoot, ".claude", "rashomon", "spec.json"), nil
	}
	root, err := store.DefaultRoot()
	if err != nil {
		return "", err
	}
	path := hook.LocalSpecPath(root, repoRoot)
	if path == "" {
		return "", errors.New("this directory names no project, so nothing was written")
	}
	return path, nil
}

// specTargetHere is defaultSpecTarget for the working directory's project.
func specTargetHere(local bool) (string, error) {
	if !local {
		if path, err := specPath(nil); err == nil {
			return path, nil
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return defaultSpecTarget(baseline.Key(cwd), local)
}

// upsertSpecFile puts in's gates and rules into the spec at path, each in the
// place of the one of its id or after the others; what else the file holds
// stays, and a file that does not read is left as it is.
func upsertSpecFile(path string, in spec.File) error {
	root, err := store.DefaultRoot()
	if err != nil {
		return err
	}
	if spec.IsLocalPath(path) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
	}
	if _, err := os.Stat(root); err == nil {
		release, err := store.LockSettings(root)
		if err != nil {
			return err
		}
		defer release()
	}
	f := &spec.File{RashomonSpec: 1}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		if f, err = readSpecFile(path); err != nil {
			return fmt.Errorf("the spec that is there does not read, so nothing was written: %w", err)
		}
	}
	f.Gates = mergedByID(f.Gates, in.Gates, func(g spec.Gate) string { return g.ID })
	f.Rules = mergedByID(f.Rules, in.Rules, func(r spec.Rule) string { return r.ID })
	return writeSpecFile(path, *f)
}

// trustSpecAt is `rashomon spec trust` of path.
func trustSpecAt(path string, stdout io.Writer) error {
	return cmdSpec([]string{"trust", path}, stdout)
}

// correctionSessionsByRule reads learn.FileEpisodes read-only using jsonscan
// and maps each correction rule ID to the session IDs that contributed to it.
func correctionSessionsByRule() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	storeRoot, err := store.DefaultRoot()
	if err != nil {
		return out
	}
	cwd, err := os.Getwd()
	if err != nil {
		return out
	}
	epPath := filepath.Join(storeRoot, learn.DirLearn, learn.ProjectDir(storeRoot, cwd), learn.FileEpisodes)
	data, err := regfile.ReadCapped(epPath, maxEpisodeScanBytes)
	if err != nil {
		return out
	}
	topKeys := jsonscan.NewKeySet("session", "key")
	keyKeys := jsonscan.NewKeySet("v", "kind", "act", "scope", "detail")
	actKeys := jsonscan.NewKeySet("class", "program", "verb")
	scopeKeys := jsonscan.NewKeySet("dir")
	for _, raw := range bytes.Split(data, []byte{'\n'}) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var top [2]jsonscan.Span
		if jsonscan.Top(raw, topKeys, top[:]) != nil {
			continue
		}
		sess := applyScanText(raw, top[0])
		if sess == "" {
			continue
		}
		var ks [5]jsonscan.Span
		if jsonscan.Field(raw, top[1], keyKeys, ks[:]) != nil {
			continue
		}
		detail := applyScanText(raw, ks[4])
		if episode.Kind(applyScanText(raw, ks[1])) != episode.Correction || detail == "block" {
			continue
		}
		var as [3]jsonscan.Span
		var ss [1]jsonscan.Span
		_ = jsonscan.Field(raw, ks[2], actKeys, as[:])
		_ = jsonscan.Field(raw, ks[3], scopeKeys, ss[:])
		cls := trace.ActClass(applyScanInt(raw, as[0]))
		dir := applyScanText(raw, ss[0])
		var sc episode.Scope
		switch cls {
		case trace.ActExec:
			sc = episode.Scope{}
		case trace.ActWrite:
			cls = trace.ActEdit
			sc = episode.Scope{Dir: dir}
		default:
			sc = episode.Scope{Dir: dir}
		}
		rk := episode.Key{
			V: int(applyScanInt(raw, ks[0])), Kind: episode.Correction, Detail: detail,
			Act:   episode.ActSig{Class: cls, Program: applyScanText(raw, as[1]), Verb: applyScanText(raw, as[2])},
			Scope: sc,
		}
		r := compile.CorrectionRule(rk, rk, 1, 1, 1)
		if r == nil {
			continue
		}
		if out[r.ID] == nil {
			out[r.ID] = map[string]bool{}
		}
		out[r.ID][sess] = true
	}
	return out
}

func applyScanText(b []byte, sp jsonscan.Span) string {
	if sp.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(b, sp)
	if err != nil {
		return ""
	}
	return s
}

func applyScanInt(b []byte, sp jsonscan.Span) int64 {
	if sp.Kind != jsonscan.Number {
		return 0
	}
	n, err := strconv.ParseInt(string(sp.Raw(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// applyCorrections writes the rules ps drafts into the project's spec, each
// with a correction as its origin. When recorded transcript copies exist, each
// drafted rule marks its contributing correction sessions as TargetFailure,
// replays through backtest.ReplayCandidate, and gates via compile.BuildSpec
// with OriginCorrection (P0). With no clean session to replay (a cold start
// included) the repository spec takes nothing and the rule is said to be
// skipped; the local spec stages it untrusted and says there is no control.
func applyCorrections(ps []learn.CorrectionProposal, local bool, stdout io.Writer) error {
	var rawRules []spec.Rule
	for _, p := range ps {
		if p.DraftRule != nil {
			r := *p.DraftRule
			r.Origin = &spec.RuleOrigin{SourceKind: spec.OriginCorrection}
			rawRules = append(rawRules, r)
		}
	}
	if len(rawRules) == 0 {
		_, err := fmt.Fprintf(stdout, "no rule is drafted, so nothing was written: a rule needs one act corrected in %d sessions on %d days, "+
			"in the sessions `rashomon learn mine` has read\n", learn.CorrectionSessions, learn.CorrectionDays)
		return err
	}
	root, sessions, scope, err := recordedSessions()
	if err != nil {
		return err
	}
	path, err := specTargetHere(local)
	if err != nil {
		return err
	}
	byRule := correctionSessionsByRule()
	f, blocked, accepted, err := gateCorrectionDrafts(rawRules, root, scope, sessions, byRule, local)
	if err != nil {
		return err
	}
	if len(f.Rules) == 0 {
		return reportRejectedCorrections(blocked, path, stdout)
	}
	if err := upsertSpecFile(path, f); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %d drafted rules to %s:\n", len(f.Rules), shown(path))
	for _, r := range f.Rules {
		fmt.Fprintf(stdout, "    %s (%s): %s\n", r.ID, r.Kind, r.Why)
	}
	for _, a := range accepted {
		if a.score.CleanSessions == 0 { // the local spec alone takes such a rule
			fmt.Fprintf(stdout, "warning: cold-start n=0 clean sessions for %s [evidence_status=%s, upper_fpr_95=%.3f]; staged untrusted — run rashomon bodies on and rashomon spec backtest before trusting\n",
				a.id, a.status, a.upperFPR95)
		}
		if a.score.CleanSessions+a.score.TargetSessions == 0 {
			continue
		}
		fmt.Fprintf(stdout, "replayed %s [evidence_status=%s, true_hits=%d, false_blocks=%d, clean_sessions=%d, upper_fpr_95=%.3f]\n",
			a.id, a.status, a.score.TrueHits, a.score.FalseBlocks, a.score.CleanSessions, a.upperFPR95)
	}
	for _, b := range blocked {
		warnStaleRule(path, b.id, stdout)
		fmt.Fprintf(stdout, "skipped %s [evidence_status=%s, false_blocks=%d, true_hits=%d, clean_sessions=%d, upper_fpr_95=%.3f]\n",
			b.id, b.status, b.score.FalseBlocks, b.score.TrueHits, b.score.CleanSessions, b.upperFPR95)
	}
	return sayTrustNext(path, stdout)
}

type scoredCorrection struct {
	id         string
	status     string
	upperFPR95 float64
	score      compile.ReplayScore
}

// withV5Sessions is sessions, the transcript copies' own, with each session of
// the project at root the store recorded and no copy holds, where its records
// decide f (backtest.CanFastPathV5). Those records are of scope v5, so with one
// the replay is at it: at v4 a scratch store would withhold the very paths.
func withV5Sessions(f spec.File, root, scope string, sessions []backtest.SessionTranscript) ([]backtest.SessionTranscript, string, error) {
	if !backtest.CanFastPathV5(f) {
		return sessions, scope, nil
	}
	st, err := openStoreForRead()
	if errors.Is(err, store.ErrNoStore) {
		return sessions, scope, nil
	}
	if err != nil {
		return nil, "", err
	}
	recorded, err := backtest.LoadV5Sessions(st, root, f)
	if err != nil {
		return nil, "", err
	}
	have := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		have[s.ID] = true
	}
	all := slices.Clone(sessions)
	for _, s := range recorded {
		if !have[s.ID] {
			have[s.ID] = true
			all, scope = append(all, s), store.RecordScopeV5
		}
	}
	return all, scope, nil
}

// gateCorrectionDrafts replays each rule alone over the sessions that decide it
// and is the spec of those that pass. A rule for the repository passes as a
// mined one does (compile.PassesGate). One for the person's local spec may
// stop no clean session either, and where a session on record is the one it
// was corrected in, it must stop that.
func gateCorrectionDrafts(rules []spec.Rule, root, scope string, sessions []backtest.SessionTranscript, byRule map[string]map[string]bool, local bool) (spec.File, []scoredCorrection, []scoredCorrection, error) {
	origin := spec.RuleOrigin{SourceKind: spec.OriginCorrection}
	var drafts []compile.Candidate
	var blocked, accepted []scoredCorrection
	for i := range rules {
		r := rules[i]
		r.Origin = &origin
		single := spec.File{RashomonSpec: 1, Rules: []spec.Rule{r}}
		ruleSessions, ruleScope, err := withV5Sessions(single, root, scope, slices.Clone(sessions))
		if err != nil {
			return spec.File{}, nil, nil, err
		}
		contrib := byRule[r.ID]
		for j := range ruleSessions {
			if contrib[ruleSessions[j].ID] {
				ruleSessions[j].TargetFailure = true
			}
		}
		score, err := backtest.ReplayCandidate(single, root, ruleScope, ruleSessions)
		if err != nil {
			return spec.File{}, nil, nil, err
		}
		a := backtest.AssessEvidence(score)
		sc := scoredCorrection{id: r.ID, status: a.Status, upperFPR95: a.UpperFPR95, score: score}
		c := compile.Candidate{Rule: &r, Origin: origin, Score: &score}
		passes := compile.PassesGate(&c.Origin, score)
		if local {
			// The rule keeps its correction origin; the candidate names none,
			// or BuildSpec would hold it to the repository's gate.
			c.Origin = spec.RuleOrigin{}
			passes = score.FalseBlocks == 0 && (score.TrueHits >= 1 || score.TargetSessions == 0)
		}
		if !passes {
			blocked = append(blocked, sc)
			continue
		}
		accepted = append(accepted, sc)
		drafts = append(drafts, c)
	}
	f, err := compile.BuildSpec(drafts)
	return f, blocked, accepted, err
}

func warnStaleRule(path, id string, stdout io.Writer) {
	if existing, err := readSpecFile(path); err == nil {
		if slices.ContainsFunc(existing.Rules, func(r spec.Rule) bool { return r.ID == id }) {
			fmt.Fprintf(stdout, "warning: existing staged rule %s in %s was not updated; remove it before trusting\n", id, shown(path))
		}
	}
}

func reportRejectedCorrections(blocked []scoredCorrection, path string, stdout io.Writer) error {
	conflicts, uncontrolled, total := 0, 0, 0
	for _, b := range blocked {
		total = max(total, b.score.TargetSessions+b.score.CleanSessions)
		if b.score.FalseBlocks > 0 {
			conflicts++
		}
		if b.score.CleanSessions == 0 && (b.score.TrueHits >= 1 || b.score.TargetSessions == 0) {
			uncontrolled++
		}
		warnStaleRule(path, b.id, stdout)
		fmt.Fprintf(stdout, "skipped %s [evidence_status=%s, false_blocks=%d, true_hits=%d, clean_sessions=%d, upper_fpr_95=%.3f]\n",
			b.id, b.status, b.score.FalseBlocks, b.score.TrueHits, b.score.CleanSessions, b.upperFPR95)
	}
	if conflicts > 0 {
		return fmt.Errorf("nothing was written: %d drafted rule(s) conflicted with recorded clean sessions across %d transcript(s)", conflicts, total)
	}
	if uncontrolled > 0 {
		return fmt.Errorf("nothing was written: %d drafted rule(s) have insufficient clean controls across %d transcript(s); run rashomon bodies on, record sessions without the failure, and apply again", uncontrolled, total)
	}
	return fmt.Errorf("nothing was written: drafted correction rule(s) matched no recorded failure across %d transcript(s); use rashomon spec lock or rashomon spec backtest --failure-session", total)
}

// sayTrustNext says what makes the spec at path count.
func sayTrustNext(path string, stdout io.Writer) error {
	_, err := fmt.Fprintf(stdout, "run rashomon spec trust %s to activate it\n", shellWord(path))
	return err
}
