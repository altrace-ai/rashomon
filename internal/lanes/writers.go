package lanes

// What the note on an edit reads of the other sessions: which of them are
// live and wrote the file the call edited. The hook asks on every file edit,
// so the read is bounded: one listing of the runs with a stat of each one's
// records where no other session was recorded lately; where some were, the
// first peerHead bytes of at most peerLooked runs' coverage, and at most
// peerRuns runs opened, peerTail bytes of each file.

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

const (
	peerLooked = 32
	peerRuns   = 4
	peerHead   = 4 << 10
	peerTail   = 256 << 10
)

// Recent is the run directories, other than self's, whose records were
// written within LiveWindow of now, newest first and at most peerLooked (32)
// of them: Writers looks at no other run, and opens at most peerRuns (4) of
// these. A listing that fails names none.
func Recent(st *store.Store, self string, now time.Time) []string {
	runs := filepath.Join(st.Root(), store.DirRuns)
	entries, err := os.ReadDir(runs)
	if err != nil {
		return nil
	}
	own, since := filepath.Base(st.RunDir(self)), now.Add(-LiveWindow)
	type written struct {
		name string
		at   time.Time
	}
	var found []written
	for _, e := range entries {
		name := e.Name()
		if name == own || name == store.UnattributedSession || !e.IsDir() || store.IsServerRun(name) {
			continue
		}
		info, err := os.Stat(filepath.Join(runs, name, store.FileRecords))
		if err == nil && !info.ModTime().Before(since) {
			found = append(found, written{name, info.ModTime()})
		}
	}
	slices.SortFunc(found, func(a, b written) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.name, b.name)) })
	var names []string
	for _, w := range found[:min(len(found), peerLooked)] {
		names = append(names, w.name)
	}
	return names
}

// Writer is another live session's latest write of one file.
type Writer struct {
	Session string
	// SameCheckout reports a write in the work tree the file was asked in,
	// else in another work tree of the repository.
	SameCheckout bool
	LastMS       int64
}

// peers is the runs of recent that Writers opens: the first peerRuns that
// started in this repository and, where those are fewer, as many as are left
// of the first whose repository cannot be told. A run of another repository
// is never one of them.
func (r *repository) peers(st *store.Store, recent []string) []string {
	var ours, unknown []string
	for _, name := range recent {
		if len(ours) == peerRuns {
			break
		}
		var started place
		if run, err := st.ReadRunStart(name, peerHead); err == nil {
			if dir := lastDirectory(run); filepath.IsAbs(dir) {
				started = r.locate(dir)
			}
		}
		switch {
		case started.root != "":
			ours = append(ours, name)
		case !started.elsewhere:
			unknown = append(unknown, name)
		}
	}
	all := append(ours, unknown...)
	return all[:min(len(all), peerRuns)]
}

// Writers is the file at the absolute path as its repository names it, and
// each session among those of recent it opens (peers) that has not ended and
// wrote that file within LiveWindow of now, latest write first. A path in no
// git repository has no writers. Only a call that ended ok, in the foreground,
// and names the file it wrote counts: a record with no path, as record scope
// v4 holds it, shows no write.
func Writers(st *store.Store, recent []string, path string, now time.Time) (rel string, out []Writer) {
	repo, _, ok := openRepo(filepath.Dir(path))
	if !ok {
		return "", nil
	}
	worktree, rel, ok := repo.file(path)
	if !ok {
		return "", nil
	}
	since := now.Add(-LiveWindow).UnixMilli()
	for _, name := range repo.peers(st, recent) {
		run, err := st.ReadRunTail(name, peerTail)
		if err != nil || ended(run) {
			continue
		}
		if w, ok := lastWrite(repo.file, run, worktree, rel, since); ok {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b Writer) int {
		return cmp.Or(cmp.Compare(b.LastMS, a.LastMS), cmp.Compare(a.Session, b.Session))
	})
	return rel, out
}

// lastWrite is run's latest write of rel since the time since, false for
// none. A write in the work tree asked about is kept over a later one in
// another: it is the one that changed the file this session edits.
func lastWrite(at At, run *store.Run, worktree, rel string, since int64) (Writer, bool) {
	landed := map[string]int64{}
	for i := range run.Executions {
		x := &run.Executions[i]
		if x.Outcome == store.ExecOK && !x.Backgrounded && x.RecordedAtMS >= since {
			landed[x.ToolUseID] = x.RecordedAtMS
		}
	}
	w := Writer{Session: run.SessionID()}
	cwd, base := lastDirectory(run), filepath.Base(filepath.FromSlash(rel))
	for i := range run.Declarations {
		d := &run.Declarations[i]
		ms, ok := landed[d.ToolUseID]
		if !ok {
			continue
		}
		for _, p := range verify.Writes(d).Paths {
			// The names differ for almost every path: ask that first, before
			// the path's directory is looked up.
			if !strings.EqualFold(filepath.Base(p), base) {
				continue
			}
			abs, ok := absolute(p, d.CWD, cwd)
			if !ok {
				continue
			}
			root, got, in := at(abs)
			if !in || got != rel {
				continue
			}
			same := root == worktree
			if same && !w.SameCheckout || same == w.SameCheckout && ms > w.LastMS {
				w.SameCheckout, w.LastMS = same, ms
			}
		}
	}
	return w, w.LastMS > 0
}
