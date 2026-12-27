package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/install"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/store"
)

// noteRig is an install whose session edits files of a project that other
// sessions, recorded in the same store, have written.
type noteRig struct {
	*planSession
	peers *lanesRig
	calls int
}

func newNoteRig(t *testing.T, scope string) *noteRig {
	t.Helper()
	s := newPlanSession(t, scope)
	t.Setenv("AI_AGENT", "claude-code_2-1-354_harness")
	// An unrelated spec rule would not speak on these files; none at all
	// keeps the note's slot to this card.
	if err := os.Remove(filepath.Join(s.project, ".claude", "rashomon", "spec.json")); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	return &noteRig{planSession: s, peers: &lanesRig{t: t, st: st, repo: s.project}}
}

// peer is another session recorded in the project, its records ago old.
func (r *noteRig) peer(id string, ago time.Duration) rigSession {
	return r.peers.session(id, r.project, ago)
}

func (r *noteRig) at(rel string) string {
	return filepath.Join(r.project, filepath.FromSlash(rel))
}

// stamp is when id's records were last written, the time its run is ordered by.
func (r *noteRig) stamp(id string, ago time.Duration) {
	r.t.Helper()
	at := time.Now().Add(-ago)
	if err := os.Chtimes(filepath.Join(r.peers.st.RunDir(id), store.FileRecords), at, at); err != nil {
		r.t.Fatal(err)
	}
}

// noteCall is one call of the rig's own session.
type noteCall struct {
	prompt, tool, agent string
	input               map[string]any
	failed              bool
}

// run declares and ends the call, and returns what its post printed.
func (r *noteRig) run(c noteCall) prNote {
	r.t.Helper()
	r.calls++
	in, _ := json.Marshal(c.input)
	var n prNote
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		if c.failed && event == "PostToolUse" {
			event = hook.FailureEvent
		}
		head := newBenchHead(event)
		head.CWD = r.project
		p := struct {
			benchToolPayload
			Agent string `json:"agent_id,omitempty"`
			Error string `json:"error,omitempty"`
		}{benchToolPayload: benchToolPayload{benchHead: head, PromptID: c.prompt, ToolName: c.tool, ToolInput: in,
			ToolUseID: fmt.Sprintf("note-%d", r.calls)}, Agent: c.agent}
		entry := cmdPost
		switch event {
		case "PreToolUse":
			entry = cmdHook
		case "PostToolUse":
			p.ToolResponse = json.RawMessage(`{"stdout":"","stderr":"","interrupted":false,"isImage":false}`)
		default:
			p.Error = "Exit code 1\nno"
		}
		var out, errOut bytes.Buffer
		if code := entry([]string{install.Marker, r.id}, bytes.NewReader(benchJSON(r.t, p)), &out, &errOut); code != exitOK || errOut.Len() != 0 {
			r.t.Fatalf("%s %s exited %d, stderr %q", event, c.tool, code, errOut.String())
		}
		if out.Len() > 0 && event != "PreToolUse" {
			if err := json.Unmarshal(out.Bytes(), &n); err != nil {
				r.t.Fatalf("%s printed %q: %v", event, out.String(), err)
			}
		}
	}
	return n
}

// edit is a landed Edit of rel in prompt, and what the agent was told at it.
func (r *noteRig) edit(prompt, rel string) string {
	r.t.Helper()
	return r.run(noteCall{prompt: prompt, tool: "Edit",
		input: map[string]any{"file_path": r.at(rel), "old_string": "a", "new_string": "b"}}).Specific.Context
}

func laneNote(path, ago, where string) string {
	return "rashomon record: another session in this repository wrote '" + path + "' " + ago + ", in " +
		where + "; this session has now written it too."
}

