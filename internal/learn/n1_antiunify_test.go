package learn

import (
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"encoding/json"
	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

func TestAntiUnify_StructuralASTAndTokens(t *testing.T) {
	// Case 1: Go AST structural anti-unification with literal discrimination & variable hole.
	au := AntiUnify(`exec.Command("sh", "-c", userCmd)`, `exec.Command("git", "status")`)
	if !au.ASTStructured {
		t.Fatalf("expected ASTStructured=true for Go calls, got %+v", au)
	}
	if !strings.Contains(au.Invariant, "exec.Command(") || len(au.Holes) < 2 {
		t.Fatalf("unexpected invariant/holes: %+v", au)
	}
	draft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-go-1",
		Bad:       `exec.Command("sh", "-c", userCmd)`,
		Good:      `exec.Command("git", "status")`,
		FilePath:  "internal/runner/*.go",
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 Go AST: %v", err)
	}
	re := regexp.MustCompile(draft.Rule.Pattern)
	if !re.MatchString(`exec.Command("sh", "-c", otherInput)`) {
		t.Errorf("pattern %q did not match generalized bad call", draft.Rule.Pattern)
	}
	if re.MatchString(`exec.Command("git", "status")`) {
		t.Errorf("pattern %q falsely matched corrected form", draft.Rule.Pattern)
	}

	// Case 2: Differing callee sink with variable argument generalization.
	sinkDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-sink-1",
		Bad:       `eval(rawPayload)`,
		Good:      `json.loads(rawPayload)`,
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 sink: %v", err)
	}
	sinkRe := regexp.MustCompile(sinkDraft.Rule.Pattern)
	if !sinkRe.MatchString(`eval(anotherVar)`) {
		t.Errorf("sink pattern %q failed to generalize argument", sinkDraft.Rule.Pattern)
	}
	if sinkRe.MatchString(`json.loads(anotherVar)`) {
		t.Errorf("sink pattern %q matched corrected sink", sinkDraft.Rule.Pattern)
	}

	// Case 3: CLI command token alignment (--force -> --force-with-lease).
	cmdAU := AntiUnify("git push --force origin main", "git push --force-with-lease origin main")
	if cmdAU.Invariant != "git push ?0 origin main" {
		t.Errorf("CLI invariant = %q, want %q", cmdAU.Invariant, "git push ?0 origin main")
	}

	// Case 4: Single-sided (bad only) generalization.
	single := AntiUnify("os.system(cmd)", "")
	if single.GeneralizedBad != "os.system(?0)" {
		t.Errorf("single generalized = %q, want os.system(?0)", single.GeneralizedBad)
	}
}

func TestClopperPearsonUpper95_ColdStartAndReplay(t *testing.T) {
	if got := ClopperPearsonUpper95(0, 0); got != 1.0 {
		t.Errorf("Upper95(0,0) = %v, want 1.0", got)
	}
	if got := ClopperPearsonUpper95(0, 1); math.Abs(got-0.95) > 1e-9 {
		t.Errorf("Upper95(0,1) = %v, want 0.95", got)
	}
	if got := ClopperPearsonUpper95(0, 30); got >= 0.10 || math.Abs(got-(1-math.Pow(0.05, 1.0/30.0))) > 1e-9 {
		t.Errorf("Upper95(0,30) = %v, want < 0.10", got)
	}
	if got := ClopperPearsonUpper95(1, 30); got < 0.10 || got > 0.20 {
		t.Errorf("Upper95(1,30) = %v, expected in [0.10, 0.20]", got)
	}
}

