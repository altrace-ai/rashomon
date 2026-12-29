package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/editmarks"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// railWrongRuntime is the one guardrail a command's run is judged by, and not
// a file.
const railWrongRuntime = "toolchain-wrong-runtime"

// railDialect is a form of a library that the version the project has of it does
// not have: one an old or a new major version speaks (Mismatch), or a name the
// installed package lacks (surfaceHit).
const railDialect = "toolchain-dialect"

// railHit is one guardrail a change violates: kind, its rule id without the
// prefix; the file and what in it, which name it in the steer log as a digest;
// its words, the fullest first, and the ones that name nothing of the project.
// owed says it leaves a row, and soft that this one never does, though its
// kind may.
type railHit struct {
	kind, rel, subject string
	clauses            []string
	bare               string
	owed, soft         bool
}

func (h railHit) rule() string { return guardrailRulePrefix + h.kind }

func hasKind(hits []railHit, kind string) bool {
	return slices.ContainsFunc(hits, func(h railHit) bool { return h.kind == kind })
}

// railObligation reports a kind that states a fact of the file or of the run,
// which the Stop holds; any other is a likeness, told and never held.
func railObligation(kind string) bool {
	switch kind {
	case "generated-source", "chesterton-fence", "toolchain-syntax", "toolchain-loopcopy", "toolchain-module", "toolchain-pin-raise",
		railWrongRuntime, "wire-drift", "obs-alert-blind", "async-blocking-path", "test-skip-added":
		return true
	}
	return false
}

// railRank orders the hits of one call: the first names the note.
func railRank(kind string) int {
	switch {
	case kind == "chesterton-fence":
		return 0
	case kind == "wire-drift":
		return 1
	case kind == "generated-source":
		return 2
	case railObligation(kind):
		return 3
	}
	return 4
}

// joinClauses is the hits in one clause, each in the fullest of its wordings
// there is room for beside the ones before it, and their bare forms likewise.
// A wording the sanitizer refuses or would cut is left out, not said in part.
func joinClauses(hits []railHit) (clause, bare string) {
	join := func(have, more string) (string, bool) {
		san, ok := render.SanitizeClause(more)
		if !ok || have == "" {
			return string(san), ok
		}
		whole := have + "; " + string(san)
		got, ok := render.SanitizeClause(whole)
		return whole, ok && string(got) == whole
	}
	for i, h := range hits {
		if i > 0 && clause == "" {
			break // the first names the note, and it has no words
		}
		for _, text := range h.clauses {
			if next, ok := join(clause, text); ok {
				clause = next
				if both, ok := join(bare, h.bare); ok {
					bare = both
				}
				break
			}
		}
	}
	return clause, bare
}

// railChange is one file's change as every guardrail reads it: the file before
// and after, and the lines of each that the other has not, with the lines
// around them.
type railChange struct {
	rel       string
	cur       []byte
	was, now  string
	gone, new string
}

func newRailChange(rel string, prev, cur []byte) railChange {
	c := railChange{rel: rel, cur: cur, was: string(prev), now: string(cur)}
	c.gone, c.new = onlyIn(c.was, c.now), onlyIn(c.now, c.was)
	return c
}

// whole is the change as one text for another, which is how the scans that
// compare a file with itself read it. It is no whole write to them: a scan
// told so reads every line as new.
func (c railChange) whole() lang.LandedChange {
	return lang.LandedChange{Rel: c.rel, Src: c.cur, From: []string{c.was}, To: []string{c.now}}
}

