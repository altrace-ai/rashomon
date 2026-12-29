package learn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// ColdStartUpper95 is U_95(0, 1) = 1 - 0.05^1 = 0.95 at N=1 cold start.
const ColdStartUpper95 = 0.95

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
	bad, good = strings.TrimSpace(bad), strings.TrimSpace(good)
	if bad == "" {
		return AntiUnifyResult{}
	}
	holes, holeList, pairs := map[string]int{}, []AntiUnifyHole(nil), []holePair(nil)
	tBad, sBad := parseAnyAST(bad)
	if good == "" {
		r := renderAST(generalizeSingle(tBad, true, holes, &holeList, &pairs), nil, nil, 0, false)
		return AntiUnifyResult{GeneralizedBad: r, Invariant: r, Mode: tBad.kind, Holes: holeList, ASTStructured: sBad}
	}
	tGood, sGood := parseAnyAST(good)
	lgg := lggTrees(tBad, tGood, holes, &holeList, &pairs)
	var disc []string
	for _, h := range holeList {
		if h.Bad != "" && !slices.Contains(disc, h.Bad) {
			disc = append(disc, h.Bad)
		}
	}
	return AntiUnifyResult{
		GeneralizedBad: renderAST(lgg, holeList, pairs, -1, false), GeneralizedGood: renderAST(lgg, holeList, pairs, 1, false),
		Invariant: renderAST(lgg, nil, nil, 0, false), Mode: tBad.kind, Holes: holeList, Discriminating: disc, ASTStructured: sBad && sGood,
	}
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
	au := AntiUnify(ep.Bad, ep.Good)
	rule, err := buildN1Rule(ep, au)
	if err != nil {
		return N1Draft{}, err
	}
	draft := applyN1Evidence(N1Draft{Rule: rule, AntiUnify: au}, score)
	return draft, screenAndValidateN1(&draft)
}

// EvaluateN1Replay gates promotion past advisory on FalseBlocks == 0 and TrueHits >= 1.
func EvaluateN1Replay(d N1Draft, score compile.ReplayScore, promoteToBlocking bool) N1Draft {
	out := applyN1Evidence(d, &score)
	if promoteToBlocking && out.PassesReplayGate && score.FalseBlocks == 0 {
		out.Enforcement = N1Blocking
	}
	return out
}

func applyN1Evidence(d N1Draft, score *compile.ReplayScore) N1Draft {
	d.ColdStartUpper95, d.Enforcement = ColdStartUpper95, N1Advisory
	if score == nil || score.CleanSessions <= 0 {
		d.EvidenceStatus, d.UpperFPR95, d.PassesReplayGate = N1EvidenceColdStart, 1.0, false
		if score != nil && score.FalseBlocks > 0 {
			d.FalseBlocks, d.TrueHits, d.EvidenceStatus = score.FalseBlocks, score.TrueHits, N1EvidenceConflict
			d.Rule.Why = clipRunes(fmt.Sprintf("N=1 anti-unified rule in conflict (%d false blocks); kept advisory.", score.FalseBlocks), spec.MaxWhyRunes)
		}
	} else {
		d.FalseBlocks, d.CleanSessions, d.TrueHits = score.FalseBlocks, score.CleanSessions, score.TrueHits
		d.UpperFPR95 = ClopperPearsonUpper95(score.FalseBlocks, score.CleanSessions)
		d.PassesReplayGate = score.FalseBlocks == 0 && score.TrueHits >= 1
		d.EvidenceStatus = N1EvidenceUnmatched
		if score.FalseBlocks > 0 {
			d.EvidenceStatus = N1EvidenceConflict
		} else if d.PassesReplayGate {
			d.EvidenceStatus = N1EvidenceReplayVerified
		}
	}
	lbl := strings.ReplaceAll(d.EvidenceStatus, "_", " ")
	d.AdvisoryGuidance = fmt.Sprintf("Advisory (%s, n %d, U95 %.2f, false blocks %d): %s", lbl, d.CleanSessions, d.UpperFPR95, d.FalseBlocks, d.Rule.HardControl)
	d.SkillMarkdown = fmt.Sprintf("<!-- rashomon:%s -->\n- [%s | %s | U95 %.2f] %s", d.Rule.ID, d.Enforcement, lbl, d.UpperFPR95, d.Rule.Why)
	if d.Rule.Alternative != "" {
		d.SkillMarkdown += " Prefer: " + d.Rule.Alternative
	}
	return d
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
			ep.Bad = strings.TrimSpace(k.Act.Program + " " + k.Act.Verb + " " + strings.Join(r.Removed, " "))
			if len(r.Added) > 0 {
				ep.Good = strings.TrimSpace(k.Act.Program + " " + k.Act.Verb + " " + strings.Join(r.Added, " "))
			}
		}
		if d, err := CompileN1(ep, nil); err == nil && !seen[d.Rule.ID] {
			seen[d.Rule.ID], drafts = true, append(drafts, d)
		}
	}
	return drafts
}

