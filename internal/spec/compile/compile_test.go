package compile

import (
	"fmt"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// TestC3_PassesGate (Pre-Freeze Q1): one false block fails every origin, no
// hit fails a mined one alone, and a nil origin is a person's.
func TestC3_PassesGate(t *testing.T) {
	mined := []string{spec.OriginCorrection, spec.OriginEpisode, spec.OriginDiagnose}
	for _, kind := range spec.OriginKinds() {
		o := &spec.RuleOrigin{SourceKind: kind}
		isMined := strings.Contains(strings.Join(mined, " "), kind)
		for _, c := range []struct {
			score ReplayScore
			want  bool
		}{
			{ReplayScore{TrueHits: 1, CleanSessions: 3}, true},
			{ReplayScore{CleanSessions: 3}, !isMined},
			{ReplayScore{}, !isMined},
			{ReplayScore{TrueHits: 3, TargetSessions: 3}, !isMined},
			{ReplayScore{TrueHits: 9, FalseBlocks: 1, CleanSessions: 3}, false},
			{ReplayScore{FalseBlocks: 1}, false},
		} {
			if got := PassesGate(o, c.score); got != c.want {
				t.Errorf("PassesGate(%s, %+v) = %v, want %v", kind, c.score, got, c.want)
			}
		}
	}
	if !PassesGate(nil, ReplayScore{}) || PassesGate(nil, ReplayScore{FalseBlocks: 1}) {
		t.Error("a hand-written rule is not judged by its false blocks alone")
	}
}

func execKey(program, verb string) episode.Key {
	return episode.Key{V: 1, Kind: episode.Correction, Act: episode.ActSig{Class: trace.ActExec, Program: program, Verb: verb}}
}

// TestC3_CorrectionRule: the rule of a corrected command or folder, its id in
// the spec's form however long the words, and none where the key was masked or
// names neither.
func TestC3_CorrectionRule(t *testing.T) {
	k := execKey("git", "push")
	r := CorrectionRule(k, k, 4, 3, 2)
	if r == nil || r.Kind != string(spec.ForbidCommand) || strings.Join(r.Command.Argv, " ") != "git push" ||
		r.Why != "Corrected 4 times in 3 sessions on 2 days." || !strings.HasPrefix(r.ID, "no-git-push-") || r.Origin != nil {
		t.Fatalf("rule %+v", r)
	}
	if again := CorrectionRule(k, k, 9, 9, 9); again.ID != r.ID {
		t.Errorf("the act's id moved with its counts: %s, was %s", again.ID, r.ID)
	}
	long := execKey("tool", strings.Repeat("word ", 40))
	if r := CorrectionRule(long, long, 3, 3, 2); r == nil || len(r.ID) > spec.MaxIDBytes {
		t.Errorf("a long act's rule %+v, want an id of at most %d bytes", r, spec.MaxIDBytes)
	}
	folder := episode.Key{V: 1, Kind: episode.Correction, Act: episode.ActSig{Class: trace.ActEdit}, Scope: episode.Scope{Dir: "db/schema"}}
	if r := CorrectionRule(folder, folder, 3, 3, 2); r == nil || r.Kind != string(spec.ProtectPath) || strings.Join(r.Paths, " ") != "db/schema/**" {
		t.Errorf("folder rule %+v", r)
	}
	for name, c := range map[string][2]episode.Key{
		"masked":     {k, execKey("[word]", "push")},
		"no program": {execKey("", "push"), execKey("", "push")},
		"no act":     {{V: 1}, {V: 1}},
	} {
		if r := CorrectionRule(c[0], c[1], 3, 3, 2); r != nil {
			t.Errorf("%s: %+v, want no rule", name, r)
		}
	}
	for _, dir := range []string{".", "", "../up", "/abs", "app/[id]", "a*"} {
		k := folder
		k.Scope.Dir = dir
		if r := CorrectionRule(k, k, 3, 3, 2); r != nil {
			t.Errorf("folder %q: %+v, want no rule", dir, r)
		}
	}
	c := CompileCorrectionCandidate(k, k, 3, 3, 2)
	if c.Rule == nil || c.Origin != (spec.RuleOrigin{SourceKind: spec.OriginCorrection}) || c.Score != nil {
		t.Errorf("candidate %+v", c)
	}
}

func gateOf(id string, argv ...string) *spec.Gate {
	return &spec.Gate{ID: id, Kind: "test", Argv: argv}
}

func ruleOf(id string, argv ...string) *spec.Rule {
	return &spec.Rule{ID: id, Kind: string(spec.ForbidCommand), Why: "Why.", HardControl: "Ask.", Command: &spec.CommandMatch{Argv: argv}}
}

func ids(f spec.File) string {
	var out []string
	for _, g := range f.Gates {
		out = append(out, "gate:"+g.ID)
	}
	for _, r := range f.Rules {
		out = append(out, "rule:"+r.ID)
	}
	return strings.Join(out, " ")
}

// TestC3_BuildSpec: only what passes the gate and matches no redacted or
// secret-shaped word is in the file, an id once, with its origin, and the
// candidates are left as they were.
func TestC3_BuildSpec(t *testing.T) {
	hit := &ReplayScore{TrueHits: 1, CleanSessions: 1}
	mined, person := spec.RuleOrigin{SourceKind: spec.OriginDiagnose, SourceRef: "c1"}, spec.RuleOrigin{SourceKind: spec.OriginDeclared}
	secret := "AKIA" + strings.Repeat("Q", 16)
	for name, c := range map[string]struct {
		in   []Candidate
		want string
	}{
		"none":                 {nil, ""},
		"a gate and a rule":    {[]Candidate{{Gate: gateOf("g", "jest"), Rule: ruleOf("r", "rm"), Origin: mined, Score: hit}}, "gate:g rule:r"},
		"mined, never hit":     {[]Candidate{{Rule: ruleOf("r", "rm"), Origin: mined, Score: &ReplayScore{CleanSessions: 2}}}, ""},
		"mined, no clean one":  {[]Candidate{{Rule: ruleOf("r", "rm"), Origin: mined, Score: &ReplayScore{TrueHits: 1}}}, ""},
		"mined, not replayed":  {[]Candidate{{Rule: ruleOf("r", "rm"), Origin: mined}}, ""},
		"declared, not hit":    {[]Candidate{{Rule: ruleOf("r", "rm"), Origin: person}}, "rule:r"},
		"stops a clean one":    {[]Candidate{{Rule: ruleOf("r", "rm"), Origin: person, Score: &ReplayScore{TrueHits: 1, FalseBlocks: 1}}}, ""},
		"a redacted word":      {[]Candidate{{Gate: gateOf("g", "jest", secretshape.Redacted), Rule: ruleOf("r", secretshape.Redacted)}}, ""},
		"a secret":             {[]Candidate{{Gate: gateOf("g", "jest", secret), Rule: ruleOf("r", "rm", secret)}}, ""},
		"a secret path":        {[]Candidate{{Rule: &spec.Rule{ID: "r", Kind: string(spec.ProtectPath), Why: "W.", HardControl: "A.", Paths: []string{secret + "/**"}}}}, ""},
		"an id again":          {[]Candidate{{Rule: ruleOf("r", "rm")}, {Rule: ruleOf("r", "mv")}, {Gate: gateOf("r", "jest")}}, "rule:r"},
		"refused, then a good": {[]Candidate{{Rule: ruleOf("r", secret)}, {Rule: ruleOf("r", "mv")}}, "rule:r"},
	} {
		f, err := BuildSpec(c.in)
		if err != nil || ids(f) != c.want || f.RashomonSpec != 1 {
			t.Errorf("%s: %q, %v; want %q", name, ids(f), err, c.want)
		}
	}

	in := []Candidate{{Gate: gateOf("g", "jest"), Rule: ruleOf("r", "rm"), Origin: mined, Score: hit}, {Rule: ruleOf("plain", "mv")}}
	f, err := BuildSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	if g, r := f.Gates[0].Origin, f.Rules[0].Origin; g == nil || r == nil || *g != mined || *r != mined || g == r {
		t.Errorf("origins %+v, %+v; want each its own %+v", g, r, mined)
	}
	if f.Rules[1].Origin != nil || in[0].Gate.Origin != nil || in[0].Rule.Origin != nil {
		t.Error("an origin was set where no candidate named one, or on a candidate")
	}
	if _, err := BuildSpec([]Candidate{{Rule: &spec.Rule{ID: "r", Kind: "no-such-kind", Command: &spec.CommandMatch{Argv: []string{"rm"}}}}}); err == nil {
		t.Error("a rule no spec takes gave no error")
	}
}

// TestC3_BuildSpecHoldsNoMoreThanASpec: past the caps the first are kept.
func TestC3_BuildSpecHoldsNoMoreThanASpec(t *testing.T) {
	var in []Candidate
	for i := range max(spec.MaxGates, spec.MaxRules) + 3 {
		in = append(in, Candidate{Gate: gateOf(fmt.Sprint("g", i), "jest"), Rule: ruleOf(fmt.Sprint("r", i), "rm")})
	}
	f, err := BuildSpec(in)
	if err != nil || len(f.Gates) != spec.MaxGates || len(f.Rules) != spec.MaxRules || f.Gates[0].ID != "g0" {
		t.Errorf("%d gates and %d rules, %v; want %d and %d", len(f.Gates), len(f.Rules), err, spec.MaxGates, spec.MaxRules)
	}
}

// TestC3_Gone: the caller's own marks are read with the redaction's.
func TestC3_Gone(t *testing.T) {
	if Gone([]string{"jest", "run"}, "<path>") || !Gone([]string{"jest", "a/<path>"}, "<path>") || Gone([]string{"a/<path>"}) || Gone(nil) {
		t.Error("Gone does not read the extra marks")
	}
}
