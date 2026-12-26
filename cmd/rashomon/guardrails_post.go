package main

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/internal/baseline"
	"github.com/altrace-ai/rashomon/internal/editmarks"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/intent"
	"github.com/altrace-ai/rashomon/internal/jsonscan"
	"github.com/altrace-ai/rashomon/internal/regfile"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/toolchain"
)

const (
	guardrailKeyPrefix = "guardrail:"
	guardrailMaxTurn   = 1
	guardrailMaxSess   = 3
)

var (
	editKeysOnce sync.Once
	editKeysVal  *jsonscan.KeySet
	cmdKeysOnce  sync.Once
	cmdKeysVal   *jsonscan.KeySet
	pairKeysOnce sync.Once
	pairKeysVal  *jsonscan.KeySet
	turnKeysOnce sync.Once
	turnKeysVal  *jsonscan.KeySet
)

func editKeySet() *jsonscan.KeySet {
	editKeysOnce.Do(func() {
		editKeysVal = jsonscan.NewKeySet("file_path", "old_string", "new_string", "content", "edits")
	})
	return editKeysVal
}

func cmdKeySet() *jsonscan.KeySet {
	cmdKeysOnce.Do(func() { cmdKeysVal = jsonscan.NewKeySet("command") })
	return cmdKeysVal
}

func pairKeySet() *jsonscan.KeySet {
	pairKeysOnce.Do(func() { pairKeysVal = jsonscan.NewKeySet("old_string", "new_string") })
	return pairKeysVal
}

// guardrailJoin runs ephemeral AutoSteer 2.0 PostToolUse checks independent of
// edit_marks, returning at most 1 model-visible declared-fact redirect per call
// and at most 3 per session.
func guardrailJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	call, ok := p.Call()
	if !ok || call.Failed || call.Interrupted || p.Unheard(env) {
		return nil
	}
	root := baseline.Key(call.Cwd)
	if root == "" {
		return nil
	}
	lines, _, _ := st.ReadSteer(call.Session)
	if guardrailCount(lines) >= guardrailMaxSess || guardrailGivenForTurn(lines, p.PromptID()) {
		return nil
	}
	switch call.Tool {
	case "Edit", "MultiEdit", "Write":
		return guardrailEdit(st, p, call, root, lines)
	case "Bash":
		return guardrailRun(st, p, call, root, lines)
	}
	return nil
}

func guardrailGivenForTurn(lines [][]byte, promptID string) bool {
	if promptID == "" || guardrailMaxTurn <= 0 {
		return false
	}
	turnKeysOnce.Do(func() {
		turnKeysVal = jsonscan.NewKeySet("pattern", "state", "key", "prompt_id", "suppressed_by", "level")
	})
	var sp [6]jsonscan.Span
	for _, b := range lines {
		if jsonscan.Top(b, turnKeysVal, sp[:]) != nil {
			continue
		}
		pat, _ := jsonscan.DecodeString(b, sp[0])
		if pat != string(pattern.DeclaredFact) {
			continue
		}
		key, _ := jsonscan.DecodeString(b, sp[2])
		if !strings.HasPrefix(key, guardrailKeyPrefix) {
			continue
		}
		pid, _ := jsonscan.DecodeString(b, sp[3])
		if pid != promptID {
			continue
		}
		state, _ := jsonscan.DecodeString(b, sp[1])
		sup, _ := jsonscan.DecodeString(b, sp[4])
		lvl, _ := jsonscan.DecodeString(b, sp[5])
		if state == string(steer.LineStateDelivered) || (sup == string(steer.SuppressedByArmOff) && lvl == steer.LevelNudge.String()) {
			return true
		}
	}
	return false
}

func guardrailCount(lines [][]byte) int {
	n := 0
	hook.Given(lines, pattern.DeclaredFact, guardrailKeyPrefix, true, func(string) { n++ })
	return n
}