func buildN1Rule(ep CorrectionEpisode, au AntiUnifyResult) (spec.Rule, error) {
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
		argv, flags, req := commandMatchFromEpisode(ep)
		if len(argv) == 0 {
			return spec.Rule{}, errN1Empty
		}
		r.Kind, r.Command, r.ID = string(spec.ForbidCommand), &spec.CommandMatch{Argv: argv, Flags: flags, RequireFlags: req}, n1RuleID("n1-cmd", strings.Join(argv, "-")+"-"+strings.Join(flags, "-"), ep.Bad+ep.Good)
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
	pat, err := compileAntiUnifyRegex(au, ep.Bad)
	if err != nil {
		return spec.Rule{}, err
	}
	r.Kind, r.Pattern, r.ID = string(spec.ForbidCode), pat, n1RuleID("n1-code", au.Invariant, ep.Bad+ep.Good)
	if ep.FilePath != "" {
		r.Paths = []string{ep.FilePath}
	}
	return r, nil
}

func commandMatchFromEpisode(ep CorrectionEpisode) (argv, flags, req []string) {
	badToks, goodToks := strings.Fields(ep.Bad), strings.Fields(ep.Good)
	if len(badToks) == 0 && ep.Act.Program != "" {
		badToks = append([]string{ep.Act.Program}, strings.Fields(ep.Act.Verb)...)
	}
	for _, tok := range badToks {
		if strings.HasPrefix(tok, "-") && !slices.Contains(goodToks, tok) && !slices.Contains(flags, tok) {
			flags = append(flags, tok)
		} else if !strings.HasPrefix(tok, "-") && len(argv) < 3 && (len(goodToks) == 0 || slices.Contains(goodToks, tok) || len(argv) == 0) {
			argv = append(argv, tok)
		}
	}
	if len(argv) == 0 && len(badToks) > 0 {
		argv = []string{badToks[0]}
	}
	for _, tok := range goodToks {
		if strings.HasPrefix(tok, "-") && !slices.Contains(badToks, tok) && !slices.Contains(req, tok) {
			req = append(req, tok)
		}
	}
	return argv, flags, req
}

func compileAntiUnifyRegex(au AntiUnifyResult, rawBad string) (string, error) {
	src := au.GeneralizedBad
	if src == "" {
		src = rawBad
	}
	var b strings.Builder
	for i := 0; i < len(src); {
		if src[i] == '?' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9' {
			for i++; i < len(src) && src[i] >= '0' && src[i] <= '9'; i++ {
			}
			b.WriteString(`[^\n;]{1,64}`)
		} else if unicode.IsSpace(rune(src[i])) {
			for ; i < len(src) && unicode.IsSpace(rune(src[i])); i++ {
			}
			b.WriteString(`\s*`)
		} else {
			b.WriteString(regexp.QuoteMeta(src[i : i+1]))
			i++
		}
	}
	pat := b.String()
	if pat == "" || len(pat) > spec.MaxPatternBytes {
		return "", errN1Invalid
	}
	prog, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return "", err
	}
	if cprog, err := syntax.Compile(prog.Simplify()); err != nil || len(cprog.Inst) > spec.MaxPatternInstructions {
		return "", errN1Invalid
	}
	return pat, nil
}

