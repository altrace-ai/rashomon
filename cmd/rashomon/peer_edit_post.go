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
	// peerEditTTL is how old another session's write may be and be told.
	peerEditTTL = 30 * time.Minute
	// peerEditMaxPaths is how many of a call's files are recorded and asked for.
	peerEditMaxPaths = 16
)

// peerLiveSession is one live session's last landed write: where, when, and
// the files by their paths in the worktree. It mirrors the store's
// LiveSessionEntry, which the two hooks below are bound to once W2-5 merges
// (store.TouchLiveSession, store.LivePeers).
type peerLiveSession struct {
	Session, CommonDir, Worktree string
	UpdatedUnixMS, LastMutUnixMS int64
	Paths                        []string
}

// The registry's two ends, which do nothing until they are bound, and the
// clock the deadline is read from.
var (
	touchLiveSessionHook = func(root string, entry peerLiveSession, now time.Time) error { return nil }
	livePeersHook        = func(root, commonDir, excludeSession string, paths []string, now, deadline time.Time) []peerLiveSession {
		return nil
	}
	peerDeadlineNow = time.Now
)

// peerEditJoin records what the call changed for the repository's other
// sessions, and is the call's agent-interference note where one of them
// changed the same file. Every landed write is recorded, a shell line's and a
// subagent's among them, and that of a call that failed after it wrote, which
// is told nothing itself. The other sessions are asked for only where the
// policy would send the note (peerEditHeard), so a call whose note reaches no
// one reads nothing of them.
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
	late := func() bool { return !peerDeadlineNow().Before(deadline) }
	worktree := muts[0].ProjectRoot
	commonDir := peerCommonDir(worktree)
	if late() {
		return nil
	}
	nowMS := env.Now.UnixMilli()
	// A write that is not recorded is one a peer is not told of, and no more.
	_ = touchLiveSessionHook(st.Root(), peerLiveSession{Session: call.Session, CommonDir: commonDir, Worktree: worktree,
		UpdatedUnixMS: nowMS, LastMutUnixMS: nowMS, Paths: paths}, env.Now)
	if call.Failed || call.Interrupted || !peerEditHeard(p, env, payload, call, string(muts[0].FactID)) || late() {
		return nil
	}
	ask := func(files []string) []peerLiveSession {
		return livePeersHook(st.Root(), commonDir, call.Session, files, env.Now, deadline)
	}
	peers := ask(paths)
	if len(peers) == 0 || late() {
		return nil
	}
	return peerEditFinding(st, call, payload, worktree, peerWrites(paths, peers, ask, late), late, env.Now)
}

// peerWrite is another session's write of one file, at by.LastMutUnixMS.
type peerWrite struct {
	file string
	by   peerLiveSession
}

// peerWrites is each write of paths by one of peers, the sessions that wrote
// any of them. A session's time is that of the newest file it was asked for
// by, so where there are more files than one each is asked for alone, and none
// is told with another's time. nil once late.
func peerWrites(paths []string, peers []peerLiveSession, ask func(files []string) []peerLiveSession, late func() bool) []peerWrite {
	var out []peerWrite
	for _, file := range paths {
		if len(paths) > 1 {
			if late() {
				return nil
			}
			peers = ask([]string{file})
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
// carries a note there. A subagent's call carries none.
func peerEditHeard(p *hook.Post, env hook.SteerEnv, payload *hookio.Payload, call hook.CallFacts, factID string) bool {
	attended := !env.CI && env.Surface != string(harness.SurfaceSDK) || env.Headless
	var can steer.ChannelCap
	if attended && payload != nil && !p.Unheard(env) {
		version, source := steer.ClientVersion(env.AIAgent)
		can = steer.CapsFor(string(steer.EventPostToolUse), steer.Client{Version: version, Source: source,
			MirrorInBand: env.MirrorInBand, Subagent: call.AgentID != ""})
	}
	v := steer.Violation{RuleID: "peer-edit", Source: steer.SourceRecord, Severity: steer.SevAdvisory,
		Certainty: steer.CertHeuristic, Trusted: true, AgentID: call.AgentID, FactID: factID}
	return steer.DecideIntervention(v, steer.StagePostTool, can) == steer.ActionAdvisoryNudge
}

// peerCommonDir is the git directory every worktree of the repository shares,
// worktree itself where it is no repository.
func peerCommonDir(worktree string) string {
	_, common, ok := baseline.GitDirs(worktree)
	switch {
	case !ok:
		return worktree
	case common != filepath.Join(worktree, ".git"):
		return baseline.Resolve(common)
	}
	return common
}

// peerPaths is the first peerEditMaxPaths distinct files muts wrote: a file
// that was removed was not written.
func peerPaths(muts []events.LandedMutation) []string {
	var out []string
	for _, m := range muts {
		if len(out) == peerEditMaxPaths {
			break
		}
		if m.Op != store.MutDelete && m.RelPath != "" && !slices.Contains(out, m.RelPath) {
			out = append(out, m.RelPath)
		}
	}
	return out
}

// peerEditFinding is the note for the one of writes the session is owed: not
// one it was told of, in any prompt, none where the prompt has had its note,
// and none once late. A write in the same checkout is told before one in
// another worktree, and the newest first.
func peerEditFinding(st *store.Store, call hook.CallFacts, payload *hookio.Payload, worktree string, writes []peerWrite,
	late func() bool, now time.Time) []steer.Finding {
	if len(writes) == 0 {
		return nil
	}
	prompt, _ := payload.Str(hookio.PromptID)
	lines, _, _ := st.ReadSteer(call.Session)
	if late() || len(peerEditGiven(peerPromptLines(lines, prompt))) >= peerEditPerPrompt {
		return nil
	}
	ever, key := peerEditGiven(lines), st.Key()
	var best peerWrite
	var rest string
	bestSame := false
	for _, w := range writes {
		at := w.by.LastMutUnixMS
		if w.by.Session == "" || w.by.Session == call.Session || at <= 0 || now.Sub(time.UnixMilli(at)) > peerEditTTL {
			continue
		}
		same := peerSameCheckout(w.by.Worktree, worktree)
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
	m, ok := peerEditMessage(best.file, bestSame, best.by.LastMutUnixMS, now)
	if !ok {
		return nil
	}
	prio, _ := pattern.Priority(pattern.AgentInterference)
	return []steer.Finding{{Pattern: pattern.AgentInterference, Key: peerEditKeyPrefix + rest, Priority: prio,
		MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone, Message: m, Evidence: []int64{call.Seq}, AfterSeq: call.Seq}}
}

// peerSameCheckout reports two worktree roots as one folder.
func peerSameCheckout(a, b string) bool {
	return a != "" && (a == b || baseline.Resolve(a) == baseline.Resolve(b))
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
