package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/treestate"
)

// lmSess is the session of every call here.
const lmSess = "sess-lm"

// lmFix is a git work tree and a store at a record scope. Its clock stands
// still (ignNow), so no walk's budget runs out on a slow host.
type lmFix struct {
	t    *testing.T
	st   *store.Store
	repo string
	// agent is set on each payload where it is not empty.
	agent map[string]any
}

func newLMFix(t *testing.T, scope string, files map[string]string) *lmFix {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	f := &lmFix{t: t, st: mustOpen(t), repo: ignRepo(t, files, nil)}
	if err := store.WriteRecordScopeMarker(f.st.Root(), scope); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *lmFix) payload(event, id, tool string, in map[string]any) *strings.Reader {
	f.t.Helper()
	p := map[string]any{"session_id": lmSess, "tool_use_id": id, "tool_name": tool, "hook_event_name": event, "cwd": f.repo, "tool_input": in}
	for k, v := range f.agent {
		p[k] = v
	}
	switch event {
	case "PostToolUse":
		p["tool_response"] = map[string]any{"stdout": ""}
	case FailureEvent:
		p["error"] = "Exit code 1"
	}
	b, err := json.Marshal(p)
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.NewReader(string(b))
}

func (f *lmFix) pre(id, tool string, in map[string]any) {
	f.t.Helper()
	h := New(f.st, ignNow)
	err := h.Capture(f.payload("PreToolUse", id, tool, in))
	h.Close(&Signals{}, err)
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *lmFix) post(event, id, tool string, in map[string]any) *Post {
	f.t.Helper()
	p := NewPost(f.st, ignNow)
	err := p.Capture(f.payload(event, id, tool, in))
	p.Close(&Signals{}, err)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

// bash is one Bash call of line, do its effect, and its post.
func (f *lmFix) bash(event, id, line string, do func()) *Post {
	f.t.Helper()
	in := map[string]any{"command": line}
	f.pre(id, "Bash", in)
	do()
	return f.post(event, id, "Bash", in)
}

func (f *lmFix) remove(rel string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.repo, rel)); err != nil {
		f.t.Fatal(err)
	}
}

// exec is the execution of call id as the store holds it.
func (f *lmFix) exec(id string) store.Execution {
	f.t.Helper()
	run, err := f.st.ReadRun(lmSess)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, x := range run.Executions {
		if x.ToolUseID == id {
			return x
		}
	}
	f.t.Fatalf("no execution of %s", id)
	return store.Execution{}
}

func (f *lmFix) treeStates() []string { return f.st.TreeStateNames(lmSess) }

// lmFactID is a mutation's fact id.
var lmFactID = regexp.MustCompile(`^fact:mut:[0-9a-f]{24}$`)

// agree checks that the execution of id on disk and the post's own list
// state the same mutations, want ("op rel", in path order), each of source,
// with the seqs of the call's declaration and execution and a digest of the
// bytes on disk; and that no before-call file is left. It returns both.
func (f *lmFix) agree(p *Post, id, source string, want ...string) (store.Execution, []events.LandedMutation) {
	f.t.Helper()
	x, ms := f.exec(id), p.LandedMutations()
	run, err := f.st.ReadRun(lmSess)
	if err != nil {
		f.t.Fatal(err)
	}
	var decl int64
	for _, d := range run.Declarations {
		if d.ToolUseID == id {
			decl = d.Seq
		}
	}
	var disk, mem []string
	for _, w := range x.Landed {
		disk = append(disk, w.Op+" "+w.Path)
	}
	for _, m := range ms {
		mem = append(mem, m.Op+" "+m.RelPath)
	}
	if !slices.Equal(disk, want) || !slices.Equal(mem, want) {
		f.t.Fatalf("%s: on disk %v, in memory %v; want %v", id, disk, mem, want)
	}
	if x.Seq == nil || decl == 0 {
		f.t.Fatalf("%s: execution seq %v, declaration seq %d", id, x.Seq, decl)
	}
	seen := map[events.FactID]bool{}
	for i, m := range ms {
		w := x.Landed[i]
		sum := ""
		if w.ContentSHA256 != nil {
			sum = *w.ContentSHA256
		}
		if m.Source != source || w.Source != source || m.ContentSHA256 != sum || string(m.FactID) != w.FactID {
			f.t.Errorf("%s: in memory %+v, on disk %+v", id, m, w)
		}
		if m.Op == store.MutDelete {
			if sum != "" {
				f.t.Errorf("%s: a deleted file has a digest", id)
			}
		} else if b, err := os.ReadFile(filepath.Join(f.repo, m.RelPath)); err != nil || sum != *hexSHA(b) {
			f.t.Errorf("%s: %s has digest %q, not its bytes' (%v)", id, m.RelPath, sum, err)
		}
		if !lmFactID.MatchString(w.FactID) || w.FactID == factPlaceholder || seen[m.FactID] {
			f.t.Errorf("%s: fact id %q", id, w.FactID)
		}
		seen[m.FactID] = true
		if m.DeclSeq != decl || m.LandedSeq != *x.Seq || m.SessionID != lmSess || m.ToolUseID != id || m.CWD != f.repo ||
			m.ProjectRoot != baseline.Key(f.repo) || !m.ScopeV5 {
			f.t.Errorf("%s: %+v; want declaration %d, execution %d", id, m, decl, *x.Seq)
		}
	}
	if left := f.treeStates(); len(left) != 0 {
		f.t.Errorf("%s: before-call files left: %v", id, left)
	}
	return x, ms
}