func TestCompileN1_ColdStartAdvisoryAndReplayGate(t *testing.T) {
	ep := CorrectionEpisode{
		ID:        "ep-1",
		SessionID: "sess-cold-1",
		Kind:      "command",
		Bad:       "git push --force origin main",
		Good:      "git push --force-with-lease origin main",
		Act:       episode.ActSig{Class: trace.ActExec, Program: "git", Verb: "push"},
	}
	draft, err := CompileN1(ep, nil)
	if err != nil {
		t.Fatalf("CompileN1 command: %v", err)
	}
	// R6: Must remain strictly advisory at cold start (n=0, U95(0,1)=0.95).
	if draft.Enforcement != N1Advisory {
		t.Errorf("Enforcement = %q, want %q", draft.Enforcement, N1Advisory)
	}
	if draft.EvidenceStatus != N1EvidenceColdStart {
		t.Errorf("EvidenceStatus = %q, want %q", draft.EvidenceStatus, N1EvidenceColdStart)
	}
	if draft.ColdStartUpper95 != 0.95 || draft.PassesReplayGate {
		t.Errorf("unexpected cold-start stats: %+v", draft)
	}
	if draft.Rule.Kind != string(spec.ForbidCommand) || draft.Rule.Command == nil {
		t.Fatalf("expected forbid_command rule, got %+v", draft.Rule)
	}
	if len(draft.Rule.Command.Flags) != 1 || draft.Rule.Command.Flags[0] != "--force" {
		t.Errorf("Flags = %v, want [--force]", draft.Rule.Command.Flags)
	}
	if len(draft.Rule.Command.RequireFlags) != 0 {
		t.Errorf("RequireFlags = %v, want empty when --force already discriminates (REG-A7-1)", draft.Rule.Command.RequireFlags)
	}
	if !strings.Contains(draft.Rule.Alternative, "--force-with-lease") {
		t.Errorf("Alternative = %q, want mention of --force-with-lease", draft.Rule.Alternative)
	}
	if !strings.Contains(draft.SkillMarkdown, "<!-- rashomon:"+draft.Rule.ID+" -->") {
		t.Errorf("SkillMarkdown missing rashomon marker: %s", draft.SkillMarkdown)
	}
	rawSpec, _ := json.Marshal(spec.File{RashomonSpec: 1, Rules: []spec.Rule{draft.Rule}})
	if _, _, err := spec.Parse(rawSpec); err != nil {
		t.Fatalf("synthesized rule failed spec.Parse: %v", err)
	}

	// Replay gate: FalseBlocks > 0 blocks promotion even when requested.
	conflict := EvaluateN1Replay(draft, compile.ReplayScore{TrueHits: 2, TargetSessions: 2, FalseBlocks: 1, CleanSessions: 10}, true)
	if conflict.EvidenceStatus != N1EvidenceConflict || conflict.PassesReplayGate || conflict.Enforcement != N1Advisory {
		t.Errorf("expected conflict to keep advisory enforcement, got %+v", conflict)
	}

	// Replay gate: CleanSessions=1 with U95=0.95 > 0.10 must NOT promote to blocking (P1-41).
	tooFew := EvaluateN1Replay(draft, compile.ReplayScore{TrueHits: 1, TargetSessions: 1, FalseBlocks: 0, CleanSessions: 1}, true)
	if tooFew.PassesReplayGate || tooFew.Enforcement != N1Advisory {
		t.Errorf("n=1 (U95=%.2f) promoted past advisory: %+v", tooFew.UpperFPR95, tooFew)
	}

	// Replay gate: FalseBlocks == 0 && TrueHits >= 1 && U95 <= 0.10 permits promotion past advisory.
	verified := EvaluateN1Replay(draft, compile.ReplayScore{TrueHits: 2, TargetSessions: 2, FalseBlocks: 0, CleanSessions: 30}, true)
	if verified.EvidenceStatus != N1EvidenceReplayVerified || !verified.PassesReplayGate || verified.Enforcement != N1Blocking {
		t.Errorf("expected replay_verified + blocking after FalseBlocks==0, got %+v", verified)
	}
	if verified.UpperFPR95 >= 0.10 {
		t.Errorf("UpperFPR95 = %v at n=30, want < 0.10", verified.UpperFPR95)
	}
	if !strings.Contains(verified.SkillMarkdown, "[blocking | replay verified") {
		t.Errorf("SkillMarkdown not re-rendered for blocking promotion: %s", verified.SkillMarkdown)
	}

	// Secret-shaped correction text must be refused.
	if _, err := CompileN1(CorrectionEpisode{Bad: "curl -H sk-ant-api03-secretvalue1234567890abcdef"}, nil); err == nil {
		t.Errorf("expected secret-shaped episode to be refused")
	}
}