func screenAndValidateN1(d *N1Draft) error {
	for _, txt := range []string{d.Rule.Why, d.Rule.HardControl, d.Rule.Alternative, d.AdvisoryGuidance} {
		if secretshape.Secretish(txt) {
			return errN1Barred
		}
	}
	if (d.Rule.Command != nil && compile.Gone(d.Rule.Command.Argv)) || compile.Gone(d.Rule.Paths) || slot.RefuseHosts(d.AdvisoryGuidance) != nil {
		return errN1Barred
	}
	b, err := json.Marshal(spec.File{RashomonSpec: 1, Rules: []spec.Rule{d.Rule}})
	if err == nil {
		_, _, err = spec.Parse(b)
	}
	return err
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

func parseAnyAST(src string) (astNode, bool) {
	if expr, err := parser.ParseExpr(src); err == nil && expr != nil {
		return goExprToNode(expr), true
	}
	if f, err := parser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() {\n"+src+"\n}\n", 0); err == nil && len(f.Decls) == 1 {
		if fn, ok := f.Decls[0].(*ast.FuncDecl); ok && fn.Body != nil && len(fn.Body.List) > 0 {
			return goExprToNode(fn.Body.List[0]), true
		}
	}
	toks := strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ", ",", " ").Replace(src))
	kids := make([]astNode, len(toks))
	for i, t := range toks {
		k := "ident"
		if strings.HasPrefix(t, "-") {
			k = "flag"
		} else if len(t) > 0 && (t[0] == '"' || t[0] == '\'' || t[0] == '`' || (t[0] >= '0' && t[0] <= '9')) {
			k = "lit"
		}
		kids[i] = astNode{kind: k, label: t}
	}
	return astNode{kind: "cmd", label: "cmd", children: kids}, false
}

func goExprToNode(node ast.Node) astNode {
	switch e := node.(type) {
	case *ast.ExprStmt:
		return goExprToNode(e.X)
	case *ast.Ident:
		return astNode{kind: "ident", label: e.Name}
	case *ast.BasicLit:
		return astNode{kind: "lit", label: e.Value}
	case *ast.SelectorExpr:
		return astNode{kind: "sel", label: e.Sel.Name, children: []astNode{goExprToNode(e.X)}}
	case *ast.CallExpr:
		kids := make([]astNode, 1+len(e.Args))
		kids[0] = goExprToNode(e.Fun)
		for i, a := range e.Args {
			kids[i+1] = goExprToNode(a)
		}
		return astNode{kind: "call", label: "()", children: kids}
	case *ast.BinaryExpr:
		return astNode{kind: "binop", label: e.Op.String(), children: []astNode{goExprToNode(e.X), goExprToNode(e.Y)}}
	default:
		return astNode{kind: "expr", label: fmt.Sprintf("%T", node)}
	}
}

func lggTrees(a, b astNode, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	if a.kind == b.kind && a.label == b.label && len(a.children) == len(b.children) {
		if len(a.children) == 0 {
			return a
		}
		kids := make([]astNode, len(a.children))
		for i := range a.children {
			kids[i] = lggTrees(a.children[i], b.children[i], holes, list, pairs)
		}
		return astNode{kind: a.kind, label: a.label, children: kids}
	}
	r := func(n astNode) string { return renderAST(n, nil, nil, 0, false) }
	if a.kind == "call" && b.kind == "call" && len(a.children) > 0 && len(b.children) > 0 && r(a.children[0]) == r(b.children[0]) {
		return astNode{kind: "call", label: "()", children: append([]astNode{a.children[0]}, lggFlat(a.children[1:], b.children[1:], r, holes, list, pairs)...)}
	}
	if a.kind == b.kind && (a.kind == "cmd" || a.kind == "seq") {
		return astNode{kind: a.kind, label: a.label, children: lggFlat(a.children, b.children, r, holes, list, pairs)}
	}
	return makeHole(a, b, holes, list, pairs)
}