// onlyIn is the lines of text that other has not, or has fewer of, each with
// the three lines on either side.
func onlyIn(text, other string) string {
	if text == other || text == "" {
		return ""
	}
	if other == "" {
		return text
	}
	have := map[string]int{}
	for line := range strings.Lines(other) {
		have[strings.TrimRight(line, "\r\n")]++
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	keep := make([]bool, len(lines))
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		if have[line] > 0 {
			have[line]--
			continue
		}
		for k := max(0, i-3); k <= min(len(lines)-1, i+3); k++ {
			keep[k] = true
		}
	}
	var b strings.Builder
	for i, line := range lines {
		if keep[i] {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// undone is the file as it was before the edit, false where the texts the edit
// put in do not say where they stand.
func undone(cur []byte, ch lang.LandedChange) ([]byte, bool) {
	if ch.Whole || len(ch.From) != len(ch.To) {
		return nil, false
	}
	for i := len(ch.To) - 1; i >= 0; i-- {
		to := []byte(ch.To[i])
		if len(to) == 0 || bytes.Count(cur, to) != 1 {
			return nil, false
		}
		cur = bytes.Replace(cur, to, []byte(ch.From[i]), 1)
	}
	return cur, true
}

func resolveFilePath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Join(baseline.Resolve(filepath.Dir(p)), filepath.Base(p))
}

// maxGeneratedConfig is the longest configuration read for a generator's source.
const maxGeneratedConfig = 1 << 20

// generatedHit is an edit made to a generator's output: which source the
// change belongs in, since the next run of the generator writes the file
// again. A file too long to read whole, as a generator's often is, is judged
// by its start.
func generatedHit(root, rel string, cur []byte, read bool) (railHit, bool) {
	if !read {
		cur = longFileHead(filepath.Join(root, filepath.FromSlash(rel)))
	}
	tool, source, regen, ok := editmarks.GeneratedSource(cur, root, rel, func(rel string) ([]byte, bool) {
		b, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), maxGeneratedConfig)
		return b, err == nil
	})
	if !ok {
		return railHit{}, false
	}
	bare := "that file as the output of " + tool
	clause := bare + ", made from " + source + "; the next " + regen + " overwrites this edit"
	if regen == "" {
		clause = "that file as generated, in " + source
	}
	return railHit{kind: "generated-source", rel: rel, clauses: []string{clause, bare}, bare: bare}, true
}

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

// toolchainHits is what the change added that the runtime the project pins
// does not take, and a pin it raised, which would make the first go away
// without the code being right. A pin the person asked to move is none. Last is
// what it asks of an installed package that the package does not have
// (surfaceHit), asked only where no other hit of the kind stands. tr is the
// project, which one call's scans share.
func toolchainHits(tr *toolchain.Tree, transcript string, c railChange) []railHit {
	if !toolchain.Concerns(c.rel) {
		return nil
	}
	ch := c.whole()
	var out []railHit
	add := func(n lang.ToolchainNote, found bool) {
		if !found || n.Class == lang.NotePinRaised && promptUpgradesPin(transcript, n.Since) {
			return
		}
		if kind, clause := formatToolchainNote(n); kind != "" && !hasKind(out, kind) {
			out = append(out, railHit{kind: kind, clauses: []string{clause, formatToolchainBare(n)}, bare: formatToolchainBare(n)})
		}
	}
	add(toolchain.Mismatch(tr, ch))
	add(toolchain.Raised(tr, ch))
	if !hasKind(out, railDialect) {
		if h, ok := surfaceHit(tr, ch); ok {
			out = append(out, h)
		}
	}
	return out
}

// ranOn is the runtime a passing test run was on, by its output or its own
// words, where the project pins another. One on the right runtime is kept too
// (rightRuntime): it is what settles an earlier one that was not.
func (r *rail) ranOn() (dir string, note lang.ToolchainNote, bad bool) {
	seen, hasBanner, passRun := r.p.LastRuntime()
	if !passRun {
		return "", note, false
	}
	var sp [1]jsonscan.Span
	var words []string
	if jsonscan.Top(r.call.Input, cmdKeySet(), sp[:]) == nil {
		words = strings.Fields(spanText(r.call.Input, sp[0]))
	}
	dir = "."
	if rel, err := filepath.Rel(r.root, baseline.Resolve(r.call.Cwd)); err == nil && filepath.IsLocal(rel) && rel != "." {
		dir = filepath.ToSlash(rel)
	}
	if !hasBanner {
		seen = lang.RuntimeWitness{}
	}
	tr := toolchain.Open(r.root)
	w, ok := toolchain.Ran(tr, dir, words, seen)
	if !ok {
		return "", note, false
	}
	note, bad = toolchain.WrongRuntime(tr, dir, w)
	r.rightRuntime = !bad
	return dir, note, bad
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
	if off := info.Size() - maxTranscriptTail; off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return false
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxTranscriptTail))
	defer clear(buf)
	if err != nil {
		return false
	}
	trRoleOnce.Do(func() { trRoleVal = jsonscan.NewKeySet("type", "role", "message", "content", "text") })
	trTextOnce.Do(func() { trTextVal = jsonscan.NewKeySet("role", "content", "text") })
	lastPrompt := ""
	for _, ln := range bytes.Split(buf, []byte("\n")) {
		var sp [5]jsonscan.Span
		if ln = bytes.TrimSpace(ln); len(ln) == 0 || ln[0] != '{' || jsonscan.Top(ln, trRoleVal, sp[:]) != nil ||
			spanText(ln, sp[0]) != "user" && spanText(ln, sp[1]) != "user" {
			continue
		}
		text := spanText(ln, sp[4])
		if text == "" {
			text = spanText(ln, sp[3])
		}
		var ms [3]jsonscan.Span
		if text == "" && sp[2].Kind == jsonscan.Object && jsonscan.Field(ln, sp[2], trTextVal, ms[:]) == nil {
			if text = spanText(ln, ms[1]); text == "" {
				text = spanText(ln, ms[2])
			}
		}
		if text != "" {
			lastPrompt = text
		}
	}
	return lang.UpgradeIntent(lastPrompt, target)
}