func TestMine_N1SingleCorrectionRetiresColdStartWait(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	l, err := Open(root, "proj-n1", now)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	trPath := filepath.Join(root, "session1.jsonl")
	if err := os.WriteFile(trPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := []trace.Step{
		{Kind: trace.Call, At: now, Cwd: root, Session: "s-only-1", Call: &trace.CallStep{ID: "c1", Tool: "Bash", Class: trace.ActExec, Command: "git push --force"}},
		{Kind: trace.Result, At: now.Add(time.Second), Cwd: root, Session: "s-only-1", Result: &trace.ResultStep{CallID: "c1"}},
		{Kind: trace.Said, At: now.Add(2 * time.Second), Cwd: root, Session: "s-only-1", Origin: trace.OriginPerson, Signal: trace.SignalInterrupt, Text: "stop!"},
	}
	src := MineSource{
		Path:    trPath,
		Session: "s-only-1",
		Root:    root,
		Read: func(_ io.Reader, fn func(trace.Step)) (int, error) {
			for _, st := range steps {
				fn(st)
			}
			return 0, nil
		},
	}
	res, err := Mine(l, []MineSource{src}, MineOptions{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("Mine: %v", err)
	}
	// Existing 3-session x 2-day ledger candidate gate stays untouched (0 proposed).
	if res.Proposed != 0 {
		t.Errorf("Proposed = %d, want 0 (cold-start ledger promotion stays gated)", res.Proposed)
	}
	// N=1 anti-unification immediately synthesizes an advisory draft rule from 1 correction!
	if len(res.N1Drafts) != 1 {
		t.Fatalf("got %d N1Drafts, want 1 from single N=1 correction", len(res.N1Drafts))
	}
	d := res.N1Drafts[0]
	if d.Enforcement != N1Advisory || d.EvidenceStatus != N1EvidenceColdStart {
		t.Errorf("expected cold-start advisory draft, got enforcement=%q status=%q", d.Enforcement, d.EvidenceStatus)
	}
	if d.Rule.Kind != string(spec.ForbidCommand) || d.Rule.Command == nil || d.Rule.Command.Argv[0] != "git" {
		t.Errorf("unexpected synthesized N1 rule: %+v", d.Rule)
	}
	if len(d.Rule.Command.Argv) != 2 || d.Rule.Command.Argv[1] != "push" || len(d.Rule.Command.Flags) != 1 || d.Rule.Command.Flags[0] != "--force" {
		t.Errorf("CompileN1FromRows collapsed flags: %+v", d.Rule.Command)
	}
}

func TestN1_CommandAndCodeDiscrimination(t *testing.T) {
	// P1-40: git push --force origin main -> git push --force-with-lease origin main
	// must match ONLY --force, never plain git push origin main or --force-with-lease.
	draft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-cmd-disc",
		Kind:      "command",
		Bad:       "git push --force origin main",
		Good:      "git push --force-with-lease origin main",
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 command: %v", err)
	}
	cm := draft.Rule.Command
	if cm == nil || len(cm.Argv) != 2 || cm.Argv[0] != "git" || cm.Argv[1] != "push" {
		t.Fatalf("Argv = %+v, want [git push]", cm)
	}
	if !matchesN1Command(cm, "git push --force origin main") {
		t.Errorf("command rule missed bad command")
	}
	if matchesN1Command(cm, "git push origin main") {
		t.Errorf("command rule falsely fired on plain git push origin main")
	}
	if matchesN1Command(cm, "git push --force-with-lease origin main") {
		t.Errorf("command rule falsely fired on good command")
	}

	// P1-42: http.Get(url) -> client.Get(url) must keep http.Get concrete and never match client.Get(url).
	httpDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-http-1",
		Bad:       "http.Get(url)",
		Good:      "client.Get(url)",
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 http.Get: %v", err)
	}
	re := regexp.MustCompile(httpDraft.Rule.Pattern)
	if !re.MatchString("http.Get(url)") {
		t.Errorf("pattern %q did not match Bad http.Get(url)", httpDraft.Rule.Pattern)
	}
	if re.MatchString("client.Get(url)") {
		t.Errorf("pattern %q falsely matched Good client.Get(url)", httpDraft.Rule.Pattern)
	}

	// P2-44: literal ?1 in code must not become a wildcard.
	qDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-q1",
		Bad:       `fmt.Sprintf("?1", a)`,
		Good:      `fmt.Sprintf("%s", a)`,
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 ?1 literal: %v", err)
	}
	qRe := regexp.MustCompile(qDraft.Rule.Pattern)
	if qRe.MatchString(`fmt.Sprintf("other", a)`) {
		t.Errorf("literal ?1 turned into wildcard in pattern %q", qDraft.Rule.Pattern)
	}

	// P1-43: bare row without distinguishing flags/args must not collapse to forbid_command argv=[git push].
	bare := CompileN1FromRows([]episodeRow{{
		ID:      "r-bare",
		Session: "s1",
		Key:     episode.Key{Kind: episode.Correction, Detail: "interrupt", Act: episode.ActSig{Class: trace.ActExec, Program: "git", Verb: "push"}},
	}})
	if len(bare) != 0 {
		t.Errorf("expected 0 drafts from bare program+verb row, got %+v", bare)
	}

	// Masked flags/tokens (<*>, -p<*>, --token=<*>) must neither emit literal <*> conditions
	// nor collapse to bare program+verb.
	maskedOnly := CompileN1FromRows([]episodeRow{{
		ID:      "r-masked",
		Session: "s-masked",
		Key:     episode.Key{Kind: episode.Correction, Detail: "interrupt", Act: episode.ActSig{Class: trace.ActExec, Program: "git", Verb: "push"}},
		Removed: []string{hiddenWord},
		Flags:   []string{"-p" + hiddenWord, "--token=" + hiddenWord},
	}})
	if len(maskedOnly) != 0 {
		t.Errorf("expected 0 drafts from masked-only row, got %+v", maskedOnly)
	}
	if _, err := CompileN1(CorrectionEpisode{
		SessionID: "s-masked-direct",
		Kind:      "command",
		Bad:       "git push --token=" + hiddenWord,
		Act:       episode.ActSig{Class: trace.ActExec, Program: "git", Verb: "push"},
	}, nil); err == nil {
		t.Errorf("expected masked-flag direct CompileN1 episode to be refused")
	}

	// Path-draft self-conflict fix: evaluating synthesized protect_path draft against its
	// own correction row must yield TrueHits>=1 and FalseBlocks==0 (not N1EvidenceConflict).
	pathRows := []episodeRow{{
		ID:      "r-path-1",
		Session: "s-path-1",
		Key:     episode.Key{Kind: episode.Correction, Detail: "interrupt", Scope: episode.Scope{Dir: "db/migrations"}},
	}}
	pathDrafts := evaluateN1Drafts(CompileN1FromRows(pathRows), pathRows)
	if len(pathDrafts) != 1 {
		t.Fatalf("got %d path drafts, want 1", len(pathDrafts))
	}
	if pathDrafts[0].EvidenceStatus == N1EvidenceConflict || pathDrafts[0].FalseBlocks != 0 || pathDrafts[0].TrueHits != 1 {
		t.Errorf("path draft self-conflicted: %+v", pathDrafts[0])
	}
}