func lggFlat(ac, bc []astNode, r func(astNode) string, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) (out []astNode) {
	for i, j := 0, 0; i < len(ac) || j < len(bc); {
		if i < len(ac) && j < len(bc) && r(ac[i]) == r(bc[j]) {
			out, i, j = append(out, ac[i]), i+1, j+1
		} else if i < len(ac) && j+1 < len(bc) && r(ac[i]) == r(bc[j+1]) {
			out, j = append(out, makeHole(astNode{}, bc[j], holes, list, pairs)), j+1
		} else if i+1 < len(ac) && j < len(bc) && r(ac[i+1]) == r(bc[j]) {
			out, i = append(out, makeHole(ac[i], astNode{}, holes, list, pairs)), i+1
		} else if i < len(ac) && j < len(bc) {
			out, i, j = append(out, lggTrees(ac[i], bc[j], holes, list, pairs)), i+1, j+1
		} else if i < len(ac) {
			out, i = append(out, makeHole(ac[i], astNode{}, holes, list, pairs)), i+1
		} else {
			out, j = append(out, makeHole(astNode{}, bc[j], holes, list, pairs)), j+1
		}
	}
	return out
}

func generalizeSingle(n astNode, keep bool, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	if !keep && (n.kind == "lit" || n.kind == "ident") {
		return makeHole(n, astNode{}, holes, list, pairs)
	}
	kids := make([]astNode, len(n.children))
	for i, ch := range n.children {
		kids[i] = generalizeSingle(ch, (n.kind == "call" && i == 0) || (n.kind == "cmd" && (i <= 1 || ch.kind == "flag")) || n.kind == "sel", holes, list, pairs)
	}
	return astNode{kind: n.kind, label: n.label, children: kids}
}

func makeHole(a, b astNode, holes map[string]int, list *[]AntiUnifyHole, pairs *[]holePair) astNode {
	rb, rg := renderAST(a, nil, nil, 0, false), renderAST(b, nil, nil, 0, false)
	key := rb + "\x00" + rg
	if idx, ok := holes[key]; ok {
		return astNode{kind: "hole", label: fmt.Sprintf("?%d", idx)}
	}
	idx, kind := len(*list), a.kind
	if kind == "" {
		kind = b.kind
	}
	v := fmt.Sprintf("?%d", idx)
	holes[key] = idx
	*list, *pairs = append(*list, AntiUnifyHole{Var: v, Kind: kind, Bad: rb, Good: rg}), append(*pairs, holePair{bad: a, good: b})
	return astNode{kind: "hole", label: v}
}

func renderAST(n astNode, holes []AntiUnifyHole, pairs []holePair, side int, keep bool) string {
	if n.kind == "hole" && side != 0 {
		for i, h := range holes {
			if h.Var == n.label {
				sn := map[bool]astNode{true: pairs[i].bad, false: pairs[i].good}[side < 0]
				if sn.kind == "" {
					return ""
				}
				if keep || sn.kind == "flag" || sn.kind == "lit" || len(sn.children) > 0 {
					return renderSub(sn, n.label, keep)
				}
				return n.label
			}
		}
	}
	if len(n.children) == 0 {
		return n.label
	}
	parts, calChg := make([]string, 0, len(n.children)), side != 0 && n.kind == "call" && len(n.children) > 0 && n.children[0].kind == "hole"
	for i, c := range n.children {
		if calChg && i > 0 && c.kind == "ident" {
			parts = append(parts, fmt.Sprintf("?%d", len(holes)+i-1))
		} else if s := renderAST(c, holes, pairs, side, n.kind == "call" && i == 0); s != "" {
			parts = append(parts, s)
		}
	}
	switch n.kind {
	case "sel":
		return parts[0] + "." + n.label
	case "call":
		return parts[0] + "(" + strings.Join(parts[1:], ", ") + ")"
	case "binop":
		return parts[0] + " " + n.label + " " + parts[1]
	case "group":
		return n.label[:1] + strings.Join(parts, " ") + n.label[1:]
	default:
		return strings.Join(parts, " ")
	}
}

func renderSub(sn astNode, fb string, keep bool) string {
	if len(sn.children) == 0 {
		return map[bool]string{true: fb, false: sn.label}[sn.kind == "ident" && !keep]
	}
	kids := make([]astNode, len(sn.children))
	for i, c := range sn.children {
		kids[i] = astNode{label: renderSub(c, fb, (sn.kind == "call" && i == 0) || sn.kind == "sel" || c.kind == "lit" || c.kind == "flag")}
	}
	return renderAST(astNode{kind: sn.kind, label: sn.label, children: kids}, nil, nil, 0, false)
}
