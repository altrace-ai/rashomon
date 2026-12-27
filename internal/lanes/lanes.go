// Package lanes reads the live sessions of one git repository out of what the
// store already records: each one's worktree, branch, the files it wrote and
// its failing checks, the files two of them wrote, and what a graph index says
// one file uses of another. It writes nothing, runs no git and keeps nothing
// of its own. A session rashomon does not record is not seen.
package lanes

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

// LiveWindow is how old a session's newest record may be for it to be live.
const LiveWindow = 30 * time.Minute

// Lane is one live session in the repository.
type Lane struct {
	Session string `json:"session"`
	// Worktree is the root of the work tree the session works in.
	Worktree string `json:"worktree"`
	// Branch is the branch HEAD names there, null where HEAD is detached or
	// could not be read; Head is the commit of a detached HEAD.
	Branch *string `json:"branch"`
	Head   *string `json:"detached_head"`
	LastMS int64   `json:"last_record_unix_ms"`
	// Files are the files of this repository the session wrote, newest first.
	Files []File `json:"files"`
	// ScopeHidden counts the calls that wrote a path the record scope does not
	// hold, Unnamed the other calls that may have written a file the record
	// does not name.
	ScopeHidden int `json:"calls_with_paths_not_held_at_this_record_scope"`
	Unnamed     int `json:"calls_with_unnamed_writes"`
	// Incomplete reports records of the session that are lost or unreadable.
	Incomplete bool `json:"records_incomplete"`
	// Failing is verify.OpenFailing of the session.
	Failing int `json:"open_failing_checks"`
}

// File is one file a session wrote, in one work tree of the repository.
type File struct {
	// Path is relative to Worktree, with forward slashes.
	Path     string `json:"path"`
	Worktree string `json:"worktree"`
	LastMS   int64  `json:"last_write_unix_ms"`
}

// View is the lanes of one repository at one time.
type View struct {
	// Worktree is the root of the work tree asked about.
	Worktree string
	// Lanes are the live sessions, newest record first.
	Lanes []Lane
	// Unread counts the recently written runs that could not be read, Unplaced
	// the live sessions with no recorded directory: either may be a lane here.
	Unread, Unplaced int
	// Paused reports that recording is paused now, Missing that records of the
	// window were removed or never made.
	Paused, Missing bool
}

// Gather is the lanes of the repository dir is in, at now. A nil st is a
// machine that has recorded nothing. A dir in no git repository is an error.
func Gather(st *store.Store, dir string, now time.Time) (View, error) {
	repo, root, ok := openRepo(dir)
	if !ok {
		return View{}, fmt.Errorf("%q is in no git repository", dir)
	}
	v := View{Worktree: root, Lanes: []Lane{}}
	if st == nil {
		return v, nil
	}
	names, err := st.Runs()
	if err != nil {
		return View{}, err
	}
	since := now.Add(-LiveWindow)
	for _, name := range names {
		if name != store.UnattributedSession && touched(filepath.Join(st.Root(), store.DirRuns, name), since) {
			v.add(st, repo, name, since.UnixMilli())
		}
	}
	slices.SortFunc(v.Lanes, func(a, b Lane) int {
		return cmp.Or(cmp.Compare(b.LastMS, a.LastMS), cmp.Compare(a.Session, b.Session))
	})
	return v, v.holes(st, since.UnixMilli())
}

// touched reports a run directory with a record file written at or after
// since. A record is written no earlier than the time it carries, so a run
// whose files are all older holds no live record and is not opened.
func touched(dir string, since time.Time) bool {
	for _, name := range [...]string{store.FileRecords, store.FileSpill, store.FileCoverage} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.ModTime().Before(since) {
			return true
		}
	}
	return false
}

// add files the run named name as a lane of v where it is a live session of
// repo.
func (v *View) add(st *store.Store, repo *repository, name string, since int64) {
	run, err := st.ReadRunDirForReport(name)
	if err != nil {
		v.Unread++
		return
	}
	last := lastRecorded(run)
	if last < since || ended(run) {
		// Its files were written in the window: a line of them that cannot be
		// read may be the record that makes it a live session.
		if run.Skipped > 0 {
			v.Unread++
		}
		return
	}
	cwd := lastDirectory(run)
	l := Lane{Session: run.SessionID(), LastMS: last, Files: []File{}, Failing: verify.OpenFailing(run),
		Incomplete: run.Skipped > 0 || len(run.Dropped()) > 0}
	repo.writes(&l, run, cwd)
	if cwd != "" {
		l.Worktree = repo.worktree(cwd)
	}
	if l.Worktree == "" && len(l.Files) > 0 {
		l.Worktree = l.Files[0].Worktree // it works elsewhere and writes here
	}
	switch {
	case l.Worktree != "":
		l.Branch, l.Head = head(l.Worktree)
		v.Lanes = append(v.Lanes, l)
	case cwd == "":
		v.Unplaced++
	}
}

// lastRecorded is the time of the run's newest record.
func lastRecorded(run *store.Run) int64 {
	var last int64
	for i := range run.Declarations {
		last = max(last, run.Declarations[i].RecordedAtMS)
	}
	for i := range run.Executions {
		last = max(last, run.Executions[i].RecordedAtMS)
	}
	for i := range run.Terminals {
		last = max(last, run.Terminals[i].RecordedAtMS)
	}
	for i := range run.Coverage {
		last = max(last, run.Coverage[i].RecordedAtMS)
	}
	return last
}

// ended reports a session whose SessionEnd is on the record with no start
// after it: a resumed session starts again under its own id.
func ended(run *store.Run) bool {
	var start, end int64
	for _, c := range run.Coverage {
		switch c.Phase {
		case store.PhaseStart:
			start = max(start, c.RecordedAtMS)
		case store.PhaseEnd:
			end = max(end, c.RecordedAtMS)
		}
	}
	return end > 0 && end >= start
}

// lastDirectory is the directory of the run's newest coverage record that
// names one, which every record scope holds; "" for none.
func lastDirectory(run *store.Run) string {
	var at int64
	dir := ""
	for _, c := range run.Coverage {
		if c.CWD != "" && c.RecordedAtMS >= at {
			dir, at = c.CWD, c.RecordedAtMS
		}
	}
	return dir
}

// holes marks what may have kept a session or a write of the window out of
// the record.
func (v *View) holes(st *store.Store, since int64) error {
	paused, _, err := store.Paused(st.Root())
	v.Paused = paused || err != nil
	gaps, skipped, err := st.ReadGaps()
	if err != nil {
		return err
	}
	v.Missing = skipped > 0 || slices.ContainsFunc(gaps, func(g store.Gap) bool {
		return g.Reason != store.GapSizeCap && g.ToUnixMS >= since
	})
	return nil
}