// TestLAN2a_TheEditOfAFileAnotherSessionWroteIsTold: the note, in its words,
// to the agent and mirrored to the person, for a write in the same checkout,
// in another worktree, and by a shell line that names what it wrote; and the
// steer line holds the file, the minutes and the place.
func TestLAN2a_TheEditOfAFileAnotherSessionWroteIsTold(t *testing.T) {
	t.Run("same checkout", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.peer("peer-raw-id", 4*time.Minute).edit(r.at("internal/x.go"))
		n := r.run(noteCall{prompt: "p1", tool: "Write", input: map[string]any{"file_path": r.at("internal/x.go"), "content": "x"}})
		want := laneNote("internal/x.go", "4 minutes ago", "the same checkout")
		if n.Specific.Context != want || !strings.Contains(n.System, want) || n.Specific.Event != "PostToolUse" {
			t.Errorf("told %q, the person %q; want %q", n.Specific.Context, n.System, want)
		}
		lines, _, err := r.peers.st.ReadSteer(benchSessionID)
		if err != nil || len(lines) != 1 {
			t.Fatalf("%d steer lines, %v", len(lines), err)
		}
		wantIn(t, string(lines[0]), `"pattern":"agent-interference"`, `"state":"delivered"`, `"level":"nudge"`,
			`"minutes":4`, `"path":"internal/x.go"`, `"where":"the same checkout"`)
		// The other session is in the key, as a keyed digest only.
		wantNot(t, string(lines[0]), "peer-raw-id")
	})
	t.Run("another worktree", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		wt := r.peers.worktree("side", "side")
		r.peers.session("peer", wt, 2*time.Minute).edit(filepath.Join(wt, "x.go"))
		if got, want := r.edit("p1", "x.go"), laneNote("x.go", "2 minutes ago", "another worktree"); got != want {
			t.Errorf("told %q, want %q", got, want)
		}
	})
	t.Run("the same checkout over a later write elsewhere", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		wt := r.peers.worktree("side", "side")
		peer := r.peer("peer", 9*time.Minute)
		peer.edit(r.at("x.go"))
		peer.age = time.Minute
		peer.edit(filepath.Join(wt, "x.go"))
		if got, want := r.edit("p1", "x.go"), laneNote("x.go", "9 minutes ago", "the same checkout"); got != want {
			t.Errorf("told %q, want %q", got, want)
		}
	})
	t.Run("a shell line and a relative path", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		written := []string{"api/list.txt"}
		r.peer("peer", time.Minute).call(store.Declaration{ToolName: "Bash",
			Shape:         shape.Shape{VerbClass: shape.VerbExecute, MayWrite: true},
			DeclarationV5: store.DeclarationV5{WrittenPaths: written}}, store.ExecOK, 0)
		got := r.run(noteCall{prompt: "p1", tool: "Edit",
			input: map[string]any{"file_path": "api/list.txt", "old_string": "a", "new_string": "b"}}).Specific.Context
		if want := laneNote("api/list.txt", "1 minute ago", "the same checkout"); got != want {
			t.Errorf("told %q, want %q", got, want)
		}
	})
	t.Run("under a minute old", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.peer("peer", 0).edit(r.at("x.go"))
		if got, want := r.edit("p1", "x.go"), laneNote("x.go", "less than a minute ago", "the same checkout"); got != want {
			t.Errorf("told %q, want %q", got, want)
		}
	})
	t.Run("a path the slot refuses", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.peer("peer", time.Minute).edit(r.at("a b.go"))
		got := r.edit("p1", "a b.go")
		wantIn(t, got, "wrote the file this call edited 1 minute ago, in the same checkout;")
		wantNot(t, got, "a b.go")
	})
}

