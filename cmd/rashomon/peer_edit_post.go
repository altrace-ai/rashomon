package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The peer note: at a call that changed a file another live session of the
// repository changed in the last half hour, that it did. What the sessions
// changed is read from the live-session registry, never from their runs.

const (
	// peerEditKeyPrefix opens an agent-interference note's steer key: the
	// prefix, then the file, the other session (both keyed digests) and the
	// time of that session's write, joined by ':'. A write is told once, so
	// the key of one already told is in the steer log.
	peerEditKeyPrefix = "wrote:"
	// peerEditPerPrompt is the most of these notes one prompt is given.
	peerEditPerPrompt = 1
	// peerEditDeadline is how long the join may take: past it, it says nothing.
	peerEditDeadline = 10 * time.Millisecond
)

// The registry's read and the clock the deadline is read from, which a test
// replaces. store.LivePeers holds the deadline to the real clock.
var (
	livePeersHook   = store.LivePeers
	peerDeadlineNow = time.Now
)

// peerEditJoin records what the call changed for the repository's other
// sessions, and is the call's agent-interference note where one of them
// changed the same file. Every landed write is recorded, a shell line's and a
// subagent's among them, and that of a call that failed after it wrote, which
// is told nothing itself. The other sessions are asked for only where the
// policy would send the note (peerEditHeard), so a call whose note reaches no
// one reads nothing of them, but for a call with files a tree diff alone
// found, which asks whose those are before it records them (peerOwnPaths). A
// write outside a repository has no peers, and is not recorded, as such a
// session's start is not (hook.RunProbe).
func peerEditJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, payload *hookio.Payload) []steer.Finding {
	call, ok := p.Call()
	if !ok || !p.ScopeV5() {
		return nil // below v5 no record holds a path
	}
	muts := p.LandedMutations()
	paths := peerPaths(muts)
	if len(paths) == 0 {
		return nil
	}
	deadline := peerDeadlineNow().Add(peerEditDeadline)
	worktree := muts[0].ProjectRoot
	commonDir := peerCommonDir(worktree)
	if commonDir == "" || peerLate(deadline) {
		return nil
	}
	if walked, beforeMS := peerWalked(muts, paths), p.BeforeWalkUnixMS(); len(walked) > 0 && beforeMS > 0 {
		paths = peerOwnPaths(st.Root(), commonDir, call.Session, worktree, paths, walked, beforeMS, env.Now, deadline)
		if len(paths) == 0 || peerLate(deadline) {
			return nil // none is its own, or whose they are was not read in time
		}
	}
	nowMS := env.Now.UnixMilli()
	// A write that is not recorded is one a peer is not told of, and no more.
	_ = store.TouchLiveSession(st.Root(), store.LiveSessionEntry{Session: call.Session, CommonDir: commonDir, Worktree: worktree,
		UpdatedUnixMS: nowMS, LastMutUnixMS: nowMS, Paths: paths}, env.Now)
	if call.Failed || call.Interrupted || !peerEditHeard(p, env, payload, call, string(muts[0].FactID)) || peerLate(deadline) {
		return nil
	}
	peers := livePeersHook(st.Root(), commonDir, call.Session, paths, env.Now, deadline)
	if len(peers) == 0 || peerLate(deadline) {
		return nil
	}
	writes := peerWrites(st.Root(), commonDir, call.Session, paths, peers, env.Now, deadline)
	return peerEditFinding(st, call, payload, worktree, writes, env.Now, deadline)
}

// peerLate reports whether the join's deadline has passed. It is no closure of
// peerEditJoin's: one that held env would move it to the heap at every call.
func peerLate(deadline time.Time) bool { return !peerDeadlineNow().Before(deadline) }

// peerWrite is another session's write of one file, at by.LastMutUnixMS.
type peerWrite struct {
	file string
	by   store.LiveSessionEntry
}

// peerWrites is each write of paths by one of peers, the sessions that wrote
// any of them. A session's time is that of the newest file it was asked for
// by, so where there are more files than one each is asked for alone, and none
// is told with another's time. nil once late.
func peerWrites(root, commonDir, session string, paths []string, peers []store.LiveSessionEntry, now, deadline time.Time) []peerWrite {
	var out []peerWrite
	for i, file := range paths {
		if len(paths) > 1 {
			if peerLate(deadline) {
				return nil
			}
			peers = livePeersHook(root, commonDir, session, paths[i:i+1:i+1], now, deadline)
		}
		for _, peer := range peers {
			if slices.Contains(peer.Paths, file) {
				out = append(out, peerWrite{file, peer})
			}
		}
	}
	return out
}

