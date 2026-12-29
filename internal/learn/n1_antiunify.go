package learn

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// ColdStartUpper95 is U_95(0, 1) = 1 - 0.05^1 = 0.95 at N=1 cold start.
const ColdStartUpper95 = 0.95

// N1MaxFPR95 is the maximum 95% Clopper-Pearson upper FPR bound permitted for
// promoting an N=1 draft rule past advisory to blocking.
const N1MaxFPR95 = 0.10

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

type astNode struct {
	kind, label string
	children    []astNode
}
type holePair struct{ bad, good astNode }

// AntiUnify performs structural AST/token anti-unification (Plotkin LGG).
func AntiUnify(bad, good string) AntiUnifyResult {
	au, _ := antiUnifyInternal(bad, good)
	return au
}

func antiUnifyInternal(bad, good string) (AntiUnifyResult, string) {
	bad, good = strings.TrimSpace(bad), strings.TrimSpace(good)
	if bad == "" {
		return AntiUnifyResult{}, ""
	}
	holes, holeList, pairs := map[string]int{}, []AntiUnifyHole(nil), []holePair(nil)
	tBad, sBad := parseAnyAST(bad)
	if good == "" {
		gen := generalizeSingle(tBad, true, holes, &holeList, &pairs)
		r := renderAST(gen, nil, nil, 0, false, false)
		patSrc := renderAST(gen, nil, nil, 0, false, true)
		return AntiUnifyResult{GeneralizedBad: r, Invariant: r, Mode: tBad.kind, Holes: holeList, ASTStructured: sBad}, patSrc
	}
	tGood, sGood := parseAnyAST(good)
	lgg := lggTrees(tBad, tGood, holes, &holeList, &pairs)
	var disc []string
	for _, h := range holeList {
		if h.Bad != "" && !slices.Contains(disc, h.Bad) {
			disc = append(disc, h.Bad)
		}
	}
	au := AntiUnifyResult{
		GeneralizedBad:  renderAST(lgg, holeList, pairs, -1, false, false),
		GeneralizedGood: renderAST(lgg, holeList, pairs, 1, false, false),
		Invariant:       renderAST(lgg, nil, nil, 0, false, false),
		Mode:            tBad.kind,
		Holes:           holeList,
		Discriminating:  disc,
		ASTStructured:   sBad && sGood,
	}
	patSrc := renderAST(lgg, holeList, pairs, -1, false, true)
	return au, patSrc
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
	if secretshape.Secretish(ep.Bad) || secretshape.Secretish(ep.Good) {
		return N1Draft{}, errN1Barred
	}
	au, patSrc := antiUnifyInternal(ep.Bad, ep.Good)
	rule, err := buildN1Rule(ep, au, patSrc)
	if err != nil {
		return N1Draft{}, err
	}
	draft := applyN1Evidence(N1Draft{Rule: rule, AntiUnify: au}, score)
	return draft, screenAndValidateN1(&draft)
}

// EvaluateN1Replay gates promotion past advisory on FalseBlocks == 0,
// TrueHits >= 1, and UpperFPR95 <= N1MaxFPR95.
func EvaluateN1Replay(d N1Draft, score compile.ReplayScore, promoteToBlocking bool) N1Draft {
	out := applyN1Evidence(d, &score)
	if promoteToBlocking && out.PassesReplayGate && score.FalseBlocks == 0 && out.UpperFPR95 <= N1MaxFPR95 {
		out.Enforcement = N1Blocking
		out.Rule.Why = clipRunes(fmt.Sprintf("N=1 anti-unified rule (replay verified: n %d, U95 %.2f <= %.2f).", out.CleanSessions, out.UpperFPR95, N1MaxFPR95), spec.MaxWhyRunes)
		renderN1Labels(&out)
	}
	return out
}