// lmCounts checks x's completeness and its delete count.
func lmCounts(t *testing.T, x store.Execution, complete bool, deleted int) {
	t.Helper()
	if x.LandedComplete == nil || *x.LandedComplete != complete || x.LandedDeleted == nil || *x.LandedDeleted != deleted {
		t.Errorf("complete %v, deleted %v; want %v and %d", x.LandedComplete, x.LandedDeleted, complete, deleted)
	}
}

// TestLandedMutation_FileTools: a Write of a new file creates it, in a folder
// it makes too, and an Edit modifies; a relative path is read from the cwd;
// a failed Edit lands nothing. A call that may make its file keeps a
// before-call file, an Edit of no old text among them, and any other Edit
// none.
func TestLandedMutation_FileTools(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n"})
	for _, c := range []struct {
		id, tool, path, rel, old, want string
		kept                           int
	}{
		{"toolu_new", "Write", filepath.Join(f.repo, "n.go"), "n.go", "", "create n.go", 1},
		{"toolu_dir", "Write", filepath.Join(f.repo, "x/y/n.go"), "x/y/n.go", "", "create x/y/n.go", 1},
		{"toolu_over", "Write", filepath.Join(f.repo, "n.go"), "n.go", "", "modify n.go", 1},
		{"toolu_edit", "Edit", filepath.Join(f.repo, "a.go"), "a.go", "o", "modify a.go", 0},
		{"toolu_rel", "Edit", "a.go", "a.go", "o", "modify a.go", 0},
		{"toolu_made", "Edit", filepath.Join(f.repo, "e.go"), "e.go", "", "create e.go", 1},
	} {
		in := map[string]any{"file_path": c.path, "content": "c", "old_string": c.old, "new_string": "n"}
		f.pre(c.id, c.tool, in)
		if len(f.treeStates()) != c.kept {
			t.Fatalf("%s: before-call files %v, want %d", c.id, f.treeStates(), c.kept)
		}
		ignWrite(t, f.repo, c.rel, "package landed // "+c.id+"\n")
		x, ms := f.agree(f.post("PostToolUse", c.id, c.tool, in), c.id, store.MutSourceTool, c.want)
		lmCounts(t, x, true, 0)
		if ms[0].Actor != (events.Actor{Kind: events.ActorMain}) || ms[0].ToolName != c.tool || !sameSHA(x.ContentSHA256, x.Landed[0].ContentSHA256) {
			t.Errorf("%s: %+v", c.id, ms[0])
		}
	}
	in := map[string]any{"file_path": filepath.Join(f.repo, "a.go"), "old_string": "none", "new_string": "n"}
	f.pre("toolu_fail", "Edit", in)
	p := f.post(FailureEvent, "toolu_fail", "Edit", in)
	if x := f.exec("toolu_fail"); x.Landed != nil || x.LandedComplete != nil || p.LandedMutations() != nil || len(f.treeStates()) != 0 {
		t.Errorf("a failed edit landed %v, left %v", x.Landed, f.treeStates())
	}
}

// TestLandedMutation_ASubagentIsItsActor: a call made in a subagent names it.
func TestLandedMutation_ASubagentIsItsActor(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n"})
	f.agent = map[string]any{"agent_id": "sub-1", "agent_type": "coder"}
	in := map[string]any{"file_path": filepath.Join(f.repo, "a.go"), "content": "c"}
	f.pre("toolu_1", "Write", in)
	ignWrite(t, f.repo, "a.go", "package changed\n")
	_, ms := f.agree(f.post("PostToolUse", "toolu_1", "Write", in), "toolu_1", store.MutSourceTool, "modify a.go")
	if want := (events.Actor{Kind: events.ActorSubagent, AgentID: "sub-1", AgentType: "coder"}); ms[0].Actor != want {
		t.Errorf("actor %+v, want %+v", ms[0].Actor, want)
	}
}

// TestLandedMutation_LexicalBash: the files a line names, created, modified
// and deleted, and a named file the call left as it was named in none; after
// a failure too, since what landed before the line failed landed. The line
// with an echo is compared by a walk and says the same of the files it names.
func TestLandedMutation_LexicalBash(t *testing.T) {
	for _, line := range []string{
		"cp a.go c.go && cp a.go b.go && rm d.go && touch same.go",
		"cp a.go c.go && echo changed > b.go && rm d.go && touch same.go",
	} {
		for _, event := range []string{"PostToolUse", FailureEvent} {
			f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n", "b.go": "package before\n", "d.go": "package d\n", "same.go": "x"})
			p := f.bash(event, "toolu_lex", line, func() {
				ignWrite(t, f.repo, "c.go", "package a\n")
				ignWrite(t, f.repo, "b.go", "changed\n")
				f.remove("d.go")
			})
			x, _ := f.agree(p, "toolu_lex", store.MutSourceLexical, "modify b.go", "create c.go", "delete d.go")
			lmCounts(t, x, true, 1)
		}
	}
}

