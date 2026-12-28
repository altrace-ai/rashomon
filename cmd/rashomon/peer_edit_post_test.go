package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// liveRegistry is the live-session registry in memory, as the store's is
// specified: an entry per session, dropped at the TTL and at the session's
// end, at most 32 of them and 16 files in each.
type liveRegistry struct {
	entries []peerLiveSession
	// asked is how many times the other sessions were asked for.
	asked int
}

const (
	liveMaxSessions = 32
	liveMaxPaths    = 16
)

func (l *liveRegistry) touch(_ string, e peerLiveSession, now time.Time) error {
	e.Paths = slices.Clone(e.Paths[:min(len(e.Paths), liveMaxPaths)])
	kept := []peerLiveSession{e}
	for _, x := range l.entries {
		if x.Session != e.Session && now.Sub(time.UnixMilli(x.UpdatedUnixMS)) <= peerEditTTL {
			kept = append(kept, x)
		}
	}
	slices.SortStableFunc(kept, func(a, b peerLiveSession) int { return int(b.UpdatedUnixMS - a.UpdatedUnixMS) })
	l.entries = kept[:min(len(kept), liveMaxSessions)]
	return nil
}

func (l *liveRegistry) peers(_, commonDir, exclude string, paths []string, now, deadline time.Time) []peerLiveSession {
	l.asked++
	if peerDeadlineNow().After(deadline) {
		return nil
	}
	var out []peerLiveSession
	for _, x := range l.entries {
		overlaps := slices.ContainsFunc(x.Paths, func(p string) bool { return slices.Contains(paths, p) })
		if x.Session != exclude && overlaps && sameLiveDir(x.CommonDir, commonDir) && now.Sub(time.UnixMilli(x.UpdatedUnixMS)) <= peerEditTTL {
			out = append(out, x)
		}
	}
	return out
}

func sameLiveDir(a, b string) bool {
	if a == b {
		return true
	}
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// end is the session's SessionEnd.
func (l *liveRegistry) end(session string) {
	l.entries = slices.DeleteFunc(l.entries, func(x peerLiveSession) bool { return x.Session == session })
}

// of is the session's entry, nil for none.
func (l *liveRegistry) of(session string) *peerLiveSession {
	for i := range l.entries {
		if l.entries[i].Session == session {
			return &l.entries[i]
		}
	}
	return nil
}

// peerRig is a session whose project other sessions work in too.
type peerRig struct {
	*trailSession
	live *liveRegistry
}

func newPeerRig(t *testing.T, scope string) *peerRig {
	t.Helper()
	r := &peerRig{trailSession: newTrailSession(t, scope), live: &liveRegistry{}}
	touch, peers, clock := touchLiveSessionHook, livePeersHook, peerDeadlineNow
	t.Cleanup(func() { touchLiveSessionHook, livePeersHook, peerDeadlineNow = touch, peers, clock })
	touchLiveSessionHook, livePeersHook = r.live.touch, r.live.peers
	// The clock stands still, so a slow machine is no expired deadline.
	at := time.Now()
	peerDeadlineNow = func() time.Time { return at }
	return r
}

// as runs act as another session in dir, whose write it then dates ago.
func (r *peerRig) as(session, dir string, ago time.Duration, act func()) {
	r.t.Helper()
	was := *r.trailSession
	r.session, r.dir, r.agent, r.prompt = session, dir, "", "peer-prompt"
	act()
	r.session, r.dir, r.agent, r.prompt = was.session, was.dir, was.agent, was.prompt
	e := r.live.of(session)
	if e == nil {
		r.t.Fatalf("the write of %s was not recorded", session)
	}
	e.LastMutUnixMS -= ago.Milliseconds()
	e.UpdatedUnixMS -= ago.Milliseconds()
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
// person, and the log holds no session's id.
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
// live session changed the file, or where the call is a subagent's; and that
// call is still recorded for the other sessions.
func TestPeerEdit_Silent(t *testing.T) {
	for name, act := range map[string]func(r *peerRig){
		"no other session":  func(*peerRig) {},
		"another file":      func(r *peerRig) { r.peer("peer", "api/other.txt", time.Minute) },
		"31 minutes ago":    func(r *peerRig) { r.peer("peer", peerFile, 31*time.Minute) },
		"an ended session":  func(r *peerRig) { r.peer("peer", peerFile, time.Minute); r.live.end("peer") },
		"its own subagent":  func(r *peerRig) { r.agent = "sub-1"; r.edit(peerFile); r.agent = "" },
		"a subagent's call": func(r *peerRig) { r.peer("peer", peerFile, time.Minute); r.agent = "sub-1" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newPeerRig(t, store.RecordScopeV5)
			act(r)
			r.live.end(benchSessionID)
			if got := r.edit(peerFile).Specific.Context; got != "" {
				t.Errorf("told %q", got)
			}
			nothingOf(t, "the log", r.log(), "agent-interference")
			if e := r.live.of(benchSessionID); e == nil || !slices.Equal(e.Paths, []string{peerFile}) || e.Worktree != r.project {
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
		{"CI", store.RecordScopeV5, func(t *testing.T, _ *peerRig) { t.Setenv("CI", "1") }, 0, true},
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
			r.edit(peerFile)
			if r.live.asked != c.asked || (r.live.of(benchSessionID) != nil) != c.recorded {
				t.Errorf("asked %d times, recorded %t; want %d, %t", r.live.asked, r.live.of(benchSessionID) != nil, c.asked, c.recorded)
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

// TestPeerEdit_PastItsDeadlineItSaysNothing: a deadline that passes before the
// call is recorded stops there, and one that passes after it stops before the
// other sessions are asked for.
func TestPeerEdit_PastItsDeadlineItSaysNothing(t *testing.T) {
	for _, c := range []struct {
		name     string
		inTime   int // the reads of the clock before the deadline passes
		recorded bool
	}{{"before the record", 1, false}, {"after the record", 2, true}} {
		t.Run(c.name, func(t *testing.T) {
			r := newPeerRig(t, store.RecordScopeV5)
			r.peer("peer", peerFile, time.Minute)
			asked, reads, at := r.live.asked, 0, time.Now()
			peerDeadlineNow = func() time.Time {
				if reads++; reads > c.inTime {
					return at.Add(peerEditDeadline)
				}
				return at
			}
			if got := r.edit(peerFile).Specific.Context; got != "" {
				t.Errorf("told %q", got)
			}
			if r.live.asked != asked || (r.live.of(benchSessionID) != nil) != c.recorded {
				t.Errorf("asked %d times more, recorded %t", r.live.asked-asked, r.live.of(benchSessionID) != nil)
			}
		})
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
