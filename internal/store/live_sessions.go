package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The live sessions of a store: one small file under its root that says which
// sessions are at work now, in which repository, and which paths each changed
// last, so a session that changes a file can be told that a peer has too
// without a walk of every run. It is a view that hooks keep by the way and not
// a record: an entry lost costs one note.
//
// It holds paths, so it is kept at record scope v5 alone. Below it nothing is
// written, a file left from before is removed at the next touch or removal,
// and no peer is read.
const (
	// FileLiveSessions is the file, under the store root.
	FileLiveSessions = "live_sessions.json"
	// TempLiveSessionsPrefix begins the name a write has until it is renamed
	// over FileLiveSessions.
	TempLiveSessionsPrefix = ".live_sessions.json.rashomon-"
	// MaxLiveSessions is how many sessions are kept, the last updated first.
	MaxLiveSessions = 32
	// LiveSessionTTL is how long after its last update a session is live.
	LiveSessionTTL = 30 * time.Minute
	// MaxLiveSessionPaths is how many of a session's paths are kept, the last
	// changed ones.
	MaxLiveSessionPaths = 16
)

const (
	// maxLiveSessionsBytes bounds the file. One entry at every cap fits in it.
	maxLiveSessionsBytes = 512 << 10
	// liveMergeTries is how often one write starts over because the file was
	// replaced while its own was synced. Each costs a sync on a hook's time.
	liveMergeTries = 2
	// liveTempAge is how old a temporary file is when no write still holds it.
	liveTempAge = time.Minute
)

// LiveSessionEntry is one live session. CommonDir is its repository's common
// git directory, the same for every worktree of it, Worktree the root of the
// one it is in, and Paths the paths it changed, relative to that root with
// forward slashes, the last changed last.
type LiveSessionEntry struct {
	Session       string   `json:"session"`
	CommonDir     string   `json:"common_dir"`
	Worktree      string   `json:"worktree,omitempty"`
	UpdatedUnixMS int64    `json:"updated_unix_ms"`
	LastMutUnixMS int64    `json:"last_mut_unix_ms,omitempty"`
	Paths         []string `json:"paths,omitempty"`
}

// TouchLiveSession enters the session as live now, or adds what entry says to
// what is held of it: its paths join the ones it has, and what entry leaves
// empty stays. A session that is in another repository than before starts over.
// It drops every other session past LiveSessionTTL and the oldest past
// MaxLiveSessions. An entry that names no session, or one too long to keep, is
// passed over.
func TouchLiveSession(root string, entry LiveSessionEntry, now time.Time) error {
	if root == "" || entry.Session == "" || entry.Session == UnattributedSession || len(entry.Session) > MaxIDBytes {
		return nil
	}
	if !keepsLiveSessions(root) {
		return nil
	}
	if entry.CommonDir != "" {
		entry.CommonDir = filepath.Clean(entry.CommonDir)
	}
	if len(entry.CommonDir) > MaxPathBytes {
		return nil
	}
	if entry.Worktree != "" {
		entry.Worktree = filepath.Clean(entry.Worktree)
	}
	if len(entry.Worktree) > MaxPathBytes {
		entry.Worktree = ""
	}
	if entry.UpdatedUnixMS <= 0 {
		entry.UpdatedUnixMS = now.UnixMilli()
	}
	entry.Paths = cleanLivePaths(entry.Paths, MaxLiveSessionPaths)
	if len(entry.Paths) > 0 && entry.LastMutUnixMS <= 0 {
		entry.LastMutUnixMS = entry.UpdatedUnixMS
	}
	return updateLiveSessions(root, func(cur []LiveSessionEntry) []LiveSessionEntry {
		return touchedLive(cur, entry, now)
	})
}

// RemoveLiveSession takes an ended session out, and with the last one the
// file. No file is not an error, and is not made.
func RemoveLiveSession(root, session string, now time.Time) error {
	if root == "" || session == "" || session == UnattributedSession {
		return nil
	}
	if !keepsLiveSessions(root) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(root, FileLiveSessions)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return updateLiveSessions(root, func(cur []LiveSessionEntry) []LiveSessionEntry {
		return slices.DeleteFunc(liveAt(cur, now), func(e LiveSessionEntry) bool { return e.Session == session })
	})
}

