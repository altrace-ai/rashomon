package learn

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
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
	if len(sinkDraft.Rule.Paths) == 0 || !sinkDraft.Rule.Covers("pkg/service.go") {
		t.Errorf("forbid_code without FilePath must cover files, got Paths=%v", sinkDraft.Rule.Paths)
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
	if !slices.Equal(draft.Rule.Command.Argv, []string{"git", "push"}) {
		t.Errorf("Argv = %v, want [git push]", draft.Rule.Command.Argv)
	}
	if !slices.Equal(draft.Rule.Command.Flags, []string{"--force"}) {
		t.Errorf("Flags = %v, want [--force]", draft.Rule.Command.Flags)
	}
	if len(draft.Rule.Command.RequireFlags) != 0 {
		t.Errorf("RequireFlags = %v, want empty when Flags is non-empty", draft.Rule.Command.RequireFlags)
	}
	// P1-2: Validate against real verify.MatchCommand on bad, good, and plain safe push.
	if got := verify.MatchCommand(draft.Rule.Command, ep.Bad); got != verify.Violation {
		t.Errorf("MatchCommand(bad) = %v, want Violation", got)
	}
	if got := verify.MatchCommand(draft.Rule.Command, ep.Good); got != verify.NoRecordedViolation {
		t.Errorf("MatchCommand(good) = %v, want NoRecordedViolation", got)
	}
	if got := verify.MatchCommand(draft.Rule.Command, "git push origin main"); got != verify.NoRecordedViolation {
		t.Errorf("MatchCommand(plain safe push) = %v, want NoRecordedViolation", got)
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

	// Replay gate: FalseBlocks == 0 && TrueHits >= 1 && CleanSessions >= 30 permits promotion.
	verified := EvaluateN1Replay(conflict, compile.ReplayScore{TrueHits: 2, TargetSessions: 2, FalseBlocks: 0, CleanSessions: 30}, true)
	if verified.EvidenceStatus != N1EvidenceReplayVerified || !verified.PassesReplayGate || verified.Enforcement != N1Blocking {
		t.Errorf("expected replay_verified + blocking after FalseBlocks==0, got %+v", verified)
	}
	if verified.UpperFPR95 >= 0.10 {
		t.Errorf("UpperFPR95 = %v at n=30, want < 0.10", verified.UpperFPR95)
	}
	if !strings.Contains(verified.SkillMarkdown, "[blocking | replay verified") {
		t.Errorf("SkillMarkdown not re-rendered for blocking promotion: %s", verified.SkillMarkdown)
	}
	if strings.Contains(verified.Rule.Why, "conflict") {
		t.Errorf("Rule.Why stale after promotion: %q", verified.Rule.Why)
	}

	// Secret-shaped correction text must be refused.
	if _, err := CompileN1(CorrectionEpisode{Bad: "curl -H sk-ant-api03-secretvalue1234567890abcdef"}, nil); err == nil {
		t.Errorf("expected secret-shaped episode to be refused")
	}
}

func TestP1_1_ForbidCodeNeverMatchesGoodOrAllCode(t *testing.T) {
	cases := []struct {
		name     string
		ep       CorrectionEpisode
		badMatch string
		noMatch  []string
	}{
		{
			name: "differing identifier stays literal",
			ep: CorrectionEpisode{
				SessionID: "s1",
				Bad:       `verify(tok, insecureKey)`,
				Good:      `verify(tok, secureKey)`,
			},
			badMatch: `verify(tok, insecureKey)`,
			noMatch:  []string{`verify(tok, secureKey)`, `verify(tok, other)`},
		},
		{
			name: "python keyword arg with FilePath",
			ep: CorrectionEpisode{
				SessionID: "s2",
				Bad:       `requests.get(url, verify=False)`,
				Good:      `requests.get(url, verify=True)`,
				FilePath:  "client/http.py",
			},
			badMatch: `requests.get(url, verify=False)`,
			noMatch:  []string{`requests.get(url, verify=True)`},
		},
		{
			name: "bare identifier pair",
			ep: CorrectionEpisode{
				SessionID: "s3",
				Bad:       `foo`,
				Good:      `bar`,
			},
			badMatch: `foo`,
			noMatch:  []string{`bar`, `unrelated_code`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := CompileN1(tc.ep, nil)
			if err != nil {
				t.Fatalf("CompileN1: %v", err)
			}
			if d.Rule.Kind != string(spec.ForbidCode) {
				t.Fatalf("Kind = %q, want forbid_code", d.Rule.Kind)
			}
			re := regexp.MustCompile(d.Rule.Pattern)
			if !re.MatchString(tc.badMatch) {
				t.Errorf("pattern %q did not match bad %q", d.Rule.Pattern, tc.badMatch)
			}
			for _, good := range tc.noMatch {
				if re.MatchString(good) {
					t.Errorf("pattern %q falsely matched %q", d.Rule.Pattern, good)
				}
			}
		})
	}

	// Repeated hole without good side (x == x) must be refused because RE2 has no backreferences.
	if _, err := CompileN1(CorrectionEpisode{SessionID: "s4", Bad: "x == x"}, nil); err == nil {
		t.Errorf("expected repeated-hole pattern x == x to be refused")
	}
	// Pattern with no literal identifier or operator must be refused.
	if _, err := CompileN1(CorrectionEpisode{SessionID: "s5", Bad: "()"}, nil); err == nil {
		t.Errorf("expected anchorless pattern () to be refused")
	}
}

func TestP1_2_And_P1_3_CommandMatchingAndPositionalArgs(t *testing.T) {
	// Required flag added on good side with no forbidden flag on bad side.
	reqDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-req",
		Kind:      "command",
		Bad:       "git push origin main",
		Good:      "git push --dry-run origin main",
		Act:       episode.ActSig{Class: trace.ActExec, Program: "git", Verb: "push"},
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 require_flags: %v", err)
	}
	if !slices.Equal(reqDraft.Rule.Command.Argv, []string{"git", "push"}) || !slices.Equal(reqDraft.Rule.Command.RequireFlags, []string{"--dry-run"}) {
		t.Errorf("unexpected command match: %+v", reqDraft.Rule.Command)
	}
	if got := verify.MatchCommand(reqDraft.Rule.Command, "git push origin main"); got != verify.Violation {
		t.Errorf("MatchCommand(bad) = %v, want Violation", got)
	}
	if got := verify.MatchCommand(reqDraft.Rule.Command, "git push --dry-run origin main"); got != verify.NoRecordedViolation {
		t.Errorf("MatchCommand(good) = %v, want NoRecordedViolation", got)
	}

	// P1-3: Positional argument correction keeps diverging token as final argv word.
	posDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-pos",
		Kind:      "command",
		Bad:       "npm install left",
		Good:      "npm install right",
		Act:       episode.ActSig{Class: trace.ActExec, Program: "npm", Verb: "install"},
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 positional: %v", err)
	}
	if !slices.Equal(posDraft.Rule.Command.Argv, []string{"npm", "install", "left"}) {
		t.Errorf("Argv = %v, want [npm install left]", posDraft.Rule.Command.Argv)
	}
	if got := verify.MatchCommand(posDraft.Rule.Command, "npm install left"); got != verify.Violation {
		t.Errorf("MatchCommand(bad) = %v, want Violation", got)
	}
	if got := verify.MatchCommand(posDraft.Rule.Command, "npm install right"); got != verify.NoRecordedViolation {
		t.Errorf("MatchCommand(good) = %v, want NoRecordedViolation", got)
	}
	if got := verify.MatchCommand(posDraft.Rule.Command, "npm install"); got != verify.NoRecordedViolation {
		t.Errorf("MatchCommand(plain) = %v, want NoRecordedViolation", got)
	}

	// P1-3: Unexpressible positional diff (bad is prefix of good, or diverges after shared flag).
	if _, err := CompileN1(CorrectionEpisode{
		SessionID: "s-pos-bad1",
		Kind:      "command",
		Bad:       "npm install",
		Good:      "npm install right",
		Act:       episode.ActSig{Class: trace.ActExec, Program: "npm", Verb: "install"},
	}, nil); err == nil {
		t.Errorf("expected unexpressible prefix command diff to fail")
	}
	if _, err := CompileN1(CorrectionEpisode{
		SessionID: "s-pos-bad2",
		Kind:      "command",
		Bad:       "kubectl -n prod get pods",
		Good:      "kubectl -n staging get pods",
		Act:       episode.ActSig{Class: trace.ActExec, Program: "kubectl", Verb: "get"},
	}, nil); err == nil {
		t.Errorf("expected post-flag positional diff not expressible as prefix to fail")
	}
}

