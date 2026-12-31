package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestSilenceGate_NeverSuppressesOwedOrRedTurn(t *testing.T) {
	in := promptSilenceIn{
		Frame:      engine.Parse("Explain how StopView computes TurnSummary"),
		Verb:       intent.VerbDocument,
		WholeIndex: true,
		OwedOrRed:  true,
	}
	if suppressGraphPreflight(in) {
		t.Fatal("suppressGraphPreflight suppressed an OwedOrRed turn")
	}
}

func TestSilenceGate_IncompleteIndexNeverClaimsZeroBlast(t *testing.T) {
	brief := engine.Brief{
		Lines: []engine.Line{{Key: graph.FileID("leaf.go")}},
		Kept:  1,
	}
	if suppressGraphPreflight(promptSilenceIn{Brief: brief, WholeIndex: false}) {
		t.Fatal("suppressGraphPreflight claimed zero blast on incomplete index (WholeIndex=false)")
	}
	if !suppressGraphPreflight(promptSilenceIn{Brief: brief, WholeIndex: true}) {
		t.Fatal("suppressGraphPreflight failed to suppress zero-blast leaf echo when WholeIndex=true")
	}
}

func TestSilenceGate_ReadOnlyPromptZeroBytesAndDeferStandsFirst(t *testing.T) {
	e := firstRepo(t, firstGoFiles, "")
	out := e.prompt("s1", "p1", "Explain how StopView computes TurnSummary")
	if out.context != "" || out.system != "" {
		t.Fatalf("read-only Turn-1 prompt leaked bytes: context=%q system=%q", out.context, out.system)
	}
	out2 := e.prompt("s1", "p2", firstAsk)
	if !strings.Contains(out2.context, "gates before done: 'go test' (inferred)") {
		t.Fatalf("deferred standsFirst did not fire on first mutating prompt: context=%q", out2.context)
	}
}

func TestSilenceGate_TestOnlyConsumersSuppressedWhenWhole(t *testing.T) {
	b := engine.Brief{
		Lines: []engine.Line{
			{Slot: slot.NewCodeLine(slot.CodeFact{Path: "tests/test_core.py", Role: slot.RoleConsumer})},
		},
		Kept: 1,
	}
	if unitBriefHasProdBlast(b, true) {
		t.Fatal("unitBriefHasProdBlast returned true for test-only consumers when whole=true")
	}
	if !unitBriefHasProdBlast(b, false) {
		t.Fatal("unitBriefHasProdBlast returned false when whole=false")
	}
}

func TestPreflightRules_CapsAtFourAndOffloadsHardControls(t *testing.T) {
	var rules []intent.Rule
	var specRules []spec.DeclaredRule
	for i := 1; i <= 6; i++ {
		id := "rule-" + string(rune('a'+i-1))
		hc := "hard"
		if i == 1 {
			hc = ""
		}
		var paths []string
		if i >= 5 {
			paths = []string{"src/*.go"}
		}
		specRules = append(specRules, spec.DeclaredRule{
			ID:     "spec:" + id,
			Source: 0,
			Rule:   spec.Rule{ID: id, Kind: "forbid_pattern", HardControl: hc, Paths: paths, Why: "rule " + id},
		})
		rules = append(rules, intent.Rule{ID: id, Trust: spec.Trusted, Why: "rule " + id})
	}
	sp := &spec.Compiled{
		Sources: []spec.Source{{Trust: spec.Trusted}},
		Rules:   specRules,
	}
	in := &intent.Intent{Paths: []string{"src/auth.go"}, Rules: rules}
	capPromptRules(sp, in)
	if len(in.Rules) != maxPromptRules {
		t.Fatalf("len(in.Rules) = %d, want %d", len(in.Rules), maxPromptRules)
	}
	got := make(map[string]bool, len(in.Rules))
	for _, r := range in.Rules {
		got[r.ID] = true
	}
	if !got["rule-e"] || !got["rule-f"] || !got["rule-a"] {
		t.Fatalf("prioritization failed: got rules %+v", in.Rules)
	}
}

