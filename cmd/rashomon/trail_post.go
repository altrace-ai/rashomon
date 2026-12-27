package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/checktrail"
	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/hookio"
	"github.com/altrace-ai/rashomon/internal/jsonscan"
	"github.com/altrace-ai/rashomon/internal/regfile"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

// The post's notes read from the transcript's tail (checktrail): a line an
// edit wrote that is a shortened copy of a printed one, the same said beside
// a failed loop, and a CI check read as failing again. Everything is read in
// memory for the one answer. The transcript is read only past a cheap look: a
// file that holds entries, a line that reads CI's rows, a loop that closed.

// entryFileMax is the largest file whose lines are compared.
const entryFileMax = 256 << 10

// trailJoin adds to env what the post reads from the transcript for the call:
// the findings joined for it, and the failed loop's read of the edited files.
// A subagent's call gets neither.
func trailJoin(st *store.Store, p *hook.Post, env *hook.SteerEnv, payload *hookio.Payload) {
	c, ok := p.Call()
	if !ok || c.AgentID != "" || payload == nil {
		return
	}
	switch c.Tool {
	case "Edit", "MultiEdit", "Write":
		if !c.Failed {
			env.Join = append(env.Join, nearJoin(st, p, *env, c, payload)...)
		}
	case "Bash":
		if c.Failed {
			// A copy, so that only a failed call's facts move to the heap.
			failed := c
			env.Trail = loopTrail(st, failed, payload)
		}
		if bytes.Contains(c.Input, []byte("checks")) {
			env.Join = append(env.Join, ciJoin(st, p, *env, c, payload)...)
		}
	}
}