// TestLAN2b_SilentWithoutAnotherLiveWriterOfTheFile: no note for a file only
// this session or its subagents wrote, for an ended or older session, for a
// write that did not land, or for a call that is no landed edit of the main
// session, or where the records hold no path.
func TestLAN2b_SilentWithoutAnotherLiveWriterOfTheFile(t *testing.T) {
	edit := func(r *noteRig) noteCall {
		return noteCall{prompt: "p1", tool: "Edit", input: map[string]any{"file_path": r.at("x.go"), "old_string": "a", "new_string": "b"}}
	}
	wrote := func(r *noteRig) { r.peer("peer", time.Minute).edit(r.at("x.go")) }
	for name, c := range map[string]struct {
		others func(r *noteRig)
		mine   func(c *noteCall)
		scope  string
	}{
		"only this session and its subagent": {others: func(r *noteRig) {
			sub := edit(r)
			sub.agent = "agent-1"
			r.run(sub)
			r.run(edit(r))
		}},
		"another file": {others: func(r *noteRig) { r.peer("peer", time.Minute).edit(r.at("y.go")) }},
		"an ended session": {others: func(r *noteRig) {
			s := r.peer("peer", time.Minute)
			s.edit(r.at("x.go"))
			s.coverage(store.PhaseEnd)
		}},
		"a write 31 minutes old": {others: func(r *noteRig) { r.peer("peer", 31*time.Minute).edit(r.at("x.go")) }},
		"a failed edit": {others: func(r *noteRig) {
			x := r.at("x.go")
			r.peer("peer", time.Minute).call(store.Declaration{ToolName: "Edit", Shape: shape.Shape{VerbClass: shape.VerbWrite},
				DeclarationV5: store.DeclarationV5{FilePath: &x}}, store.ExecFailed, 1)
		}},
		"an edit with no end": {others: func(r *noteRig) {
			x := r.at("x.go")
			r.peer("peer", time.Minute).call(store.Declaration{ToolName: "Edit", Shape: shape.Shape{VerbClass: shape.VerbWrite},
				DeclarationV5: store.DeclarationV5{FilePath: &x}}, "", 0)
		}},
		"a command moved to the background": {others: func(r *noteRig) {
			s := r.peer("peer", time.Minute)
			s.call(store.Declaration{ToolName: "Bash", Shape: shape.Shape{VerbClass: shape.VerbExecute, MayWrite: true},
				DeclarationV5: store.DeclarationV5{WrittenPaths: []string{r.at("x.go")}}}, "", 0)
			if err := r.peers.st.AppendExecution(store.Execution{Type: store.TypeExecution, SchemaVersion: store.CallSchemaVersion,
				RecordedAtMS: s.at(), SessionID: s.id, ToolUseID: fmt.Sprintf("toolu-%d", r.peers.calls), ToolName: "Bash",
				Outcome: store.ExecOK, Backgrounded: true}); err != nil {
				r.t.Fatal(err)
			}
		}},
		"a read of the file": {others: wrote, mine: func(c *noteCall) { c.tool = "Read" }},
		"a subagent's edit":  {others: wrote, mine: func(c *noteCall) { c.agent = "agent-1" }},
		"a failed edit here": {others: wrote, mine: func(c *noteCall) { c.failed = true }},
		"record scope v4":    {others: wrote, scope: store.RecordScopeV4},
	} {
		t.Run(name, func(t *testing.T) {
			scope := c.scope
			if scope == "" {
				scope = store.RecordScopeV5
			}
			r := newNoteRig(t, scope)
			c.others(r)
			call := edit(r)
			if c.mine != nil {
				c.mine(&call)
			}
			if n := r.run(call); n.Specific.Context != "" {
				t.Errorf("told %q", n.Specific.Context)
			}
			// No line at all: a subagent's note would be withheld at its
			// channel and still be on the log.
			lines, _, err := r.peers.st.ReadSteer(benchSessionID)
			if err != nil {
				t.Fatal(err)
			}
			wantNot(t, string(bytes.Join(lines, nil)), "agent-interference")
		})
	}
}