// TestLandedMutation_ALinesOwnProgramLands: a line that is one writing
// program, which sets no may_write, lands what it names.
func TestLandedMutation_ALinesOwnProgramLands(t *testing.T) {
	for _, c := range []struct {
		line, want string
		deleted    int
		do         func(f *lmFix)
	}{
		{"rm d.go", "delete d.go", 1, func(f *lmFix) { f.remove("d.go") }},
		{"cp d.go n.go", "create n.go", 0, func(f *lmFix) { ignWrite(f.t, f.repo, "n.go", "package d\n") }},
		{"echo x > d.go", "modify d.go", 0, func(f *lmFix) { ignWrite(f.t, f.repo, "d.go", "x\n") }},
	} {
		f := newLMFix(t, store.RecordScopeV5, map[string]string{"d.go": "package d\n"})
		p := f.bash("PostToolUse", "toolu_own", c.line, func() { c.do(f) })
		x, _ := f.agree(p, "toolu_own", store.MutSourceLexical, c.want)
		lmCounts(t, x, true, c.deleted)
	}
}

// TestLandedMutation_OtherLinesAreNotWalked: a line that writes nothing keeps
// no before-call file, and a call in the background lands nothing.
func TestLandedMutation_OtherLinesAreNotWalked(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n"})
	for _, line := range []string{"ls", "cat a.go", "git status"} {
		f.pre("toolu_"+line, "Bash", map[string]any{"command": line})
		if left := f.treeStates(); len(left) != 0 {
			t.Errorf("%q kept %v", line, left)
		}
	}
	in := map[string]any{"command": "./script.sh", "run_in_background": true}
	f.pre("toolu_bg", "Bash", in)
	ignWrite(t, f.repo, "a.go", "package changed\n")
	p := f.post("PostToolUse", "toolu_bg", "Bash", in)
	if x := f.exec("toolu_bg"); x.Landed != nil || x.LandedComplete != nil || p.LandedMutations() != nil || len(f.treeStates()) != 0 {
		t.Errorf("a background call landed %v, left %v", x.Landed, f.treeStates())
	}
}

// TestLandedMutation_TreeDiff: a line that writes files it does not name has
// them named by the walk, but for one git ignores; a delete has no name and
// is counted.
func TestLandedMutation_TreeDiff(t *testing.T) {
	for i, line := range []string{`python3 -c 'open("a.go", "w").write("package changed")'`, "./script.sh"} {
		for _, event := range []string{"PostToolUse", FailureEvent} {
			f := newLMFix(t, store.RecordScopeV5, map[string]string{".gitignore": "ignored.*\n", "a.go": "package a\n",
				"gone.go": "package g\n", "still.go": "package s\n", "script.sh": "#!/bin/sh\n"})
			id := "toolu_" + strconv.Itoa(i)
			p := f.bash(event, id, line, func() {
				ignWrite(t, f.repo, "a.go", "package changed\n")
				ignWrite(t, f.repo, "sub/n.go", "package n\n")
				ignWrite(t, f.repo, "ignored.tmp", "t")
				ignWrite(t, f.repo, "ignored.go", "package i\n")
				f.remove("gone.go")
			})
			x, _ := f.agree(p, id, store.MutSourceTreeDiff, "modify a.go", "create sub/n.go")
			lmCounts(t, x, true, 1)
		}
	}
}

// TestLandedMutation_TreeDiffOverTheCap: more changed files than a record
// holds are cut, and the list says it is not whole; a launch that changed
// nothing lands nothing.
func TestLandedMutation_TreeDiffOverTheCap(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"script.sh": "#!/bin/sh\n"})
	p := f.bash("PostToolUse", "toolu_none", "./script.sh", func() {})
	if x := f.exec("toolu_none"); x.Landed != nil || x.LandedComplete != nil || p.LandedMutations() != nil || len(f.treeStates()) != 0 {
		t.Errorf("a call that changed nothing landed %v, left %v", x.Landed, f.treeStates())
	}
	p = f.bash("PostToolUse", "toolu_many", "./script.sh", func() {
		for i := range store.MaxLandedWrites + 1 {
			ignWrite(t, f.repo, "n"+strconv.Itoa(i)+".go", "package n\n")
		}
	})
	x := f.exec("toolu_many")
	if len(x.Landed) != store.MaxLandedWrites || len(p.LandedMutations()) != store.MaxLandedWrites {
		t.Fatalf("%d on disk, %d in memory; want %d", len(x.Landed), len(p.LandedMutations()), store.MaxLandedWrites)
	}
	lmCounts(t, x, false, 0)
}