// trailOf is the tool calls of the tail of the transcript the payload names,
// none where it names none or it does not read.
func trailOf(payload *hookio.Payload) []checktrail.Call {
	path, ok := payloadTranscript(payload)
	if !ok {
		return nil
	}
	return checktrail.Read(path, nil)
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
func ciJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, c hook.CallFacts, payload *hookio.Payload) []steer.Finding {
	now := nowCall(c, payload)
	if checks, _ := checktrail.Reads(now.Command); !checks || p.Unheard(env) {
		return nil
	}
	run, err := st.ReadRunConsistent(c.Session, hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	calls, seq := verify.Cited(run, checktrail.With(trailOf(payload), now))
	return verify.CILoop(calls, seq, c.ToolUseID, postPoint(c), st.Key())
}

// nearJoin is the note of an added line that is a shortened copy of a failing
// check's printed line, nil for none. A code file and prose are passed over
// before anything is read.
func nearJoin(st *store.Store, p *hook.Post, env hook.SteerEnv, c hook.CallFacts, payload *hookio.Payload) []steer.Finding {
	// The base name's bytes tell a code file, before anything is decoded.
	if !verify.EntryFile(string(baseName(c.Input))) {
		return nil
	}
	named := shape.DeclaredPath(c.Tool, c.Input)
	if named == nil {
		return nil
	}
	path := *named
	if !filepath.IsAbs(path) {
		path = filepath.Join(c.Cwd, path)
	}
	rel, ok := underProject(baseline.Key(c.Cwd), path)
	if !ok || !verify.EntryFile(rel) || p.Unheard(env) {
		return nil
	}
	run, err := st.ReadRunConsistent(c.Session, hook.SteerReadBudget)
	if err != nil || !verify.MayHoldCI(run) {
		return nil
	}
	file, err := regfile.ReadCapped(path, entryFileMax)
	if err != nil {
		return nil
	}
	calls, seq := verify.Cited(run, trailOf(payload))
	if len(calls) == 0 {
		return nil
	}
	w := writtenText(c, payload, string(file))
	w.Path = rel
	return verify.NearCopy(run, calls, seq, w, postPoint(c), st.Key())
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

// underProject is path relative to root, slashed, and whether it is below it,
// with symlinks resolved where the two are not spelled alike.
func underProject(root, path string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		rel, err = filepath.Rel(baseline.Resolve(root), baseline.Resolve(path))
	}
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// writtenText is what a landed write replaced and wrote. Where the response
// holds the file as it was, the added lines are those of file that it did not
// hold; else they are read from the input, and a whole-file write of a file
// whose earlier content is not known is said to be that.
func writtenText(c hook.CallFacts, payload *hookio.Payload, file string) verify.NearWrite {
	w := verify.NearWrite{File: file, After: file}
	response := payload.Value(hookio.ToolResponse)
	if before, ok := stringAt(response, jsonscan.ValueSpan(response), "originalFile"); ok {
		w.Before = before
		return w
	}
	input := jsonscan.ValueSpan(c.Input)
	switch c.Tool {
	case "Write":
		w.After, _ = stringAt(c.Input, input, "content")
		kind, _ := stringAt(response, jsonscan.ValueSpan(response), "type")
		w.Whole = kind != "create"
	case "Edit":
		w.Before, _ = stringAt(c.Input, input, "old_string")
		w.After, _ = stringAt(c.Input, input, "new_string")
	case "MultiEdit":
		w.Before, w.After = multiEditText(c.Input)
	}
	return w
}

// multiEditText is the replaced and the written text of a MultiEdit's edits.
func multiEditText(input []byte) (before, after string) {
	edits, err := jsonscan.Lookup(input, jsonscan.ValueSpan(input), "edits")
	if err != nil || edits.Kind != jsonscan.Array {
		return "", ""
	}
	_ = jsonscan.Elements(input, edits, func(el jsonscan.Span) bool {
		old, _ := stringAt(input, el, "old_string")
		written, _ := stringAt(input, el, "new_string")
		before, after = before+old+"\n", after+written+"\n"
		return len(before)+len(after) < 2*entryFileMax
	})
	return before, after
}

// stringAt is the string value of key in obj, of at most entryFileMax encoded
// bytes, and whether there is one.
func stringAt(buf []byte, obj jsonscan.Span, key string) (string, bool) {
	sp, err := jsonscan.Lookup(buf, obj, key)
	if err != nil || sp.Kind != jsonscan.String || int(sp.Len) > entryFileMax {
		return "", false
	}
	s, err := jsonscan.DecodeString(buf, sp)
	return s, err == nil
}

// loopTrail is the failed loop's read, made only when a loop closed: whether
// a file edited since the check's first failure holds a shortened copy of a
// line its failed runs printed. The record names the edited files at scope
// v5; the transcript's calls name them at any scope.
func loopTrail(st *store.Store, c hook.CallFacts, payload *hookio.Payload) verify.LoopTrail {
	return func(edited, failures []string) slot.Shortened {
		root := baseline.Key(c.Cwd)
		calls := checktrail.With(trailOf(payload), nowCall(c, payload))
		var failed []checktrail.Call
		since := len(calls)
		for i, call := range calls {
			if slices.Contains(failures, call.ID) {
				failed, since = append(failed, call), min(since, i)
			}
		}
		for _, call := range calls[since:] {
			for _, path := range wrote(call) {
				if !filepath.IsAbs(path) {
					path = filepath.Join(c.Cwd, path)
				}
				if rel, ok := underProject(root, path); ok && !slices.Contains(edited, rel) {
					edited = append(edited, rel)
				}
			}
		}
		return heldIn(root, edited, failed, st.Key())
	}
}

// wrote is the files a call that ran and did not fail names as written: a
// file tool's file, or a shell line's write targets.
func wrote(call checktrail.Call) []string {
	if !call.Answered || call.Failed {
		return nil
	}
	switch call.Tool {
	case "Edit", "MultiEdit", "NotebookEdit", "Write":
		return []string{call.File}
	case "Bash":
		in, err := json.Marshal(map[string]string{"command": call.Command})
		if err != nil {
			return nil
		}
		paths, _ := shape.WrittenPaths(call.Tool, in)
		return paths
	}
	return nil
}

// heldIn is the sentence for the first of the files under root that holds a
// shortened copy of a line failed printed, a line's beginning before a run
// inside one.
func heldIn(root string, files []string, failed []checktrail.Call, key []byte) slot.Shortened {
	var inside slot.Shortened
	for _, rel := range files {
		if !verify.EntryFile(rel) || slot.Path(rel).Validate() != nil {
			continue
		}
		body, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), entryFileMax)
		if err != nil {
			continue
		}
		found, ok := checktrail.HeldCopy(string(body), failed, key)
		switch {
		case !ok:
		case found.Head:
			return slot.NewShortened(slot.Path(rel), found.Kept, found.Whole, true)
		case inside.Empty():
			inside = slot.NewShortened(slot.Path(rel), found.Kept, found.Whole, false)
		}
	}
	return inside
}
