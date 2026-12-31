package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// bdConversion is the file the blast-delta tests read and edit: three
// functions its neighbour calls, one only the file itself calls, and a class.
const (
	bdFile       = "frames/conversion.py"
	bdConversion = `def helper(x):
    return x


def select_columns(batch):
    cols = helper(batch)
    return cols


def drop_columns(batch):
    return helper(batch)


def cast_columns(batch):
    return helper(batch)


class Frame:
    def narrow(self):
        return helper(self)

    def widen(self):
        return self
`
	bdArrow = `from frames.conversion import Frame, cast_columns, drop_columns, select_columns


def to_arrow(batch):
    return select_columns(batch)


def trim(batch):
    return drop_columns(cast_columns(batch))


class ArrowFrame(Frame):
    pass
`
	bdTest = `from frames.conversion import select_columns


def test_select_columns():
    assert select_columns(1) == 1
`
	bdSelectNote = "symbol 'select_columns' in 'frames/conversion.py' has cross-file dependents at 'frames/_arrow.py:5'; associated test files: 'tests/test_conversion.py'."
)

// bdSession is a plan session over those files, indexed by the real indexer
// with a binary index, keeping .py edits (ubPyYes).
func bdSession(t *testing.T, scope string) *planSession {
	t.Helper()
	s := ubPostSession(t, scope)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.project = project
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFiles(t, project, map[string]string{
		index.ConfigFile: `{"units":[{"path":"frames","mod_root":"","modules":["frames"],"lang":"py"},` +
			`{"path":"tests","mod_root":"","modules":["tests"],"lang":"py"}]}`,
		"frames/__init__.py":       "",
		bdFile:                     bdConversion,
		"frames/_arrow.py":         bdArrow,
		"frames/leaf.py":           "def lonely():\n    return 1\n",
		"tests/test_conversion.py": bdTest,
	})
	if err := graphIndex([]string{project}, io.Discard); err != nil {
		t.Fatal(err)
	}
	hdr, err := graph.ReadIndexHeader(filepath.Join(project, filepath.FromSlash(graph.GraphFile)))
	if err != nil || hdr.Ridx == "" {
		t.Fatalf("premise: the index names no binary index (%v)", err)
	}
	ubPyYes(t, s, 9)
	if scope != store.RecordScopeV5 {
		if err := store.WriteRecordScopeMarker(s.root, scope); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// promptAt runs the real prompt entry on text under promptID, so an earlier
// prompt's standing directive can be recorded without spending prompt-1's note
// window.
func (s *planSession) promptAt(promptID, text string) string {
	s.t.Helper()
	head := newBenchHead("UserPromptSubmit")
	head.CWD = s.project
	body := benchJSON(s.t, struct {
		benchHead
		Prompt   string `json:"prompt"`
		PromptID string `json:"prompt_id"`
	}{head, text, promptID})
	var out, errOut bytes.Buffer
	if code := cmdRecap([]string{"pending", install.Marker, s.id}, bytes.NewReader(body), &out, &errOut); code != exitOK || errOut.Len() != 0 {
		s.t.Fatalf("prompt exited %d, stderr %q", code, errOut.String())
	}
	return out.String()
}

// read runs the real post entry on a Read of rel; offset and limit are left out
// of the input at 0.
func (s *planSession) read(useID, rel string, offset, limit int) string {
	in := map[string]any{"file_path": filepath.Join(s.project, filepath.FromSlash(rel))}
	if offset > 0 {
		in["offset"] = offset
	}
	if limit > 0 {
		in["limit"] = limit
	}
	return s.call(true, "Read", useID, in)
}

// swap replaces old by now in rel on disk and runs the real post entry on that
// Edit.
func (s *planSession) swap(useID, rel, old, now string) string {
	s.t.Helper()
	path := filepath.Join(s.project, filepath.FromSlash(rel))
	src, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	if strings.Count(string(src), old) != 1 {
		s.t.Fatalf("premise: %q is not in %s once", old, rel)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(src), old, now, 1)), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return s.call(true, "Edit", useID, map[string]any{"file_path": path, "old_string": old, "new_string": now})
}

// blastLines is the session's blast-delta steer lines.
func (s *planSession) blastLines() []steer.Line {
	var out []steer.Line
	for _, l := range s.steerLog() {
		if l.Pattern == string(pattern.BlastRadius) && strings.HasPrefix(l.Key, blastKeyPrefix) {
			out = append(out, l)
		}
	}
	return out
}

// bdText is what stdout tells the agent, "" for no output.
func bdText(t *testing.T, stdout string) string {
	t.Helper()
	if stdout == "" {
		return ""
	}
	var o struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &o); err != nil {
		t.Fatalf("the entry printed %q: %v", stdout, err)
	}
	return o.HookSpecificOutput.AdditionalContext
}

