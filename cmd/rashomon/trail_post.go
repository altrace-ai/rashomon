package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/checktrail"
	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/hookio"
	"github.com/altrace-ai/rashomon/internal/jsonscan"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

// The post's notes read from the transcript's tail (checktrail): a line an
// edit wrote that is a shortened copy of a printed one, the same said beside
// a failed loop, and a CI check read as failing again. Everything is read in
// memory for the one answer, and no file of the project is opened: an edit is
// read from its own payload, and an earlier one from the transcript's record
// of its input. The tail is read once a post, and only past a cheap look: a
// file that holds entries, a line that reads CI's rows, a loop that closed.

// entryTextMax is the longest text of a payload that is compared.
const entryTextMax = 256 << 10

// ciRead is the bytes of a transcript that holds a CI read, whatever program
// its line starts with and whatever its output is piped to. A log read tells
// nothing without one.
const ciRead = "gh pr checks"

// tailCalls is the calls of the transcript's tail, read once and bounded
// (checktrail.Tail): nil where the transcript does not read, and where need
// is unset and the tail holds no CI read, which is then neither held nor
// parsed.
func tailCalls(transcript string, need bool) []checktrail.Call {
	word := []byte(ciRead)
	if need {
		word = nil
	}
	return checktrail.Calls(checktrail.Tail(transcript, word))
}

// trailJoin adds to env what the post reads from the transcript for the call:
// the findings joined for it, and the failed loop's read of the tail. A
// subagent's call gets neither. A Bash call that passed and whose line holds
// no "checks", and an edit of a code file, return before anything is opened,
// read or allocated.
func trailJoin(st *store.Store, p *hook.Post, env *hook.SteerEnv, payload *hookio.Payload, transcript string) {
	c, ok := p.Call()
	if !ok || c.AgentID != "" || transcript == "" {
		return
	}
	switch c.Tool {
	case "Edit", "MultiEdit", "Write":
		if !c.Failed {
			env.Join = append(env.Join, nearJoin(st, p, *env, c, payload, transcript)...)
		}
	case "Bash":
		reads := bytes.Contains(c.Input, []byte("checks"))
		if !c.Failed && !reads {
			return
		}
		// A copy, so that only such a call's facts move to the heap. The tail
		// with the call is read once, for the loop and for the CI rows where
		// a line is both.
		now := c
		calls := sync.OnceValue(func() []checktrail.Call {
			return checktrail.With(tailCalls(transcript, true), nowCall(now, payload))
		})
		if now.Failed {
			env.Trail = func() ([]checktrail.Call, func(string) string) { return calls(), projectName(now.Cwd) }
		}
		if reads {
			env.Join = append(env.Join, ciJoin(st, p, *env, now, calls)...)
		}
	}
}

// postPoint is the point a post's finding is made at.
func postPoint(c hook.CallFacts) verify.Point {
	return verify.Point{Seq: c.Seq, SessionID: c.Session}
}

// nowCall is the call a failed or CI-reading post is running for, as the
// transcript will hold it.
func nowCall(c hook.CallFacts, payload *hookio.Payload) checktrail.Call {
	line, _ := shape.CommandLine(c.Tool, c.Input, store.MaxCommandBytes)
	out := ""
	if c.Failed {
		out = checktrail.Text(payload.Raw, payload.Spans[hookio.Error])
	} else {
		response := payload.Value(hookio.ToolResponse)
		for _, key := range [2]string{"stdout", "stderr"} {
			if sp, err := jsonscan.Lookup(response, jsonscan.ValueSpan(response), key); err == nil {
				out += checktrail.Text(response, sp) + "\n"
			}
		}
	}
	return checktrail.Call{ID: c.ToolUseID, Tool: c.Tool, Command: line, Answered: true, Failed: c.Failed, Output: out}
}