// LivePeers is the live sessions other than excludeSession, the last updated
// first, that are in the repository whose common directory is commonDir and
// changed one of paths. It writes nothing. The zero deadline is none; past
// one, it stops, and answers with the peers it is already sure of.
//
// The paths are compared first, in memory, so a directory is looked at only
// for a peer that shares one.
func LivePeers(root, commonDir, excludeSession string, paths []string, now, deadline time.Time) []LiveSessionEntry {
	late := func() bool { return !deadline.IsZero() && time.Now().After(deadline) }
	if late() || root == "" || commonDir == "" {
		return nil
	}
	wantPaths := cleanLivePaths(paths, 0)
	if len(wantPaths) == 0 {
		return nil
	}
	if scope, _ := RecordScopeMarker(root); scope != RecordScopeV5 {
		return nil
	}
	cur, _ := readLiveSessions(filepath.Join(root, FileLiveSessions))
	if late() {
		return nil
	}
	cleanCommon := filepath.Clean(commonDir)
	var self fs.FileInfo
	looked := false
	var peers []LiveSessionEntry
	for _, e := range liveAt(cur, now) {
		if e.Session == excludeSession || e.CommonDir == "" || !sharesLivePath(e.Paths, wantPaths) {
			continue
		}
		if filepath.Clean(e.CommonDir) != cleanCommon {
			if late() {
				break
			}
			if !looked {
				self, _ = os.Stat(cleanCommon)
				looked = true
			}
			if self == nil {
				continue
			}
			if peer, err := os.Stat(e.CommonDir); err != nil || !os.SameFile(self, peer) {
				continue
			}
		}
		peers = append(peers, e)
	}
	sortLive(peers)
	return peers
}

// keepsLiveSessions reports whether root's record scope lets the file be kept.
// Where it does not, a file from before the scope changed is removed.
func keepsLiveSessions(root string) bool {
	if scope, _ := RecordScopeMarker(root); scope == RecordScopeV5 {
		return true
	}
	_ = os.Remove(filepath.Join(root, FileLiveSessions))
	return false
}

// touchedLive is cur at now with entry in it (TouchLiveSession).
func touchedLive(cur []LiveSessionEntry, entry LiveSessionEntry, now time.Time) []LiveSessionEntry {
	next := []LiveSessionEntry{}
	for _, prev := range liveAt(cur, now) {
		if prev.Session != entry.Session {
			next = append(next, prev)
			continue
		}
		if entry.CommonDir != "" && prev.CommonDir != "" && !sameCommonDir(entry.CommonDir, prev.CommonDir) {
			continue
		}
		entry.CommonDir = cmp.Or(entry.CommonDir, prev.CommonDir)
		entry.Worktree = cmp.Or(entry.Worktree, prev.Worktree)
		entry.UpdatedUnixMS = max(entry.UpdatedUnixMS, prev.UpdatedUnixMS)
		entry.LastMutUnixMS = max(entry.LastMutUnixMS, prev.LastMutUnixMS)
		entry.Paths = mergeLivePaths(prev.Paths, entry.Paths)
	}
	next = append(next, entry)
	sortLive(next)
	return next[:min(len(next), MaxLiveSessions)]
}

// liveAt is the entries of cur that name a session and are live at now.
func liveAt(cur []LiveSessionEntry, now time.Time) []LiveSessionEntry {
	cutoff := now.Add(-LiveSessionTTL).UnixMilli()
	return slices.DeleteFunc(slices.Clone(cur), func(e LiveSessionEntry) bool {
		return e.Session == "" || e.UpdatedUnixMS < cutoff
	})
}

// sortLive orders es by their last update, the latest first, and by session
// where two are as late.
func sortLive(es []LiveSessionEntry) {
	slices.SortFunc(es, func(a, b LiveSessionEntry) int {
		return cmp.Or(cmp.Compare(b.UpdatedUnixMS, a.UpdatedUnixMS), strings.Compare(a.Session, b.Session))
	})
}

