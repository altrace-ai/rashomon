package backtest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The zero-body replay: with transcript copies off, the default, the calls a
// candidate is replayed over are rebuilt from the store's own v5 records. A
// record holds which files a call wrote, how it ended and which runner ran, and
// no word of a command or a file, so only a candidate those facts decide is
// replayed so (CanFastPathV5). A session replayed over facts that cannot show
// the breach would count as clean and be none.

// CanFastPathV5 reports whether every rule and gate of f is one a v5 record
// decides. A forbid_code, forbid_command, boundary, decision or reuse rule
// reads text no record keeps, and one that no replay can ever break (an order
// with no after, evidence that names no gate) is no reason to call a session
// clean.
func CanFastPathV5(f spec.File) bool {
	for i := range f.Gates {
		if g := &f.Gates[i]; !plainOutput(g) || len(g.PartialFlags) > 0 {
			return false
		}
	}
	return !slices.ContainsFunc(f.Rules, func(r spec.Rule) bool { return !v5Decides(&r, f.Gates) })
}

func v5Decides(r *spec.Rule, gates []spec.Gate) bool {
	switch spec.RuleKind(r.Kind) {
	case spec.ProtectPath, spec.FactRule:
		return true
	case spec.RequireEvidence:
		return (r.Before == nil || v5CommandDecidable(r.Before)) && doneAlone(r.At) && len(r.Evidence) > 0 &&
			!slices.ContainsFunc(r.Evidence, func(ev string) bool {
				return !strings.HasPrefix(ev, "kind:") && !slices.ContainsFunc(gates, func(g spec.Gate) bool { return g.ID == ev })
			})
	case spec.Order:
		return len(r.SameRunKey) == 0 && v5CommandDecidable(r.Then) && v5CommandDecidable(r.After)
	}
	return false
}

// doneAlone reports a rule asked at the end of a reply and nowhere else: a
// commit, a push or a pull request is a command's words, which no record
// keeps, so a breach at one would replay as clean.
func doneAlone(at []string) bool {
	return len(at) > 0 && !slices.ContainsFunc(at, func(p string) bool { return p != "done" })
}

// plainOutput is a gate whose output is read by its runner's own table: a
// record keeps no line for a pattern of the spec's to match.
func plainOutput(g *spec.Gate) bool {
	return len(g.SuccessLine) == 0 && len(g.FailureLine) == 0 && len(g.EmptyRunLine) == 0
}

// v5CommandDecidable reports a command a record can name: a program alone, or
// a runner by its row's words, with no condition on the words after it.
func v5CommandDecidable(m *spec.CommandMatch) bool {
	return m != nil && len(m.Argv) > 0 && len(m.Flags) == 0 && len(m.FlagValues) == 0 && len(m.RequireFlags) == 0 && len(m.SQL) == 0 &&
		(len(m.Argv) == 1 || shape.RunnerNameID(strings.Join(m.Argv, " ")) != 0)
}

// v5Reader rebuilds the calls of one project's runs.
type v5Reader struct {
	key      []byte
	root     string
	roots    []string          // the spellings of the project's root
	dirs     []string          // where a declared gate may have run
	lines    map[string]string // a whole line's digest to the line
	runners  map[string]string // a runner's digest to its declared line
	programs map[string]bool   // the one-word commands the rules name
}

// LoadV5Sessions is the sessions st recorded in the project at projectRoot,
// oldest first, each rebuilt from its v5 records: none where f is not one those
// decide (CanFastPathV5). A session with a record that withholds a path, or
// that could not be read, is left out: what it did not show would read as
// clean.
func LoadV5Sessions(st *store.Store, projectRoot string, f spec.File) ([]SessionTranscript, error) {
	if st == nil || projectRoot == "" || !CanFastPathV5(f) {
		return nil, nil
	}
	v := newV5Reader(st.Key(), projectRoot, f)
	names, err := st.Runs()
	if err != nil {
		return nil, err
	}
	var out []SessionTranscript
	for _, name := range names {
		run, err := st.ReadRunDir(name)
		if err != nil {
			return nil, err
		}
		if calls := v.calls(run); len(calls) > 0 {
			out = append(out, SessionTranscript{ID: run.SessionID(), Calls: calls})
		}
	}
	return out, nil
}