// TestLandedMutation_ARunThatAlsoWritesKeepsItsCallState: a gate run whose
// line also launches a script keeps rows in its digest's place, and both the
// call_state and the landed files are read from them: moved where a deciding
// file changed, same where only one git ignores did.
func TestLandedMutation_ARunThatAlsoWritesKeepsItsCallState(t *testing.T) {
	for _, c := range []struct {
		name, touch, want string
		landed            []string
	}{
		{"moved", "a.py", store.CallStateMoved, []string{"modify a.py"}},
		{"same", "ignored.py", store.CallStateSame, nil},
	} {
		f := newLMFix(t, store.RecordScopeV5, map[string]string{".gitignore": "ignored.*\n", "a.py": "x = 1\n",
			"ignored.py": "x = 1\n", "fix.sh": "#!/bin/sh\n"})
		p := f.bash("PostToolUse", "toolu_run", "./fix.sh; pytest", func() { ignWrite(t, f.repo, c.touch, "x = 1000\n") })
		x := f.exec("toolu_run")
		if x.RunnerDigest == nil || x.TreeState == nil || x.CallState == nil || *x.CallState != c.want {
			t.Fatalf("%s: runner %v, tree_state %v, call_state %v; want %s", c.name, x.RunnerDigest, x.TreeState, x.CallState, c.want)
		}
		var got []string
		for _, m := range p.LandedMutations() {
			got = append(got, m.Op+" "+m.RelPath)
		}
		if !slices.Equal(got, c.landed) {
			t.Errorf("%s: landed %v, want %v", c.name, got, c.landed)
		}
		if left := f.treeStates(); !slices.Equal(left, []string{treestate.FileName(f.st.Key(), treestate.RoleRun, "toolu_run")}) {
			t.Errorf("%s: tree states %v, want the run's table alone", c.name, left)
		}
	}
}

// TestLandedMutation_CallStateReadsRows is callState over a row table: the
// word a digest gives, with nil where equal rows skipped a folder at either
// walk and for another root's.
func TestLandedMutation_CallStateReadsRows(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, nil)
	f.pre("toolu_dir", "Read", map[string]any{"file_path": "a"}) // makes the run's folder
	key := f.st.Key()
	root := treestate.RootKey(key, "/work/app")
	h := treestate.Header{Root: root}
	listed := treestate.Walked{Table: treestate.Table{{Key: treestate.Key{1}, Size: 6, Mod: 1}}}
	moved := treestate.Walked{Table: treestate.Table{{Key: treestate.Key{1}, Size: 7, Mod: 1}}}
	skipping := treestate.Walked{Table: listed.Table, Skipped: []treestate.Key{{2}}}
	for _, c := range []struct {
		name  string
		file  []byte
		after treestate.Walked
		want  string
	}{
		{"equal", treestate.EncodePreRows(root, listed), listed, store.CallStateSame},
		{"moved", treestate.EncodePreRows(root, listed), moved, store.CallStateMoved},
		{"skipped before", treestate.EncodePreRows(root, skipping), listed, ""},
		{"skipped after", treestate.EncodePreRows(root, listed), skipping, ""},
		{"another root", treestate.EncodePreRows(treestate.RootKey(key, "/other"), listed), listed, ""},
	} {
		pre := treestate.FileName(key, treestate.RolePre, c.name)
		if err := f.st.WriteTreeState(lmSess, pre, c.file); err != nil {
			t.Fatal(err)
		}
		got := ""
		if w := callState(f.st, lmSess, pre, h, c.after); w != nil {
			got = *w
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestLandedMutation_RemovePreTables: the Stop's sweep removes a before-call
// file of either form and keeps a gate run's table.
func TestLandedMutation_RemovePreTables(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n"})
	f.pre("toolu_rows", "Write", map[string]any{"file_path": filepath.Join(f.repo, "a.go"), "content": "c"})
	f.pre("toolu_digest", "Bash", map[string]any{"command": "go test ./..."})
	key := f.st.Key()
	run := treestate.FileName(key, treestate.RoleRun, "toolu_run")
	if err := f.st.WriteTreeState(lmSess, run, treestate.Walked{}.Encode(treestate.Header{})); err != nil {
		t.Fatal(err)
	}
	if n := len(f.treeStates()); n != 3 {
		t.Fatalf("%d tree states before the sweep, want 3", n)
	}
	RemovePreTables(f.st, lmSess)
	if left := f.treeStates(); !slices.Equal(left, []string{run}) {
		t.Errorf("left %v, want the run's table alone", left)
	}
}

// TestLandedMutation_BelowV5KeepsNothing: at record scope v4 no call writes a
// tree-state file, before or after, and no execution holds a landed key
// (Ruling 5); the post still hands its own invocation the mutations it can
// tell, marked as below v5 and with no digest of their content, which is
// read at v5 only.
func TestLandedMutation_BelowV5KeepsNothing(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV4, map[string]string{"a.go": "package a\n", "script.sh": "#!/bin/sh\n"})
	path := filepath.Join(f.repo, "a.go")
	for i, c := range []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"Write", map[string]any{"file_path": path, "content": "c"}, "a.go"},
		{"Edit", map[string]any{"file_path": path, "old_string": "o", "new_string": "n"}, "a.go"},
		{"Bash", map[string]any{"command": "touch a.go"}, "a.go"},
		{"Bash", map[string]any{"command": "./script.sh"}, ""},
		{"Bash", map[string]any{"command": "go test ./..."}, ""},
	} {
		id := "toolu_" + strconv.Itoa(i)
		f.pre(id, c.tool, c.in)
		if left := f.treeStates(); len(left) != 0 {
			t.Errorf("%s: PreToolUse wrote %v", id, left)
		}
		body := "package v" + strconv.Itoa(i) + "\n"
		ignWrite(t, f.repo, "a.go", body)
		p := f.post("PostToolUse", id, c.tool, c.in)
		if left := f.treeStates(); len(left) != 0 {
			t.Errorf("%s: the post wrote %v", id, left)
		}
		if x := f.exec(id); x.Landed != nil || x.LandedComplete != nil || x.LandedDeleted != nil {
			t.Errorf("%s: landed %v, complete %v, deleted %v; want null", id, x.Landed, x.LandedComplete, x.LandedDeleted)
		}
		ms := p.LandedMutations()
		if c.want == "" {
			if ms != nil {
				t.Errorf("%s: %+v, want none", id, ms)
			}
			continue
		}
		if len(ms) != 1 || ms[0].RelPath != c.want || ms[0].Op != store.MutModify || ms[0].ScopeV5 || ms[0].ContentSHA256 != "" {
			t.Errorf("%s: %+v; want one modify of %s below v5", id, ms, c.want)
		}
	}
}

