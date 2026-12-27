package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/hookio"
	"github.com/altrace-ai/rashomon/internal/intent"
	"github.com/altrace-ai/rashomon/internal/jsonscan"
	"github.com/altrace-ai/rashomon/internal/lanes"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
)

const (
	// interferenceKeyPrefix opens an agent-interference note's steer key: the
	// prefix, then the file, the other session (both keyed digests) and the
	// time of that session's write, joined by ':'. A write is told once, so
	// the key of one already told is in the steer log.
	interferenceKeyPrefix = "wrote:"
	// interferencePerPrompt is the most of these notes one prompt is given.
	interferencePerPrompt = 2
)

// interferenceJoin is the post's agent-interference note: the main session's
// landed file edit of a file another live session of the repository wrote in
// the last 30 minutes. In order: the call; the record scope (below v5 no
// record holds a path, so nothing is known and nothing is said) and whether a
// note could reach anyone, so that an edit whose note could not be sent never
// lists the runs; the listing; and only then the other sessions' records.
func interferenceJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, payload *hookio.Payload) []steer.Finding {
	c, ok := p.Call()
	if !ok || c.Failed || c.AgentID != "" || payload == nil || !fileEdit(c.Tool) {
		return nil
	}
	if scope, _ := store.RecordScopeMarker(st.Root()); scope != store.RecordScopeV5 || p.Unheard(env) {
		return nil
	}
	recent := lanes.Recent(st, c.Session, env.Now)
	if len(recent) == 0 {
		return nil
	}
	path := shape.DeclaredPath(c.Tool, c.Input)
	if path == nil {
		return nil
	}
	file := *path
	if !filepath.IsAbs(file) {
		if !filepath.IsAbs(c.Cwd) {
			return nil
		}
		file = filepath.Join(c.Cwd, file)
	}
	rel, writers := lanes.Writers(st, recent, file, env.Now)
	if len(writers) == 0 {
		return nil
	}
	prompt, _ := payload.Str(hookio.PromptID)
	return interferenceFindings(st, c, prompt, rel, writers, env.Now)
}

// fileEdit reports a tool that changes the one file its input names. It is
// asked before the listing, so a shell call or a read costs none.
func fileEdit(tool string) bool {
	switch tool {
	case "Edit", "MultiEdit", "NotebookEdit", "Write":
		return true
	}
	return false
}

// interferenceFindings is a note for each of writers that the session is
// owed: not one whose write it was told of, in any prompt, not a second one of
// this file and that session in this prompt, and no more than the prompt has
// left of interferencePerPrompt.
func interferenceFindings(st *store.Store, c hook.CallFacts, prompt, rel string, writers []lanes.Writer,
	now time.Time) []steer.Finding {
	lines, _, _ := st.ReadSteer(c.Session)
	ever := interferenceGiven(lines)
	here := interferenceGiven(promptLines(lines, prompt))
	prio, _ := pattern.Priority(pattern.AgentInterference)
	key := st.Key()
	digest := intent.PathDigest(key, rel)
	var out []steer.Finding
	for _, w := range writers {
		pair := digest + ":" + intent.PathDigest(key, w.Session) + ":"
		rest := pair + strconv.FormatInt(w.LastMS, 10)
		ofPair := func(given string) bool { return strings.HasPrefix(given, pair) }
		if len(here)+len(out) >= interferencePerPrompt || slices.Contains(ever, rest) || slices.ContainsFunc(here, ofPair) {
			continue
		}
		m, ok := interferenceMessage(rel, w, now)
		if !ok {
			continue
		}
		out = append(out, steer.Finding{Pattern: pattern.AgentInterference, Key: interferenceKeyPrefix + rest, Priority: prio,
			MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone, Message: m, Evidence: []int64{c.Seq}, AfterSeq: c.Seq})
	}
	return out
}

// interferenceGiven is the keys, less their prefix, of the notes lines show as
// given (hook.Given).
func interferenceGiven(lines [][]byte) []string {
	var out []string
	hook.Given(lines, pattern.AgentInterference, interferenceKeyPrefix, true, func(rest string) { out = append(out, rest) })
	return out
}

// promptLines is the steer lines decided for prompt.
func promptLines(lines [][]byte, prompt string) [][]byte {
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

// interferenceMessage is w's note on the file rel, the file left out where the
// path slot refuses it; false where neither form renders.
func interferenceMessage(rel string, w lanes.Writer, now time.Time) (render.Message, bool) {
	where := "another worktree"
	if w.SameCheckout {
		where = "the same checkout"
	}
	in := slot.NewEnum(slot.EnumCheckout, where)
	ago := slot.Age(max(0, now.Sub(time.UnixMilli(w.LastMS))/time.Minute))
	m, err := render.New(pattern.AgentInterference, render.InterferenceBinding{Path: slot.Path(rel), Minutes: ago, Where: in})
	if err != nil {
		m, err = render.New(pattern.AgentInterference, render.InterferenceUnnamedBinding{Minutes: ago, Where: in})
	}
	return m, err == nil
}