// sameCommonDir reports whether a and b are one directory, by name or, where
// a link gives it two, on disk.
func sameCommonDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// cleanLivePath is p as the file holds a path, "" for one that is no path
// within a worktree or is too long to keep.
func cleanLivePath(p string) string {
	if p == "" {
		return ""
	}
	p = path.Clean(filepath.ToSlash(p))
	if p == "." || p == ".." || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "../") || len(p) > MaxPathBytes {
		return ""
	}
	return p
}

// cleanLivePaths is ps as the file holds them, each once, where it is last,
// and only the last limit of them; 0 is no limit.
func cleanLivePaths(ps []string, limit int) []string {
	seen := make(map[string]bool, len(ps))
	var out []string
	for i := len(ps) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if p := cleanLivePath(ps[i]); p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	slices.Reverse(out)
	return out
}

// mergeLivePaths is the paths a session has with the ones it changed since
// after them, the last MaxLiveSessionPaths.
func mergeLivePaths(prev, add []string) []string {
	return cleanLivePaths(slices.Concat(prev, add), MaxLiveSessionPaths)
}

// sharesLivePath reports whether a path of have is one of want, which is
// clean.
func sharesLivePath(have, want []string) bool {
	return slices.ContainsFunc(have, func(p string) bool {
		p = cleanLivePath(p)
		return p != "" && slices.Contains(want, p)
	})
}

// updateLiveSessions replaces the file by what change makes of its entries, or
// removes it where that is none. change is called again on a second read, so
// it must not keep what it is given.
//
// No lock is held from the read to the rename. A write over a file another
// process replaced since its read would drop what that one entered, so it
// looks once more when its own is synced, which is where the time goes, and
// starts over at most liveMergeTries times. That narrows the window and does
// not close it: what is lost there is an entry, which its session's next touch
// enters again.
func updateLiveSessions(root string, change func([]LiveSessionEntry) []LiveSessionEntry) error {
	file := filepath.Join(root, FileLiveSessions)
	for tries := 0; ; tries++ {
		cur, base := readLiveSessions(file)
		next := change(cur)
		if len(next) == 0 {
			if tries < liveMergeTries && liveReplaced(file, base) {
				continue
			}
			if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		encoded, err := encodeLiveSessions(next)
		if err != nil {
			return err
		}
		tmp, err := stageLiveSessions(root, encoded)
		if err != nil {
			return err
		}
		if tries < liveMergeTries && liveReplaced(file, base) {
			os.Remove(tmp) //nolint:errcheck // best effort, as a stage's own is
			continue
		}
		if err := os.Rename(tmp, file); err != nil {
			os.Remove(tmp) //nolint:errcheck // the rename error is what matters
			return err
		}
		return nil
	}
}

// liveReplaced reports whether the file is another than the one base was read
// of, nil where there was none: every write renames a new one into place, so
// one stat tells. A file gone since the read is one too, since a session that
// ended may have taken it away.
func liveReplaced(file string, base fs.FileInfo) bool {
	now, err := os.Lstat(file)
	switch {
	case err != nil:
		return base != nil
	case base == nil:
		return true
	}
	return !os.SameFile(base, now) || !base.ModTime().Equal(now.ModTime()) || base.Size() != now.Size()
}

// encodeLiveSessions is the file's text for es, in order, without the last of
// them where all are more than a read takes.
func encodeLiveSessions(es []LiveSessionEntry) ([]byte, error) {
	for {
		b, err := json.Marshal(struct {
			V        int                `json:"v"`
			Sessions []LiveSessionEntry `json:"sessions"`
		}{1, es})
		if err != nil || len(b) <= maxLiveSessionsBytes || len(es) <= 1 {
			return b, err
		}
		es = es[:len(es)-1]
	}
}

// stageLiveSessions writes encoded, synced, to a temporary file of its own
// under root, whose name it returns. Nothing is left behind where it fails.
func stageLiveSessions(root string, encoded []byte) (name string, err error) {
	removeStaleLiveTemps(root)
	tmp, err := os.CreateTemp(root, TempLiveSessionsPrefix+"*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp.Name()) //nolint:errcheck // best effort
		}
	}()
	err = tmp.Chmod(fileMode)
	if err == nil {
		_, err = tmp.Write(encoded)
	}
	if err == nil {
		err = syncFull(tmp)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	return tmp.Name(), err
}

// removeStaleLiveTemps removes the temporary files of writes killed before
// their rename. Best effort: one left is seen by the next write.
func removeStaleLiveTemps(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), TempLiveSessionsPrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) >= liveTempAge {
			os.Remove(filepath.Join(root, e.Name())) //nolint:errcheck // best effort
		}
	}
}