// TestLAN2c_ToldOncePerWriteAndTwicePerPrompt: a write is told once, a file
// and a session once a prompt, a newer write again at a later prompt, and no
// prompt is given more than two.
func TestLAN2c_ToldOncePerWriteAndTwicePerPrompt(t *testing.T) {
	r := newNoteRig(t, store.RecordScopeV5)
	peer := r.peer("peer", 5*time.Minute)
	peer.edit(r.at("x.go"))
	for i, step := range []struct {
		prompt string
		write  time.Duration // the peer writes again first, this long ago
		want   string
	}{
		{prompt: "p1", want: "5 minutes ago"},
		{prompt: "p1"},
		{prompt: "p2"}, // told of that write already
		{prompt: "p2", write: 2 * time.Minute, want: "2 minutes ago"},
		{prompt: "p2", write: time.Minute}, // the file and the session, once a prompt
		{prompt: "p3", want: "1 minute ago"},
		{prompt: "p4"},
	} {
		if step.write != 0 {
			peer.age = step.write
			peer.edit(r.at("x.go"))
		}
		want := ""
		if step.want != "" {
			want = laneNote("x.go", step.want, "the same checkout")
		}
		if got := r.edit(step.prompt, "x.go"); got != want {
			t.Errorf("step %d, prompt %s: told %q, want %q", i, step.prompt, got, want)
		}
	}

	r = newNoteRig(t, store.RecordScopeV5)
	peer = r.peer("peer", time.Minute)
	for _, f := range []string{"a.go", "b.go", "c.go"} {
		peer.edit(r.at(f))
	}
	for _, step := range []struct {
		prompt, file string
		told         bool
	}{{"p1", "a.go", true}, {"p1", "b.go", true}, {"p1", "c.go", false}, {"p2", "c.go", true}} {
		// Past the budget's window of records, where it alone would allow a
		// third note: the two a prompt is this note's own limit.
		if step.prompt == "p1" && step.file == "c.go" {
			own := r.peers.session(benchSessionID, r.project, 0)
			for range 230 {
				own.call(store.Declaration{ToolName: "Read"}, "", 0)
			}
		}
		if got := r.edit(step.prompt, step.file); (got != "") != step.told {
			t.Errorf("%s in %s: told %q", step.file, step.prompt, got)
		}
	}
}

// wrote is a session in dir that wrote the file at path a minute ago, its
// records last written ago.
func (r *noteRig) wrote(id, dir, path string, ago time.Duration) rigSession {
	r.t.Helper()
	s := r.peers.session(id, dir, time.Minute)
	s.edit(path)
	r.stamp(id, ago)
	return s
}

// movedHere is a session that started in another repository, made thirty calls
// there, more than 4 KiB of coverage, now works in the rig's, and wrote rel
// there a minute ago, its records last written ago.
func (r *noteRig) movedHere(id, rel string, ago time.Duration) {
	r.t.Helper()
	s := r.peers.session(id, r.otherRepo(), time.Minute)
	for range 30 {
		s.coverage(store.PhaseCall)
	}
	s.cwd = r.project
	s.coverage(store.PhaseCall)
	s.edit(r.at(rel))
	r.stamp(id, ago)
}

// otherRepo is a new repository that is not the rig's.
func (r *noteRig) otherRepo() string {
	r.t.Helper()
	other := r.t.TempDir()
	r.peers.file(other, ".git/HEAD", "ref: refs/heads/main\n")
	return other
}

// busyElsewhere is n live sessions, each in a repository of its own, each
// with ten edits of its own x.go: records that name a file of the edited
// file's name. The first was written ago, each next one a second later.
func (r *noteRig) busyElsewhere(n int, ago time.Duration) {
	r.t.Helper()
	for i := range n {
		other := r.otherRepo()
		id := fmt.Sprintf("elsewhere-%d-%s", i, ago)
		s := r.peers.session(id, other, time.Minute)
		for range 10 {
			s.edit(filepath.Join(other, "x.go"))
		}
		r.stamp(id, ago-time.Duration(i)*time.Second)
	}
}

// liveHere is n live sessions of the rig's repository that wrote another
// file, written from ago on, each a second later than the one before.
func (r *noteRig) liveHere(n int, ago time.Duration) {
	r.t.Helper()
	for i := range n {
		r.wrote(fmt.Sprintf("here-%d", i), r.project, r.at("other.go"), ago-time.Duration(i)*time.Second)
	}
}