// TestBlastDelta_AWindowedReadNamesItsSymbolsDependents: a read of the lines of
// select_columns names it, the line of the other file that calls it and the test
// file. The lines are the file's as it reads now, and the call site's too: both
// files have grown by lines at the top since the index. A read of a method's
// lines is about the method and not its class, which another file inherits from
// too. Break: take the lines from the index, or tell of the whole file.
func TestBlastDelta_AWindowedReadNamesItsSymbolsDependents(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	got := bdText(t, s.read("toolu_bd1", bdFile, 5, 3))
	if want := "rashomon record: " + bdSelectNote; got != want {
		t.Errorf("the read printed\n%q, want\n%q", got, want)
	}
	lines := s.blastLines()
	if len(lines) != 1 || lines[0].State != steer.LineStateDelivered || lines[0].Event != string(steer.EventPostToolUse) {
		t.Fatalf("blast-delta lines %+v, want one delivered at PostToolUse", lines)
	}
	if strings.Contains(lines[0].Key, "select_columns") {
		t.Errorf("the key %q names the symbol", lines[0].Key)
	}

	moved := bdSession(t, store.RecordScopeV5)
	putFiles(t, moved.project, map[string]string{bdFile: "# a\n# b\n# c\n# d\n" + bdConversion, "frames/_arrow.py": "# a\n" + bdArrow})
	if got := bdText(t, moved.read("toolu_bd1", bdFile, 9, 3)); !strings.Contains(got, "'select_columns'") || !strings.Contains(got, "'frames/_arrow.py:6'") {
		t.Errorf("a read of the lines select_columns moved to printed %q", got)
	}

	class := bdSession(t, store.RecordScopeV5)
	if got := bdText(t, class.read("toolu_bd1", bdFile, 17, 7)); !strings.Contains(got, "'Frame'") || !strings.Contains(got, "'frames/_arrow.py") {
		t.Errorf("a read of the class another file inherits from printed %q", got)
	}
}

// TestBlastDelta_ASymbolIsToldOnceASession: after a read told of
// select_columns, a read of it and an edit of its body print nothing and count
// no unitbrief_miss. A second distinct symbol's blast note prints (Reserve=0),
// a third blast note in the window is held by budget_repeat to leave the third
// slot for another pattern, and once a third note fills the window, an edit
// that breaks select_columns' signature is still told of via PassesWindow.
func TestBlastDelta_ASymbolIsToldOnceASession(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	s.promptAt("prompt-0", "do not run rm.")
	if got := bdText(t, s.read("toolu_bd1", bdFile, 5, 3)); !strings.Contains(got, bdSelectNote) {
		t.Fatalf("premise: the first read printed %q", got)
	}
	if out := s.read("toolu_bd2", bdFile, 5, 3); out != "" {
		t.Errorf("a second read printed %q, want nothing", out)
	}
	if out := s.swap("toolu_bd3", bdFile, "cols = helper(batch)", "cols = helper(batch)  # same"); out != "" {
		t.Errorf("an edit of the body printed %q, want nothing", out)
	}
	if n := len(s.misses()); n != 0 {
		t.Errorf("%d unitbrief_miss records, want 0", n)
	}
	if got := bdText(t, s.read("toolu_bd40", bdFile, 10, 2)); !strings.Contains(got, "'frames/_arrow.py:9'") {
		t.Fatalf("second distinct blast-delta note did not print: %q", got)
	}
	if got := bdText(t, s.read("toolu_bd41", bdFile, 14, 2)); !strings.Contains(got, "'frames/_arrow.py:9'") {
		t.Fatalf("third distinct blast-delta note did not print: %q", got)
	}
	if got := bdText(t, s.read("toolu_bd42", bdFile, 19, 2)); !strings.Contains(got, "'Frame.narrow'") || !strings.Contains(got, "'frames/_arrow.py") {
		t.Fatalf("fourth distinct blast-delta note (method with class fallback) did not print: %q", got)
	}
	if out := s.read("toolu_bd43", bdFile, 22, 2); out != "" {
		t.Errorf("a fifth blast-radius note in the window printed %q, want held by budget_repeat", out)
	}
	if got := bdText(t, s.call(true, "Bash", "toolu_mask", map[string]any{"command": "rm -f notes.txt"})); got == "" {
		t.Fatalf("premise: non-blast note did not print in the reserved general slot after four blast notes")
	}
	got := bdText(t, s.swap("toolu_bd6", bdFile, "def select_columns(batch):", "def select_columns(batch, strict):"))
	if !strings.Contains(got, "select_columns") || !strings.Contains(got, "'frames/_arrow.py:5'") || strings.Contains(got, bdSelectNote) {
		t.Errorf("a breaking edit in a full window printed %q, want the contract's note", got)
	}
	found := false
	for _, l := range s.steerLog() {
		found = found || l.Kind == string(steer.KindContractDelta) && l.State == steer.LineStateDelivered
	}
	if !found {
		t.Error("no delivered contract-delta line")
	}
}