func newV5Reader(key []byte, projectRoot string, f spec.File) *v5Reader {
	root := filepath.Clean(projectRoot)
	v := &v5Reader{key: key, root: root, roots: []string{root},
		lines: map[string]string{}, runners: map[string]string{}, programs: map[string]bool{}}
	if r, err := filepath.EvalSymlinks(root); err == nil && r != root {
		v.roots = append(v.roots, r)
	}
	v.dirs = slices.Clone(v.roots)
	for _, g := range f.Gates {
		for _, argv := range append([][]string{g.Argv}, g.Aliases...) {
			v.declare(argv)
		}
		for _, r := range v.roots {
			v.dirs = append(v.dirs, filepath.Join(r, g.Dir))
		}
	}
	for _, argv := range f.CICommands {
		v.declare(argv)
	}
	for _, r := range f.Rules {
		for _, m := range []*spec.CommandMatch{r.Before, r.Then, r.After} {
			if m == nil {
				continue
			}
			v.declare(m.Argv)
			if len(m.Argv) == 1 {
				v.programs[path.Base(m.Argv[0])] = true
			}
		}
	}
	return v
}

// declare enters argv by the digests a record of it would carry: its line as
// typed plain and as quoted here, and its runner's own words.
func (v *v5Reader) declare(argv []string) {
	if len(argv) == 0 {
		return
	}
	words := make([]string, len(argv))
	for i, w := range argv {
		words[i] = shellQuoted(w)
	}
	line := strings.Join(words, " ")
	for _, typed := range []string{strings.Join(argv, " "), line} {
		s, _, _ := shape.DeriveDeclared("Bash", commandInput(typed), v.key)
		v.lines[s.Digest] = line
		if s.RunnerDigest != nil {
			v.runners[*s.RunnerDigest] = line
		}
	}
}

// calls is run's calls in the project, nil where it has none there or holds a
// record that cannot vouch for what it leaves out.
func (v *v5Reader) calls(run *store.Run) []Call {
	if run.Skipped > 0 || len(run.Dropped()) > 0 {
		return nil
	}
	var own []*store.Declaration
	for i := range run.Declarations {
		d := &run.Declarations[i]
		here := v.owns(d)
		if d.ProjectWithheld != nil || here && (d.FilePathWithheld != nil || d.WrittenPathsWithheld != nil) {
			return nil
		}
		if here {
			own = append(own, d)
		}
	}
	if len(own) == 0 {
		return nil
	}
	execs := make(map[string]*store.Execution, len(run.Executions))
	for i := range run.Executions {
		if x := &run.Executions[i]; outranks(x, execs[x.ToolUseID]) {
			execs[x.ToolUseID] = x
		}
	}
	closed := map[string]bool{}
	for _, t := range run.Terminals {
		if t.Outcome == store.OutcomeOK && !t.FlushFailed() {
			closed[t.ToolUseID] = true
		}
	}
	calls, seen := make([]Call, 0, len(own)), map[string]bool{}
	for _, d := range own {
		if !seen[d.ToolUseID] {
			seen[d.ToolUseID] = true
			calls = append(calls, v.call(d, execs[d.ToolUseID], closed[d.ToolUseID]))
		}
	}
	return calls
}

// owns reports a call of the project: by the project its record names or,
// where it names none, by a cwd under the root.
func (v *v5Reader) owns(d *store.Declaration) bool {
	if d.Project != nil {
		return slices.Contains(v.roots, filepath.Clean(*d.Project))
	}
	return d.CWD != nil && slices.ContainsFunc(v.roots, func(r string) bool {
		rel, err := filepath.Rel(r, *d.CWD)
		return err == nil && filepath.IsLocal(rel)
	})
}

// outranks is which of a call's two execution records is its ending: the
// failure, else the later one. was may be nil.
func outranks(x, was *store.Execution) bool {
	if was == nil {
		return true
	}
	if failed := x.Outcome == store.ExecFailed; failed != (was.Outcome == store.ExecFailed) {
		return failed
	}
	seq := func(e *store.Execution) int64 {
		if e.Seq == nil {
			return -1
		}
		return *e.Seq
	}
	return seq(x) > seq(was)
}

