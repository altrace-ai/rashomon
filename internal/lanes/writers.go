package lanes

// What the note on an edit reads of the other sessions: which of them are
// live and wrote the file the call edited. The hook asks on every file edit,
// so the read is bounded: one listing of the runs with a stat of each one's
// records where no other session was recorded lately; where some were, the
// last 4 KiB of the coverage of at most 32 of them, and of at most eight of
// those the last 256 KiB of the records file and of the spill file, parsed
// only where they may name the edited file.

import (
	"bytes"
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
	peerRuns   = 8
	peerEnd    = 4 << 10
	peerTail   = 256 << 10
)

// Recent is the run directories, other than self's, whose records were
// written within LiveWindow of now, newest first and at most peerLooked (32)
// of them: Writers looks at no other run, and opens at most peerRuns (8) of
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

// peers is the runs of recent that Writers opens, each as the end of its
// coverage reads: the first peerRuns (8) of those not ended, taking the ones
// working in this repository, then the ones whose repository cannot be told,
// then the ones working elsewhere. A session works where the newest record in
// the last peerEnd (4 KiB) of its coverage that names a directory says, and
// has ended where those bytes hold its end and no later start. One working
// elsewhere is opened in a place left over: a session at an outer root can
// write a file of a repository nested in it. Only where more than peerRuns
// have not ended are their directories looked up, since a disk that does not
// answer holds the hook there; else all are opened, in the order of recent.
func (r *repository) peers(tails *store.RunTails, recent []string) []*store.Run {
	var live, ours, unknown, elsewhere []*store.Run
	for _, name := range recent {
		if run, err := tails.End(name, peerEnd); err == nil && !ended(run) {
			live = append(live, run)
		}
	}
	if len(live) <= peerRuns {
		return live
	}
	for _, run := range live {
		if len(ours) == peerRuns {
			break
		}
		var at place
		if dir := lastDirectory(run); filepath.IsAbs(dir) {
			at = r.locate(dir)
		}
		switch {
		case at.root != "":
			ours = append(ours, run)
		case at.elsewhere:
			elsewhere = append(elsewhere, run)
		default:
			unknown = append(unknown, run)
		}
	}
	all := slices.Concat(ours, unknown, elsewhere)
	return all[:min(len(all), peerRuns)]
}

// named reports bytes of a record that may name a file called base. The
// record is JSON, which spells a path as the call gave it but for what it
// escapes, and a disk may open one file by another case or another
// normalisation form. A base of ASCII that JSON writes as it is has one form
// and is searched for without regard to case; any other is taken to be held by
// all bytes, which are then parsed. lastWrite compares names by case alone, so
// a write under another normalisation form is not found by either.
func named(base string) func([]byte) bool {
	if strings.ContainsFunc(base, func(c rune) bool { return c < ' ' || c > '~' || strings.ContainsRune(`"\<>&`, c) }) {
		return func([]byte) bool { return true }
	}
	want := []byte(strings.ToLower(base))
	// Two letters outside ASCII fold into it: the Kelvin sign and the long s.
	var folds [][]byte
	for letter, other := range map[byte]string{'k': "\u212a", 's': "\u017f"} {
		if bytes.IndexByte(want, letter) >= 0 {
			folds = append(folds, []byte(other))
		}
	}
	var low []byte // one buffer for every line asked about
	return func(b []byte) bool {
		low = append(low[:0], b...)
		for i, c := range low {
			if 'A' <= c && c <= 'Z' {
				low[i] = c + 'a' - 'A'
			}
		}
		return bytes.Contains(low, want) || slices.ContainsFunc(folds, func(f []byte) bool { return bytes.Contains(b, f) })
	}
}

// Writers is the file at the absolute path as its repository names it, and
// each session among those of recent it opens (peers) that wrote that file
// within LiveWindow of now, by the last peerTail (256 KiB) of its records and
// of its spill, latest write first. A path in no git repository has no
// writers. Only a call that ended ok, in the foreground, and names the file it
// wrote counts: a record with no path, as record scope v4 holds it, shows no
// write.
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
	holds, at := named(filepath.Base(filepath.FromSlash(rel))), once(repo.only(path, rel))
	tails := &store.RunTails{Store: st}
	runs := repo.peers(tails, recent)
	for i, run := range runs {
		runs[i] = nil // its calls are not kept once it is judged
		if tails.Calls(run, peerTail, holds) != nil {
			continue
		}
		if w, ok := lastWrite(at, run, worktree, rel, since); ok {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b Writer) int {
		return cmp.Or(cmp.Compare(b.LastMS, a.LastMS), cmp.Compare(a.Session, b.Session))
	})
	return rel, out
}

// only is file for the paths that may be the file rel, which is at path: one
// that ends in rel, or that opens the same file. Placing a path reads each
// directory it goes through, and a session may write a file of this name in
// hundreds of them. A path that reaches rel in another work tree through a
// link inside that tree is passed over.
func (r *repository) only(path, rel string) At {
	end := string(filepath.Separator) + filepath.FromSlash(rel)
	asked, err := os.Stat(path)
	return func(p string) (string, string, bool) {
		if n := len(p) - len(end); n < 0 || !strings.EqualFold(p[n:], end) {
			info, statErr := os.Stat(p)
			if err != nil || statErr != nil || !os.SameFile(asked, info) {
				return "", "", false
			}
		}
		return r.file(p)
	}
}

// once is at, asked once of each path: a session writes one file many times.
func once(at At) At {
	type answer struct {
		root, rel string
		ok        bool
	}
	seen := map[string]answer{}
	return func(path string) (string, string, bool) {
		a, found := seen[path]
		if !found {
			a.root, a.rel, a.ok = at(path)
			seen[path] = a
		}
		return a.root, a.rel, a.ok
	}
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
