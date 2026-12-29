package learn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// ColdStartUpper95 is U_95(0, 1) = 1 - 0.05^1 = 0.95 at N=1 cold start.
const ColdStartUpper95 = 0.95

// N1MatureCleanSessions matches backtest.MatureCleanSessions (30 clean sessions
// with 0 false blocks holds U_95 under 10%) so N=1 drafts cannot promote to
// blocking on a single clean session.
const N1MatureCleanSessions = 30

// maxN1InputBytes bounds Bad/Good correction snippets before AST parsing.
const maxN1InputBytes = 4096

const (
	N1Advisory               = "advisory"
	N1Blocking               = "blocking"
	N1EvidenceColdStart      = "advisory_cold_start"
	N1EvidenceConflict       = "conflict"
	N1EvidenceReplayVerified = "replay_verified"
	N1EvidenceUnmatched      = "unmatched_target"
)

type CorrectionEpisode struct {
	ID, SessionID, Kind, Bad, Good, FilePath string
	Languages                                []string
	Act                                      episode.ActSig
	Scope                                    episode.Scope
}

type AntiUnifyHole struct {
	Var  string `json:"var"`
	Kind string `json:"kind"`
	Bad  string `json:"bad"`
	Good string `json:"good,omitempty"`
}

type AntiUnifyResult struct {
	GeneralizedBad  string          `json:"generalized_bad"`
	GeneralizedGood string          `json:"generalized_good,omitempty"`
	Invariant       string          `json:"invariant"`
	Mode            string          `json:"mode"`
	Holes           []AntiUnifyHole `json:"holes,omitempty"`
	Discriminating  []string        `json:"discriminating,omitempty"`
	ASTStructured   bool            `json:"ast_structured"`
}

type N1Draft struct {
	Rule             spec.Rule       `json:"rule"`
	AntiUnify        AntiUnifyResult `json:"anti_unify"`
	Enforcement      string          `json:"enforcement"`
	EvidenceStatus   string          `json:"evidence_status"`
	UpperFPR95       float64         `json:"upper_fpr_95"`
	ColdStartUpper95 float64         `json:"cold_start_upper_95"`
	FalseBlocks      int             `json:"false_blocks"`
	CleanSessions    int             `json:"clean_sessions"`
	TrueHits         int             `json:"true_hits"`
	PassesReplayGate bool            `json:"passes_replay_gate"`
	AdvisoryGuidance string          `json:"advisory_guidance"`
	SkillMarkdown    string          `json:"skill_markdown"`
}

var (
	errN1Empty   = errors.New("learn: n1 correction requires bad pattern or act")
	errN1Barred  = errors.New("learn: n1 rule text is secret-shaped or names a host")
	errN1Invalid = errors.New("learn: n1 synthesized rule failed spec validation")
)

// AntiUnify performs structural AST/token anti-unification (Plotkin LGG).
func AntiUnify(bad, good string) AntiUnifyResult {
	au, _ := antiUnifyState(bad, good)
	return au
}

