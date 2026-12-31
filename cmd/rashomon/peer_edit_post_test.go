package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/consent"
	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// liveFile is the store's live_sessions.json as it is on disk.
type liveFile struct {
	V        int       `json:"v"`
	Sessions []liveRow `json:"sessions"`
}

// liveRow is one session's entry in it, with the time of each of its Paths.
type liveRow struct {
	store.LiveSessionEntry
	PathMutMS []int64 `json:"path_mut_ms,omitempty"`
}

// peerRig is a session whose project other sessions work in too, all of them
// in the store's own live_sessions.json.
type peerRig struct {
	*trailSession
}

func newPeerRig(t *testing.T, scope string) *peerRig {
	t.Helper()
	r := &peerRig{newTrailSession(t, scope)}
	clock := peerDeadlineNow
	t.Cleanup(func() { peerDeadlineNow = clock })
	// The clock stands still, so a slow machine is no expired deadline, and
	// stands ahead, since store.LivePeers holds the deadline to the real one.
	at := time.Now().Add(time.Hour)
	peerDeadlineNow = func() time.Time { return at }
	return r
}

// live is the registry on disk, with no sessions where there is no file.
func (r *peerRig) live() liveFile {
	r.t.Helper()
	var f liveFile
	b, err := os.ReadFile(filepath.Join(r.root, store.FileLiveSessions))
	if errors.Is(err, fs.ErrNotExist) {
		return f
	}
	if err != nil {
		r.t.Fatal(err)
	}
	if err := json.Unmarshal(b, &f); err != nil {
		r.t.Fatalf("the registry holds %q: %v", b, err)
	}
	return f
}

// of is the session's entry on disk, nil for none.
func (r *peerRig) of(session string) *liveRow {
	r.t.Helper()
	rows := r.live().Sessions
	if i := slices.IndexFunc(rows, func(x liveRow) bool { return x.Session == session }); i >= 0 {
		return &rows[i]
	}
	return nil
}

// forget takes the session out of the registry.
func (r *peerRig) forget(session string) {
	r.t.Helper()
	if err := store.RemoveLiveSession(r.root, session, time.Now()); err != nil {
		r.t.Fatal(err)
	}
}

// countAsks counts, from here on, how often the other sessions are asked for.
// The store still answers.
func (r *peerRig) countAsks() *int {
	n, was := new(int), livePeersHook
	r.t.Cleanup(func() { livePeersHook = was })
	livePeersHook = func(root, commonDir, exclude string, paths []string, now, deadline time.Time) []store.LiveSessionEntry {
		*n++
		return store.LivePeers(root, commonDir, exclude, paths, now, deadline)
	}
	return n
}

// probe is the session's SessionStart (store.PhaseStart) or SessionEnd
// (store.PhaseEnd).
func (r *peerRig) probe(phase string) {
	r.t.Helper()
	in := map[string]any{"session_id": r.session, "transcript_path": benchTranscript, "cwd": r.dir, "permission_mode": "default"}
	if phase == store.PhaseStart {
		in["hook_event_name"], in["source"] = "SessionStart", "startup"
	} else {
		in["hook_event_name"], in["reason"] = "SessionEnd", "other"
	}
	var errOut bytes.Buffer
	if code := cmdProbe([]string{phase, install.Marker, r.id}, bytes.NewReader(benchJSON(r.t, in)), io.Discard, &errOut); code != exitOK || errOut.Len() != 0 {
		r.t.Fatalf("probe %s exited %d, stderr %q", phase, code, errOut.String())
	}
}

// acting runs act as another session in dir.
func (r *peerRig) acting(session, dir string, act func()) {
	r.t.Helper()
	was := *r.trailSession
	r.session, r.dir, r.agent, r.prompt = session, dir, "", "peer-prompt"
	act()
	r.session, r.dir, r.agent, r.prompt = was.session, was.dir, was.agent, was.prompt
}