func applyN1Evidence(d N1Draft, score *compile.ReplayScore) N1Draft {
	d.ColdStartUpper95, d.Enforcement = ColdStartUpper95, N1Advisory
	if score == nil || score.CleanSessions <= 0 {
		d.EvidenceStatus, d.UpperFPR95, d.PassesReplayGate = N1EvidenceColdStart, 1.0, false
		if score != nil {
			d.FalseBlocks, d.TrueHits = score.FalseBlocks, score.TrueHits
			if score.FalseBlocks > 0 {
				d.EvidenceStatus = N1EvidenceConflict
				d.Rule.Why = clipRunes(fmt.Sprintf("N=1 anti-unified rule in conflict (%d false blocks); kept advisory.", score.FalseBlocks), spec.MaxWhyRunes)
			}
		}
	} else {
		d.FalseBlocks, d.CleanSessions, d.TrueHits = score.FalseBlocks, score.CleanSessions, score.TrueHits
		d.UpperFPR95 = ClopperPearsonUpper95(score.FalseBlocks, score.CleanSessions)
		d.PassesReplayGate = score.FalseBlocks == 0 && score.TrueHits >= 1 && d.UpperFPR95 <= N1MaxFPR95
		d.EvidenceStatus = N1EvidenceUnmatched
		switch {
		case score.FalseBlocks > 0:
			d.EvidenceStatus = N1EvidenceConflict
			d.Rule.Why = clipRunes(fmt.Sprintf("N=1 anti-unified rule in conflict (%d false blocks); kept advisory.", score.FalseBlocks), spec.MaxWhyRunes)
		case d.PassesReplayGate:
			d.EvidenceStatus = N1EvidenceReplayVerified
		case score.TrueHits >= 1:
			d.EvidenceStatus = N1EvidenceColdStart
		}
	}
	renderN1Labels(&d)
	return d
}

func renderN1Labels(d *N1Draft) {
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
}

// CompileN1FromRows synthesizes initial advisory N=1 drafts from kept correction rows,
// retiring the 3 sessions x 2 UTC days cold-start wait for generating a draft rule.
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
		if k.Act.Class == trace.ActExec && k.Act.Program != "" {
			badExtra := unmaskedWords(slices.Concat(r.Removed, r.Flags))
			goodExtra := unmaskedWords(r.Added)
			if len(badExtra) == 0 && len(goodExtra) == 0 {
				// Never collapse an exec correction to bare program + verb.
				continue
			}
			ep.Bad = strings.TrimSpace(k.Act.Program + " " + k.Act.Verb + " " + strings.Join(badExtra, " "))
			if len(goodExtra) > 0 {
				ep.Good = strings.TrimSpace(k.Act.Program + " " + k.Act.Verb + " " + strings.Join(goodExtra, " "))
			}
		}
		if d, err := CompileN1(ep, nil); err == nil && !seen[d.Rule.ID] {
			seen[d.Rule.ID], drafts = true, append(drafts, d)
		}
	}
	return drafts
}

// evaluateN1Drafts scores synthesized N=1 drafts against mined episode rows via
// EvaluateN1Replay without auto-promoting past advisory.
func evaluateN1Drafts(drafts []N1Draft, rows []episodeRow) []N1Draft {
	if len(drafts) == 0 || len(rows) == 0 {
		return drafts
	}
	type sessObs struct {
		cmds      []string
		paths     []string
		corrs     []string
		corrPaths []string
	}
	bySession := map[string]*sessObs{}
	var sessOrder []string
	for _, r := range rows {
		so := bySession[r.Session]
		if so == nil {
			so = &sessObs{}
			bySession[r.Session] = so
			sessOrder = append(sessOrder, r.Session)
		}
		k := correctedAct(r.Key)
		if k.Act.Class == trace.ActExec && k.Act.Program != "" {
			extra := unmaskedWords(r.Removed)
			if len(extra) == 0 {
				extra = unmaskedWords(r.Flags)
			}
			cmd := strings.TrimSpace(k.Act.Program + " " + k.Act.Verb + " " + strings.Join(extra, " "))
			if r.Key.Kind == episode.Correction {
				so.corrs = append(so.corrs, cmd)
			} else {
				so.cmds = append(so.cmds, cmd)
				if goodExtra := unmaskedWords(r.Added); len(goodExtra) > 0 {
					so.cmds = append(so.cmds, strings.TrimSpace(k.Act.Program+" "+k.Act.Verb+" "+strings.Join(goodExtra, " ")))
				}
			}
		} else if k.Scope.Dir != "" {
			p := k.Scope.Dir + "/x"
			if r.Key.Kind == episode.Correction {
				so.corrPaths = append(so.corrPaths, p)
			} else {
				so.paths = append(so.paths, p)
			}
		}
	}
	out := make([]N1Draft, len(drafts))
	for i, d := range drafts {
		var score compile.ReplayScore
		for _, sid := range sessOrder {
			so := bySession[sid]
			hitCorr := false
			if d.Rule.Command != nil {
				for _, cmd := range so.corrs {
					if matchesN1Command(d.Rule.Command, cmd) {
						hitCorr = true
						break
					}
				}
			}
			if !hitCorr && d.Rule.Command == nil && len(d.Rule.Paths) > 0 {
				for _, p := range so.corrPaths {
					if d.Rule.Covers(p) {
						hitCorr = true
						break
					}
				}
			}
			if hitCorr {
				score.TargetSessions++
				score.TrueHits++
				continue
			}
			if len(so.corrs) == 0 && len(so.corrPaths) == 0 && len(so.cmds) == 0 && len(so.paths) == 0 {
				continue
			}
			score.CleanSessions++
			falseHit := false
			if d.Rule.Command != nil {
				for _, cmd := range so.cmds {
					if matchesN1Command(d.Rule.Command, cmd) {
						falseHit = true
						break
					}
				}
			}
			if !falseHit && len(d.Rule.Paths) > 0 {
				for _, p := range so.paths {
					if d.Rule.Covers(p) {
						falseHit = true
						break
					}
				}
			}
			if falseHit {
				score.FalseBlocks++
			}
		}
		out[i] = EvaluateN1Replay(d, score, false)
	}
	return out
}

