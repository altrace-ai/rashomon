package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// cmdPost handles one PostToolUse invocation, under the same rule as hook: it
// is invoked by Claude Code and it always succeeds. Once the record is
// durable it runs the steer step and prints what the step returns, the one
// line it writes to stdout; a record that may be lost is not cited, so after
// a failed Flush the step does not run (card 2.3 R1).
//
// A declaration is a request. This is what closes it: the record that the call
// the agent asked for went on to run.
func cmdPost(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Guarded whole, for the reason given in cmdHook.
	return guardedHook(stderr, func() error {
		hook.IgnoreBrokenPipe()
		sig := hook.WatchSignals()
		defer sig.Stop()

		payload, in, standDown, id := claudeHostGuard(stdin)
		if standDown {
			return nil
		}

		if checkPaused(args, in(), store.PhasePost, stderr) {
			return nil
		}

		st := openForHook(args, stderr)
		if st == nil {
			return nil
		}
		if standsDown(args, st, stderr, install.EventPostToolUse, install.EventPostToolUseFailure) {
			return nil
		}

		p := hook.NewPost(st, time.Now)
		// Group commit, as in cmdHook.
		st.DeferDurability()
		// See cmdHook's own comment on payload != nil.
		captureErr := safe.Guard(func() error {
			if payload != nil {
				return p.CapturePayload(payload)
			}
			return p.Capture(in())
		})
		// As in cmdHook: Guard is for Close's panic, and a coverage record
		// Close did not write reads as its absence (H-10).
		_ = safe.Guard(func() error { p.Close(sig, captureErr); return nil })
		markFired(st, sessionOf(payload), postEvent(payload))
		if err := safe.Guard(p.Flush); err != nil {
			fmt.Fprintln(stderr, flushLostLine)
			return nil
		}
		env := steerEnv(id, time.Now(), st.Root())
		call, _ := p.Call()
		kind := postKindOf(call.Tool)
		switch kind {
		case postReads:
			env.Join, _ = blastDeltaJoin(st, p, env)
		case postActs:
			env.Join = editJoins(st, p, env)
		}
		// An approved lesson at its trigger ranks below both (learned-fact's
		// priority), as at the prompt (learn_deliver.go). Its trigger can be a
		// read, so it is asked of every call.
		transcript, _ := payloadTranscript(payload)
		if kind == postActs {
			// The prompts queued behind a call that only read are folded by the
			// next one that may write, or at the turn's end.
			foldPostQueued(st, payload, transcript)
		}
		env.Join = append(env.Join, learnJoin(st, p, env, transcript)...)
		if kind == postActs {
			env.Join = append(env.Join, guardrailJoin(st, p, env)...)
			env.Join = append(env.Join, peerEditJoin(st, p, env, payload)...)
			env.Join = append(env.Join, directiveJoin(st, p, env, transcript)...)
		}
		if b := p.Steer(env); len(b) > 0 {
			fmt.Fprintln(stdout, string(b))
		}
		return nil
	})
}

// postKind is what a tool's post is asked: nothing of the project for a search,
// what depends on the lines for a read, and every check for a call that may have
// changed something.
type postKind uint8

const (
	postActs postKind = iota
	postReads
	postSearches
)

// postKindOf is tool's kind. The names are Claude Code's own and this program's
// own server's; a tool not named here may have changed something.
func postKindOf(tool string) postKind {
	if strings.HasPrefix(tool, "mcp__rashomon__") {
		return postSearches
	}
	switch tool {
	case "Grep", "Glob", "LS", "ToolSearch", "TodoWrite":
		return postSearches
	case "Read":
		return postReads
	}
	return postActs
}

// editJoins is what a call that may have changed code is told of it. A breaking
// change of a contract is told alone. Else the unit's brief is said where the
// session keeps one, and where it keeps none the dependents of the symbol
// edited are (blastDeltaJoin); with neither, unitBriefJoin reads the unit or
// counts its miss. Contract delta and conflict outrank unit brief by priority
// (card m2-seam1 D6).
func editJoins(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	var cdFound, about []steer.Finding
	if !p.IsInertEdit() {
		var breaking, told bool
		if cdFound, breaking = contractDeltaJoin(st, p, env); !breaking {
			kept := unitBriefKept(st, p)
			if kept {
				if about = unitBriefJoin(st, p, env); len(about) > 0 {
					cdFound = nil
				}
			}
			if len(about) == 0 {
				about, told = blastDeltaJoin(st, p, env)
				if !told && !kept {
					if about = unitBriefJoin(st, p, env); len(about) > 0 {
						cdFound = nil
					}
				}
			}
		}
	}
	return append(append(cdFound, conflictJoin(st, p, env)...), about...)
}

// foldPostQueued is foldQueuedDirectives after a tool call of the main
// agent's. A subagent's call names the subagent's own transcript, or the
// session's while its main agent waits, and nothing is queued to it.
func foldPostQueued(st *store.Store, payload *hookio.Payload, transcript string) {
	if payload == nil {
		return
	}
	if agentID, _ := payload.Str(hookio.AgentID); agentID != "" {
		return
	}
	promptID, _ := payload.Str(hookio.PromptID)
	cwd, _ := payload.Str(hookio.CWD)
	_ = safe.Guard(func() error {
		foldQueuedDirectives(st, sessionOf(payload), promptID, keyOf(cwd), transcript, time.Now())
		return nil
	})
}