// peerEditHeard reports whether the policy sends the note at this call: a
// person or an opt-in reads the session, its notes are on, and the client
// carries a note there. A subagent's call carries one from Claude Code 2.1.354
// on (Ruling 2A), and none below it.
func peerEditHeard(p *hook.Post, env hook.SteerEnv, payload *hookio.Payload, call hook.CallFacts, factID string) bool {
	attended := !env.CI && env.Surface != string(harness.SurfaceSDK) || env.Headless
	var can steer.ChannelCap
	if attended && payload != nil && !p.Unheard(env) {
		version, source := steer.ClientVersion(env.AIAgent)
		can = steer.CapsFor(string(steer.EventPostToolUse), steer.Client{Version: version, Source: source,
			MirrorInBand: env.MirrorInBand, Subagent: call.AgentID != "",
			ClaudeHarness: env.HarnessID == string(harness.ClaudeCode) || env.HarnessID == string(harness.ClaudeCodePresumed)})
	}
	v := steer.Violation{RuleID: "peer-edit", Source: steer.SourceRecord, Severity: steer.SevAdvisory,
		Certainty: steer.CertHeuristic, Trusted: true, AgentID: call.AgentID, FactID: factID}
	return steer.DecideIntervention(v, steer.StagePostTool, can) == steer.ActionAdvisoryNudge
}

// peerCommonDir is the git directory every worktree of the repository shares,
// "" where it is no repository. Only one a commondir file names is resolved:
// the registry cleans what it is given, and takes two names of one directory
// as the same (store.LivePeers).
func peerCommonDir(worktree string) string {
	gitDir, common, ok := baseline.GitDirs(worktree)
	if !ok {
		return ""
	}
	if common != gitDir {
		return baseline.Resolve(filepath.Clean(common))
	}
	return common
}

// peerPaths is the first store.MaxLiveSessionPaths distinct files muts wrote:
// a file that was removed was not written.
func peerPaths(muts []events.LandedMutation) []string {
	var out []string
	for _, m := range muts {
		if len(out) == store.MaxLiveSessionPaths {
			break
		}
		if m.Op != store.MutDelete && m.RelPath != "" && !slices.Contains(out, m.RelPath) {
			if out == nil {
				out = make([]string, 0, min(len(muts), store.MaxLiveSessionPaths))
			}
			out = append(out, m.RelPath)
		}
	}
	return out
}

// peerWalked is those of paths, the files muts wrote, that a tree diff alone
// says the call wrote: neither its tool nor its line names them.
func peerWalked(muts []events.LandedMutation, paths []string) []string {
	var out []string
	for _, file := range paths {
		if !slices.ContainsFunc(muts, func(m events.LandedMutation) bool {
			return m.RelPath == file && m.Op != store.MutDelete && m.Source != store.MutSourceTreeDiff
		}) {
			out = append(out, file)
		}
	}
	return out
}

// peerOwnPaths is paths less each of walked (peerWalked) that another session
// wrote in the same checkout since beforeMS, when the call's own walk before
// it was kept: the tree diff found that session's write, not the call's. A
// write from before the walk is in it, so a file changed since is the call's.
// The walked files are asked for together first, and each alone only where one
// of them is such a write, since a session's time is that of the newest file
// it was asked for by.
func peerOwnPaths(root, commonDir, session, worktree string, paths, walked []string, beforeMS int64, now, deadline time.Time) []string {
	resolvedWT := baseline.Resolve(worktree)
	theirs := func(files []string) bool {
		return slices.ContainsFunc(livePeersHook(root, commonDir, session, files, now, deadline), func(peer store.LiveSessionEntry) bool {
			return peer.LastMutUnixMS >= beforeMS && peerSameCheckout(peer.Worktree, worktree, resolvedWT)
		})
	}
	if !theirs(walked) {
		return paths
	}
	return slices.DeleteFunc(paths, func(file string) bool {
		return slices.Contains(walked, file) && (len(walked) == 1 || theirs([]string{file}))
	})
}