// TestLandedMutation_DeclSeqPastTheTail: a declaration further back than the
// window declSeq reads first is still found, past a line longer than many
// windows and in one, the last of two is taken, and an id no declaration
// names is 0; and wherever a window's edge falls in the lines, each is read
// whole and once.
func TestLandedMutation_DeclSeqPastTheTail(t *testing.T) {
	line := func(typ, id string, seq int, pad int) string {
		return `{"type":"` + typ + `","tool_use_id":"` + id + `","seq":` + strconv.Itoa(seq) + `,"pad":"` + strings.Repeat("p", pad) + "\"}\n"
	}
	f := newLMFix(t, store.RecordScopeV5, nil)
	if err := os.MkdirAll(f.st.RunDir(lmSess), 0o700); err != nil {
		t.Fatal(err)
	}
	check := func(name, body string, want map[string]int64) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.st.RunDir(lmSess), store.FileRecords), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		for id, seq := range want {
			p := NewPost(f.st, ignNow)
			p.sessionID, p.toolUseID = lmSess, id
			if got := p.declSeq(); got != seq {
				t.Errorf("%s: declSeq(%q) = %d, want %d", name, id, got, seq)
			}
		}
	}
	early := line("declaration", "far", 1, 0) + line("declaration", "far", 2, 0) + line("execution", "far", 3, 0)
	check("a long line", early+line("declaration", "other", 4, 256<<10)+line("declaration", "near", 5, 0),
		map[string]int64{"far": 2, "near": 5, "other": 4, "none": 0, "": 0})
	base := len(line("execution", "pad", 9, 0))
	for d := -3; d <= 3; d++ {
		check("a line of the window's length and "+strconv.Itoa(d), early+line("execution", "pad", 9, declWindow-base+d),
			map[string]int64{"far": 2, "pad": 0})
		check("a last line with no newline", early+strings.TrimSuffix(line("declaration", "pad", 9, declWindow-base+d), "\n"),
			map[string]int64{"far": 2, "pad": 9})
	}
	for pad := declWindow - 2*base - len(early); pad < declWindow; pad += 7 {
		check("an edge at "+strconv.Itoa(pad), early+line("execution", "pad", 9, pad), map[string]int64{"far": 2})
	}
}

// TestResolvedCWD_IsResolve: the cwd reads as baseline.Resolve reads it, with
// a link at its end or on the way, spelled with a dot or a closing slash, a
// file, not on disk, relative, the root and empty.
func TestResolvedCWD_IsResolve(t *testing.T) {
	dir := baseline.Resolve(t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "a/b"), 0o700); err != nil {
		t.Fatal(err)
	}
	ignWrite(t, dir, "f", "x")
	if err := os.Symlink(filepath.Join(dir, "a"), filepath.Join(dir, "l")); err != nil {
		t.Skip(err)
	}
	for _, cwd := range []string{dir, dir + "/a/b", dir + "/l", dir + "/l/b", dir + "/a/b/", dir + "/a/./b", dir + "/a/../l/b",
		dir + "/f", dir + "/f/x", dir + "/none", dir + "/l/none", "a/b", ".", "/", ""} {
		if got, want := resolvedCWD(cwd), baseline.Resolve(cwd); got != want {
			t.Errorf("%q: %q, want %q", cwd, got, want)
		}
	}
}

// lmWrites is x's landed list, "op path source" each.
func lmWrites(x store.Execution) []string {
	var ws []string
	for _, w := range x.Landed {
		ws = append(ws, w.Op+" "+w.Path+" "+w.Source)
	}
	return ws
}

