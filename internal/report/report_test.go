package report

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestAccounting_ACallTheHookRefusedIsDenied: a call with a pretool_denied is
// denied by the hook and not by the user, whether its result's words are ones isDenial knows or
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
			if !slices.Equal(tr.DeniedByHook, []string{"toolu_no"}) || tr.DeniedByUser == nil || len(tr.DeniedByUser) != 0 {
				t.Errorf("denied_by_hook = %v, denied_by_user = %v, want toolu_no by the hook alone", tr.DeniedByHook, tr.DeniedByUser)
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
// handed over are not written. A call the store says the hook refused leaves the
// results and the user's denials for the hook's; one the transcript says the
// hook refused and the store says ran is a result.
func TestAccounting_SettlingARefusalLeavesTheReadAlone(t *testing.T) {
	set := NewTranscriptSet()
	set.IDs["a"], set.Results["a"] = true, true
	set.IDs["b"], set.Denied["b"] = true, true
	set.IDs["ran"], set.HookDenied["ran"] = true, true
	results, denied, byHook := settleHookDenied(set, nil, map[string]bool{"a": true, "b": true, "elsewhere": true}, map[string]bool{"ran": true})
	if len(results) != 1 || !results["ran"] || len(denied) != 0 || len(byHook) != 2 || !byHook["a"] || !byHook["b"] {
		t.Errorf("settled to results %v, denials %v and hook denials %v, want ran, none, and a and b", results, denied, byHook)
	}
	if !set.Results["a"] || !set.Denied["b"] || !set.HookDenied["ran"] || len(set.Results) != 1 || len(set.HookDenied) != 1 {
		t.Errorf("the read's sets were written: %+v", set)
	}
	if results, denied, _ := settleHookDenied(set, nil, nil, nil); !results["a"] || !denied["b"] {
		t.Error("with no refusal the results and denials are not the read's")
	}
}

// TestAccounting_AHookDenialTheTranscriptAloneTells: with no pretool_denied on
// record the transcript's words name the hook's refusal, on no gap list; where an
// execution of the call is on record it ran, and is held to that.
func TestAccounting_AHookDenialTheTranscriptAloneTells(t *testing.T) {
	for _, ran := range []bool{false, true} {
		const path = "t.jsonl"
		body := `{"message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_no"}]}}` + "\n" + hookRefusedLine(t, "toolu_no", true, hookRefusal)
		set := NewTranscriptSet()
		if err := TranscriptIDs(strings.NewReader(body), set); err != nil {
			t.Fatal(err)
		}
		run := &store.Run{Declarations: []store.Declaration{{ToolUseID: "toolu_no", ToolName: "Bash", SessionID: "s", TranscriptPath: path}}}
		want := []string{"toolu_no"}
		if ran {
			run.Executions, want = []store.Execution{{ToolUseID: "toolu_no", SessionID: "s"}}, []string{}
		}
		tr := groupFor(t, build(run, map[string]TranscriptReading{path: {Set: set}}), path)
		if !slices.Equal(tr.DeniedByHook, want) || len(tr.DeniedByUser)+len(tr.ExecutedButUnrecorded)+len(tr.DeclaredWithoutResult) != 0 {
			t.Errorf("ran %v: %+v, want denied_by_hook %v and no gap", ran, tr, want)
		}
		if denied := deniedSet([]Transcript{tr}); denied["toolu_no"] == ran {
			t.Errorf("ran %v: the chain's denied set is %v", ran, denied)
		}
	}
}

// TestRollup_ASideLoadedSessionIsSettledByItsProof: the absent entries before the
// first present_invocation are what a session with --settings hooks writes before
// all three have run, and count for nothing; one after it, one with no such
// record, and any other reason before it, count. Break: forgive every absent
// entry of a run that holds the proof.
func TestRollup_ASideLoadedSessionIsSettledByItsProof(t *testing.T) {
	absent, probe := store.ReasonHookEntryAbsent, store.ReasonProbeAbsent
	bad := func(phase string, reason *string, entry string) store.Coverage {
		return store.Coverage{Phase: phase, State: store.StateUnverified, Reason: reason, HookEntry: entry}
	}
	start, call := bad(store.PhaseStart, &absent, store.EntryAbsent), bad(store.PhaseCall, &absent, store.EntryAbsent)
	proof := func(phase string) store.Coverage {
		return store.Coverage{Phase: phase, State: store.StateVerified, HookEntry: store.EntryPresentInvocation}
	}
	for _, c := range []struct {
		name    string
		covs    []store.Coverage
		reasons []string
		atStart string
	}{
		{"proved", []store.Coverage{start, call, proof(store.PhasePost), proof(store.PhaseEnd)}, nil, store.EntryPresentInvocation},
		{"never proved", []store.Coverage{start, call}, []string{absent}, store.EntryAbsent},
		{"absent after the proof", []store.Coverage{start, proof(store.PhasePost), call}, []string{absent}, store.EntryPresentInvocation},
		{"another reason before it", []store.Coverage{start, bad(store.PhaseCall, &probe, store.EntryAbsent), proof(store.PhasePost)}, []string{probe}, store.EntryPresentInvocation},
		{"prior settings entry before proof", []store.Coverage{{Phase: store.PhaseStart, State: store.StateVerified, HookEntry: store.EntryPresentSettings}, call, proof(store.PhasePost)}, []string{absent}, store.EntryPresentSettings},
		{"prior settings entry directly to proof", []store.Coverage{{Phase: store.PhaseStart, State: store.StateVerified, HookEntry: store.EntryPresentSettings}, proof(store.PhasePost)}, []string{absent}, store.EntryPresentSettings},
	} {
		f := RollupCoverage(c.covs)
		if !slices.Equal(f.Reasons, c.reasons) || f.HookEntryAtStart != c.atStart || !f.StartRecorded {
			t.Errorf("%s: %+v, want reasons %v and %s at start", c.name, f, c.reasons, c.atStart)
		}
	}
}