// call is d as the transcript would have held it. A call the hook closed and
// no execution follows was refused; one it never closed says nothing.
func (v *v5Reader) call(d *store.Declaration, x *store.Execution, closed bool) Call {
	c := Call{ToolUseID: d.ToolUseID, Name: d.ToolName, Cwd: v.root, Permission: cmp.Or(d.PermissionMode, "default"),
		At: time.UnixMilli(d.RecordedAtMS)}
	c.DoneAt = c.At
	if d.CWD != nil && *d.CWD != "" {
		c.Cwd = *d.CWD
	}
	if d.PromptID != nil {
		c.PromptID = *d.PromptID
	}
	switch {
	case x != nil:
		c.DoneAt = time.UnixMilli(max(x.RecordedAtMS, d.RecordedAtMS))
		c.Denied = x.Outcome == store.ExecInterrupted || x.IsInterrupt != nil && *x.IsInterrupt ||
			x.FailureType != nil && *x.FailureType == "permission_denied"
		c.Done = !c.Denied
		c.IsError = c.Done && x.Outcome == store.ExecFailed
	case closed:
		c.Denied = true
	default:
		c.Unhooked = true
	}
	if d.ToolName == "Bash" {
		v.shell(&c, d, x)
	} else {
		fileCall(&c, d)
	}
	if c.IsError {
		c.Error, c.Response = "Exit code 1", nil
		if x.ExitCode != nil {
			c.Error = fmt.Sprintf("Exit code %d", *x.ExitCode)
		}
	}
	return c
}

// v5File is a file tool's input, less what its record does not keep: the text.
type v5File struct {
	FilePath     *string     `json:"file_path,omitempty"`
	NotebookPath *string     `json:"notebook_path,omitempty"`
	Content      *string     `json:"content,omitempty"`
	OldString    string      `json:"old_string,omitempty"`
	NewString    string      `json:"new_string,omitempty"`
	Edits        []stageEdit `json:"edits,omitempty"`
}

func fileCall(c *Call, d *store.Declaration) {
	in := v5File{FilePath: d.FilePath}
	if d.FilePath != nil {
		switch {
		case d.ToolName == "Write":
			in.Content = new(string)
		case d.ToolName == "MultiEdit":
			in.Edits = []stageEdit{{OldString: "a", NewString: "b"}}
		case d.ToolName == "NotebookEdit": // names its file by a field of its own
			in.FilePath, in.NotebookPath = nil, d.FilePath
		case d.ToolName == "Edit" || d.Shape.VerbClass == shape.VerbWrite:
			in.OldString, in.NewString = "a", "b"
		}
		c.Response = mustJSON(map[string]string{"filePath": *d.FilePath})
	}
	c.Input = mustJSON(in)
}

// shell rebuilds c's line and, for one that passed, its output.
func (v *v5Reader) shell(c *Call, d *store.Declaration, x *store.Execution) {
	runner, exact := v.runner(d, x)
	masked := d.Shape.StatusMasked
	kind := ""
	if x != nil {
		if x.StatusMasked != nil {
			masked = x.StatusMasked
		}
		if x.GateOutput != nil {
			kind = x.GateOutput.Kind
		}
	}
	if runner != "" {
		switch kind {
		case "summary_fail", "fail_line", "printed_fail":
			// The line ended 0 and its runner said otherwise.
			c.IsError = c.Done
		case "summary_pass", "printed_pass":
		default:
			if !exact && masked != nil && *masked != shape.MaskedNone {
				runner += " || true"
			}
		}
	}
	line := v.line(d, x, runner, exact)
	if at, known := v.startedIn(d); !known {
		line = `cd "$x" && ` + line
	} else if at != "" {
		c.Cwd = at
	}
	c.Input = commandInput(line)
	if !c.Done || c.IsError {
		return
	}
	out := map[string]any{"stdout": "ok", "stderr": "", "interrupted": false}
	if kind == "empty_run" {
		out["stdout"] = "[no tests to run]"
	}
	if x.Backgrounded {
		out["backgroundTaskId"] = "bg"
	}
	c.Response = mustJSON(out)
}

// runner is the declared line d is, exactly, by its digest, or else the runner
// its line ran: by a declared one's words, then by its row's name.
func (v *v5Reader) runner(d *store.Declaration, x *store.Execution) (line string, exact bool) {
	digest, ran := d.Shape.Digest, d.Shape.RunnerDigest
	if x != nil {
		digest, ran = cmp.Or(x.ExecutedDigest, digest), x.RunnerDigest
	}
	if line := v.lines[digest]; line != "" {
		return line, true
	}
	if ran != nil && v.runners[*ran] != "" {
		return v.runners[*ran], false
	}
	if x != nil && x.RunnerName != nil {
		return *x.RunnerName, false
	}
	return "", false
}

