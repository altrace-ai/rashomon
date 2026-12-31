package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestTranscript_PreToolUseHookDenialAndMetaAreDeniedNotMismatch(t *testing.T) {
	hookErrText := "PreToolUse:Bash hook error: rashomon rule directive:46218a91: session directive from turn 1 bars git"
	realFailText := "Exit code 1\n" + hookErrText

	path := filepath.Join(t.TempDir(), "hook_denial.jsonl")
	lines := []map[string]any{
		{"message": map[string]any{"role": "assistant", "content": []blk{
			{Type: "tool_use", ID: "toolu_hook_text"},
			{Type: "tool_use", ID: "toolu_hook_meta"},
			{Type: "tool_use", ID: "toolu_real_exec"},
		}}},
		{
			"message": map[string]any{"role": "user", "content": []blk{
				{Type: "tool_result", ToolUseID: "toolu_hook_text", IsError: true, Content: hookErrText},
				{Type: "tool_result", ToolUseID: "toolu_hook_meta", IsError: true, Content: "blocked by policy"},
				{Type: "tool_result", ToolUseID: "toolu_real_exec", IsError: true, Content: realFailText},
			}},
			"tool_result_meta": []map[string]any{
				{"tool_use_id": "toolu_hook_meta", "non_execution_kind": "permission-rule", "refused_by": "hook"},
			},
		},
	}
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read-only
	set := NewTranscriptSet()
	if err := TranscriptIDs(f, set); err != nil {
		t.Fatalf("TranscriptIDs: %v", err)
	}
	results, denied := set.Results, set.HookDenied
	for _, id := range []string{"toolu_hook_text", "toolu_hook_meta"} {
		if !denied[id] {
			t.Errorf("%s not marked denied (denied=%v)", id, denied)
		}
		if results[id] {
			t.Errorf("%s counted in results; would trigger false executed_but_unrecorded", id)
		}
	}
	if denied["toolu_real_exec"] || !results["toolu_real_exec"] {
		t.Errorf("toolu_real_exec with Exit code 1 prefix misclassified: denied=%v results=%v", denied["toolu_real_exec"], results["toolu_real_exec"])
	}
}

func TestFamilies_MultilineExportWrapperResolvesUnittestRunnerToPythonFamily(t *testing.T) {
	key := []byte("fam-multiline-py")
	cmd := "export PYTHONPATH=$PWD/python\npython -m unittest pyspark.sql.tests.arrow.test_arrow_grouped_map"
	raw, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	run := &store.Run{
		Declarations: []store.Declaration{{
			ToolUseID: "toolu_py_multi",
			ToolName:  "Bash",
			SessionID: "sess-py",
			Shape:     shape.Derive("Bash", raw, key),
		}},
		Executions: []store.Execution{{
			ToolUseID:   "toolu_py_multi",
			SessionID:   "sess-py",
			ExecutionV5: store.ExecutionV5{GateOutput: &store.GateOutput{Parser: "unittest"}},
		}},
	}
	fc := buildFamilies(run, nil)
	f, ok := familyByName(fc, "python")
	if !ok || f.Calls != 1 {
		t.Fatalf("expected python family with 1 call, got %+v (ok=%v, not_exercised=%v)", f, ok, fc.NotExercised)
	}
	if slices.Contains(fc.NotExercised, "python") {
		t.Errorf("python listed in NotExercised: %v", fc.NotExercised)
	}
}