// ciJoin is the note of a CI check read as failing again, nil for any call
// whose line reads no rows.
func ciJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, c hook.CallFacts, calls func() []checktrail.Call) []steer.Finding {
	line, _ := shape.CommandLine(c.Tool, c.Input, store.MaxCommandBytes)
	if !checktrail.ReadsChecks(line) || p.Unheard(env) {
		return nil
	}
	run, err := st.ReadRunConsistent(c.Session, hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	return verify.NewTrail(run, calls()).CILoop(run, c.ToolUseID, postPoint(c), st.Key())
}

// nearJoin is the note of an added line that is a shortened copy of a failing
// check's printed line, nil for none. A code file and prose are passed over
// before anything is read, and the transcript is parsed only where the record
// holds a failing check or the tail a CI read.
func nearJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, c hook.CallFacts, payload *hookio.Payload, transcript string) []steer.Finding {
	// The base name's bytes tell a code file, before anything is decoded: one
	// with a short extension here, with no code of verify run, as main's edit
	// of x.go runs none; any other by verify's rule.
	base := baseName(c.Input)
	if shortExtension(base) || !verify.EntryFile(string(base)) {
		return nil
	}
	named := shape.DeclaredPath(c.Tool, c.Input)
	if named == nil {
		return nil
	}
	rel := projectName(c.Cwd)(*named)
	if rel == "" || !verify.EntryFile(rel) || p.Unheard(env) {
		return nil
	}
	run, err := st.ReadRunConsistent(c.Session, hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	calls := tailCalls(transcript, verify.HoldsFailingCheck(run))
	if len(calls) == 0 {
		return nil
	}
	w, ok := writtenText(c, payload)
	if !ok {
		return nil
	}
	w.Path = rel
	return verify.NewTrail(run, calls).NearCopy(run, w, postPoint(c), st.Key())
}

// shortExtension reports a base name that ends in a dot and one or two ASCII
// letters or digits (x.go, x.py, x.md), starts with no dot and holds no
// backslash. verify.EntryFile takes no such name: every extension of a file
// of entries is longer, a dotfile is told by its first byte, and a backslash
// may be a separator or an escape. It is no list of extensions and passes
// over nothing EntryFile would take, which
// TestFailFix_AShortExtensionIsNoEntryFile holds it to.
func shortExtension(base []byte) bool {
	dot := bytes.LastIndexByte(base, '.')
	if n := len(base) - dot - 1; dot < 1 || n < 1 || n > 2 || base[0] == '.' || bytes.IndexByte(base, '\\') >= 0 {
		return false
	}
	for _, c := range base[dot+1:] {
		if (c < '0' || c > '9') && (c|0x20 < 'a' || c|0x20 > 'z') {
			return false
		}
	}
	return true
}

// baseName is the last element of the input's file_path as its bytes spell
// it, nil where it names none.
func baseName(input []byte) []byte {
	sp, err := jsonscan.Lookup(input, jsonscan.ValueSpan(input), "file_path")
	if err != nil || sp.Kind != jsonscan.String {
		return nil
	}
	name := bytes.Trim(sp.Raw(input), `"`)
	return name[bytes.LastIndexByte(name, '/')+1:]
}

// projectName names a path as a call made in cwd spells it by its place in
// cwd's project, slashed, "" for one outside it. Symlinks are resolved where
// the two are not spelled alike.
func projectName(cwd string) func(path string) string {
	root := baseline.Key(cwd)
	return func(path string) string {
		if root == "" {
			return ""
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) {
			rel, err = filepath.Rel(baseline.Resolve(root), baseline.Resolve(path))
		}
		if err != nil || !filepath.IsLocal(rel) {
			return ""
		}
		return filepath.ToSlash(rel)
	}
}

// writtenText is what a landed write replaced and wrote, read from the call's
// payload alone. Where the response holds the file as it was (for a new file,
// nothing), the two texts are the file before and after, and a line is known
// to be added. Else a Write gives the file it wrote, and an Edit only the
// lines between the first and last of its new text, which are whole whatever
// stands around them. false where the payload shows neither.
func writtenText(c hook.CallFacts, payload *hookio.Payload) (verify.NearWrite, bool) {
	input, response := jsonscan.ValueSpan(c.Input), payload.Value(hookio.ToolResponse)
	before, known := stringAt(response, jsonscan.ValueSpan(response), "originalFile")
	if kind, _ := stringAt(response, jsonscan.ValueSpan(response), "type"); kind == "create" {
		known = true
	}
	if c.Tool == "Write" {
		after, ok := stringAt(c.Input, input, "content")
		return verify.NearWrite{Before: before, After: after, Added: known}, ok
	}
	edits := []jsonscan.Span{input}
	if c.Tool == "MultiEdit" {
		list, err := jsonscan.Lookup(c.Input, input, "edits")
		if edits = nil; err != nil || jsonscan.Elements(c.Input, list, func(el jsonscan.Span) bool {
			edits = append(edits, el)
			return len(edits) < 1<<10
		}) != nil {
			return verify.NearWrite{}, false
		}
	}
	w := verify.NearWrite{Before: before, After: before, Added: known}
	var replaced, inner []string
	for _, e := range edits {
		old, ok := stringAt(c.Input, e, "old_string")
		written, has := stringAt(c.Input, e, "new_string")
		if !ok || !has {
			return verify.NearWrite{}, false
		}
		n := 1
		if all, err := jsonscan.Lookup(c.Input, e, "replace_all"); err == nil && all.Kind == jsonscan.True {
			n = -1
		}
		// An edit the file as it was does not hold is not followed into it.
		w.Added = w.Added && old != "" && strings.Contains(w.After, old)
		w.After = strings.Replace(w.After, old, written, n)
		lines := strings.Split(written, "\n")
		replaced, inner = append(replaced, old), append(inner, lines[min(1, len(lines)):max(len(lines)-1, 1)]...)
	}
	if !w.Added {
		w.Before, w.After = strings.Join(replaced, "\n"), strings.Join(inner, "\n")
	}
	return w, true
}

// stringAt is the string value of key in obj, of at most entryTextMax encoded
// bytes, and whether there is one.
func stringAt(buf []byte, obj jsonscan.Span, key string) (string, bool) {
	sp, err := jsonscan.Lookup(buf, obj, key)
	if err != nil || sp.Kind != jsonscan.String || int(sp.Len) > entryTextMax {
		return "", false
	}
	s, err := jsonscan.DecodeString(buf, sp)
	return s, err == nil
}
