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
// a failed Edit lands nothing and still drops its before-call file.
func TestLandedMutation_FileTools(t *testing.T) {
	f := newLMFix(t, store.RecordScopeV5, map[string]string{"a.go": "package a\n"})
	for _, c := range []struct{ id, tool, path, rel, want string }{
		{"toolu_new", "Write", filepath.Join(f.repo, "n.go"), "n.go", "create n.go"},
		{"toolu_dir", "Write", filepath.Join(f.repo, "x/y/n.go"), "x/y/n.go", "create x/y/n.go"},
		{"toolu_edit", "Edit", filepath.Join(f.repo, "a.go"), "a.go", "modify a.go"},
		{"toolu_rel", "Edit", "a.go", "a.go", "modify a.go"},
	} {
		in := map[string]any{"file_path": c.path, "content": "c", "old_string": "o", "new_string": "n"}
		f.pre(c.id, c.tool, in)
		if len(f.treeStates()) != 1 {
			t.Fatalf("%s: before-call files %v, want one", c.id, f.treeStates())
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
// tell, marked as below v5.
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
		if len(ms) != 1 || ms[0].RelPath != c.want || ms[0].Op != store.MutModify || ms[0].ScopeV5 || ms[0].ContentSHA256 != *hexSHA([]byte(body)) {
			t.Errorf("%s: %+v; want one modify of %s below v5", id, ms, c.want)
		}
	}
}

// TestLandedMutation_DeclSeqPastTheTail: a declaration further back than the
// tail declSeq reads first is still found, the last of two is taken, and an
// id no declaration names is 0.
func TestLandedMutation_DeclSeqPastTheTail(t *testing.T) {
	line := func(typ, id string, seq int, pad int) string {
		return `{"type":"` + typ + `","tool_use_id":"` + id + `","seq":` + strconv.Itoa(seq) + `,"pad":"` + strings.Repeat("p", pad) + "\"}\n"
	}
	f := newLMFix(t, store.RecordScopeV5, nil)
	if err := os.MkdirAll(f.st.RunDir(lmSess), 0o700); err != nil {
		t.Fatal(err)
	}
	body := line("declaration", "far", 1, 0) + line("declaration", "far", 2, 0) + line("execution", "far", 3, 0) +
		line("declaration", "other", 4, declTail) + line("declaration", "near", 5, 0)
	if err := os.WriteFile(filepath.Join(f.st.RunDir(lmSess), store.FileRecords), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int64{"far": 2, "near": 5, "other": 4, "none": 0, "": 0} {
		p := NewPost(f.st, ignNow)
		p.sessionID, p.toolUseID = lmSess, id
		if got := p.declSeq(); got != want {
			t.Errorf("declSeq(%q) = %d, want %d", id, got, want)
		}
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