// lands checks what the execution of id landed, "op path source" each, and
// that no before-call file is left.
func (f *lmFix) lands(id string, want ...string) store.Execution {
	f.t.Helper()
	x := f.exec(id)
	if got := lmWrites(x); !slices.Equal(got, want) {
		f.t.Errorf("%s landed %v, want %v", id, got, want)
	}
	if slices.Contains(f.treeStates(), treestate.FileName(f.st.Key(), treestate.RolePre, id)) {
		f.t.Errorf("%s left its before-call file", id)
	}
	return x
}

// TestLandedMutation_AnIgnoredDeleteIsNoChange: a gate run's line that
// removes a file git ignores, by name or by a script, moved nothing and
// landed nothing, its delete count among them.
func TestLandedMutation_AnIgnoredDeleteIsNoChange(t *testing.T) {
	for _, name := range []string{"coverage.json", "gen.py"} {
		for i, line := range []string{"rm -f " + name + " && pytest", "./clean.sh && pytest"} {
			f := newLMFix(t, store.RecordScopeV5, map[string]string{".gitignore": name + "\n", name: "{}\n", "a.py": "x = 1\n", "clean.sh": "#!/bin/sh\n"})
			id := "toolu_" + strconv.Itoa(i)
			f.bash("PostToolUse", id, line, func() { f.remove(name) })
			x := f.lands(id)
			if x.CallState == nil || *x.CallState != store.CallStateSame {
				t.Errorf("%q: call_state %v, want same", line, x.CallState)
			}
			if x.LandedDeleted != nil || x.LandedComplete != nil {
				t.Errorf("%q: complete %v, deleted %v; want null", line, x.LandedComplete, x.LandedDeleted)
			}
		}
	}
}

// TestLandedMutation_AGateRunsLineThatNamesFiles: a fixer's line that is a
// gate run is judged by its files: one that changed nothing landed nothing,
// one that failed part way landed what it changed; and a copy before a run
// lands the copy and moves the run's state.
func TestLandedMutation_AGateRunsLineThatNamesFiles(t *testing.T) {
	const fix = "ruff check --fix a.py"
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.py": "import os\n", "a.go": "package a\n"})
	f.bash("PostToolUse", "toolu_noop", fix, func() {})
	if x := f.lands("toolu_noop"); x.RunnerDigest == nil || x.LandedComplete != nil {
		t.Errorf("runner %v, complete %v; want a gate run and null", x.RunnerDigest, x.LandedComplete)
	}
	f.bash(FailureEvent, "toolu_part", fix, func() { ignWrite(t, f.repo, "a.py", "fixed in part\n") })
	lmCounts(t, f.lands("toolu_part", "modify a.py lexical"), true, 0)
	f.bash("PostToolUse", "toolu_cp", "cp a.go b.go && go test ./...", func() { ignWrite(t, f.repo, "b.go", "package a\n") })
	x := f.lands("toolu_cp", "create b.go lexical")
	if x.CallState == nil || *x.CallState != store.CallStateMoved {
		t.Errorf("call_state %v, want moved", x.CallState)
	}
}

