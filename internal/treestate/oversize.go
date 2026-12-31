package treestate

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The oversize marker: a walk of a project of over MaxFiles listed files is
// no table, and cost a call the whole listing up to that bound to learn it.
// The first such walk of a session leaves a marker in the session's run
// directory, and the session's later walks of that root answer false at once
// while the marker's stamp, the size and time of the repository's index,
// stands. A walk that ended for any other reason leaves none.
//
// Known limit: files removed without git's index changing leave the marker
// standing, so the session keeps no table, the record's reading alone, until
// the index is next written.

// oversizeMagic opens a marker. No other file of this package opens with it,
// and a marker is shorter than each, so Decode and IsPreTable refuse it and
// the sweeps that go by them leave it.
const oversizeMagic = "rashomon tree-oversize 1\n"

// oversizeLen is oversizeMagic, the root key, and the stamp's size and time.
const oversizeLen = len(oversizeMagic) + keyLen + 16

// roleOversize is the marker's role in its file name (FileName).
const roleOversize = "oversize"

// gitEnvNames are the git variables that can make git read another index than
// the one stampOf finds, the hook's own list: under any, no marker is trusted
// or written.
var gitEnvNames = [...]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_CEILING_DIRECTORIES"}

// OversizeFileName is the marker's file name for root: FileName's form, the
// only one the store writes, reads and purges (store.IsTreeStateFile), under
// a role no table has.
func OversizeFileName(key []byte, root string) string {
	k := keyedOnce(key, nameDomain, roleOversize+"\x00"+root)
	return store.FileTreeStatePrefix + hex.EncodeToString(k[:8])
}

// IsOversize reports whether the session holds a marker for root whose stamp
// is the one root has now.
func IsOversize(st *store.Store, sessionID string, key []byte, root string) bool {
	if st == nil || sessionID == "" {
		return false
	}
	mark, ok := markOf(key, root)
	return ok && readMark(st, sessionID, OversizeFileName(key, root)) == mark
}

// MarkOversize leaves the session's marker for root as root stands now;
// nothing where root has no stamp.
func MarkOversize(st *store.Store, sessionID string, key []byte, root string) {
	if st == nil || sessionID == "" {
		return
	}
	if mark, ok := markOf(key, root); ok {
		_ = st.WriteTreeState(sessionID, OversizeFileName(key, root), []byte(mark))
	}
}

// WalkSession is Walk for a session's hook: false at once where the session's
// marker says root is over MaxFiles, else the walk, which leaves the marker
// where it hit that bound and removes a stale one where it ended whole. With
// no store or no session it is Walk.
func WalkSession(st *store.Store, sessionID, root string, key []byte, f Filter, deadline time.Time, now func() time.Time) (Walked, bool) {
	return walkSessionLimit(st, sessionID, root, key, f, deadline, now, MaxFiles)
}

// walkSessionLimit is WalkSession with its file bound given, so a test
// reaches the bound without twenty thousand files. It inspects the live length
// of w.entries (from which w.skip has already dropped any unreadable folder's
// entries) at the moment Listed admits the next regular file, so overLimit is
// true only when limit+1 unskipped regular listed files were reached -- never
// when skipped folders and a passed deadline end a smaller walk early.
func walkSessionLimit(st *store.Store, sessionID, root string, key []byte, f Filter, deadline time.Time, now func() time.Time, limit int) (Walked, bool) {
	if st == nil || sessionID == "" || f.Listed == nil {
		return Walk(root, key, f, deadline, now)
	}
	if root == "" || !filepath.IsAbs(root) {
		return Walked{}, false
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return Walked{}, false
	}
	// The stamp is taken before the walk: an index written during it leaves a
	// marker that no longer matches, never one that vouches for the new files.
	mark, stamped := markOf(key, root)
	name := OversizeFileName(key, root)
	kept := readMark(st, sessionID, name)
	if stamped && kept == mark {
		return Walked{}, false
	}
	overLimit, keeps := false, f.Listed
	var wk *walker
	f.Listed = func(rel string) bool {
		if !keeps(rel) {
			return false
		}
		if len(wk.entries) >= limit {
			overLimit = true
		}
		return true
	}
	wk = &walker{f: f, mac: domainMAC(key, pathDomain), deadline: deadline, now: now, maxDir: MaxDirEntries}
	var w Walked
	ok := wk.tick() && wk.folder(root, "") && len(wk.skipped) <= MaxSkipped && !overLimit
	if ok {
		w, ok = walkedFrom(wk.entries, wk.skipped, f.Aside, deadline, now)
	}
	switch {
	case ok && kept != "":
		st.RemoveTreeState(sessionID, name)
	case !ok && overLimit && stamped:
		_ = st.WriteTreeState(sessionID, name, []byte(mark))
	}
	return w, ok
}

// readMark is the marker's bytes, "" for none that can be read.
func readMark(st *store.Store, sessionID, name string) string {
	b, err := st.ReadTreeState(sessionID, name, int64(oversizeLen))
	if err != nil {
		return ""
	}
	return string(b)
}

// markOf is the marker for root as it stands now; false where root has no
// stamp to trust.
func markOf(key []byte, root string) (string, bool) {
	fi, ok := stampOf(root)
	if !ok {
		return "", false
	}
	k := PreRootKey(key, root)
	b := make([]byte, 0, oversizeLen)
	b = append(b, oversizeMagic...)
	b = append(b, k[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(fi.Size()))
	b = binary.BigEndian.AppendUint64(b, uint64(fi.ModTime().UnixNano()))
	return string(b), true
}

// stampOf is the file whose size and time stand for root's files: the index
// of its git folder, or root itself where it is no repository or has no index
// yet. False under a variable of gitEnvNames, and where git's folder is
// refused, the index is no regular file, or a stat fails.
func stampOf(root string) (fs.FileInfo, bool) {
	for _, name := range gitEnvNames {
		if _, set := os.LookupEnv(name); set {
			return nil, false
		}
	}
	gitDir, _, err := baseline.GitDirsErr(root)
	switch {
	case err == nil:
		fi, err := os.Lstat(filepath.Join(gitDir, "index"))
		if err == nil {
			return fi, fi.Mode().IsRegular()
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, false
		}
	case !errors.Is(err, baseline.ErrNotRepository):
		return nil, false
	}
	fi, err := os.Lstat(root)
	return fi, err == nil && fi.IsDir()
}