func TestP1_4_UnsupportedGoASTAndMultiStatements(t *testing.T) {
	// Assignment statement (*ast.AssignStmt) must NOT compile to `*ast.AssignStmt`.
	assignDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-assign",
		Bad:       "x := eval(y)",
		Good:      "x := safe(y)",
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 assign: %v", err)
	}
	if strings.Contains(assignDraft.Rule.Pattern, "ast") || strings.Contains(assignDraft.Rule.Alternative, "ast") {
		t.Fatalf("leaked Go AST type name: pattern=%q alt=%q", assignDraft.Rule.Pattern, assignDraft.Rule.Alternative)
	}
	re := regexp.MustCompile(assignDraft.Rule.Pattern)
	if !re.MatchString("x := eval(y)") || re.MatchString("x := safe(y)") {
		t.Errorf("assign pattern %q bad match semantics", assignDraft.Rule.Pattern)
	}

	// Multi-statement snippet must NOT drop subsequent statements.
	multiDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-multi",
		Bad:       "mu.Lock()\nwork()",
		Good:      "mu.Lock()\ndefer mu.Unlock()\nwork()",
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 multi-stmt: %v", err)
	}
	mre := regexp.MustCompile(multiDraft.Rule.Pattern)
	if !mre.MatchString("mu.Lock()\nwork()") {
		t.Errorf("multi-stmt pattern %q did not match bad", multiDraft.Rule.Pattern)
	}
	if mre.MatchString("mu.Lock()\ndefer mu.Unlock()\nwork()") {
		t.Errorf("multi-stmt pattern %q falsely matched good", multiDraft.Rule.Pattern)
	}
}