func guardrailEdit(st *store.Store, p *hook.Post, call hook.CallFacts, root string, lines [][]byte) []steer.Finding {
	ch, ok := extractLandedChange(root, call.Cwd, call.Tool, call.Input)
	if !ok {
		return nil
	}
	// Priority: (1) generated-source redirect, (2) Chesterton's Fence guard
	// deletion, (3) toolchain/pin-laundering, (4) wire-key witness,
	// (5) domain/telemetry/async/sibling.
	if f, ok := generatedRedirect(st, p, call, root, ch, lines); ok {
		return []steer.Finding{f}
	}
	if f, ok := fenceRedirect(st, p, call, root, ch, lines); ok {
		return []steer.Finding{f}
	}
	if toolchain.Concerns(ch.Rel) {
		tr := toolchain.Open(root)
		note, found := toolchain.Mismatch(tr, ch)
		if found && !(note.Class == lang.NotePinRaised && promptUpgradesPin(p.TranscriptPath(), note.Since)) {
			rule, clause := formatToolchainNote(note)
			key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), ch.Rel)
			if !alreadyGiven(lines, key) {
				if f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), ch.Rel, rule, clause, key); ok {
					if !p.ScopeV5() {
						if rec, rok := guardrailRecord(rule, formatToolchainBare(note)); rok {
							f.Record = rec
						} else {
							return nil
						}
					}
					return []steer.Finding{f}
				}
			}
		}
	}
	if f, ok := wireRedirect(st, p, call, root, ch, lines); ok {
		return []steer.Finding{f}
	}
	if f, ok := domainRedirect(st, p, call, root, ch, lines); ok {
		return []steer.Finding{f}
	}
	return nil
}

// maxGeneratedConfig is the longest configuration read for a generator's source.
const maxGeneratedConfig = 1 << 20

// generatedRedirect is the note that a landed edit was made to a generator's
// output: which source the change belongs in, since the next run of the
// generator writes the file again. It reads no switch: edit_marks keeps a mark
// in the record, and this keeps nothing but its own steer line, whose record
// form names no path under record scope v4.
func generatedRedirect(st *store.Store, p *hook.Post, call hook.CallFacts, root string, ch lang.LandedChange, lines [][]byte) (steer.Finding, bool) {
	head := ch.Src
	if len(head) == 0 {
		head = longFileHead(filepath.Join(root, filepath.FromSlash(ch.Rel)))
	}
	tool, source, regen, ok := editmarks.GeneratedSource(head, root, ch.Rel, func(rel string) ([]byte, bool) {
		b, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), maxGeneratedConfig)
		return b, err == nil
	})
	if !ok {
		return steer.Finding{}, false
	}
	const rule = "generated-source"
	key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), ch.Rel)
	if alreadyGiven(lines, key) {
		return steer.Finding{}, false
	}
	bare := "that file as the output of " + tool
	clause := bare + ", made from " + source + "; the next " + regen + " overwrites this edit"
	if regen == "" {
		clause = "that file as generated, in " + source
	}
	f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), ch.Rel, rule, clause, key)
	if !ok || p.ScopeV5() {
		return f, ok
	}
	f.Record, ok = guardrailRecord(rule, bare)
	return f, ok
}

// longFileHead is the start of a file extractLandedChange found too long to
// read whole, as a generator's output often is.
func longFileHead(path string) []byte {
	f, err := regfile.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, editmarks.GeneratedHead))
	if err != nil {
		return nil
	}
	return b
}

// guardrailRecord is the path-free form of a guardrail's note.
func sanitizeGuardrailClause(clause string) (slot.Approved, bool) {
	if san, ok := render.SanitizeClause(clause); ok {
		return san, true
	}
	return render.SanitizeClause(clauseSafeNames(clause))
}

func guardrailRecord(rule, clause string) (render.Message, bool) {
	san, ok := sanitizeGuardrailClause(clause)
	if !ok {
		return render.Message{}, false
	}
	m, err := render.New(pattern.DeclaredFact, render.GuardrailBinding{Rule: slot.RuleID(rule), Clause: san})
	return m, err == nil
}

func guardrailRun(st *store.Store, p *hook.Post, call hook.CallFacts, root string, lines [][]byte) []steer.Finding {
	dir, note, bad := p.WrongRuntime()
	if !bad {
		seen, hasBanner, passRun := p.LastRuntime()
		if !passRun {
			return nil
		}
		var sp [1]jsonscan.Span
		var words []string
		if jsonscan.Top(call.Input, cmdKeySet(), sp[:]) == nil && sp[0].Kind == jsonscan.String {
			if cmd, err := jsonscan.DecodeString(call.Input, sp[0]); err == nil {
				words = strings.Fields(cmd)
			}
		}
		dir = "."
		if rel, err := filepath.Rel(root, baseline.Resolve(call.Cwd)); err == nil && filepath.IsLocal(rel) && rel != "." {
			dir = filepath.ToSlash(rel)
		}
		tr := toolchain.Open(root)
		if !hasBanner {
			seen = lang.RuntimeWitness{}
		}
		w, ok := toolchain.Ran(tr, dir, words, seen)
		if !ok {
			return nil
		}
		note, bad = toolchain.WrongRuntime(tr, dir, w)
		if !bad {
			return nil
		}
	}
	rule, clause := formatToolchainNote(note)
	key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), dir+":"+note.Since)
	if alreadyGiven(lines, key) {
		return nil
	}
	f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), "", rule, clause, key)
	if !ok {
		return nil
	}
	if !p.ScopeV5() {
		if rec, rok := guardrailRecord(rule, formatToolchainBare(note)); rok {
			f.Record = rec
		} else {
			return nil
		}
	}
	return []steer.Finding{f}
}

