package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/trace/claudecode"
)

// foldRead reads a transcript into steps; a test replaces it.
var foldRead = claudecode.ReadContent

// foldKey is the install key a root's digest is keyed under, and whether
// this machine has one: the key of the store that is there, never of one
// made to have a key.
func foldKey() ([]byte, bool) {
	st, err := openStoreForRead()
	if err != nil {
		return nil, false
	}
	return st.Key(), true
}

// learnFold is `rashomon learn fold SESSION_FILE`: it folds the lines the
// person typed (personEvents, session.Fold) and prints the frontier's root by
// reference: its id and the digest of its words keyed under the install key
// (intent.SaidDigest), the digest a briefing's steer line holds for a quote,
// never a plain hash of them (D160). On a machine with no store there is no
// key, and it prints the id alone and says why. The standing instructions are
// counted by directive.ReadAt, the briefing's own reader; it gives neither
// the typed lines nor the session's id, so those are read as steps, which also
// reads a transcript whose records have no uuid. It writes nothing and
// delivers nothing. The key's source is an argument (foldKey is the verb's),
// not a package variable a test replaces: a variable holding a function
// that opens the store puts everything the store reaches in the process's
// initialisers as RES-2 reads them.
func learnFold(path string, key func() ([]byte, bool), stdout io.Writer) error {
	rd, err := directive.ReadAt(path, continuityCap)
	if err != nil && !errors.Is(err, directive.ErrNoMark) {
		return err
	}
	f, err := regfile.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var steps []trace.Step
	if _, err := foldRead(f, func(s trace.Step) { steps = append(steps, s) }); err != nil {
		return err
	}
	var digest func(string) string
	if k, ok := key(); ok {
		digest = func(w string) string { return intent.SaidDigest(k, w) }
	}
	sid, evs := personEvents(steps, digest)
	fr := session.Fold(sid, evs)
	switch {
	case len(fr.Intents) == 0:
		fmt.Fprintln(stdout, "root: none (no line the person wrote)")
	case fr.Intents[0].Digest == "":
		fmt.Fprintf(stdout, "root: %s (no digest: no store on this machine to key it)\n", fr.Intents[0].ID)
	default:
		fmt.Fprintf(stdout, "root: %s %s\n", fr.Intents[0].ID, fr.Intents[0].Digest)
	}
	// The events, not the intents: a line typed twice is one intent.
	fmt.Fprintf(stdout, "person lines: %d\n", len(evs))
	fmt.Fprintln(stdout, "open tasks: not read (the trace has no plan items)")
	if n := len(rd.Directives); n > 0 {
		fmt.Fprintf(stdout, "standing instructions: %d\n", n)
	} else {
		fmt.Fprintln(stdout, "standing instructions: not read (the trace has none)")
	}
	return nil
}

// personEvents is the session's id and an event for each line the person
// typed in the main conversation, a queued prompt included, at its place among
// the steps from 1. A summary, a signal and a subagent's line are none, so
// none is ever the root. PromptID is digest of the words, the caller's keyed
// one: nothing here hashes them, since a typed line is short and a plain hash
// of one is reversed by guessing it (D160). With no digest it is empty.
func personEvents(steps []trace.Step, digest func(string) string) (sid string, evs []session.Event) {
	for i, s := range steps {
		if sid == "" {
			sid = s.Session
		}
		if s.Kind != trace.Said || s.Origin != trace.OriginPerson || s.Signal != trace.SignalNone || s.Sidechain || s.Text == "" {
			continue
		}
		ev := session.Event{Seq: int64(i + 1), Intent: true}
		if digest != nil {
			ev.PromptID = digest(s.Text)
		}
		evs = append(evs, ev)
	}
	return sid, evs
}