// TestBlastDelta_AnEditIsToldOfTheFunctionItIsIn: the first edit of a body names
// that function's dependents, whatever else the file declares with more of them.
// Break: rank an edit's symbols as a read's.
func TestBlastDelta_AnEditIsToldOfTheFunctionItIsIn(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	got := bdText(t, s.swap("toolu_bd1", bdFile, "def cast_columns(batch):\n    return helper(batch)", "def cast_columns(batch):\n    return helper(helper(batch))"))
	if !strings.Contains(got, "'cast_columns'") || !strings.Contains(got, "'frames/_arrow.py:9'") {
		t.Errorf("an edit of cast_columns printed %q", got)
	}
}

// TestBlastDelta_NothingToTellIsNoBytes: a whole read of a file no other file
// depends on, a read of a test file, a read of lines that declare nothing, a
// read that failed to name a file in the index, and a search print nothing and
// leave no line. A whole read of a file others depend on tells of one symbol.
// Break: tell of a file by its tests alone, or of a test.
func TestBlastDelta_NothingToTellIsNoBytes(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	putFiles(t, s.project, map[string]string{"notes.txt": "select_columns\n"})
	for name, out := range map[string]string{
		"a file nothing depends on": s.read("toolu_bd1", "frames/leaf.py", 0, 0),
		"a local helper alone":      s.read("toolu_bd1b", bdFile, 1, 2),
		"a test file":               s.read("toolu_bd2", "tests/test_conversion.py", 0, 0),
		"lines of a test file":      s.read("toolu_bd3", "tests/test_conversion.py", 4, 2),
		"lines past the end":        s.read("toolu_bd4", bdFile, 400, 5),
		"a file of no language":     s.read("toolu_bd5", "notes.txt", 0, 0),
		"a file that is not there":  s.read("toolu_bd6", "frames/gone.py", 0, 0),
		"a search of text":          s.call(true, "Grep", "toolu_bd7", map[string]any{"pattern": "select_columns", "path": filepath.Join(s.project, bdFile)}),
		"a search of names":         s.call(true, "Glob", "toolu_bd8", map[string]any{"pattern": "**/*.py", "path": s.project}),
	} {
		if out != "" {
			t.Errorf("%s printed %q, want nothing", name, out)
		}
	}
	if n := len(s.steerLog()); n != 0 {
		t.Errorf("%d steer lines, want 0", n)
	}
	if got := bdText(t, s.read("toolu_bd9", bdFile, 0, 0)); !strings.Contains(got, "has cross-file dependents at") {
		t.Errorf("a whole read of a file others depend on printed %q", got)
	}
}

// TestBlastDelta_RecordScopeV4KeepsNoName: at record scope v4 the note is the
// same and its line holds counts alone. Break: log the note's own form.
func TestBlastDelta_RecordScopeV4KeepsNoName(t *testing.T) {
	s := bdSession(t, store.RecordScopeV4)
	if got := bdText(t, s.read("toolu_bd1", bdFile, 5, 3)); !strings.Contains(got, bdSelectNote) {
		t.Fatalf("at v4 the read printed %q, want the same note", got)
	}
	lines := s.blastLines()
	if len(lines) != 1 || !strings.Contains(lines[0].ModelText, "the repository graph names 1 cross-file dependent sites and 1 associated test files") {
		t.Fatalf("lines %+v, want one of the record form", lines)
	}
	raw, err := os.ReadFile(s.steerPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"select_columns", "conversion", "_arrow", "frames"} {
		if strings.Contains(string(raw), name) {
			t.Errorf("the steer log holds %q:\n%s", name, raw)
		}
	}
}