func unmaskedWords(in []string) []string {
	var out []string
	for _, w := range in {
		if w != "" && !strings.Contains(w, hiddenWord) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func buildN1Rule(ep CorrectionEpisode, au AntiUnifyResult, patSrc string) (spec.Rule, error) {
	ref := ep.SessionID
	if ep.ID != "" {
		ref = ep.ID
	}
	r := spec.Rule{
		Why: "N=1 human correction anti-unified rule (advisory at cold start until replay FalseBlocks==0).", HardControl: "Advisory check: verify with the human or prefer the corrected form before proceeding.",
		Languages: ep.Languages, Origin: &spec.RuleOrigin{SourceKind: spec.OriginCorrection, SourceRef: clipRunes(ref, spec.MaxWhyRunes)},
	}
	if ep.Good != "" {
		alt := strings.TrimSpace(au.GeneralizedGood)
		if alt == "" {
			alt = strings.TrimSpace(ep.Good)
		}
		r.Alternative = clipRunes("Use "+alt+" instead.", spec.MaxAlternativeRunes)
	}
	if ep.Act.Class == trace.ActExec || ep.Kind == "command" || (au.Mode == "cmd" && ep.FilePath == "" && !au.ASTStructured) {
		cm := commandMatchFromEpisode(ep)
		if cm == nil || len(cm.Argv) == 0 {
			return spec.Rule{}, errN1Empty
		}
		badCmd := strings.TrimSpace(ep.Bad)
		if badCmd == "" {
			badCmd = strings.TrimSpace(ep.Act.Program + " " + ep.Act.Verb)
		}
		if len(strings.Fields(badCmd)) > len(cm.Argv) && len(cm.Flags) == 0 && len(cm.FlagValues) == 0 && len(cm.RequireFlags) == 0 {
			return spec.Rule{}, errN1Invalid
		}
		if !matchesN1Command(cm, badCmd) || (strings.TrimSpace(ep.Good) != "" && matchesN1Command(cm, ep.Good)) {
			return spec.Rule{}, errN1Invalid
		}
		r.Kind, r.Command, r.ID = string(spec.ForbidCommand), cm, n1RuleID("n1-cmd", strings.Join(cm.Argv, "-")+"-"+strings.Join(cm.Flags, "-"), ep.Bad+ep.Good)
		return r, nil
	}
	if ep.Bad == "" && (ep.Scope.Dir != "" || ep.FilePath != "") {
		pat := ep.FilePath
		if pat == "" {
			pat = ep.Scope.Dir + "/**"
		}
		r.Kind, r.Paths, r.ID = string(spec.ProtectPath), []string{pat}, n1RuleID("n1-path", pat, ep.FilePath+ep.Scope.Dir)
		return r, nil
	}
	pat, err := compileAntiUnifyRegex(patSrc, ep.Bad, ep.Good)
	if err != nil {
		return spec.Rule{}, err
	}
	r.Kind, r.Pattern, r.ID = string(spec.ForbidCode), pat, n1RuleID("n1-code", au.Invariant, ep.Bad+ep.Good)
	if ep.FilePath != "" {
		r.Paths = []string{ep.FilePath}
	}
	return r, nil
}