// as is acting where act writes, and that write is then dated ago in the file.
func (r *peerRig) as(session, dir string, ago time.Duration, act func()) {
	r.t.Helper()
	r.acting(session, dir, act)
	f := r.live()
	i := slices.IndexFunc(f.Sessions, func(x liveRow) bool { return x.Session == session })
	if i < 0 || len(f.Sessions[i].Paths) == 0 || len(f.Sessions[i].PathMutMS) != len(f.Sessions[i].Paths) {
		r.t.Fatalf("the write of %s was not recorded: %+v", session, f)
	}
	e := &f.Sessions[i]
	for j, at := range e.PathMutMS {
		if at == e.LastMutUnixMS { // written by act, not before it
			e.PathMutMS[j] = at - ago.Milliseconds()
		}
	}
	e.LastMutUnixMS -= ago.Milliseconds()
	e.UpdatedUnixMS -= ago.Milliseconds()
	if err := os.WriteFile(filepath.Join(r.root, store.FileLiveSessions), benchJSON(r.t, f), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// peer is another session's landed edit of rel in the same checkout.
func (r *peerRig) peer(session, rel string, ago time.Duration) {
	r.t.Helper()
	r.as(session, r.project, ago, func() { r.edit(rel) })
}

// shell is a shell call that writes each of files.
func (r *peerRig) shell(files ...string) prNote {
	r.t.Helper()
	line := "echo x > " + strings.Join(files, " && echo x > ")
	return r.call("Bash", map[string]any{"command": line}, 0, func() {
		for _, f := range files {
			r.grow(f)
		}
	})
}

// worktree is a linked worktree of the project.
func (r *peerRig) worktree() string {
	r.t.Helper()
	side, err := filepath.EvalSymlinks(r.t.TempDir())
	if err != nil {
		r.t.Fatal(err)
	}
	git := filepath.Join(r.project, ".git", "worktrees", "side")
	for path, body := range map[string]string{filepath.Join(side, ".git"): "gitdir: " + git + "\n",
		filepath.Join(git, "commondir"): "../..\n", filepath.Join(git, "HEAD"): "ref: refs/heads/side\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	return side
}

// log is the session's steer log.
func (r *peerRig) log() string {
	r.t.Helper()
	st, err := store.OpenExisting(r.root)
	if err != nil {
		r.t.Fatal(err)
	}
	lines, _, err := st.ReadSteer(benchSessionID)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(bytes.Join(lines, []byte("\n")))
}

func peerNote(path, ago, where string) string {
	return "rashomon record: another session in this repository wrote '" + path + "' " + ago + ", in " +
		where + "; this session has now written it too."
}

const peerFile = "api/list.txt"

// TestPeerEdit_TheNote: a file another session changed, by a file tool or a
// shell line, in this checkout or another worktree, itself or through a
// subagent, is told at this session's own change of it, to the agent and the
// person, and the log holds no session's id. A subagent of this session is
// told too, from Claude Code 2.1.354 on (Ruling 2A).
func TestPeerEdit_TheNote(t *testing.T) {
	const same, other = "the same checkout", "another worktree"
	edited := func(r *peerRig) prNote { return r.edit(peerFile) }
	for _, c := range []struct {
		name string
		peer func(r *peerRig)
		mine func(r *peerRig) prNote
		want string
	}{
		{"four minutes ago", func(r *peerRig) { r.peer("peer-raw-id", peerFile, 4*time.Minute) }, edited, peerNote(peerFile, "4 minutes ago", same)},
		{"one minute ago", func(r *peerRig) { r.peer("peer-raw-id", peerFile, time.Minute) }, edited, peerNote(peerFile, "1 minute ago", same)},
		{"now", func(r *peerRig) { r.peer("peer-raw-id", peerFile, 0) }, edited, peerNote(peerFile, "less than a minute ago", same)},
		{"another worktree", func(r *peerRig) {
			r.as("peer-raw-id", r.worktree(), 2*time.Minute, func() { r.edit(peerFile) })
		}, edited, peerNote(peerFile, "2 minutes ago", other)},
		{"this checkout over a later write elsewhere", func(r *peerRig) {
			r.peer("peer-raw-id", peerFile, 9*time.Minute)
			r.as("peer-raw-id-2", r.worktree(), time.Minute, func() { r.edit(peerFile) })
		}, edited, peerNote(peerFile, "9 minutes ago", same)},
		{"the newest of two", func(r *peerRig) {
			r.peer("peer-raw-id", peerFile, 9*time.Minute)
			r.peer("peer-raw-id-2", peerFile, 3*time.Minute)
		}, edited, peerNote(peerFile, "3 minutes ago", same)},
		{"their shell line", func(r *peerRig) {
			r.as("peer-raw-id", r.project, 4*time.Minute, func() { r.shell(peerFile) })
		}, edited, peerNote(peerFile, "4 minutes ago", same)},
		{"this session's shell line", func(r *peerRig) { r.peer("peer-raw-id", peerFile, 4*time.Minute) },
			func(r *peerRig) prNote { return r.shell(peerFile) }, peerNote(peerFile, "4 minutes ago", same)},
		{"their subagent", func(r *peerRig) {
			r.as("peer-raw-id", r.project, 4*time.Minute, func() { r.agent = "sub-1"; r.edit(peerFile) })
		}, edited, peerNote(peerFile, "4 minutes ago", same)},
		{"this session's subagent on 2.1.354", func(r *peerRig) { r.peer("peer-raw-id", peerFile, 4*time.Minute) },
			func(r *peerRig) prNote {
				r.t.Setenv("AI_AGENT", "claude-code_2-1-354_harness")
				r.agent = "sub-1"
				return r.edit(peerFile)
			}, peerNote(peerFile, "4 minutes ago", same)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPeerRig(t, store.RecordScopeV5)
			c.peer(r)
			n := c.mine(r)
			if n.Specific.Context != c.want || !strings.Contains(n.System, c.want) {
				t.Errorf("told %q, the person %q; want %q", n.Specific.Context, n.System, c.want)
			}
			log := r.log()
			says(t, "the log", log, `"pattern":"agent-interference"`, `"state":"delivered"`)
			nothingOf(t, "the log", log, "peer-raw-id")
		})
	}
}

// TestPeerEdit_Silent: nothing is told, and no line is left, where no other
// live session changed the file, or where the call is a subagent's on a Claude
// Code below 2.1.354 (Ruling 2A); and that call is still recorded for the
// other sessions.
func TestPeerEdit_Silent(t *testing.T) {
	for name, act := range map[string]func(r *peerRig){
		"no other session": func(*peerRig) {},
		"another file":     func(r *peerRig) { r.peer("peer", "api/other.txt", time.Minute) },
		"31 minutes ago":   func(r *peerRig) { r.peer("peer", peerFile, 31*time.Minute) },
		"an ended session": func(r *peerRig) {
			r.peer("peer", peerFile, time.Minute)
			r.acting("peer", r.project, func() { r.probe(store.PhaseEnd) })
		},
		"its own subagent": func(r *peerRig) { r.agent = "sub-1"; r.edit(peerFile); r.agent = "" },
		"a subagent's call below 2.1.354": func(r *peerRig) {
			r.t.Setenv("AI_AGENT", "claude-code_2-1-353_harness")
			r.peer("peer", peerFile, time.Minute)
			r.agent = "sub-1"
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPeerRig(t, store.RecordScopeV5)
			act(r)
			r.forget(benchSessionID)
			if got := r.edit(peerFile).Specific.Context; got != "" {
				t.Errorf("told %q", got)
			}
			nothingOf(t, "the log", r.log(), "agent-interference")
			if e := r.of(benchSessionID); e == nil || !slices.Equal(e.Paths, []string{peerFile}) || e.Worktree != r.project {
				t.Errorf("the call was recorded as %+v", e)
			}
		})
	}
}

// TestPeerEdit_NoReadWhereNoNoteCouldGo: under CI, with the notes off and
// below record scope v5 the other sessions are never asked for. The control is
// the same edit with none of the three.
func TestPeerEdit_NoReadWhereNoNoteCouldGo(t *testing.T) {
	for _, c := range []struct {
		name, scope string
		set         func(t *testing.T, r *peerRig)
		asked       int
		recorded    bool
	}{
		{"CI with steer_headless off", store.RecordScopeV5, func(t *testing.T, r *peerRig) {
			t.Setenv("CI", "1")
			off := false
			if _, err := store.UpdateConfig(r.root, func(c *store.Config) { c.SteerHeadless = &off }); err != nil {
				t.Fatal(err)
			}
		}, 0, true},
		{"notes off", store.RecordScopeV5, func(t *testing.T, r *peerRig) {
			if _, err := store.UpdateConfig(r.root, func(c *store.Config) { c.SteerUser = store.SwitchOff }); err != nil {
				t.Fatal(err)
			}
		}, 0, true},
		{"record scope v4", store.RecordScopeV4, func(*testing.T, *peerRig) {}, 0, false},
		{"control", store.RecordScopeV5, func(*testing.T, *peerRig) {}, 1, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPeerRig(t, c.scope)
			c.set(t, r)
			asked := r.countAsks()
			r.edit(peerFile)
			if e := r.of(benchSessionID); *asked != c.asked || (e != nil) != c.recorded {
				t.Errorf("asked %d times, recorded %+v; want %d, recorded %t", *asked, e, c.asked, c.recorded)
			}
		})
	}
}

