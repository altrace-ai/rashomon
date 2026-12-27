package main

import (
	"github.com/altrace-ai/rashomon/internal/checktrail"
	"github.com/altrace-ai/rashomon/internal/hookio"
	"github.com/altrace-ai/rashomon/internal/recap"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

// The checks run elsewhere at the two places work leaves a session: the note
// before a push or a pull request, and the turn's end line. Both read CI's
// rows from the transcript's tail, and only where the record holds a shell
// call that could have read them (verify.MayHoldCI).

// ciBoundary is the note of a CI check failing in its newest read before b,
// nil for a commit, a subagent's call and a run with no CI to read.
func ciBoundary(st *store.Store, p *hookio.Payload, run *store.Run, b verify.Boundary, pt verify.Point) []steer.Finding {
	if pt.AgentID != nil || b.Commit && !b.PullRequest || !verify.MayHoldCI(run) {
		return nil
	}
	calls, seq := verify.Cited(run, trailOf(p))
	if len(calls) == 0 {
		return nil
	}
	tool, _ := p.Str(hookio.ToolName)
	line, _ := shape.CommandLine(tool, p.Value(hookio.ToolInput), store.MaxCommandBytes)
	_, logs := checktrail.Reads(line)
	return verify.CIBoundary(run, calls, seq, b, logs, pt, st.Key())
}

// openAtStop is the checks the turn ends with still failing, for the person's
// line: the failed gates and project scripts the record holds, then each CI
// check failing in its newest read of the transcript.
func openAtStop(st *store.Store, run *store.Run, gates []verify.GateState, seq int64, root, transcript string) []recap.OpenCheck {
	var out []recap.OpenCheck
	for _, f := range verify.OpenFailures(run, gates, seq, provenScripts(root, st.Key())) {
		out = append(out, recap.OpenCheck{Gate: f.Gate, Script: f.Script, Program: f.Program, Seq: f.Seq, Exit: f.Exit})
	}
	if transcript == "" || !verify.MayHoldCI(run) {
		return out
	}
	calls, at := verify.Cited(run, checktrail.Read(transcript, nil))
	for _, c := range checktrail.State(calls).Checks {
		if c.State == "fail" {
			out = append(out, recap.OpenCheck{CI: c.Name, Seq: at[c.Last.ID]})
		}
	}
	return out
}