// TestBlastDelta_NoIndexOfRecordsIsLoadedAtARead: where the header names a
// binary index that is not the one beside it, the read is told nothing rather
// than loading the records. Break: fall back to graph.LoadFile.
func TestBlastDelta_NoIndexOfRecordsIsLoadedAtARead(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	if err := os.Remove(filepath.Join(s.project, filepath.FromSlash(graph.RidxFile))); err != nil {
		t.Fatal(err)
	}
	if out := s.read("toolu_bd1", bdFile, 5, 3); out != "" {
		t.Errorf("with the binary index gone the read printed %q, want nothing", out)
	}
}

// TestBlastDelta_ASessionDirectiveIsSaidAtThePost: a command the person asked
// not to be run in this session is told of at the post as advice, never a
// block; a read, a search and an unrelated command are not. Break: drop
// directiveJoin, or run it for a call that changes nothing.
func TestBlastDelta_ASessionDirectiveIsSaidAtThePost(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	s.prompt("do not run rm.")
	said := func() (n int) {
		for _, l := range s.steerLog() {
			if l.Pattern == string(pattern.PlatformRule) && l.State == steer.LineStateDelivered {
				n++
			}
		}
		return n
	}
	s.read("toolu_bd1", "frames/leaf.py", 0, 0)
	s.call(true, "Grep", "toolu_bd2", map[string]any{"pattern": "lonely", "path": filepath.Join(s.project, "frames/leaf.py")})
	s.call(true, "Bash", "toolu_bd3", map[string]any{"command": "ls"})
	if n := said(); n != 0 {
		t.Fatalf("%d notes of the directive before a call against it, want 0", n)
	}
	out := s.call(true, "Bash", "toolu_bd4", map[string]any{"command": "rm -f notes.txt"})
	if said() != 1 || bdText(t, out) == "" {
		t.Errorf("a command against the directive printed %q, %d notes; want one", out, said())
	}
	if strings.Contains(out, `"decision"`) || strings.Contains(out, `"continue":false`) {
		t.Errorf("the note blocks: %q", out)
	}
}

// TestBlastDelta_ChangedLines: disjoint 1-based line ranges of the file as it
// now is that an edit changed, keeping distant hunks apart.
func TestBlastDelta_ChangedLines(t *testing.T) {
	for _, c := range []struct {
		was, now string
		want     []lineRange
	}{
		{"a\nb\nc\n", "a\nb\nc\n", nil},
		{"a\nb\nc\n", "a\nX\nc\n", []lineRange{{2, 2}}},
		{"a\nb\nc\n", "a\nX\nY\nc\n", []lineRange{{2, 3}}},
		{"a\nb\nc\n", "a\nc\n", []lineRange{{2, 2}}},
		{"a\na\n", "a\na\na\n", []lineRange{{3, 3}}},
		{"", "a\nb", []lineRange{{1, 2}}},
		{"a\nb", "a", []lineRange{{1, 1}}},
		{"L1\nL2\nL3\nL4\nL5\nL6\n", "L1\nX2\nL3\nL4\nX5\nL6\n", []lineRange{{2, 2}, {5, 5}}},
	} {
		got := changedRanges([]byte(c.was), []byte(c.now))
		if len(got) != len(c.want) {
			t.Fatalf("changedRanges(%q, %q) = %v, want %v", c.was, c.now, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("changedRanges(%q, %q)[%d] = %v, want %v", c.was, c.now, i, got[i], c.want[i])
			}
		}
	}
}