// ClopperPearsonUpper95 returns the exact one-sided 95% Clopper-Pearson upper FPR bound.
func ClopperPearsonUpper95(falseBlocks, cleanSessions int) float64 {
	if cleanSessions <= 0 || falseBlocks >= cleanSessions {
		return 1.0
	}
	if falseBlocks <= 0 {
		return 1.0 - math.Pow(0.05, 1.0/float64(cleanSessions))
	}
	lo, hi := float64(falseBlocks)/float64(cleanSessions), 1.0
	lgN, _ := math.Lgamma(float64(cleanSessions + 1))
	for range 64 {
		mid, sum := 0.5*(lo+hi), 0.0
		logP, logQ := math.Log(mid), math.Log1p(-mid)
		for i := 0; i <= falseBlocks; i++ {
			lgI, _ := math.Lgamma(float64(i + 1))
			lgNI, _ := math.Lgamma(float64(cleanSessions - i + 1))
			sum += math.Exp(lgN - lgI - lgNI + float64(i)*logP + float64(cleanSessions-i)*logQ)
		}
		if sum > 0.05 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

// CompileN1 compiles a single human correction into an N1Draft candidate spec.Rule.
func CompileN1(ep CorrectionEpisode, score *compile.ReplayScore) (N1Draft, error) {
	if strings.TrimSpace(ep.Bad) == "" && ep.Act.Program == "" && ep.Scope.Dir == "" && ep.FilePath == "" {
		return N1Draft{}, errN1Empty
	}
	if len(ep.Bad) > maxN1InputBytes || len(ep.Good) > maxN1InputBytes {
		return N1Draft{}, errN1Invalid
	}
	if secretshape.Secretish(ep.Bad) || secretshape.Secretish(ep.Good) {
		return N1Draft{}, errN1Barred
	}
	if refuseHostsText(ep.Bad) || refuseHostsText(ep.Good) {
		return N1Draft{}, errN1Barred
	}
	au, st := antiUnifyState(ep.Bad, ep.Good)
	rule, err := buildN1Rule(ep, au, st)
	if err != nil {
		return N1Draft{}, err
	}
	draft := applyN1Evidence(N1Draft{Rule: rule, AntiUnify: au}, score, false)
	return draft, screenAndValidateN1(&draft)
}

// EvaluateN1Replay gates promotion past advisory on FalseBlocks == 0,
// TrueHits >= 1, and CleanSessions >= N1MatureCleanSessions.
func EvaluateN1Replay(d N1Draft, score compile.ReplayScore, promoteToBlocking bool) N1Draft {
	return applyN1Evidence(d, &score, promoteToBlocking)
}

func applyN1Evidence(d N1Draft, score *compile.ReplayScore, promoteToBlocking bool) N1Draft {
	d.ColdStartUpper95, d.Enforcement = ColdStartUpper95, N1Advisory
	d.FalseBlocks, d.CleanSessions, d.TrueHits = 0, 0, 0
	if score == nil || score.CleanSessions <= 0 {
		d.EvidenceStatus, d.UpperFPR95, d.PassesReplayGate = N1EvidenceColdStart, 1.0, false
		if score != nil && score.FalseBlocks > 0 {
			d.FalseBlocks, d.TrueHits, d.EvidenceStatus = score.FalseBlocks, score.TrueHits, N1EvidenceConflict
		}
	} else {
		d.FalseBlocks, d.CleanSessions, d.TrueHits = score.FalseBlocks, score.CleanSessions, score.TrueHits
		d.UpperFPR95 = ClopperPearsonUpper95(score.FalseBlocks, score.CleanSessions)
		d.PassesReplayGate = score.FalseBlocks == 0 && score.TrueHits >= 1 && score.CleanSessions >= N1MatureCleanSessions
		switch {
		case score.FalseBlocks > 0:
			d.EvidenceStatus = N1EvidenceConflict
		case d.PassesReplayGate:
			d.EvidenceStatus = N1EvidenceReplayVerified
		case score.TrueHits >= 1:
			d.EvidenceStatus = N1EvidenceColdStart
		default:
			d.EvidenceStatus = N1EvidenceUnmatched
		}
	}
	if promoteToBlocking && d.PassesReplayGate && d.FalseBlocks == 0 {
		d.Enforcement = N1Blocking
	}
	d.Rule.Why = n1WhyFor(d)
	lbl := strings.ReplaceAll(d.EvidenceStatus, "_", " ")
	prefix := "Advisory"
	if d.Enforcement == N1Blocking {
		prefix = "Blocking"
	}
	d.AdvisoryGuidance = fmt.Sprintf("%s (%s, n %d, U95 %.2f, false blocks %d): %s", prefix, lbl, d.CleanSessions, d.UpperFPR95, d.FalseBlocks, d.Rule.HardControl)
	d.SkillMarkdown = fmt.Sprintf("<!-- rashomon:%s -->\n- [%s | %s | U95 %.2f] %s", d.Rule.ID, d.Enforcement, lbl, d.UpperFPR95, d.Rule.Why)
	if d.Rule.Alternative != "" {
		d.SkillMarkdown += " Prefer: " + d.Rule.Alternative
	}
	return d
}

func n1WhyFor(d N1Draft) string {
	switch {
	case d.EvidenceStatus == N1EvidenceConflict:
		return clipRunes(fmt.Sprintf("N=1 anti-unified rule in conflict (%d false blocks); kept advisory.", d.FalseBlocks), spec.MaxWhyRunes)
	case d.Enforcement == N1Blocking:
		return clipRunes(fmt.Sprintf("N=1 anti-unified rule replay-verified (%d clean sessions, 0 false blocks); promoted to blocking.", d.CleanSessions), spec.MaxWhyRunes)
	case d.EvidenceStatus == N1EvidenceReplayVerified:
		return clipRunes(fmt.Sprintf("N=1 anti-unified rule replay-verified (%d clean sessions, 0 false blocks); kept advisory.", d.CleanSessions), spec.MaxWhyRunes)
	default:
		return "N=1 human correction anti-unified rule (advisory at cold start until replay FalseBlocks==0)."
	}
}

// CompileN1FromRows synthesizes initial advisory N=1 drafts from kept correction rows,
// retiring the 3 sessions x 2 UTC days cold-start wait for generating a draft rule.
// Command corrections without a recorded diff (Removed/Added) are skipped so the
// miner never emits a whole-command ban claiming to be anti-unified.
func CompileN1FromRows(rows []episodeRow) (drafts []N1Draft) {
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Key.Kind != episode.Correction || r.Key.Detail == "block" {
			continue
		}
		k := correctedAct(r.Key)
		if sk, _, _ := shown(k, "", nil); sk != k || hideOdd(k.Act.Program) != k.Act.Program || hideOdd(k.Scope.Dir) != k.Scope.Dir {
			continue
		}
		ep := CorrectionEpisode{ID: r.ID, SessionID: r.Session, Kind: r.Key.Detail, Act: k.Act, Scope: k.Scope}
		if k.Act.Class == trace.ActExec {
			if k.Act.Program == "" || (len(r.Removed) == 0 && len(r.Added) == 0) {
				continue
			}
			prefix := strings.TrimSpace(k.Act.Program + " " + k.Act.Verb)
			ep.Bad = strings.TrimSpace(prefix + " " + strings.Join(r.Removed, " "))
			ep.Good = strings.TrimSpace(prefix + " " + strings.Join(r.Added, " "))
		}
		if d, err := CompileN1(ep, nil); err == nil && !seen[d.Rule.ID] {
			seen[d.Rule.ID], drafts = true, append(drafts, d)
		}
	}
	return drafts
}

func buildN1Rule(ep CorrectionEpisode, au AntiUnifyResult, st *auASTState) (spec.Rule, error) {
	ref := ep.SessionID
	if ep.ID != "" {
		ref = ep.ID
	}
	r := spec.Rule{
		Why:         "N=1 human correction anti-unified rule (advisory at cold start until replay FalseBlocks==0).",
		HardControl: "Advisory check: verify with the human or prefer the corrected form before proceeding.",
		Languages:   ep.Languages,
		Origin:      &spec.RuleOrigin{SourceKind: spec.OriginCorrection, SourceRef: clipRunes(ref, spec.MaxWhyRunes)},
	}
	if ep.Good != "" {
		alt := strings.TrimSpace(au.GeneralizedGood)
		if alt == "" {
			alt = strings.TrimSpace(ep.Good)
		}
		alt = sanitizeInlineText(alt)
		r.Alternative = clipRunes("Use "+alt+" instead.", spec.MaxAlternativeRunes)
	}
	if ep.Act.Class == trace.ActExec || ep.Kind == "command" || (au.Mode == "cmd" && ep.FilePath == "" && !au.ASTStructured && strings.TrimSpace(ep.Bad) != "" && isCommandShape(ep.Bad)) {
		return buildN1CommandRule(r, ep)
	}
	if strings.TrimSpace(ep.Bad) == "" && (ep.Scope.Dir != "" || ep.FilePath != "") {
		return buildN1PathRule(r, ep)
	}
	return buildN1CodeRule(r, ep, au, st)
}

func buildN1CommandRule(r spec.Rule, ep CorrectionEpisode) (spec.Rule, error) {
	argv, flags, req := commandMatchFromEpisode(ep)
	if len(argv) == 0 {
		return spec.Rule{}, errN1Empty
	}
	cmdMatch := &spec.CommandMatch{Argv: argv, Flags: flags, RequireFlags: req}
	badLine := strings.TrimSpace(ep.Bad)
	if badLine == "" {
		badLine = strings.Join(argv, " ")
	}
	if verify.MatchCommand(cmdMatch, badLine) != verify.Violation {
		return spec.Rule{}, errN1Invalid
	}
	if goodLine := strings.TrimSpace(ep.Good); goodLine != "" && verify.MatchCommand(cmdMatch, goodLine) != verify.NoRecordedViolation {
		return spec.Rule{}, errN1Invalid
	}
	r.Kind, r.Command = string(spec.ForbidCommand), cmdMatch
	r.ID = n1RuleID("n1-cmd", strings.Join(argv, "-")+"-"+strings.Join(flags, "-"), ep.Bad+ep.Good)
	return r, nil
}

func buildN1PathRule(r spec.Rule, ep CorrectionEpisode) (spec.Rule, error) {
	var pat string
	switch {
	case ep.FilePath != "":
		if ep.Act.Class != 0 && ep.Act.Class != trace.ActEdit && ep.Act.Class != trace.ActWrite {
			return spec.Rule{}, errN1Invalid
		}
		if !plainPathPattern(ep.FilePath) {
			return spec.Rule{}, errN1Invalid
		}
		pat = ep.FilePath
	case ep.Act.Class == trace.ActEdit || ep.Act.Class == trace.ActWrite:
		if !n1PlainDir(ep.Scope.Dir) {
			return spec.Rule{}, errN1Invalid
		}
		pat = ep.Scope.Dir + "/**"
	default:
		return spec.Rule{}, errN1Invalid
	}
	r.Kind, r.Paths = string(spec.ProtectPath), []string{pat}
	r.ID = n1RuleID("n1-path", pat, ep.FilePath+ep.Scope.Dir)
	return r, nil
}

func buildN1CodeRule(r spec.Rule, ep CorrectionEpisode, au AntiUnifyResult, st *auASTState) (spec.Rule, error) {
	pat, err := compileASTRegex(st, ep.Bad, ep.Good)
	if err != nil {
		return spec.Rule{}, err
	}
	r.Kind, r.Pattern = string(spec.ForbidCode), pat
	r.ID = n1RuleID("n1-code", au.Invariant, ep.Bad+ep.Good)
	switch {
	case ep.FilePath != "":
		r.Paths = []string{ep.FilePath}
	case n1PlainDir(ep.Scope.Dir):
		r.Paths = []string{ep.Scope.Dir + "/**"}
	default:
		r.Paths = []string{"**"}
	}
	return r, nil
}

func n1PlainDir(dir string) bool {
	return dir != "" && dir != "." && fs.ValidPath(dir) && !strings.ContainsAny(dir, `*?[]{}\`)
}

func plainPathPattern(p string) bool {
	return p != "" && p != "." && fs.ValidPath(strings.TrimPrefix(p, "/")) && !strings.ContainsAny(p, `[]{}\`)
}

// isCommandShape distinguishes shell invocations from non-Go code snippets that
// also fall back to the token scanner (e.g. `x := eval(y)`, `requests.get(...)`,
// multi-line statements).
func isCommandShape(src string) bool {
	if strings.ContainsAny(src, "\n;(){}") || strings.Contains(src, ":=") || strings.Contains(src, "==") {
		return false
	}
	return true
}

func commandMatchFromEpisode(ep CorrectionEpisode) (argv, flags, req []string) {
	badToks, goodToks := strings.Fields(ep.Bad), strings.Fields(ep.Good)
	if len(badToks) == 0 && ep.Act.Program != "" {
		badToks = append([]string{ep.Act.Program}, strings.Fields(ep.Act.Verb)...)
	}
	sawFlag := false
	diverged := false
	for i, tok := range badToks {
		if strings.HasPrefix(tok, "-") {
			sawFlag = true
			if !slices.Contains(goodToks, tok) && !slices.Contains(flags, tok) {
				flags = append(flags, tok)
			}
			continue
		}
		if sawFlag || diverged {
			continue
		}
		if i < len(goodToks) && strings.HasPrefix(goodToks[i], "-") {
			sawFlag = true
			continue
		}
		if len(goodToks) == 0 {
			if len(argv) < 3 {
				argv = append(argv, tok)
			}
			continue
		}
		if i < len(goodToks) && goodToks[i] == tok {
			if len(argv) < 6 {
				argv = append(argv, tok)
			}
			continue
		}
		argv = append(argv, tok)
		diverged = true
	}
	if len(argv) == 0 && len(badToks) > 0 && !strings.HasPrefix(badToks[0], "-") {
		argv = []string{badToks[0]}
	}
	if len(flags) == 0 && !diverged {
		for _, tok := range goodToks {
			if strings.HasPrefix(tok, "-") && !slices.Contains(badToks, tok) && !slices.Contains(req, tok) {
				req = append(req, tok)
			}
		}
	}
	return argv, flags, req
}

func screenAndValidateN1(d *N1Draft) error {
	// ep.Bad and ep.Good are already screened by secretshape.Secretish in
	// CompileN1; do not pass regex syntax (Pattern) or the HTML comment ID
	// marker in SkillMarkdown to the entropy scanner.
	for _, txt := range []string{d.Rule.Why, d.Rule.HardControl, d.Rule.Alternative, d.AdvisoryGuidance} {
		if secretshape.Secretish(txt) {
			return errN1Barred
		}
	}
	for _, txt := range []string{d.Rule.Why, d.Rule.HardControl, d.Rule.Alternative, d.AdvisoryGuidance, d.SkillMarkdown} {
		if refuseHostsText(txt) {
			return errN1Barred
		}
	}
	if d.Rule.Command != nil {
		for _, words := range [][]string{d.Rule.Command.Argv, d.Rule.Command.Flags, d.Rule.Command.RequireFlags} {
			if compile.Gone(words, hiddenWord) {
				return errN1Barred
			}
			for _, w := range words {
				if refuseHostsText(w) {
					return errN1Barred
				}
			}
		}
	}
	if compile.Gone(d.Rule.Paths, hiddenWord) {
		return errN1Barred
	}
	for _, p := range d.Rule.Paths {
		if refuseHostsText(p) {
			return errN1Barred
		}
	}
	b, err := json.Marshal(spec.File{RashomonSpec: 1, Rules: []spec.Rule{d.Rule}})
	if err == nil {
		_, _, err = spec.Parse(b)
	}
	return err
}

// refuseHostsText runs slot.RefuseHosts on s and on s with string quotes
// replaced by spaces so quoted hostnames (e.g. `dial("db.corp:8443")`) are
// screened alongside bare host tokens.
func refuseHostsText(s string) bool {
	if slot.RefuseHosts(s) != nil {
		return true
	}
	cleaned := strings.NewReplacer(`"`, " ", `'`, " ", "`", " ").Replace(s)
	return slot.RefuseHosts(cleaned) != nil
}

// sanitizeInlineText collapses newlines and control characters so synthesized
// Alternative strings satisfy spec.Parse's no-control-character invariant.
func sanitizeInlineText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "; ")
	s = strings.ReplaceAll(s, "\n", "; ")
	s = strings.ReplaceAll(s, "\r", "; ")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func n1RuleID(prefix, slug, seed string) string {
	sum := sha256.Sum256([]byte(prefix + "\x00" + slug + "\x00" + seed))
	tail, head := "-"+hex.EncodeToString(sum[:4]), strings.Builder{}
	head.WriteString(prefix)
	for _, c := range strings.ToLower(slug) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			if head.Len() == len(prefix) {
				head.WriteByte('-')
			}
			head.WriteRune(c)
		} else if head.Len() > len(prefix) && head.String()[head.Len()-1] != '-' {
			head.WriteByte('-')
		}
		if head.Len() >= spec.MaxIDBytes-len(tail) {
			break
		}
	}
	return strings.TrimRight(head.String(), "-") + tail
}

func clipRunes(s string, limit int) string {
	if runes := []rune(s); len(runes) > limit && limit > 0 {
		return string(runes[:limit])
	}
	return s
}
