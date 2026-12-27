package main

import (
	"strings"

	"github.com/altrace-ai/rashomon/internal/hookio"
	"github.com/altrace-ai/rashomon/internal/recap"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

// The checks run elsewhere at the two places work leaves a session: the note
// before a push or a pull request, and the turn's end line. Both read CI's
// rows from the transcript's tail, which is parsed only where it holds the
// bytes of a CI read (tailCalls), whatever the line's first program was.

// ciBoundary is the note of a CI check failing in its newest read before b,
// nil for a commit, a subagent's call and a tail with no CI read. Its caller
// has already found that a note can reach the agent.
func ciBoundary(st *store.Store, p *hookio.Payload, run *store.Run, b verify.Boundary, pt verify.Point) []steer.Finding {
	transcript, _ := payloadTranscript(p)
	if pt.AgentID != nil || b.Commit && !b.PullRequest || transcript == "" {
		return nil
	}
	calls := tailCalls(transcript, false)
	if len(calls) == 0 {
		return nil
	}
	tool, _ := p.Str(hookio.ToolName)
	line, _ := shape.CommandLine(tool, p.Value(hookio.ToolInput), store.MaxCommandBytes)
	// The push's own line may read the log, in whatever form it runs gh.
	return verify.NewTrail(run, calls).CIBoundary(run, b, strings.Contains(line, "gh run view"), pt, st.Key())
}

// openAtStop is the checks the turn ends with open, for the person's line:
// the failed gates and project scripts the record holds, then each CI check
// failing in its newest read of the transcript. A script that a later line of
// the transcript ran and passed, with other arguments, is not among them
// (verify.Trail.PassedSince). One edited since it failed is among them as a
// check that failed and has not run since, which is what the record holds,
// as is one with an edit declared after it and no outcome on record, and a
// CI check pushed over since it was read. A call that only removed files is
// no edit, and a script one removed is among them as deleted, named by the
// record's own word for the removed file (verify.Trail.AfterRemovals). A CI
// check is named at the end of the turn that read it, under prompt, and at no
// later one.
func openAtStop(st *store.Store, run *store.Run, gates []verify.GateState, seq int64, root, transcript, prompt string) []recap.OpenCheck {
	failed := verify.OpenFailures(run, gates, seq, provenScripts(root, st.Key(), verify.RemovedPaths(run)...))
	var trail verify.Trail
	if transcript != "" {
		trail = verify.NewTrail(run, tailCalls(transcript, len(failed) > 0))
	}
	var out []recap.OpenCheck
	for _, f := range failed {
		if !trail.PassedSince(f.Call) {
			f = trail.AfterRemovals(run, f)
			out = append(out, recap.OpenCheck{Gate: f.Gate, Script: f.Script, Program: f.Program, Seq: f.Seq, Deleted: f.Deleted, Exit: f.Exit,
				Since: f.Edited, Unsettled: f.Unsettled})
		}
	}
	for _, c := range trail.OpenCI(run, prompt) {
		out = append(out, recap.OpenCheck{CI: c.Name, Seq: c.Seq, Since: c.Pushed})
	}
	return out
}