// peerEditFinding is the note for the one of writes the session is owed: not
// one it was told of, in any prompt, none where the prompt has had its note,
// and none once late. A write in the same checkout is told before one in
// another worktree, and the newest first.
func peerEditFinding(st *store.Store, call hook.CallFacts, payload *hookio.Payload, worktree string, writes []peerWrite,
	now, deadline time.Time) []steer.Finding {
	if len(writes) == 0 {
		return nil
	}
	prompt, _ := payload.Str(hookio.PromptID)
	lines, _, _ := st.ReadSteer(call.Session)
	if peerLate(deadline) || len(peerEditGiven(peerPromptLines(lines, prompt))) >= peerEditPerPrompt {
		return nil
	}
	ever, key := peerEditGiven(lines), st.Key()
	var best peerWrite
	var rest string
	bestSame := false
	resolvedWT := baseline.Resolve(worktree)
	for _, w := range writes {
		at := w.by.LastMutUnixMS
		if w.by.Session == "" || w.by.Session == call.Session || at <= 0 || now.Sub(time.UnixMilli(at)) > store.LiveSessionTTL {
			continue
		}
		same := peerSameCheckout(w.by.Worktree, worktree, resolvedWT)
		if best.file != "" && (bestSame && !same || bestSame == same && at <= best.by.LastMutUnixMS) {
			continue
		}
		told := intent.PathDigest(key, w.file) + ":" + intent.PathDigest(key, w.by.Session) + ":" + strconv.FormatInt(at, 10)
		if !slices.Contains(ever, told) {
			best, bestSame, rest = w, same, told
		}
	}
	if best.file == "" {
		return nil
	}
	if peerLate(deadline) {
		return nil
	}
	m, ok := peerEditMessage(best.file, bestSame, best.by.LastMutUnixMS, now)
	if !ok {
		return nil
	}
	prio, _ := pattern.Priority(pattern.AgentInterference)
	return []steer.Finding{{Pattern: pattern.AgentInterference, Key: peerEditKeyPrefix + rest, Priority: prio,
		MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone, Message: m, Evidence: []int64{call.Seq}, AfterSeq: call.Seq}}
}

// peerSameCheckout reports a peer's worktree root as this session's, worktree,
// whose resolved name the caller makes once.
func peerSameCheckout(peerWT, worktree, resolvedWT string) bool {
	return peerWT != "" && (peerWT == worktree || baseline.Resolve(peerWT) == resolvedWT)
}

// peerEditGiven is the keys, less their prefix, of the notes lines show as
// given (hook.Given).
func peerEditGiven(lines [][]byte) []string {
	var out []string
	hook.Given(lines, pattern.AgentInterference, peerEditKeyPrefix, true, func(rest string) { out = append(out, rest) })
	return out
}

// peerPromptLines is the steer lines decided for prompt, located and not
// decoded (RES-5).
func peerPromptLines(lines [][]byte, prompt string) [][]byte {
	keys := jsonscan.NewKeySet("prompt_id")
	var at [1]jsonscan.Span
	var out [][]byte
	for _, b := range lines {
		if jsonscan.Top(b, keys, at[:]) != nil || at[0].Kind != jsonscan.String {
			continue
		}
		if id, err := jsonscan.DecodeString(b, at[0]); err == nil && id == prompt {
			out = append(out, b)
		}
	}
	return out
}

// peerEditMessage is the note on the file rel, written at wroteMS, the file
// left out where the path slot refuses it; false where neither form renders.
func peerEditMessage(rel string, sameCheckout bool, wroteMS int64, now time.Time) (render.Message, bool) {
	where := "another worktree"
	if sameCheckout {
		where = "the same checkout"
	}
	in := slot.NewEnum(slot.EnumCheckout, where)
	ago := slot.Age(max(0, now.Sub(time.UnixMilli(wroteMS))/time.Minute))
	m, err := render.New(pattern.AgentInterference, render.InterferenceBinding{Path: slot.Path(rel), Minutes: ago, Where: in})
	if err != nil {
		m, err = render.New(pattern.AgentInterference, render.InterferenceUnnamedBinding{Minutes: ago, Where: in})
	}
	return m, err == nil
}