func extractLandedChange(root, cwd, tool string, input []byte) (lang.LandedChange, bool) {
	var sp [5]jsonscan.Span
	if jsonscan.Top(input, editKeySet(), sp[:]) != nil || sp[0].Kind != jsonscan.String {
		return lang.LandedChange{}, false
	}
	rawPath, err := jsonscan.DecodeString(input, sp[0])
	if err != nil || rawPath == "" {
		return lang.LandedChange{}, false
	}
	abs := rawPath
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, rawPath)
	}
	abs = resolveFilePath(abs)
	rel, err := filepath.Rel(root, abs)
	if err != nil || !filepath.IsLocal(rel) {
		return lang.LandedChange{}, false
	}
	ch := lang.LandedChange{Rel: filepath.ToSlash(rel), Whole: tool == "Write"}
	if src, err := regfile.ReadCapped(abs, lang.MaxToolchainSource); err == nil {
		ch.Src = src
	}
	switch tool {
	case "Write":
		if sp[3].Kind == jsonscan.String {
			if c, err := jsonscan.DecodeString(input, sp[3]); err == nil {
				ch.To = []string{c}
				if len(ch.Src) == 0 {
					ch.Src = []byte(c)
				}
			}
		}
	case "Edit":
		if sp[1].Kind == jsonscan.String {
			if old, err := jsonscan.DecodeString(input, sp[1]); err == nil {
				ch.From = []string{old}
			}
		}
		if sp[2].Kind == jsonscan.String {
			if nw, err := jsonscan.DecodeString(input, sp[2]); err == nil {
				ch.To = []string{nw}
			}
		}
	case "MultiEdit":
		if sp[4].Kind == jsonscan.Array {
			_ = jsonscan.Elements(input, sp[4], func(el jsonscan.Span) bool {
				var ps [2]jsonscan.Span
				if jsonscan.Field(input, el, pairKeySet(), ps[:]) == nil {
					if ps[0].Kind == jsonscan.String {
						if old, err := jsonscan.DecodeString(input, ps[0]); err == nil {
							ch.From = append(ch.From, old)
						}
					}
					if ps[1].Kind == jsonscan.String {
						if nw, err := jsonscan.DecodeString(input, ps[1]); err == nil {
							ch.To = append(ch.To, nw)
						}
					}
				}
				return true
			})
		}
	}
	if len(ch.To) == 0 && len(ch.From) == 0 {
		return lang.LandedChange{}, false
	}
	return ch, true
}

func formatToolchainNote(n lang.ToolchainNote) (rule, clause string) {
	switch n.Class {
	case lang.NoteSyntax:
		return "toolchain-syntax", n.Runtime + " floor " + n.Floor + " (" + n.Source + ") lacks " + n.Construct + " (added in " + n.Since + ")"
	case lang.NoteLoopCopy:
		return "toolchain-loopcopy", n.Runtime + " floor " + n.Floor + " (" + n.Source + ") shares loop var; copy kept before " + n.Since
	case lang.NoteModule:
		return "toolchain-module", n.Runtime + " module format mismatch in " + n.Source + ": " + n.Construct
	case lang.NoteDialect:
		return "toolchain-dialect", n.Runtime + " " + n.Floor + " (" + n.Source + ") conflicts with " + n.Construct
	case lang.NoteSunset:
		return "toolchain-sunset", "retired model id " + n.Construct + " (" + n.Rewrite + ")"
	case lang.NotePinRaised:
		return "toolchain-pin-raise", n.Runtime + " floor raised from " + n.Floor + " to " + n.Since + " in " + n.Source
	case lang.NoteWrongRuntime:
		return "toolchain-wrong-runtime", n.Runtime + " test passed on " + n.Since + " instead of pinned " + n.Floor + " (" + n.Source + ")"
	default:
		return "toolchain-pin", n.Runtime + " floor " + n.Floor + " (" + n.Source + ")"
	}
}