func TestP1_6_ProtectPathRequiresEditAndPlainDir(t *testing.T) {
	// Interrupting a read must NOT draft protect_path.
	if _, err := CompileN1(CorrectionEpisode{
		SessionID: "s-read",
		Act:       episode.ActSig{Class: trace.ActRead},
		Scope:     episode.Scope{Dir: "internal/auth"},
	}, nil); err == nil {
		t.Errorf("expected interrupted ActRead to not draft protect_path")
	}

	// Glob-character directory like app/[slug] must NOT draft protect_path.
	if _, err := CompileN1(CorrectionEpisode{
		SessionID: "s-glob",
		Act:       episode.ActSig{Class: trace.ActEdit},
		Scope:     episode.Scope{Dir: "app/[slug]"},
	}, nil); err == nil {
		t.Errorf("expected non-plain dir app/[slug] to be rejected")
	}

	// Valid ActEdit in plain dir drafts protect_path.
	d, err := CompileN1(CorrectionEpisode{
		SessionID: "s-edit",
		Act:       episode.ActSig{Class: trace.ActEdit},
		Scope:     episode.Scope{Dir: "internal/auth"},
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 edit plainDir: %v", err)
	}
	if d.Rule.Kind != string(spec.ProtectPath) || !slices.Equal(d.Rule.Paths, []string{"internal/auth/**"}) {
		t.Errorf("unexpected protect_path rule: %+v", d.Rule)
	}
}

func TestP1_7_HostScreenChecksAllUserFields(t *testing.T) {
	hostCases := []CorrectionEpisode{
		{
			SessionID: "s-host-good",
			Kind:      "command",
			Bad:       "psql --sslmode=disable",
			Good:      "psql --host=db.corp:8443",
			Act:       episode.ActSig{Class: trace.ActExec, Program: "psql"},
		},
		{
			SessionID: "s-host-bad",
			Bad:       `dial("db.corp:8443")`,
			Good:      `dial("localhost")`,
		},
		{
			SessionID: "s-host-path",
			Act:       episode.ActSig{Class: trace.ActEdit},
			FilePath:  "configs/db.corp/prod.yaml",
		},
	}
	for _, ep := range hostCases {
		if _, err := CompileN1(ep, nil); err == nil {
			t.Errorf("expected host-bearing episode %+v to be refused", ep)
		}
	}
}

func TestP2_LearnASTUnicodeSQLAndBounds(t *testing.T) {
	// P2-L1: Literal ?1 SQL placeholder must NOT be treated as an anti-unify hole.
	sqlDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-sql",
		Bad:       `db.Query("SELECT * FROM users WHERE id = ?1", uid)`,
		Good:      `db.Query("SELECT * FROM users WHERE id = $1", uid)`,
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 SQL: %v", err)
	}
	sqlRe := regexp.MustCompile(sqlDraft.Rule.Pattern)
	if !sqlRe.MatchString(`db.Query("SELECT * FROM users WHERE id = ?1", uid)`) {
		t.Errorf("SQL pattern %q did not match bad", sqlDraft.Rule.Pattern)
	}
	if sqlRe.MatchString(`db.Query("SELECT * FROM users WHERE id = ?2", uid)`) {
		t.Errorf("SQL pattern %q treated literal ?1 as wildcard", sqlDraft.Rule.Pattern)
	}
	if sqlRe.MatchString(`db.Query("SELECT * FROM users WHERE id = $1", uid)`) {
		t.Errorf("SQL pattern %q matched good", sqlDraft.Rule.Pattern)
	}

	// P2-L2: UTF-8 characters with 0xA0/0x85 continuation bytes (e.g. 'à') stay valid UTF-8.
	utfDraft, err := CompileN1(CorrectionEpisode{
		SessionID: "s-utf8",
		Bad:       `badCall("à bientôt")`,
		Good:      `goodCall("à bientôt")`,
	}, nil)
	if err != nil {
		t.Fatalf("CompileN1 UTF-8: %v", err)
	}
	if !utf8.ValidString(utfDraft.Rule.Pattern) {
		t.Errorf("pattern is invalid UTF-8: %q", utfDraft.Rule.Pattern)
	}
	utfRe := regexp.MustCompile(utfDraft.Rule.Pattern)
	if !utfRe.MatchString(`badCall("à bientôt")`) || utfRe.MatchString(`goodCall("à bientôt")`) {
		t.Errorf("UTF-8 pattern %q match failed", utfDraft.Rule.Pattern)
	}

	// P2-L5: Oversized input is rejected before parsing.
	huge := strings.Repeat("a(", 3000) + strings.Repeat(")", 3000)
	if _, err := CompileN1(CorrectionEpisode{SessionID: "s-huge", Bad: huge}, nil); err == nil {
		t.Errorf("expected oversized input to be rejected")
	}

	// P1-5: Masked `<*>` placeholder in diff words must never leak into rule argv/flags.
	maskedRow := episodeRow{
		ID:      "r-mask",
		Session: "s-mask",
		Key:     episode.Key{V: episode.KeyVersion, Kind: episode.Correction, Detail: "interrupt", Act: episode.ActSig{Class: trace.ActExec, Program: "npm", Verb: "install"}},
		Removed: []string{hiddenWord},
		Added:   []string{"safe-pkg"},
	}
	if ds := CompileN1FromRows([]episodeRow{maskedRow}); len(ds) != 0 {
		t.Errorf("expected masked <*> row to produce 0 drafts, got %+v", ds)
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

	// P1-5: Interrupt without a subsequent differing accepted command has no diff,
	// so it must NOT emit a whole-command N=1 ban.
	noDiffSteps := []trace.Step{
		{Kind: trace.Call, At: now, Cwd: root, Session: "s-nodiff", Call: &trace.CallStep{ID: "c1", Tool: "Bash", Class: trace.ActExec, Command: "git push --force"}},
		{Kind: trace.Result, At: now.Add(time.Second), Cwd: root, Session: "s-nodiff", Result: &trace.ResultStep{CallID: "c1"}},
		{Kind: trace.Said, At: now.Add(2 * time.Second), Cwd: root, Session: "s-nodiff", Origin: trace.OriginPerson, Signal: trace.SignalInterrupt, Text: "stop!"},
	}
	noDiffSrc := MineSource{
		Path:    trPath,
		Session: "s-nodiff",
		Root:    root,
		Read: func(_ io.Reader, fn func(trace.Step)) (int, error) {
			for _, st := range noDiffSteps {
				fn(st)
			}
			return 0, nil
		},
	}
	noDiffRes, err := Mine(l, []MineSource{noDiffSrc}, MineOptions{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("Mine no-diff: %v", err)
	}
	if len(noDiffRes.N1Drafts) != 0 {
		t.Fatalf("got %d N1Drafts without a command diff, want 0", len(noDiffRes.N1Drafts))
	}

	// With a subsequent accepted command (`git push --force-with-lease`), episode
	// detection captures the diff and Mine anti-unifies a precise flag rule.
	trPath2 := filepath.Join(root, "session2.jsonl")
	if err := os.WriteFile(trPath2, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := []trace.Step{
		{Kind: trace.Call, At: now, Cwd: root, Session: "s-only-1", Call: &trace.CallStep{ID: "c1", Tool: "Bash", Class: trace.ActExec, Command: "git push --force origin main"}},
		{Kind: trace.Result, At: now.Add(time.Second), Cwd: root, Session: "s-only-1", Result: &trace.ResultStep{CallID: "c1"}},
		{Kind: trace.Said, At: now.Add(2 * time.Second), Cwd: root, Session: "s-only-1", Origin: trace.OriginPerson, Signal: trace.SignalInterrupt, Text: "stop!"},
		{Kind: trace.Call, At: now.Add(3 * time.Second), Cwd: root, Session: "s-only-1", Call: &trace.CallStep{ID: "c2", Tool: "Bash", Class: trace.ActExec, Command: "git push --force-with-lease origin main"}},
		{Kind: trace.Result, At: now.Add(4 * time.Second), Cwd: root, Session: "s-only-1", Result: &trace.ResultStep{CallID: "c2"}},
	}
	src := MineSource{
		Path:    trPath2,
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
	if len(res.N1Drafts) != 1 {
		t.Fatalf("got %d N1Drafts, want 1 from anti-unified correction", len(res.N1Drafts))
	}
	d := res.N1Drafts[0]
	if d.Enforcement != N1Advisory || d.EvidenceStatus != N1EvidenceColdStart {
		t.Errorf("expected cold-start advisory draft, got enforcement=%q status=%q", d.Enforcement, d.EvidenceStatus)
	}
	if d.Rule.Kind != string(spec.ForbidCommand) || d.Rule.Command == nil ||
		!slices.Equal(d.Rule.Command.Argv, []string{"git", "push"}) ||
		!slices.Equal(d.Rule.Command.Flags, []string{"--force"}) ||
		len(d.Rule.Command.RequireFlags) != 0 {
		t.Errorf("unexpected synthesized N1 rule: %+v", d.Rule)
	}
	if got := verify.MatchCommand(d.Rule.Command, "git push --force origin main"); got != verify.Violation {
		t.Errorf("MatchCommand(bad) = %v, want Violation", got)
	}
	if got := verify.MatchCommand(d.Rule.Command, "git push origin main"); got != verify.NoRecordedViolation {
		t.Errorf("MatchCommand(plain safe push) = %v, want NoRecordedViolation", got)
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
	if verify.MatchCommand(cm, "git push --force origin main") != verify.Violation {
		t.Errorf("command rule missed bad command")
	}
	if verify.MatchCommand(cm, "git push origin main") == verify.Violation {
		t.Errorf("command rule falsely fired on plain git push origin main")
	}
	if verify.MatchCommand(cm, "git push --force-with-lease origin main") == verify.Violation {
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
}