// readLiveSessions is the file's entries and its stat, nil for no file. One
// that is not a regular file, is over the cap or does not parse has no
// entries: a write replaces it, and a named pipe at the name holds no hook.
func readLiveSessions(file string) ([]LiveSessionEntry, fs.FileInfo) {
	// The stat is taken first: a file replaced between the two reads as
	// replaced once more, never as the one that was read.
	base, err := os.Lstat(file)
	if err != nil {
		return nil, nil
	}
	b, err := regfile.ReadCapped(file, maxLiveSessionsBytes)
	if err != nil {
		return nil, base
	}
	return parseLiveSessions(b), base
}

// The keys of the file and of an entry, in the order liveTopKeys and
// liveEntryKeys give them.
const (
	lkVersion = iota
	lkSessions
	lkCount
)

const (
	leSession = iota
	leCommonDir
	leWorktree
	leUpdated
	leLastMut
	lePaths
	leCount
)

// liveTopKeysOnce and liveEntryKeysOnce hold what the two functions return,
// built on the first call and never at init (RES-2).
var (
	liveTopKeysOnce struct {
		sync.Once
		v *jsonscan.KeySet
	}
	liveEntryKeysOnce struct {
		sync.Once
		v *jsonscan.KeySet
	}
)

func liveTopKeys() *jsonscan.KeySet {
	liveTopKeysOnce.Do(func() { liveTopKeysOnce.v = jsonscan.NewKeySet("v", "sessions") })
	return liveTopKeysOnce.v
}

func liveEntryKeys() *jsonscan.KeySet {
	liveEntryKeysOnce.Do(func() {
		liveEntryKeysOnce.v = jsonscan.NewKeySet("session", "common_dir", "worktree", "updated_unix_ms", "last_mut_unix_ms", "paths")
	})
	return liveEntryKeysOnce.v
}

// parseLiveSessions is the entries b holds, none for a text that is not the
// file's or is of another version. A value of the wrong kind reads as absent.
func parseLiveSessions(b []byte) []LiveSessionEntry {
	var top [lkCount]jsonscan.Span
	if jsonscan.Top(b, liveTopKeys(), top[:]) != nil || liveInt(b, top[lkVersion]) != 1 {
		return nil
	}
	var out []LiveSessionEntry
	_ = jsonscan.Elements(b, top[lkSessions], func(el jsonscan.Span) bool {
		var sp [leCount]jsonscan.Span
		if jsonscan.Field(b, el, liveEntryKeys(), sp[:]) != nil {
			return true
		}
		e := LiveSessionEntry{Session: liveText(b, sp[leSession]), CommonDir: liveText(b, sp[leCommonDir]), Worktree: liveText(b, sp[leWorktree]),
			UpdatedUnixMS: liveInt(b, sp[leUpdated]), LastMutUnixMS: liveInt(b, sp[leLastMut])}
		_ = jsonscan.Elements(b, sp[lePaths], func(p jsonscan.Span) bool {
			if s := liveText(b, p); s != "" {
				e.Paths = append(e.Paths, s)
			}
			return len(e.Paths) < MaxLiveSessionPaths
		})
		if e.Session != "" {
			out = append(out, e)
		}
		return true
	})
	return out
}

// liveText is a string value's text, "" for any other kind or a bad escape.
func liveText(b []byte, sp jsonscan.Span) string {
	if sp.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(b, sp)
	if err != nil {
		return ""
	}
	return s
}

// liveInt is a whole number's value, 0 for any other kind.
func liveInt(b []byte, sp jsonscan.Span) int64 {
	if sp.Kind != jsonscan.Number {
		return 0
	}
	n, err := strconv.ParseInt(string(sp.Raw(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