// expect is an edit of rel in a prompt of its own, told of a write a minute
// old in the same checkout, or not told.
func (r *noteRig) expect(rel string, told bool) {
	r.t.Helper()
	want := ""
	if told {
		want = laneNote(rel, "1 minute ago", "the same checkout")
	}
	if got := r.edit("p-"+rel, rel); got != want {
		r.t.Errorf("%s: told %q, want %q", rel, got, want)
	}
}

// TestLAN2d_EightRunsAreOpenedAndAnEndedOneTakesNoPlace: a live writer is
// found behind seven other live sessions of the repository and not behind
// eight; ended sessions, however many of the eight, take no place; and a run
// whose records are older than the window by their file's time is not opened.
func TestLAN2d_EightRunsAreOpenedAndAnEndedOneTakesNoPlace(t *testing.T) {
	t.Run("behind seven live sessions here", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("writer", r.project, r.at("x.go"), 10*time.Minute)
		r.liveHere(7, time.Minute)
		r.expect("x.go", true)
	})
	t.Run("behind eight", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("writer", r.project, r.at("x.go"), 10*time.Minute)
		r.liveHere(8, time.Minute)
		r.expect("x.go", false)
	})
	t.Run("behind eight ended ones", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("writer", r.project, r.at("x.go"), 10*time.Minute)
		for i := range 8 {
			id := fmt.Sprintf("ended-%d", i)
			s := r.wrote(id, r.project, r.at("x.go"), time.Duration(i+1)*time.Minute)
			s.coverage(store.PhaseEnd)
		}
		r.expect("x.go", true)
		lines, _, err := r.peers.st.ReadSteer(benchSessionID)
		if err != nil || len(lines) != 1 {
			t.Errorf("an ended session was told of: %d steer lines, %v", len(lines), err)
		}
	})
	t.Run("a run older than the window", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("writer", r.project, r.at("x.go"), 31*time.Minute)
		r.expect("x.go", false)
		r.stamp("writer", 0)
		if got, want := r.edit("p2", "x.go"), laneNote("x.go", "1 minute ago", "the same checkout"); got != want {
			t.Errorf("told %q, want %q", got, want)
		}
	})
}

// TestLAN2g_WhereASessionWorksNowChoosesWhenItIsOpened: the sessions working
// in this repository are opened first, then those whose repository cannot be
// told, then those working elsewhere, by where each one's last record says it
// is and not where it started.
func TestLAN2g_WhereASessionWorksNowChoosesWhenItIsOpened(t *testing.T) {
	t.Run("began elsewhere and works here", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.movedHere("writer", "x.go", time.Minute)
		r.expect("x.go", true)
	})
	t.Run("and is chosen as one of this repository", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.movedHere("writer", "x.go", 10*time.Minute)
		r.busyElsewhere(8, time.Minute)
		r.expect("x.go", true)
	})
	t.Run("began here and works elsewhere", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		s := r.wrote("writer", r.project, r.at("x.go"), time.Minute)
		s.cwd = r.otherRepo()
		s.coverage(store.PhaseCall)
		r.liveHere(8, 2*time.Minute)
		r.expect("x.go", false)
	})
	t.Run("works elsewhere and writes here", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("writer", r.otherRepo(), r.at("x.go"), time.Minute)
		r.wrote("away", r.otherRepo(), r.at("other.go"), 9*time.Minute)
		r.liveHere(7, 2*time.Minute)
		r.expect("x.go", true)
	})
	t.Run("unknown before elsewhere", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("away", r.otherRepo(), r.at("a.go"), time.Minute)
		r.wrote("no-repo", t.TempDir(), r.at("b.go"), 9*time.Minute)
		r.liveHere(7, 2*time.Minute)
		r.expect("b.go", true)
		r.expect("a.go", false)
	})
	t.Run("here before unknown", func(t *testing.T) {
		r := newNoteRig(t, store.RecordScopeV5)
		r.wrote("no-repo", t.TempDir(), r.at("b.go"), time.Minute)
		r.wrote("writer", r.project, r.at("x.go"), 9*time.Minute)
		r.liveHere(7, 2*time.Minute)
		r.expect("x.go", true)
		r.expect("b.go", false)
	})
}