// TestPeerEdit_OnceAPromptAndOnceAWrite: a prompt is told of one file however
// far its calls go, and a write is told once, until the session writes again.
func TestPeerEdit_OnceAPromptAndOnceAWrite(t *testing.T) {
	r := newPeerRig(t, store.RecordScopeV5)
	both := func(ago time.Duration) {
		r.as("peer", r.project, ago, func() { r.shell("a.txt", "b.txt") })
	}
	both(5 * time.Minute)
	for i, step := range []struct {
		prompt, file string
		before       func()
		want         string
	}{
		{"p1", "a.txt", nil, "5 minutes ago"},
		{"p1", "b.txt", nil, ""},
		{"p1", "b.txt", func() {
			// Past the window of records, where the budget alone would let it by.
			for from := r.run().LastSeq(); r.run().LastSeq() < from+230; {
				r.call("Read", map[string]any{"file_path": r.at("notes.md")}, 0, nil)
			}
		}, ""},
		{"p2", "b.txt", nil, "5 minutes ago"},
		{"p3", "a.txt", nil, ""},
		{"p4", "a.txt", func() { both(2 * time.Minute) }, "2 minutes ago"},
	} {
		if r.prompt = step.prompt; step.before != nil {
			step.before()
		}
		want := ""
		if step.want != "" {
			want = peerNote(step.file, step.want, "the same checkout")
		}
		if got := r.edit(step.file).Specific.Context; got != want {
			t.Errorf("step %d, %s in %s: told %q, want %q", i, step.file, step.prompt, got, want)
		}
	}
}