func buildGuardrailFinding(st *store.Store, call hook.CallFacts, v5 bool, rel, rule, clause, key string) (steer.Finding, bool) {
	if guardrailMaxTurn <= 0 {
		return steer.Finding{}, false
	}
	san, ok := sanitizeGuardrailClause(clause)
	if !ok {
		return steer.Finding{}, false
	}
	rid := slot.RuleID(rule)
	if rid.Validate() != nil {
		return steer.Finding{}, false
	}
	rec, err := render.New(pattern.DeclaredFact, render.GuardrailBinding{Rule: rid, Clause: san})
	if err != nil {
		return steer.Finding{}, false
	}
	msg := rec
	if rel != "" && v5 {
		if rp := slot.RelPath(rel); rp.Validate() == nil {
			if pm, perr := render.New(pattern.DeclaredFact, render.GuardrailPathBinding{Path: rp, Rule: rid, Clause: san}); perr == nil {
				msg = pm
			}
		}
	}
	prio, _ := pattern.Priority(pattern.DeclaredFact)
	return steer.Finding{
		Pattern: pattern.DeclaredFact, Kind: steer.Kind(rule), Key: key, Priority: prio,
		MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone, Message: msg, Record: rec,
		AfterSeq: call.Seq, AgentID: call.AgentID,
	}, true
}

func alreadyGiven(lines [][]byte, key string) bool {
	given := false
	hook.Given(lines, pattern.DeclaredFact, key, true, func(string) { given = true })
	return given
}

const maxTranscriptTail = 16 << 10

var (
	trRoleOnce sync.Once
	trRoleVal  *jsonscan.KeySet
	trTextOnce sync.Once
	trTextVal  *jsonscan.KeySet
)

// promptUpgradesPin reads up to the last 16 KiB of the session's transcript
// transiently in memory via regfile+jsonscan (zero disk writes, buffer cleared)
// only on the rare path where a pin floor was raised.
func promptUpgradesPin(transcriptPath, target string) bool {
	if transcriptPath == "" {
		return false
	}
	f, err := regfile.Open(transcriptPath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	off := info.Size() - maxTranscriptTail
	if off < 0 {
		off = 0
	}
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return false
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxTranscriptTail))
	if err != nil || len(buf) == 0 {
		clear(buf)
		return false
	}
	defer clear(buf)
	trRoleOnce.Do(func() { trRoleVal = jsonscan.NewKeySet("type", "role", "message", "content", "text") })
	trTextOnce.Do(func() { trTextVal = jsonscan.NewKeySet("role", "content", "text") })
	lastPrompt := ""
	for _, ln := range bytes.Split(buf, []byte("\n")) {
		ln = bytes.TrimSpace(ln)
		if len(ln) == 0 || ln[0] != '{' {
			continue
		}
		var sp [5]jsonscan.Span
		if jsonscan.Top(ln, trRoleVal, sp[:]) != nil {
			continue
		}
		typ, _ := jsonscan.DecodeString(ln, sp[0])
		role, _ := jsonscan.DecodeString(ln, sp[1])
		if typ != "user" && role != "user" {
			continue
		}
		if sp[4].Kind == jsonscan.String {
			if txt, err := jsonscan.DecodeString(ln, sp[4]); err == nil && txt != "" {
				lastPrompt = txt
			}
		} else if sp[3].Kind == jsonscan.String {
			if txt, err := jsonscan.DecodeString(ln, sp[3]); err == nil && txt != "" {
				lastPrompt = txt
			}
		} else if sp[2].Kind == jsonscan.Object {
			var ms [3]jsonscan.Span
			if jsonscan.Field(ln, sp[2], trTextVal, ms[:]) == nil {
				if ms[1].Kind == jsonscan.String {
					if txt, err := jsonscan.DecodeString(ln, ms[1]); err == nil && txt != "" {
						lastPrompt = txt
					}
				} else if ms[2].Kind == jsonscan.String {
					if txt, err := jsonscan.DecodeString(ln, ms[2]); err == nil && txt != "" {
						lastPrompt = txt
					}
				}
			}
		}
	}
	return lang.UpgradeIntent(lastPrompt, target)
}