// TestLAN2i_AFileOfANestedRepositoryWrittenFromAnOuterRoot: two sessions that
// started and work at an outer root edit a file of a repository nested in it.
func TestLAN2i_AFileOfANestedRepositoryWrittenFromAnOuterRoot(t *testing.T) {
	r := newNoteRig(t, store.RecordScopeV5)
	r.peers.file(r.project, "sub/.git/HEAD", "ref: refs/heads/main\n")
	r.wrote("writer", r.project, r.at("sub/x.go"), time.Minute)
	if got, want := r.edit("p1", "sub/x.go"), laneNote("x.go", "1 minute ago", "the same checkout"); got != want {
		t.Errorf("told %q, want %q", got, want)
	}
}

// TestLAN2j_ThirtyTwoRunsAreLookedAt: 31 busy sessions of other repositories,
// all written later, hide no writer here; with 32 of them the writer is the
// 33rd run and is not looked at.
func TestLAN2j_ThirtyTwoRunsAreLookedAt(t *testing.T) {
	r := newNoteRig(t, store.RecordScopeV5)
	r.movedHere("writer", "x.go", 10*time.Minute)
	r.busyElsewhere(31, time.Minute)
	r.expect("x.go", true)
	r.movedHere("second", "y.go", 11*time.Minute)
	r.stamp("second", 10*time.Minute+time.Second)
	r.stamp("writer", 10*time.Minute)
	r.expect("y.go", false)
}

// TestLAN2k_ANameTheRecordDoesNotSpellPlainlyIsFound: a name JSON escapes,
// and one outside ASCII, are found in another session's records.
func TestLAN2k_ANameTheRecordDoesNotSpellPlainlyIsFound(t *testing.T) {
	for _, name := range []string{"a&b.go", "a<b>.go", `a\b.go`, "\u00fcn\u00ef.go", "a\u2028b.go"} {
		t.Run(fmt.Sprintf("%+q", name), func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("not a file name there")
			}
			r := newNoteRig(t, store.RecordScopeV5)
			r.wrote("writer", r.project, r.at(name), time.Minute)
			wantIn(t, r.edit("p1", name), "another session in this repository wrote")
		})
	}
}

// TestLAN2r_AWriteNamedFromItsDirectoryIsFound: a session that wrote a file
// by a path relative to a directory below the root is found.
func TestLAN2r_AWriteNamedFromItsDirectoryIsFound(t *testing.T) {
	r := newNoteRig(t, store.RecordScopeV5)
	r.peers.file(r.project, "api/list.txt", "a\n")
	r.peers.session("peer", r.at("api"), time.Minute).call(store.Declaration{ToolName: "Bash",
		Shape:         shape.Shape{VerbClass: shape.VerbExecute, MayWrite: true},
		DeclarationV5: store.DeclarationV5{WrittenPaths: []string{"list.txt"}}}, store.ExecOK, 0)
	r.expect("api/list.txt", true)
}

// TestLAN2f_OneFileByTwoSpellings: on a disk that ignores case, a write of a
// file under another spelling is a write of that file.
func TestLAN2f_OneFileByTwoSpellings(t *testing.T) {
	r := newNoteRig(t, store.RecordScopeV5)
	r.peers.file(r.project, "api/List.txt", "a\n")
	if _, err := os.Stat(r.at("API/list.txt")); err != nil {
		t.Skip("this disk tells case apart")
	}
	r.peer("peer", time.Minute).edit(r.at("API/list.txt"))
	if got, want := r.edit("p1", "api/List.txt"), laneNote("api/List.txt", "1 minute ago", "the same checkout"); got != want {
		t.Errorf("told %q, want %q", got, want)
	}
	wantIn(t, lanesOut(t, r.project), "overlapping files: 1\n  api/List.txt\n")
}