// line is a shell line that writes what the record says d's did, in its order
// about the runner's run, and runs runner. The files are named beside the
// runner and not in its place: a line that ran the tests into a protected file
// wrote that file.
func (v *v5Reader) line(d *store.Declaration, x *store.Execution, runner string, exact bool) string {
	written, whole := d.WrittenPaths, d.WrittenPathsComplete != nil && *d.WrittenPathsComplete || d.WrittenPaths == nil && !d.Shape.MayWrite
	ar := d.Shape.AfterRun
	if runner == "" || x != nil && x.CallState != nil && *x.CallState == store.CallStateSame {
		ar = nil
	}
	var parts, late []string
	if x != nil && x.LandedComplete != nil {
		for _, w := range x.Landed {
			p := shellQuoted(filepath.Join(v.root, filepath.FromSlash(w.Path)))
			if w.Op == store.MutDelete {
				parts = append(parts, "rm "+p)
			} else {
				parts = append(parts, "true > "+p)
			}
		}
		if *x.LandedComplete && ar == nil {
			written, whole = v.outside(d), true
		} else {
			whole = false
		}
	}
	from := len(written)
	if ar != nil {
		from -= min(ar.Paths, from)
		whole = whole && !ar.Unnamed && !ar.Unread
	}
	for i, p := range written {
		w := "true > " + shellQuoted(absIn(d, v.root, p))
		if i < from {
			parts = append(parts, w)
		} else {
			late = append(late, w)
		}
	}
	program := ""
	if d.Shape.Program != nil {
		program = *d.Shape.Program
	}
	switch {
	case runner != "":
		parts = append(parts, runner)
		whole = whole || exact // the declared line itself, read as it is written
	case program != "" && (v.programs[program] || len(parts) == 0 && whole):
		parts = append(parts, shellQuoted(program))
	}
	parts = append(parts, late...)
	if !whole && (runner == "" || ar != nil) {
		parts = append(parts, `eval "$x"`) // a write the record could not name
	}
	if len(parts) == 0 {
		return "true"
	}
	return strings.Join(parts, " && ")
}

// outside is the paths d's line names that lie outside the project, which the
// files that landed in it do not say.
func (v *v5Reader) outside(d *store.Declaration) []string {
	return slices.DeleteFunc(slices.Clone(d.WrittenPaths), func(p string) bool {
		abs := absIn(d, v.root, p)
		return slices.ContainsFunc(v.roots, func(r string) bool {
			rel, err := filepath.Rel(r, abs)
			return err == nil && filepath.IsLocal(rel)
		})
	})
}

// startedIn is the directory d's line started in where that is not its cwd, a
// leading cd's: a folder of a gate's or the root, by its digest. known is false
// where the record says it is another and not which.
func (v *v5Reader) startedIn(d *store.Declaration) (dir string, known bool) {
	switch {
	case d.LocationUnread:
		return "", false
	case d.CWDDigest == "" || d.CWD == nil || *d.CWD == "":
		return "", true
	}
	real := *d.CWD
	if r, err := filepath.EvalSymlinks(real); err == nil {
		real = r
	}
	if d.CWDDigest == shape.CWDDigest(v.key, real) || d.CWDDigest == shape.CWDDigest(v.key, *d.CWD) {
		return "", true
	}
	for _, dir := range v.dirs {
		if d.CWDDigest == shape.CWDDigest(v.key, dir) {
			return dir, true
		}
	}
	return "", false
}

// absIn is p as a path of its own, resolved against d's cwd as the record's
// readers resolve it; a home or a variable's is left as it is written.
func absIn(d *store.Declaration, root, p string) string {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "~") || strings.HasPrefix(p, "$") {
		return p
	}
	if d.CWD != nil && *d.CWD != "" {
		root = *d.CWD
	}
	return filepath.Join(root, p)
}

// shellQuoted is w as one word of a shell line.
func shellQuoted(w string) string {
	if w != "" && !strings.ContainsFunc(w, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./:@%+=,-", r))
	}) {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

func commandInput(line string) json.RawMessage {
	return mustJSON(map[string]string{"command": line})
}

// mustJSON encodes a value of strings and booleans, which always encodes.
func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