// TestPeerEdit_AFailedCallThatWroteIsRecorded: a shell line that changed a file
// and then failed is told nothing of the other sessions, and they are told of
// it at their own change of the file.
func TestPeerEdit_AFailedCallThatWroteIsRecorded(t *testing.T) {
	failed := func(r *peerRig) prNote {
		return r.call("Bash", map[string]any{"command": "echo x > " + peerFile + " && false"}, 1, func() { r.grow(peerFile) })
	}
	r := newPeerRig(t, store.RecordScopeV5)
	r.as("peer", r.project, 4*time.Minute, func() { failed(r) })
	if got, want := r.edit(peerFile).Specific.Context, peerNote(peerFile, "4 minutes ago", "the same checkout"); got != want {
		t.Errorf("after a peer's failed call: told %q, want %q", got, want)
	}

	r = newPeerRig(t, store.RecordScopeV5)
	r.peer("peer", peerFile, time.Minute)
	asked := r.countAsks()
	nothingOf(t, "the failed call", failed(r).Specific.Context, "another session")
	if e := r.of(benchSessionID); e == nil || !slices.Equal(e.Paths, []string{peerFile}) || *asked != 0 {
		t.Errorf("the failed call was recorded as %+v, and asked for the others %d times", e, *asked)
	}
}