func dialectLabel(runtime, floor string) string {
	if strings.HasPrefix(floor, runtime+" ") || floor == runtime {
		return floor
	}
	return runtime + " " + floor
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
		return railDialect, dialectLabel(n.Runtime, n.Floor) + " (" + n.Source + ") conflicts with " + n.Construct
	case lang.NoteSunset:
		if os.Getenv("RASHOMON_STATIC_RULES") != "1" {
			return "", ""
		}
		return "toolchain-sunset", "retired model id " + n.Construct + " (" + n.Rewrite + ")"
	case lang.NotePinRaised:
		return "toolchain-pin-raise", n.Runtime + " floor raised from " + n.Floor + " to " + n.Since + " in " + n.Source
	case lang.NoteWrongRuntime:
		return railWrongRuntime, n.Runtime + " test passed on " + n.Since + " instead of pinned " + n.Floor + " (" + n.Source + ")"
	default:
		return "toolchain-pin", n.Runtime + " floor " + n.Floor + " (" + n.Source + ")"
	}
}

func formatToolchainBare(n lang.ToolchainNote) string {
	switch n.Class {
	case lang.NoteSyntax:
		return n.Runtime + " floor " + n.Floor + " lacks construct added in " + n.Since
	case lang.NoteLoopCopy:
		return n.Runtime + " floor " + n.Floor + " shares loop var before " + n.Since
	case lang.NoteModule:
		return n.Runtime + " module format mismatch"
	case lang.NoteDialect:
		return dialectLabel(n.Runtime, n.Floor) + " library dialect mismatch"
	case lang.NoteSunset:
		return "retired model id referenced"
	case lang.NotePinRaised:
		return n.Runtime + " floor raised from " + n.Floor + " to " + n.Since
	case lang.NoteWrongRuntime:
		return n.Runtime + " test passed on " + n.Since + " instead of pinned " + n.Floor
	default:
		return n.Runtime + " floor " + n.Floor
	}
}

func guardrailRecord(rule, clause string) (render.Message, bool) {
	san, ok := render.SanitizeClause(clause)
	if !ok {
		return render.Message{}, false
	}
	m, err := render.New(pattern.DeclaredFact, render.GuardrailBinding{Rule: slot.RuleID(rule), Clause: san})
	return m, err == nil
}

// buildGuardrailFinding is a guardrail's note, naming the file rel where the
// record may hold a path (v5).
func buildGuardrailFinding(call hook.CallFacts, v5 bool, rel, rule, clause, key string) (steer.Finding, bool) {
	san, ok := render.SanitizeClause(clause)
	rid := slot.RuleID(rule)
	if !ok || rid.Validate() != nil {
		return steer.Finding{}, false
	}
	rec, err := render.New(pattern.DeclaredFact, render.GuardrailBinding{Rule: rid, Clause: san})
	if err != nil {
		return steer.Finding{}, false
	}
	msg := rec
	if rp := slot.RelPath(rel); rel != "" && v5 && rp.Validate() == nil {
		if pm, perr := render.New(pattern.DeclaredFact, render.GuardrailPathBinding{Path: rp, Rule: rid, Clause: san}); perr == nil {
			msg = pm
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

// fileHolds reports whether f holds word, reading through one stack buffer
// with overlap so no heap buffer is allocated.
func fileHolds(path, word string) bool {
	f, err := regfile.Open(path)
	if err != nil || word == "" {
		return err == nil
	}
	defer func() { _ = f.Close() }()
	want, keep := []byte(word), 0
	var buf [4096]byte
	for {
		n, err := f.Read(buf[keep:])
		chunk := buf[:keep+n]
		if n > 0 && bytes.Contains(chunk, want) {
			return true
		}
		if err != nil {
			return false
		}
		keep = min(len(want)-1, len(chunk))
		copy(buf[:keep], chunk[len(chunk)-keep:])
	}
}
