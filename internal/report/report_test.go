package report

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestAccounting_ACallTheHookRefusedIsDenied: a call with a pretool_denied is
// denied before running, whether its result's words are ones isDenial knows or
// ones a later Claude Code might write, and whether it left a result at all:
// it is on neither recording-gap list, its result is not counted as one, and
// the session has no execution mismatch. A refused id that ran is held to its
// execution, and one of another transcript is not named here. Break: leave the
// store's word out, or count the refused result.
func TestAccounting_ACallTheHookRefusedIsDenied(t *testing.T) {
	for _, c := range []struct{ name, content string }{
		{"the words this build knows", hookRefusal},
		{"words it does not", "Blocked before running."},
		{"no result", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.jsonl")
			body := `{"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_no"},{"type":"tool_use","id":"toolu_ran"}]}}` + "\n" +
				hookRefusedLine(t, "toolu_ran", false, "ok")
			if c.content != "" {
				body += hookRefusedLine(t, "toolu_no", true, c.content)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			decl := func(id, path string) store.Declaration {
				return store.Declaration{ToolUseID: id, ToolName: "Bash", SessionID: "s", TranscriptPath: path}
			}
			run := &store.Run{
				Declarations: []store.Declaration{decl("toolu_no", path), decl("toolu_ran", path), decl("toolu_far", path+".other")},
				Executions:   []store.Execution{{ToolUseID: "toolu_ran", SessionID: "s"}},
			}
			for _, id := range []string{"toolu_no", "toolu_ran", "toolu_far"} {
				run.PretoolDenied = append(run.PretoolDenied, *store.NewPretoolDenied("s", id, "keep-migrations", "spec", "sha256:1", 1))
			}
			sess := buildFromDisk(run)
			tr := groupFor(t, sess, path)
			if !slices.Equal(tr.DeniedByUser, []string{"toolu_no"}) {
				t.Errorf("denied_by_user = %v, want toolu_no alone", tr.DeniedByUser)
			}
			if len(tr.ExecutedButUnrecorded) != 0 || len(tr.DeclaredWithoutResult) != 0 {
				t.Errorf("executed_but_unrecorded %v, declared_without_result %v, want neither", tr.ExecutedButUnrecorded, tr.DeclaredWithoutResult)
			}
			if tr.ResultsInTranscript == nil || *tr.ResultsInTranscript != 1 {
				t.Errorf("results_in_transcript = %v, want the one call that ran", tr.ResultsInTranscript)
			}
			if len(sess.Declarations.WithoutExecution) != 0 {
				t.Errorf("without_execution = %v: each is refused or ran", sess.Declarations.WithoutExecution)
			}
			if slices.Contains(sess.Coverage.Reasons, ReasonExecutionMismatch) {
				t.Errorf("coverage reasons %v name a mismatch for a refusal", sess.Coverage.Reasons)
			}
		})
	}
}

// TestAccounting_SettlingARefusalLeavesTheReadAlone: the sets the read step
// handed over are not written, and with no refusal they are handed back as
// they are.
func TestAccounting_SettlingARefusalLeavesTheReadAlone(t *testing.T) {
	set := NewTranscriptSet()
	set.IDs["a"], set.Results["a"] = true, true
	results, denied := settleHookDenied(set, nil, map[string]bool{"a": true, "elsewhere": true})
	if len(results) != 0 || len(denied) != 1 || !denied["a"] {
		t.Errorf("settled to results %v and denials %v, want a denied alone", results, denied)
	}
	if !set.Results["a"] || len(set.Denied) != 0 {
		t.Errorf("the read's sets were written: %+v", set)
	}
	if results, _ := settleHookDenied(set, nil, nil); !results["a"] {
		t.Error("with no refusal the results are not the read's")
	}
}