// TestPeerEdit_ARemovalIsNoWrite: a call that only removed the file another
// session wrote is not told it wrote it, and is not recorded as having.
func TestPeerEdit_ARemovalIsNoWrite(t *testing.T) {
	r := newPeerRig(t, store.RecordScopeV5)
	r.peer("peer", peerFile, time.Minute)
	n := r.call("Bash", map[string]any{"command": "rm " + peerFile}, 0, func() {
		if err := os.Remove(r.at(peerFile)); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(n.Specific.Context, "another session") || r.of(benchSessionID) != nil {
		t.Errorf("told %q, recorded %+v", n.Specific.Context, r.of(benchSessionID))
	}
}

// TestPeerEdit_EachFileHasItsOwnTime: of two files one session wrote at two
// times, both changed by one call here, each is told with the time of its own
// write: the newer first, the older at the next prompt.
func TestPeerEdit_EachFileHasItsOwnTime(t *testing.T) {
	r := newPeerRig(t, store.RecordScopeV5)
	r.peer("peer", "a.txt", 25*time.Minute)
	r.peer("peer", "b.txt", time.Minute)
	for _, step := range []struct{ prompt, file, ago string }{{"p1", "b.txt", "1 minute ago"}, {"p2", "a.txt", "25 minutes ago"}} {
		r.prompt = step.prompt
		if got, want := r.shell("a.txt", "b.txt").Specific.Context, peerNote(step.file, step.ago, "the same checkout"); got != want {
			t.Errorf("in %s: told %q, want %q", step.prompt, got, want)
		}
	}
}

// walkFound fails unless the session's last call landed exactly rels, each
// found by the tree diff alone.
func (r *peerRig) walkFound(rels ...string) {
	r.t.Helper()
	var got []string
	if xs := r.run().Executions; len(xs) > 0 {
		for _, w := range xs[len(xs)-1].Landed {
			got = append(got, w.Source+" "+w.Path)
		}
	}
	var want []string
	for _, rel := range rels {
		want = append(want, store.MutSourceTreeDiff+" "+rel)
	}
	if !slices.Equal(got, want) {
		r.t.Fatalf("premise: the call landed %v, want %v", got, want)
	}
}

// TestPeerEdit_APeersEditDuringAScriptIsNotTheScripts: a file another session
// of the checkout edits while a script runs here is in the script's tree diff,
// and is not recorded as this session's write: this session is told nothing,
// and neither is the other at its own next edit. Break: record every file the
// tree diff found, or date the walk after its file is removed.
func TestPeerEdit_APeersEditDuringAScriptIsNotTheScripts(t *testing.T) {
	const file = "handlers.py"
	r := newPeerRig(t, store.RecordScopeV5)
	n := r.call("Bash", map[string]any{"command": "./scripts/check.sh"}, 0, func() {
		r.acting("peer", r.dir, func() { r.edit(file) })
	})
	r.walkFound(file)
	if e := r.of("peer"); e == nil || !slices.Equal(e.Paths, []string{file}) {
		t.Fatalf("premise: the peer's edit was recorded as %+v", e)
	}
	nothingOf(t, "the script's call", n.Specific.Context+n.System, "another session")
	if e := r.of(benchSessionID); e != nil && slices.Contains(e.Paths, file) {
		t.Errorf("the peer's edit was recorded as this session's: %+v", e)
	}
	r.acting("peer", r.dir, func() {
		r.prompt = "peer-prompt-2"
		n := r.edit(file)
		nothingOf(t, "the peer's next edit", n.Specific.Context+n.System, "another session")
	})
}

// TestPeerEdit_AScriptsOwnWriteIsRecorded: a file another session edited
// before a script ran here, and the script then changed, is this session's
// write, recorded and told. Break: drop every tree diff's file a peer wrote.
func TestPeerEdit_AScriptsOwnWriteIsRecorded(t *testing.T) {
	const file = "handlers.py"
	r := newPeerRig(t, store.RecordScopeV5)
	putFiles(t, r.dir, map[string]string{"scripts/fmt.sh": "#!/bin/sh\n"})
	r.peer("peer", file, 2*time.Minute)
	n := r.call("Bash", map[string]any{"command": "./scripts/fmt.sh"}, 0, func() { r.grow(file) })
	r.walkFound(file)
	says(t, "the script's call", n.Specific.Context, peerNote(file, "2 minutes ago", "the same checkout"))
	if e := r.of(benchSessionID); e == nil || !slices.Equal(e.Paths, []string{file}) {
		t.Errorf("the script's write was recorded as %+v", e)
	}
}

// TestPeerEdit_AScriptsFilesAreJudgedOneByOne: of two files the tree diff
// found, both written by one other session, the one it wrote before the script
// is the script's and the one it wrote meanwhile is not. Break: judge both by
// the session's newest write.
func TestPeerEdit_AScriptsFilesAreJudgedOneByOne(t *testing.T) {
	const own, theirs = "gen.py", "handlers.py"
	r := newPeerRig(t, store.RecordScopeV5)
	putFiles(t, r.dir, map[string]string{"scripts/fmt.sh": "#!/bin/sh\n", own: "x = 1\n"})
	r.peer("peer", own, 2*time.Minute)
	n := r.call("Bash", map[string]any{"command": "./scripts/fmt.sh"}, 0, func() {
		r.grow(own)
		r.acting("peer", r.dir, func() { r.edit(theirs) })
	})
	r.walkFound(own, theirs)
	says(t, "the script's call", n.Specific.Context, peerNote(own, "2 minutes ago", "the same checkout"))
	if e := r.of(benchSessionID); e == nil || !slices.Equal(e.Paths, []string{own}) {
		t.Errorf("the script's writes were recorded as %+v", e)
	}
}

// TestPeerEdit_PastItsDeadlineItSaysNothing: a deadline that passes before the
// call is recorded stops there, one that passes after it stops before the
// other sessions are asked for, and one that passes while the session's own
// notes are read, or while the write to tell is chosen, says nothing of the
// answer.
func TestPeerEdit_PastItsDeadlineItSaysNothing(t *testing.T) {
	for _, c := range []struct {
		name     string
		inTime   int // the reads of the clock before the deadline passes
		recorded bool
		asked    int
	}{{"before the record", 1, false, 0}, {"after the record", 2, true, 0}, {"at the steer log", 4, true, 1}, {"at the note", 5, true, 1}} {
		t.Run(c.name, func(t *testing.T) {
			r := newPeerRig(t, store.RecordScopeV5)
			r.peer("peer", peerFile, time.Minute)
			asked, reads, at := r.countAsks(), 0, time.Now().Add(time.Hour) // ahead, as newPeerRig's
			peerDeadlineNow = func() time.Time {
				if reads++; reads > c.inTime {
					return at.Add(peerEditDeadline)
				}
				return at
			}
			if got := r.edit(peerFile).Specific.Context; got != "" {
				t.Errorf("told %q", got)
			}
			if e := r.of(benchSessionID); *asked != c.asked || (e != nil) != c.recorded || reads != c.inTime+1 {
				t.Errorf("asked %d times, recorded %+v, the clock read %d times", *asked, e, reads)
			}
		})
	}
}

// TestPeerEdit_TwoSessionsFromStartToEnd: two sessions that start, edit and
// end through the hooks' own entries, one of them in this checkout or in a
// linked worktree. Each start enters its session in the registry, a write is
// told while the session that made it is live, and its end takes it out, so a
// write it made before is told no more. Break: leave the hooks unbound, or keep
// an ended session.
func TestPeerEdit_TwoSessionsFromStartToEnd(t *testing.T) {
	const other, next = "session-a", "api/next.txt"
	for _, c := range []struct {
		name   string
		linked bool
		ended  bool
		where  string
	}{
		{"the same checkout, live", false, false, "the same checkout"},
		{"the same checkout, ended", false, true, "the same checkout"},
		{"a linked worktree, live", true, false, "another worktree"},
		{"a linked worktree, ended", true, true, "another worktree"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newPeerRig(t, store.RecordScopeV5)
			// A start sets the markers from the consent on file, and the bench
			// install's is to no notes.
			if err := consent.Append(r.root, consent.Record{
				V: consent.RecordVersion, ScopeVersion: disclose.ScopeVersion, RecordScope: consent.RecordScopeV5,
				SteerDisclosure: steer.DisclosureVersion, Steer: consent.SteerOn, Via: consent.ViaWatchYes, At: 1760000000001,
			}); err != nil {
				t.Fatal(err)
			}
			dir := r.project
			if c.linked {
				dir = r.worktree()
			}
			r.acting(other, dir, func() { r.probe(store.PhaseStart) })
			r.probe(store.PhaseStart)
			for session, worktree := range map[string]string{other: dir, benchSessionID: r.project} {
				e := r.of(session)
				if e == nil || e.CommonDir != filepath.Join(r.project, ".git") || e.Worktree != worktree || len(e.Paths) != 0 {
					t.Fatalf("%s started as %+v, want it in %s with no path", session, e, worktree)
				}
			}

			r.acting(other, dir, func() { r.edit(peerFile) })
			if got, want := r.edit(peerFile).Specific.Context, peerNote(peerFile, "less than a minute ago", c.where); got != want {
				t.Fatalf("with both live: told %q, want %q", got, want)
			}

			r.acting(other, dir, func() {
				r.edit(next)
				if c.ended {
					r.probe(store.PhaseEnd)
				}
			})
			if e := r.of(other); (e == nil) != c.ended || r.of(benchSessionID) == nil {
				t.Fatalf("ended %t: the registry holds %+v", c.ended, r.live())
			}
			// Of another prompt, so that the first note's is not what keeps it.
			r.prompt = "prompt-2"
			want, notes := "", strings.Count(r.log(), `"pattern":"agent-interference"`)
			if !c.ended {
				want = peerNote(next, "less than a minute ago", c.where)
			}
			if got := r.edit(next).Specific.Context; got != want {
				t.Errorf("ended %t: told %q, want %q", c.ended, got, want)
			}
			// A note held back would have left its line.
			if more := strings.Count(r.log(), `"pattern":"agent-interference"`) - notes; (more == 0) != c.ended {
				t.Errorf("ended %t: the steer log has %d lines more of the note", c.ended, more)
			}
		})
	}
}

// TestPeerEdit_TheRepositorysDirectory: a checkout and a worktree of it have
// one common directory, and a folder in no repository has none.
func TestPeerEdit_TheRepositorysDirectory(t *testing.T) {
	r := newPeerRig(t, store.RecordScopeV5)
	git := filepath.Join(r.project, ".git")
	for dir, want := range map[string]string{r.project: git, r.worktree(): git, t.TempDir(): ""} {
		if got := peerCommonDir(dir); got != want {
			t.Errorf("the common directory of %s is %q, want %q", dir, got, want)
		}
	}
}

// TestPeerEdit_LeavesTheLastNoteToACorrection: with one note in the window
// this one is told; with two it is held, so the third stays free.
func TestPeerEdit_LeavesTheLastNoteToACorrection(t *testing.T) {
	for steps, told := range map[string]bool{"fef": true, "fefef": false} {
		r := newPeerRig(t, store.RecordScopeV5)
		r.steps(prCheck, steps)
		r.peer("peer", peerFile, time.Minute)
		if got := r.edit(peerFile).Specific.Context; (got != "") != told {
			t.Errorf("after %s: told %q, want a note %t", steps, got, told)
		}
		if log := r.log(); !told {
			says(t, "the log", log[strings.LastIndex(log, "\n")+1:], `"pattern":"agent-interference"`, `"suppressed_by":"budget_window"`)
		}
	}
}
