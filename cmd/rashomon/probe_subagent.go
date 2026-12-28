package main

import (
	"io"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fault"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// probeSubagent is the probe entry's third word, the one command line of
// SubagentStart and SubagentStop (W-M4.3).
const probeSubagent = "subagent"

// probeEntry is the probe command: the subagent and instructions words go to
// their own handlers, and every other argument, an unknown one included, to
// cmdProbe.
func probeEntry(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == probeSubagent {
		return cmdProbeSubagent(args, stdin, stderr)
	}
	if len(args) > 0 && args[0] == probeInstructions {
		return cmdProbeInstructions(args, stdin, stderr)
	}
	return cmdProbe(args, stdin, stdout, stderr)
}

// cmdProbeSubagent marks that a subagent started or stopped in the session
// and records which (recordSubagentEvent), and does nothing else: nothing on
// stdout, exit 0 whatever happens. At SubagentStop an exit of 2 would keep the
// subagent running, so the whole body is under the barrier cmdProbe's is.
//
// It reads the payload's ids, agent_type and hook_event_name and no other
// key: last_assistant_message is the subagent's words, which no part of this
// entry reads, and what a subagent is told is W-M4.5's. A call made on a
// paused machine writes no coverage record, unlike the other entries': no call
// and no turn goes unrecorded by its absence.
func cmdProbeSubagent(args []string, stdin io.Reader, stderr io.Writer) int {
	return guardedHook(stderr, func() error {
		hook.IgnoreBrokenPipe()
		fault.Inject(fault.PointProbeStart)

		payload, _, standDown, _ := claudeHostGuard(stdin)
		if standDown {
			return nil
		}
		event := subagentEvent(payload)
		if event == "" || pausedNow() {
			return nil
		}
		st := openForHook(args, stderr)
		if st == nil || standsDown(args, st, stderr) {
			return nil
		}
		markFired(st, sessionOf(payload), event)
		recordSubagentEvent(st, payload, event, time.Now())
		return nil
	})
}

// recordSubagentEvent appends the subagent record of one of the two events
// and, at a start, takes the agent's marker, so that an agent starts once
// whichever comes first, this event or its first tool call
// (noteSubagentPreTool): a start whose marker is taken is not said again. A record that
// cannot be written is dropped: the entry has no one to tell. The payload's
// stop_hook_active is not among the keys an intake keeps (hookio.KeyNames),
// so the record's is null, which is unknown and not false.
func recordSubagentEvent(st *store.Store, payload *hookio.Payload, event string, now time.Time) {
	sessionID := sessionOf(payload)
	if sessionID == "" {
		return
	}
	rec := subagentRecord(payload, "stop", now)
	if event == "SubagentStart" {
		rec.Phase = "start"
		if rec.AgentID != nil && !st.TakeSubagentSeen(sessionID, store.SubagentMarkerName(st.Key(), *rec.AgentID)) {
			return
		}
	}
	_ = st.AppendSubagent(sessionID, rec)
}

// subagentRecord is the record of the payload's agent at phase: its ids and
// type, and never its words. A key of the wrong type reads as absent. An agent
// with no type is one Claude Code runs for itself.
func subagentRecord(payload *hookio.Payload, phase string, now time.Time) *store.Subagent {
	promptID, _ := payload.Str(hookio.PromptID)
	agentID, _ := payload.Str(hookio.AgentID)
	agentType, _ := payload.Str(hookio.AgentType)
	return &store.Subagent{EventHeader: store.EventHeader{RecordedAtMS: now.UnixMilli()}, PromptID: orNull(promptID),
		AgentID: orNull(agentID), AgentType: orNull(agentType), Phase: phase, Internal: agentType == ""}
}

// noteSubagentPreTool records the start of the subagent p's tool call was
// made by, where nothing has yet: a client that fires no SubagentStart still
// shows each agent once, at its first call. It reports whether it wrote the
// record: false for a call of the main agent's or one with no session, and for
// an agent already seen, which costs one failed create.
func noteSubagentPreTool(st *store.Store, p *hookio.Payload, now time.Time) bool {
	if st == nil || p == nil {
		return false
	}
	sessionID := sessionOf(p)
	rec := subagentRecord(p, "start", now)
	if sessionID == "" || rec.AgentID == nil || !st.TakeSubagentSeen(sessionID, store.SubagentMarkerName(st.Key(), *rec.AgentID)) {
		return false
	}
	return st.AppendSubagent(sessionID, rec) == nil
}

// subagentEvent is which of the two events the payload names, "" for any
// other name and for no payload.
func subagentEvent(payload *hookio.Payload) string {
	if payload == nil {
		return ""
	}
	name, _ := payload.Str(hookio.HookEventName)
	if name == install.EventSubagentStart || name == install.EventSubagentStop {
		return name
	}
	return ""
}

// pausedNow is checkPaused's question with no record written: a marker that
// is there and cannot be read is a pause, and any other failure to read the
// store root is not one.
func pausedNow() bool {
	root, err := store.DefaultRoot()
	if err != nil {
		return false
	}
	paused, _, err := store.Paused(root)
	return paused || err != nil && store.MarkerUnreadable(root)
}