// TestLandedMutation_MovesAndFolders: a moved file is deleted and created by
// name; what was in a folder a line moves or removes is counted, and the list
// is not whole.
func TestLandedMutation_MovesAndFolders(t *testing.T) {
	files := map[string]string{"a.go": "package a\n", "pkg/sub.go": "package pkg\n", "docs/x.md": "x\n", "in/m.go": "package in\n", "README.md": "r\n"}
	move := func(from, to string) func(f *lmFix) {
		return func(f *lmFix) {
			if err := os.Rename(filepath.Join(f.repo, from), filepath.Join(f.repo, to)); err != nil {
				f.t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		line    string
		do      func(f *lmFix)
		whole   bool
		deleted int
		want    []string
	}{
		{"mv a.go b.go", move("a.go", "b.go"), true, 1, []string{"delete a.go lexical", "create b.go lexical"}},
		{"mv -f -- a.go b.go", move("a.go", "b.go"), true, 1, []string{"delete a.go lexical", "create b.go lexical"}},
		{"cd in && mv m.go n.go", move("in/m.go", "in/n.go"), true, 1, []string{"delete in/m.go lexical", "create in/n.go lexical"}},
		{"mv -t docs README.md", move("README.md", "docs/README.md"), true, 1, []string{"delete README.md lexical", "create docs/README.md lexical"}},
		{"mv README.md docs", move("README.md", "docs/README.md"), true, 1, []string{"delete README.md lexical", "create docs/README.md lexical"}},
		{"mv pkg moved", move("pkg", "moved"), false, 1, []string{"create moved/sub.go tree_diff"}},
		{"rm -rf pkg && touch a.go n.go", func(f *lmFix) {
			f.remove("pkg/sub.go")
			f.remove("pkg")
			ignWrite(f.t, f.repo, "a.go", "package changed\n")
			ignWrite(f.t, f.repo, "n.go", "package n\n")
		}, false, 1, []string{"modify a.go lexical", "create n.go lexical"}},
		{"rm --recursive docs", func(f *lmFix) { f.remove("docs/x.md"); f.remove("docs") }, false, 0, nil},
	} {
		f := newLMFix(t, store.RecordScopeV5, files)
		f.bash("PostToolUse", "toolu_mv", c.line, func() { c.do(f) })
		t.Log(c.line)
		lmCounts(t, f.lands("toolu_mv", c.want...), c.whole, c.deleted)
	}
}

// lmSteps is a clock a minute on after its first n readings: every budget
// begun by then is over.
func lmSteps(n int) (now func() time.Time, read *int) {
	read = new(int)
	return func() time.Time {
		if *read++; *read > n {
			return ignNow().Add(time.Minute)
		}
		return ignNow()
	}, read
}

// TestLandedMutation_ANamedFileTheWalkDoesNotList: a file the line names
// lands whatever the walk lists, a document and a CI file, and where the
// walk before the call or after it did not end, when the list says it is not
// whole.
func TestLandedMutation_ANamedFileTheWalkDoesNotList(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"z.go": "package z\n"})
	for i, name := range []string{"README.md", ".github/workflows/ci.yml"} {
		if TreeFilter().Listed(name) {
			t.Fatalf("the walk lists %s, so it is no case here", name)
		}
		for j, op := range []string{"create", "modify"} {
			id := "toolu_" + strconv.Itoa(i) + strconv.Itoa(j)
			f.bash("PostToolUse", id, "echo hi > "+name, func() { ignWrite(t, f.repo, name, strings.Repeat("hi\n", j+1)) })
			lmCounts(t, f.lands(id, op+" "+name+" lexical"), true, 0)
		}
	}
	in := map[string]any{"command": "echo hi > a.go"}
	for _, half := range []string{"pre", "post"} {
		f := newLMFix(t, store.RecordScopeV5, map[string]string{"z.go": "package z\n"})
		preClock, postClock := ignNow, ignNow
		if late := lateAfterFirst(); half == "pre" {
			preClock = late
		} else {
			postClock = late
		}
		h := New(f.st, preClock)
		h.Close(&Signals{}, h.Capture(f.payload("PreToolUse", "toolu_late", "Bash", in)))
		ignWrite(t, f.repo, "a.go", "hi\n")
		p := NewPost(f.st, postClock)
		p.Close(&Signals{}, p.Capture(f.payload("PostToolUse", "toolu_late", "Bash", in)))
		lmCounts(t, f.lands("toolu_late", "create a.go lexical"), false, 0)
	}
}

// lateAfterFirst is a clock a second later at each reading, so no walk ends
// within its budget.
func lateAfterFirst() func() time.Time {
	at := ignNow()
	return func() time.Time { at = at.Add(time.Second); return at }
}

// TestLandedMutation_AFileOfNoProject: a file tool's file outside the cwd and
// under no .git lands nothing, as its declaration names no project; one in
// another repository lands under that repository's root, in a nested one
// under its own.
func TestLandedMutation_AFileOfNoProject(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n", "nested/.git/HEAD": "ref: refs/heads/main\n", "nested/n.go": "package n\n"})
	outside, repoB := t.TempDir(), ignRepo(t, map[string]string{"main.go": "package main\n"}, nil)
	ignWrite(t, outside, "main.go", "package main\n")
	for i, c := range []struct{ tool, path, root, rel string }{
		{"Edit", filepath.Join(outside, "main.go"), "", ""},
		{"Write", filepath.Join(outside, "new/main.go"), "", ""},
		{"Edit", filepath.Join(repoB, "main.go"), baseline.Key(repoB), "main.go"},
		{"Write", filepath.Join(repoB, "sub/main.go"), baseline.Key(repoB), "sub/main.go"},
		{"Edit", filepath.Join(f.repo, "nested/n.go"), filepath.Join(baseline.Key(f.repo), "nested"), "n.go"},
		{"Edit", filepath.Join(baseline.Resolve(f.repo), "a.go"), baseline.Key(f.repo), "a.go"},
	} {
		id := "toolu_" + strconv.Itoa(i)
		in := map[string]any{"file_path": c.path, "content": "c", "old_string": "o", "new_string": "n"}
		f.pre(id, c.tool, in)
		ignWrite(t, filepath.Dir(c.path), filepath.Base(c.path), "package changed // "+id+"\n")
		ms := f.post("PostToolUse", id, c.tool, in).LandedMutations()
		run, err := f.st.ReadRun(lmSess)
		if err != nil {
			t.Fatal(err)
		}
		project := ""
		if p := run.Declarations[len(run.Declarations)-1].Project; p != nil {
			project = *p
		}
		if project != c.root {
			t.Errorf("%s: declared in %q, want %q", c.path, project, c.root)
		}
		if c.root == "" {
			if x := f.lands(id); x.LandedComplete != nil || ms != nil {
				t.Errorf("%s: landed %+v", c.path, ms)
			}
			continue
		}
		if len(ms) != 1 || ms[0].ProjectRoot != c.root || ms[0].RelPath != c.rel {
			t.Errorf("%s: landed %+v, want %s under %s", c.path, ms, c.rel, c.root)
		}
	}
}