// TestBlastDelta_ShiftedGoFileUsesLiveASTSpansAndMultiHunkSkipsMiddle: after
// lines are inserted at the top of a Go file, Read and multi-hunk Write match
// the live Go AST spans rather than stale index line numbers or untouched
// middle functions.
func TestBlastDelta_ShiftedGoFileUsesLiveASTSpansAndMultiHunkSkipsMiddle(t *testing.T) {
	s := ubPostSession(t, store.RecordScopeV5)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.project = project
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	const goSvc = "package svc\n\nconst Limit = 10\n\nfunc First() int {\n\treturn Limit\n}\n\nfunc Middle() int {\n\treturn 2\n}\n\nfunc Last() int {\n\treturn 3\n}\n"
	const goUse = "package api\n\nimport \"example.test/m/svc\"\n\nfunc Run() int {\n\treturn svc.Limit + svc.First() + svc.Middle() + svc.Last()\n}\n"
	putFiles(t, project, map[string]string{
		"go.mod":     "module example.test/m\n\ngo 1.24\n",
		"svc/svc.go": goSvc,
		"api/api.go": goUse,
	})
	if err := graphIndex([]string{"--source", project}, io.Discard); err != nil {
		t.Fatal(err)
	}
	// Shift all declarations in svc/svc.go down by 8 comment lines without re-indexing.
	shifted := "// 1\n// 2\n// 3\n// 4\n// 5\n// 6\n// 7\n// 8\n" + goSvc
	putFiles(t, project, map[string]string{"svc/svc.go": shifted})
	// Lines 21..23 now hold Last() (and Limit moved from line 3 to line 11).
	got := bdText(t, s.read("toolu_go_read", "svc/svc.go", 21, 3))
	if !strings.Contains(got, "'Last'") || strings.Contains(got, "'Middle'") || strings.Contains(got, "'First'") || strings.Contains(got, "'Limit'") {
		t.Fatalf("windowed read of shifted Go Last() printed %q, want Last alone", got)
	}

	// Now perform a 2-hunk MultiEdit touching ONLY the top comment and Last() (already told!),
	// leaving Limit, First(), and Middle() untouched in between: none of them may fire!
	twoHunk := strings.Replace(strings.Replace(shifted, "// 1\n", "// 1 edited\n", 1), "return 3", "return 30", 1)
	putFiles(t, project, map[string]string{"svc/svc.go": twoHunk})
	out := s.call(true, "MultiEdit", "toolu_go_2hunk", map[string]any{
		"file_path": filepath.Join(project, "svc", "svc.go"),
		"edits": []map[string]any{
			{"old_string": "// 1\n", "new_string": "// 1 edited\n"},
			{"old_string": "return 3", "new_string": "return 30"},
		},
	})
	if out != "" {
		t.Errorf("2-hunk MultiEdit around untouched Middle()/First()/Limit printed %q, want nothing", out)
	}
}

// TestBlastDelta_DirectMethodCallerOutranksClassFallbackSites verifies that 4
// alphabetically earlier class references (a.py..d.py) never evict a method's
// direct uncertain/edited caller in z.py.
func TestBlastDelta_DirectMethodCallerOutranksClassFallbackSites(t *testing.T) {
	s := bdSession(t, store.RecordScopeV5)
	putFiles(t, s.project, map[string]string{
		"frames/a.py": "from frames.conversion import Frame\n",
		"frames/b.py": "from frames.conversion import Frame\n",
		"frames/c.py": "from frames.conversion import Frame\n",
		"frames/d.py": "from frames.conversion import Frame\n",
		"frames/z.py": "def run(f):\n    return f.narrow()\n",
	})
	if err := graphIndex([]string{s.project}, io.Discard); err != nil {
		t.Fatal(err)
	}
	gs, gh, err := graph.LoadFile(s.project)
	if err != nil {
		t.Fatal(err)
	}
	rev := graph.RevCommit(gh.Rev.Commit)
	// Add a direct MayCall from z.py into Frame.narrow so direct uncertain (z.py)
	// competes against 4 class references (a.py..d.py).
	gs.AssertEdge(graph.Edge{
		Src:   graph.SymID("py", "frames", "func", "frames.z.run"),
		Pred:  graph.MayCall,
		Dst:   graph.SymID("py", "frames", "method", "frames.conversion.Frame.narrow"),
		Attrs: map[string]string{"line": "2"},
		Rev:   rev,
	})
	if err := graph.SaveFile(s.project, gs, gh); err != nil {
		t.Fatal(err)
	}
	got := bdText(t, s.read("toolu_rank", bdFile, 19, 2))
	if !strings.Contains(got, "'frames/z.py:2'") {
		t.Fatalf("method blast note evicted direct z.py caller for class refs: %q", got)
	}
}