// payloadTranscript is the payload's transcript_path, "" with no payload or
// none in it.
func payloadTranscript(payload *hookio.Payload) (string, bool) {
	if payload == nil {
		return "", false
	}
	s, err := payload.Str(hookio.TranscriptPath)
	return s, err == nil && s != ""
}

// openPostView opens the index under root for a post's few lookups: the binary
// index, and where the repository has none, the records of a small one. An
// index of another shape is not read at a post.
func openPostView(root string) (graph.View, graph.Header, bool) {
	path := filepath.Join(root, filepath.FromSlash(graph.GraphFile))
	hdr, err := graph.ReadIndexHeader(path)
	if err != nil || hdr.Rev.Commit == "" {
		return nil, hdr, false
	}
	if hdr.Ridx != "" || hdr.Schema == graph.SchemaRidx {
		rv, ok := openRidxOf(root, hdr)
		if !ok {
			return nil, hdr, false
		}
		return rv, hdr, true
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() > blastRecordsMax {
		return nil, hdr, false
	}
	s, hdr, err := graph.LoadFile(root)
	if err != nil {
		return nil, hdr, false
	}
	return s, hdr, true
}

// unitBriefKept reports whether the session keeps a brief of the unit the call
// landed in.
func unitBriefKept(st *store.Store, p *hook.Post) bool {
	e, ok := p.LandedGoEdit()
	if !ok || st == nil {
		return false
	}
	unit, ok := e.Unit()
	if !ok {
		return false
	}
	_, err := os.Lstat(filepath.Join(graph.UnitBriefDir(st.Root(), e.Session), graph.UnitBriefFileName(e.Root, unit)))
	return err == nil
}

// directiveJoin tells the agent of a call that goes against what the person
// asked to stand in this session (directive.ProjectRules, read to the
// subcommand by AdviceRules). It is advice at the post and blocks nothing: what
// a prompt said is never a rule PreToolUse refuses a call by.
func directiveJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, transcript string) []steer.Finding {
	if st == nil || p == nil {
		return nil
	}
	cf, ok := p.Call()
	if !ok || cf.Failed || cf.Interrupted || cf.Session == "" {
		return nil
	}
	call := verify.RuleCall{Seq: cf.Seq, ToolName: cf.Tool, CWD: cf.Cwd, ToolUseID: cf.ToolUseID}
	switch cf.Tool {
	case "Bash":
		call.Command, _ = shape.CommandLine(cf.Tool, cf.Input, store.MaxCommandBytes)
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		if name := shape.DeclaredPath(cf.Tool, cf.Input); name != nil {
			call.FilePath = *name
		}
	}
	if call.Command == "" && call.FilePath == "" || p.Unheard(env) || !directiveHeard(env, cf.AgentID) {
		return nil
	}
	standing := session.LoadFrontier(st, cf.Session).Directives
	rules := directive.ProjectRules(standing)
	if len(rules) == 0 {
		return nil
	}
	if call.Command != "" {
		cmds, whole := shape.Commands(call.Command)
		rules, call.Cmds = directive.AdviceRules(rules, standing, transcript, st.Key(), cmds, whole)
		call.CmdsRead, call.CmdsOK = true, whole
	}
	call.Project = baseline.Key(cf.Cwd)
	at := verify.Point{Seq: cf.Seq, SessionID: cf.Session, StoreRoot: st.Root()}
	if cf.AgentID != "" {
		at.AgentID = &cf.AgentID
	}
	view := verify.RulesAtCall(&spec.Compiled{Trust: spec.Builtin, Rules: rules}, call, at, string(steer.EventPostToolUse))
	var out []steer.Finding
	for _, f := range view.Findings {
		if f.Pattern == pattern.PlatformRule || f.Pattern == pattern.Integrity {
			f.MaxLevel, f.StopForm = steer.LevelNudge, steer.StopFormNone
			out = append(out, f)
		}
	}
	return out
}

// directiveHeard reports whether the policy sends a standing directive's note at
// this post, over the channels the client carries there.
func directiveHeard(env hook.SteerEnv, agentID string) bool {
	version, source := steer.ClientVersion(env.AIAgent)
	can := steer.CapsFor(string(steer.EventPostToolUse), steer.Client{Version: version, Source: source,
		MirrorInBand: env.MirrorInBand, Subagent: agentID != "",
		ClaudeHarness: env.HarnessID == string(harness.ClaudeCode) || env.HarnessID == string(harness.ClaudeCodePresumed)})
	v := steer.Violation{RuleID: "session-directive", Source: steer.SourceDirective, Certainty: steer.CertHeuristic,
		Severity: steer.SevAdvisory, Trusted: true, AgentID: agentID}
	return steer.DecideIntervention(v, steer.StagePostTool, can) == steer.ActionAdvisoryNudge
}