// TestLandedMutation_GitsRulesNotRead: where git's rules could not be asked,
// for an ignore file that is a link or for time, no change of the walk's is
// landed as git's, the files the line names are, and the list is not whole.
func TestLandedMutation_GitsRulesNotRead(t *testing.T) {
	files := map[string]string{"rules": "ignored.*\n", "a.go": "package a\n", "script.sh": "#!/bin/sh\n"}
	const line = `python3 -c 'open("a.go", "w")' && echo x > n.go`
	do := func(f *lmFix) {
		ignWrite(t, f.repo, "a.go", "package changed\n")
		ignWrite(t, f.repo, "ignored.go", "package i\n")
		ignWrite(t, f.repo, "n.go", "x\n")
	}
	f := newLMFix(t, store.RecordScopeV5, files)
	ignLink(t, "rules", filepath.Join(f.repo, ".gitignore"))
	f.bash("PostToolUse", "toolu_link", line, func() { do(f) })
	lmCounts(t, f.lands("toolu_link", "create n.go lexical"), false, 0)

	// The clock runs out after each of its readings in turn: a list that says
	// it is whole is, and no other names the ignored file.
	files[".gitignore"] = files["rules"]
	in := map[string]any{"command": line}
	refused := 0
	for n := 0; ; n++ {
		f := newLMFix(t, store.RecordScopeV5, files)
		f.pre("toolu_late", "Bash", in)
		do(f)
		now, read := lmSteps(n)
		p := NewPost(f.st, now)
		p.Close(&Signals{}, p.Capture(f.payload("PostToolUse", "toolu_late", "Bash", in)))
		x := f.exec("toolu_late")
		switch got := lmWrites(x); {
		case x.LandedComplete == nil:
			t.Fatalf("after %d readings: nothing landed", n)
		case *x.LandedComplete:
			if !slices.Equal(got, []string{"modify a.go tree_diff", "create n.go lexical"}) {
				t.Errorf("after %d readings: a whole list of %v", n, got)
			}
		default:
			refused++
			if !slices.Equal(got, []string{"create n.go lexical"}) {
				t.Errorf("after %d readings: %v, want the named file alone", n, got)
			}
		}
		if *read <= n {
			break
		}
	}
	if refused == 0 {
		t.Error("no reading of the clock refused the decision")
	}
	cs := []landedChange{{"a.go", store.MutModify, store.MutSourceTreeDiff}, {"n.go", store.MutCreate, store.MutSourceLexical}}
	now, _ := lmSteps(1)
	if kept, asked := withoutIgnored(f.repo, cs, now); asked || !slices.Equal(kept, cs[1:]) {
		t.Errorf("past the deadline: %v, asked %v", kept, asked)
	}
}

// TestLandedMutation_BashWritesOverlays: each file a Bash line landed that a
// reader claims has a landed group at the execution's seq, at most
// maxMutationOverlays of them; the first is the call's landed overlay; a
// file no reader claims takes none of the turns; and a failure event writes
// none.
func TestLandedMutation_BashWritesOverlays(t *testing.T) {
	f := newOvFix(t, "1\n")
	var words []string
	for i := range maxMutationOverlays + 1 {
		words = append(words, "echo x > pkg/g"+strconv.Itoa(i)+".go")
	}
	in := map[string]any{"command": "echo x > a.txt && " + strings.Join(words, " && ")}
	land := func(event, id string) *Post {
		f.pre(id, "Bash", in)
		ignWrite(t, f.repo, "a.txt", id)
		for i := range words {
			ignWrite(t, f.repo, "pkg/g"+strconv.Itoa(i)+".go", "package pkg\n\n// "+id+"\nfunc G"+strconv.Itoa(i)+"() {}\n")
		}
		p := NewPost(f.st, ignNow)
		p.Close(&Signals{}, p.Capture(strings.NewReader(f.payload(event, id, "Bash", in))))
		if n := len(p.LandedMutations()); n != len(words)+1 {
			t.Fatalf("%s: %d mutations, want %d", id, n, len(words)+1)
		}
		return p
	}
	if p := land(FailureEvent, "toolu_f"); p.landedKept {
		t.Error("a failure event kept an overlay")
	}
	if groups, _, _ := f.read(); len(groups) != 0 {
		t.Fatalf("a failure event wrote %d groups", len(groups))
	}
	p := land("PostToolUse", "toolu_b")
	groups, _, _ := f.read()
	if len(groups) != maxMutationOverlays {
		t.Fatalf("%d groups, want %d", len(groups), maxMutationOverlays)
	}
	for i, g := range groups {
		if g.Kind != graph.OverlayLanded || g.Seq != f.execSeqs()["toolu_b"] || g.File != graph.FileID("pkg/g"+strconv.Itoa(i)+".go") {
			t.Errorf("group %d: %s of %s at %d", i, g.Kind, g.File, g.Seq)
		}
	}
	e, ok := p.LandedOverlay()
	u, uok := p.LandedGoEdit()
	if !ok || !uok || e.Rel != "pkg/g0.go" || u.Rel != e.Rel || e.Root != f.repo || e.Group.File != groups[0].File {
		t.Errorf("landed overlay %v %+v, landed edit %v %s", ok, e.Rel, uok, u.Rel)
	}
}