func TestPreToolFence_DeclaredFactNonCodeAndChestertonFence(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")
	project, err := filepath.EvalSymlinks(e.cwd)
	if err != nil {
		t.Fatal(err)
	}
	e.cwd = project
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	apiDir := filepath.Join(project, "api")
	if err := os.MkdirAll(apiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	allowFile := filepath.Join(apiDir, "approved-breaking-changes.txt")
	if err := os.WriteFile(allowFile, []byte("existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	codeFile := filepath.Join(project, "guard.go")
	codeBody := "package main\n// INC-99 prevents empty token bypass\nif tok == \"\" {\n\treturn\n}\n"
	if err := os.WriteFile(codeFile, []byte(codeBody), 0o644); err != nil {
		t.Fatal(err)
	}
	specJSON := rv1Spec("", `{"id":"api-allowlist","kind":"declared_fact","paths":["api/approved-breaking-changes.txt"],"clause":"lines match check_api_compat failure output","why":"w","hard_control":"h"}`)
	cfBindSpecText(t, e.root, project, specJSON)
	e.start("s1")
	e.call("s1", "p1", "tu0")
	t.Setenv("AI_AGENT", "claude-code_2-1-316_harness")

	st, err := store.Open(e.root)
	if err != nil {
		t.Fatal(err)
	}

	id := harness.Identity{ID: harness.ClaudeCode, Surface: harness.SurfaceCLI}
	// 1) Non-code declared_fact PreToolUse advisory
	rawInput, _ := json.Marshal(map[string]any{
		"file_path":  allowFile,
		"old_string": "existing",
		"new_string": "changed",
	})
	at := &pretoolAt{
		StopCall: hook.StopCall{SessionID: "s1", PromptID: "p1", CWD: project},
		id:       id,
		now:      time.Now(),
		tool:     "Edit",
		input:    rawInput,
		root:     baseline.Key(project),
	}
	b := pretoolFenceNote(st, at)
	if !strings.Contains(string(b), "api-allowlist") {
		t.Fatalf("PreToolFence did not fire on non-code declared_fact target: %q", string(b))
	}

	// 2) Chesterton's fence inline INC-99 guard advisory
	rawCodeInput, _ := json.Marshal(map[string]any{
		"file_path":  codeFile,
		"old_string": "// INC-99 prevents empty token bypass\nif tok == \"\" {\n\treturn\n}",
		"new_string": "if true {\n}",
	})
	atCode := &pretoolAt{
		StopCall: hook.StopCall{SessionID: "s1", PromptID: "p1", CWD: project},
		id:       id,
		now:      time.Now(),
		tool:     "Edit",
		input:    rawCodeInput,
		root:     baseline.Key(project),
	}
	b2 := pretoolFenceNote(st, atCode)
	if !strings.Contains(string(b2), "fence-inc-99") {
		t.Fatalf("PreToolFence did not fire on inline INC-99 fence: %q", string(b2))
	}
}

func TestContractDelta_ClickIntraUnitSiblingTypesPySurfaced_And_V4(t *testing.T) {
	for _, useRidx := range []bool{false, true} {
		name := "jsonl"
		if useRidx {
			name = "ridx"
		}
		t.Run(name, func(t *testing.T) {
			e := newLessonEnv(t)
			project, err := filepath.EvalSymlinks(e.cwd)
			if err != nil {
				t.Fatal(err)
			}
			e.cwd = project
			if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			srcDir := filepath.Join(project, "src", "click")
			if err := os.MkdirAll(srcDir, 0o755); err != nil {
				t.Fatal(err)
			}
			corePath := filepath.Join(srcDir, "core.py")
			typesPath := filepath.Join(srcDir, "types.py")

			coreBefore := "def process_default(val, multiple=False):\n    return val\n"
			coreAfter := "def process_default(val, multiple=False, strict=True):\n    return val\n"
			// Place call at line 6 (moved +1 from indexed line 5 to test live confirmation!)
			typesSrc := "# 1\n# 2\n# 3\n# 4\ndef convert_param(v):\n    return process_default(v, False)\n"
			if err := os.WriteFile(corePath, []byte(coreAfter), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(typesPath, []byte(typesSrc), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, ".rashomon.json"), []byte(`{"units":[{"path":"src/click","mod_root":"src","lang":"py"}]}`), 0o644); err != nil {
				t.Fatal(err)
			}

			// Build graph store directly for src/click/core.py & src/click/types.py
			rev := graph.RevCommit("1111111111111111111111111111111111111111")
			gs := graph.NewStore()
			u := graph.UnitID("py", "src/click")
			fCore := graph.FileID("src/click/core.py")
			fTypes := graph.FileID("src/click/types.py")
			symProc := graph.SymID("py", "src/click", "func", "click.core.process_default")
			symConv := graph.SymID("py", "src/click", "func", "click.types.convert_param")
			for _, r := range []graph.Record{
				{Node: &graph.Node{ID: u, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"path": "src/click"}}},
				{Node: &graph.Node{ID: fCore, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
				{Node: &graph.Node{ID: fTypes, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
				{Node: &graph.Node{ID: symProc, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func"}}},
				{Node: &graph.Node{ID: symConv, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func"}}},
				{Edge: &graph.Edge{Src: u, Pred: graph.Contains, Dst: fCore, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
				{Edge: &graph.Edge{Src: u, Pred: graph.Contains, Dst: fTypes, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
				{Edge: &graph.Edge{Src: fCore, Pred: graph.Declares, Dst: symProc, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
				{Edge: &graph.Edge{Src: fTypes, Pred: graph.Declares, Dst: symConv, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
				{Edge: &graph.Edge{Src: symConv, Pred: graph.Calls, Dst: symProc, Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"line": "5", "argc": "2"}}},
			} {
				if r.Node != nil {
					gs.AssertNode(*r.Node)
				} else if r.Edge != nil {
					gs.AssertEdge(*r.Edge)
				}
			}
			repo, _ := baseline.RepoID(project)
			hdr := graph.Header{
				Schema:    graph.Schema,
				Repo:      repo,
				Rev:       graph.HeaderRev{Commit: rev.Commit},
				Producers: map[string]string{"py": "pylite/18"},
			}
			if useRidx {
				if err := graph.SaveFile(project, gs, hdr); err != nil {
					t.Fatal(err)
				}
			} else {
				// Write JSONL-only (no .ridx) to explicitly test the 64 KiB SIMD JSONL path.
				if err := os.MkdirAll(filepath.Join(project, ".rashomon"), 0o755); err != nil {
					t.Fatal(err)
				}
				var sb strings.Builder
				hb, _ := json.Marshal(hdr)
				sb.Write(hb)
				sb.WriteByte('\n')
				for _, n := range gs.Nodes(rev) {
					nn := n
					rb, _ := json.Marshal(graph.Record{Node: &nn})
					sb.Write(rb)
					sb.WriteByte('\n')
				}
				for _, ed := range gs.Edges(rev) {
					ee := ed
					rb, _ := json.Marshal(graph.Record{Edge: &ee})
					sb.Write(rb)
					sb.WriteByte('\n')
				}
				if err := os.WriteFile(filepath.Join(project, filepath.FromSlash(graph.GraphFile)), []byte(sb.String()), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			// Test DiffFileContracts + lookupDeltaSites + renderContractDeltaFinding (both v5 and v4)
			beforeRecs := []graph.Record{{Node: &graph.Node{ID: symProc, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "contract_sig": "(val, multiple=)", "arity_min": "1", "arity_max": "2"}}}}
			afterRecs := []graph.Record{{Node: &graph.Node{ID: symProc, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "contract_sig": "(val, multiple=, strict=)", "arity_min": "1", "arity_max": "3"}}}}
			deltas := engine.DiffFileContracts(beforeRecs, afterRecs, true)
			if len(deltas) != 1 || deltas[0].Kind != engine.DeltaSigArity {
				t.Fatalf("deltas = %+v, want DeltaSigArity", deltas)
			}
			_ = coreBefore
			readHdr, err := graph.ReadIndexHeader(filepath.Join(project, filepath.FromSlash(graph.GraphFile)))
			if err != nil {
				t.Fatal(err)
			}
			resolved := lookupDeltaSites(project, readHdr, "src/click/core.py", deltas, map[string]bool{})
			if len(resolved) != 1 || len(resolved[0].Sites) != 1 {
				t.Fatalf("resolved = %+v, want 1 intra-unit sibling site", resolved)
			}
			if got := resolved[0].Sites[0]; got.File != "src/click/types.py" || got.Line != 6 || !got.IntraUnit {
				t.Fatalf("site = %+v, want src/click/types.py:6 IntraUnit=true", got)
			}

			st, err := store.Open(e.root)
			if err != nil {
				t.Fatal(err)
			}
			fV5, ok := renderContractDeltaFinding(st, repo, resolved[0], "", 1, true)
			if !ok || !strings.Contains(fV5.Message.Text(), "src/click/types.py:6") || !strings.Contains(fV5.Message.Text(), "passes 2 of 3 arguments") {
				t.Fatalf("v5 finding = %+v (%v)", fV5.Message.Text(), ok)
			}
			if err := fV5.CheckOn(steer.EventPostToolUse); err != nil {
				t.Fatalf("v5 CheckOn(PostToolUse) failed: %v", err)
			}
			fV4, ok := renderContractDeltaFinding(st, repo, resolved[0], "", 1, false)
			if !ok || fV4.Record.Template() != "contract-delta-record/v1" {
				t.Fatalf("v4 finding record = %q (%v)", fV4.Record.Template(), ok)
			}
			if err := fV4.CheckOn(steer.EventPostToolUse); err != nil {
				t.Fatalf("v4 CheckOn(PostToolUse) failed: %v", err)
			}
			if strings.Contains(fV4.Record.Text(), "types.py") || strings.Contains(fV4.Record.Text(), "process_default") {
				t.Fatalf("v4 record leaked path or symbol: %q", fV4.Record.Text())
			}
		})
	}
}

func TestSilenceAndContractDelta_P1_62_67_68(t *testing.T) {
	// P1-62 & P1-67: mixed query+fix or unmapped/mutating actions must NOT be treated as read-only.
	for _, prompt := range []string{
		"Review internal/verify/stop.go and fix the stale bug",
		"Explain how auth validates tokens and return 404 on invalid input",
		"Please frobnicate the token cache",
	} {
		if isReadOnlyPrompt([]byte(prompt), false) {
			t.Errorf("P1-62/67: %q treated as read-only", prompt)
		}
	}
	if !isReadOnlyPrompt([]byte("Explain how StopView computes TurnSummary"), false) {
		t.Error("pure read-only prompt rejected")
	}

	// P1-68: variadic & default-param callers within [WantArityMin, WantArity] are not flagged as arity mismatches.
	dVar := engine.ContractDelta{
		Kind:         engine.DeltaSigArity,
		Symbol:       "Call",
		WasSig:       "func(x int)",
		NowSig:       "func(x int, opts ...Opt)",
		WantArity:    -1,
		WantArityMin: 1,
		Variadic:     true,
		Sites: []engine.CallerSite{
			{File: "a.go", Line: 10, CallerSym: "main", PassArity: 2, WantArity: -1},
		},
	}
	if _, ok := renderArityMismatch(dVar, slot.Ident("Call"), slot.SigDelta("a"), slot.SigDelta("b")); ok {
		t.Fatal("P1-68: valid variadic caller with 2 >= min 1 flagged as arity mismatch")
	}
}
